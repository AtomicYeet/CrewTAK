package resources

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	pdfHead  = []byte("%PDF-1.7\n%âãÏÓ\n")
	zipHead  = []byte("PK\x03\x04\x14\x00\x06\x00")
	jpegHead = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
)

func TestCheckDocumentFileTypes(t *testing.T) {
	cases := []struct {
		name  string
		head  []byte
		label string
	}{
		{"CBA 2025-2028.pdf", pdfHead, "PDF"},
		{"SOG A22.PDF", pdfHead, "PDF"},
		{"Holdover form.docx", zipHead, "Word"},
		{"OT tracker.xlsx", zipHead, "Excel"},
		{"old policy.doc", oleMagic, "Word"},
		{"old sheet.xls", oleMagic, "Excel"},
		{"scan.jpg", jpegHead, "Image"},
		{"scan.png", []byte("\x89PNG\r\n\x1a\n...."), "Image"},
		{"photo.heic", []byte("\x00\x00\x00\x18ftypheic\x00\x00"), "Image"},
	}
	for _, tc := range cases {
		k, err := checkDocumentFile(tc.name, 1000, tc.head)
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if k.Label != tc.label {
			t.Fatalf("%s: kind %q want %q", tc.name, k.Label, tc.label)
		}
	}
}

func TestCheckDocumentFileRejects(t *testing.T) {
	if _, err := checkDocumentFile("notes.txt", 10, []byte("hello")); err == nil {
		t.Fatal("txt should be refused")
	}
	if _, err := checkDocumentFile("evil.svg", 10, []byte("<svg")); err == nil {
		t.Fatal("svg should be refused")
	}
	if _, err := checkDocumentFile("page.html", 10, []byte("<html>")); err == nil {
		t.Fatal("html should be refused")
	}
	if _, err := checkDocumentFile("fake.pdf", 10, []byte("<html><script>")); err == nil || !strings.Contains(err.Error(), "PDF") {
		t.Fatalf("renamed html should be refused as not a PDF, got %v", err)
	}
	if _, err := checkDocumentFile("empty.pdf", 0, nil); err == nil {
		t.Fatal("empty file should be refused")
	}
	_, err := checkDocumentFile("huge.pdf", MaxDocumentBytes+1, pdfHead)
	if !errors.Is(err, errDocTooBig) {
		t.Fatalf("over 50 MB should be too big, got %v", err)
	}
	if _, err := checkDocumentFile("max.pdf", MaxDocumentBytes, pdfHead); err != nil {
		t.Fatalf("exactly 50 MB should be fine, got %v", err)
	}
}

func TestPDFHeaderAfterJunk(t *testing.T) {
	head := append([]byte("\xEF\xBB\xBF\r\n"), pdfHead...)
	if _, err := checkDocumentFile("a.pdf", 100, head); err != nil {
		t.Fatalf("header within first KB should be accepted: %v", err)
	}
}

func TestCleanFileName(t *testing.T) {
	cases := map[string]string{
		"C:\\Users\\todd\\Desktop\\SOG A22.pdf": "SOG A22.pdf",
		"../../etc/passwd.pdf":                  "passwd.pdf",
		"  two   spaces .pdf ":                  "two spaces .pdf",
		"quote\"d\x00name.pdf":                  "quotedname.pdf",
	}
	for in, want := range cases {
		if got := cleanFileName(in); got != want {
			t.Fatalf("cleanFileName(%q) = %q want %q", in, got, want)
		}
	}
	long := strings.Repeat("a", 300) + ".pdf"
	got := cleanFileName(long)
	if len([]rune(got)) != maxFileNameLen || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("long name not shortened with extension kept: %d %q", len(got), got[len(got)-8:])
	}
}

func TestNormalizeDocument(t *testing.T) {
	f, err := normalizeDocument(documentFields{Title: "  SOG   A22 ", Notes: " Holdovers \n"}, "x.pdf")
	if err != nil || f.Title != "SOG A22" || f.Notes != "Holdovers" {
		t.Fatalf("got %+v %v", f, err)
	}
	f, err = normalizeDocument(documentFields{}, "Local_1234 CBA 2025-2028.pdf")
	if err != nil || f.Title != "Local 1234 CBA 2025-2028" {
		t.Fatalf("title from file name: got %+v %v", f, err)
	}
	if _, err := normalizeDocument(documentFields{}, ""); err == nil {
		t.Fatal("title required when there is no file name")
	}
	if _, err := normalizeDocument(documentFields{Title: strings.Repeat("x", maxTitleLen+1)}, ""); err == nil {
		t.Fatal("long title should be refused")
	}
	if _, err := normalizeDocument(documentFields{Title: "ok", Notes: strings.Repeat("x", maxNotesLen+1)}, ""); err == nil {
		t.Fatal("long notes should be refused")
	}
}

func TestNaturalSort(t *testing.T) {
	got := []string{"SOG A10", "sog a2", "Bloodborne", "SOG A22", "SOG A1", "sog b1", "2024 MOU"}
	sort.SliceStable(got, func(i, j int) bool { return naturalLess(got[i], got[j]) })
	want := []string{"2024 MOU", "Bloodborne", "SOG A1", "sog a2", "SOG A10", "SOG A22", "sog b1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestDocLinks(t *testing.T) {
	secret := []byte("test-secret")
	now := time.Date(2026, 11, 28, 18, 0, 0, 0, time.UTC)
	link := docFileLink(secret, 42, now, true)
	if !strings.HasPrefix(link, "/crewtak/document-files/42?") || !strings.HasSuffix(link, "&dl=1") {
		t.Fatalf("unexpected link %q", link)
	}
	exp := now.Add(docLinkTTL).Unix()
	sig := linkSignature(secret, docLinkScope, 42, exp)
	es := strconv.FormatInt(exp, 10)
	if !validDocLink(secret, 42, es, sig, now) {
		t.Fatal("fresh link should be valid")
	}
	if validDocLink(secret, 43, es, sig, now) {
		t.Fatal("signature must not work for another file")
	}
	if validDocLink([]byte("other"), 42, es, sig, now) {
		t.Fatal("signature must not work with another secret")
	}
	if validDocLink(secret, 42, es, sig, now.Add(docLinkTTL+time.Minute)) {
		t.Fatal("expired link should be refused")
	}
	if validDocLink(secret, 42, strconv.FormatInt(exp+3600, 10), sig, now) {
		t.Fatal("changing the expiry must break the signature")
	}
}
