package resources

// Rules for the Resources document libraries (Policies, Union Docs, Crash
// Charts, ...). Standard library only so they
// are easy to test. Keep the categories, file types and limits in step with
// the frontend's src/crewtak/documents.js.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Categories of the starting document blocks. A document's category is the
// key of its Resources block (blocks.go); blocks added in Module Settings get
// their own keys.
const (
	CategoryPolicies = "policies"
	CategoryUnion    = "union"
)

const (
	// MaxDocumentBytes is the largest file accepted (50 MB).
	MaxDocumentBytes = 50 << 20
	maxTitleLen      = 150
	maxNotesLen      = 300
	maxFileNameLen   = 200
	// docLinkTTL: how long an open/download link from the list stays good.
	docLinkTTL = 12 * time.Hour
)

var errDocTooBig = errors.New("That file is over the 50 MB limit")

// docKind describes one accepted file type.
type docKind struct {
	Label       string // shown on the page: PDF, Word, Excel, Image
	ContentType string
	Inline      bool // opens in the browser rather than downloading
	magic       func(head []byte) bool
}

var (
	oleMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1} // .doc / .xls
	zipMagic = []byte("PK\x03\x04")                                   // .docx / .xlsx
)

func isPDF(h []byte) bool {
	// The spec allows junk before the header; readers look in the first 1 KB.
	if len(h) > 1024 {
		h = h[:1024]
	}
	return bytes.Contains(h, []byte("%PDF-"))
}
func isOLE(h []byte) bool  { return bytes.HasPrefix(h, oleMagic) }
func isZip(h []byte) bool  { return bytes.HasPrefix(h, zipMagic) }
func isJPEG(h []byte) bool { return bytes.HasPrefix(h, []byte{0xFF, 0xD8, 0xFF}) }
func isPNG(h []byte) bool  { return bytes.HasPrefix(h, []byte("\x89PNG\r\n\x1a\n")) }
func isGIF(h []byte) bool  { return bytes.HasPrefix(h, []byte("GIF8")) }
func isWebP(h []byte) bool {
	return len(h) >= 12 && bytes.Equal(h[:4], []byte("RIFF")) && bytes.Equal(h[8:12], []byte("WEBP"))
}
func isHEIC(h []byte) bool { return len(h) >= 12 && bytes.Equal(h[4:8], []byte("ftyp")) }

var docKinds = map[string]docKind{
	".pdf":  {"PDF", "application/pdf", true, isPDF},
	".doc":  {"Word", "application/msword", false, isOLE},
	".docx": {"Word", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", false, isZip},
	".xls":  {"Excel", "application/vnd.ms-excel", false, isOLE},
	".xlsx": {"Excel", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", false, isZip},
	".jpg":  {"Image", "image/jpeg", true, isJPEG},
	".jpeg": {"Image", "image/jpeg", true, isJPEG},
	".png":  {"Image", "image/png", true, isPNG},
	".gif":  {"Image", "image/gif", true, isGIF},
	".webp": {"Image", "image/webp", true, isWebP},
	".heic": {"Image", "image/heic", true, isHEIC},
	".heif": {"Image", "image/heif", true, isHEIC},
}

func fileExt(name string) string {
	return strings.ToLower(path.Ext(name))
}

// kindForFile returns the kind for a stored file name (unknown → download as
// a generic file).
func kindForFile(name string) docKind {
	if k, ok := docKinds[fileExt(name)]; ok {
		return k
	}
	return docKind{Label: "File", ContentType: "application/octet-stream"}
}

// cleanFileName keeps just the base name, drops control characters and
// shortens it (keeping the extension) so it is safe to store and to send back
// in a download header.
func cleanFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '"' {
			return -1
		}
		return r
	}, name)
	name = collapseSpaces(name)
	if r := []rune(name); len(r) > maxFileNameLen {
		ext := []rune(path.Ext(name))
		if len(ext) > 10 {
			ext = nil
		}
		name = string(r[:maxFileNameLen-len(ext)]) + string(ext)
	}
	return name
}

// checkDocumentFile validates an upload by name, size and its first bytes.
func checkDocumentFile(name string, size int64, head []byte) (docKind, error) {
	if size <= 0 {
		return docKind{}, errors.New("That file is empty")
	}
	if size > MaxDocumentBytes {
		return docKind{}, errDocTooBig
	}
	k, ok := docKinds[fileExt(name)]
	if !ok {
		return docKind{}, errors.New("Only PDF, Word, Excel and image files (JPG, PNG, GIF, WebP, HEIC) can be uploaded")
	}
	if !k.magic(head) {
		return docKind{}, fmt.Errorf("That file doesn't look like a real %s file", k.Label)
	}
	return k, nil
}

// collapseSpaces is shared with the Contacts rules (contact_fields.go).

// titleFromFileName: "SOG_A22 Holdovers.pdf" → "SOG A22 Holdovers".
func titleFromFileName(name string) string {
	base := strings.TrimSuffix(name, path.Ext(name))
	base = strings.NewReplacer("_", " ").Replace(base)
	return collapseSpaces(base)
}

type documentFields struct {
	Title string `json:"title"`
	Notes string `json:"notes"`
}

// normalizeDocument tidies and checks the title and notes. fileName (may be
// empty) supplies the title when none was typed.
func normalizeDocument(f documentFields, fileName string) (documentFields, error) {
	out := documentFields{
		Title: collapseSpaces(f.Title),
		Notes: strings.TrimSpace(f.Notes),
	}
	if out.Title == "" && fileName != "" {
		out.Title = titleFromFileName(fileName)
		if r := []rune(out.Title); len(r) > maxTitleLen {
			out.Title = strings.TrimSpace(string(r[:maxTitleLen]))
		}
	}
	if out.Title == "" {
		return out, errors.New("Title is required")
	}
	if len([]rune(out.Title)) > maxTitleLen {
		return out, fmt.Errorf("Title can be at most %d characters", maxTitleLen)
	}
	if len([]rune(out.Notes)) > maxNotesLen {
		return out, fmt.Errorf("Notes can be at most %d characters", maxNotesLen)
	}
	return out, nil
}

// naturalLess compares titles ignoring case, with runs of digits compared as
// numbers ("SOG A2" before "SOG A10").
func naturalLess(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		ca, cb := a[0], b[0]
		if isDigit(ca) && isDigit(cb) {
			na, ra := leadingDigits(a)
			nb, rb := leadingDigits(b)
			ta, tb := strings.TrimLeft(na, "0"), strings.TrimLeft(nb, "0")
			if len(ta) != len(tb) {
				return len(ta) < len(tb)
			}
			if ta != tb {
				return ta < tb
			}
			a, b = ra, rb
			continue
		}
		if ca != cb {
			return ca < cb
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func leadingDigits(s string) (string, string) {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

// --- signed file links ---------------------------------------------------------
// The list hands out short-lived signed links so a file opens in a normal
// browser tab (which can't send the login token). Only someone who could load
// the list gets a link.

func linkSignature(secret []byte, scope string, id int, exp int64) string {
	mac := hmac.New(sha256.New, secret)
	fmt.Fprintf(mac, "%s:%d:%d", scope, id, exp)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignedFileLink is a link to path/<id> (relative to /api/v1) that stays good
// for docLinkTTL. scope keeps one kind of file's links from opening another's.
func SignedFileLink(secret []byte, scope, path string, id int, now time.Time, download bool) string {
	exp := now.Add(docLinkTTL).Unix()
	link := fmt.Sprintf("%s/%d?exp=%d&sig=%s", path, id, exp, linkSignature(secret, scope, id, exp))
	if download {
		link += "&dl=1"
	}
	return link
}

// ValidFileLink checks a SignedFileLink's exp and sig.
func ValidFileLink(secret []byte, scope string, id int, expStr, sig string, now time.Time) bool {
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || sig == "" || now.Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(linkSignature(secret, scope, id, exp)), []byte(sig))
}

const docLinkScope = "crewtak-doc"

func docFileLink(secret []byte, versionID int, now time.Time, download bool) string {
	return SignedFileLink(secret, docLinkScope, "/crewtak/document-files", versionID, now, download)
}

func validDocLink(secret []byte, versionID int, expStr, sig string, now time.Time) bool {
	return ValidFileLink(secret, docLinkScope, versionID, expStr, sig, now)
}
