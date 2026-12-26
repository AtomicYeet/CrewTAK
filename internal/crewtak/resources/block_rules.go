package resources

// Rules for Resources → Module Settings: the blocks on the Resources hub
// (Contacts, Policies, Union Docs, Crash Charts and any added later), who can
// see each one, who can change what's in it, and which files a document
// block takes. Standard library only so it is easy to test. Keep in step with
// the frontend's src/crewtak/resourceBlocks.js.

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Block kinds, picked when a block is added in Module Settings. There is
// only ever one phone book (key "contacts").
const (
	KindContacts  = "contacts"  // phone book
	KindDocuments = "documents" // document library
	KindPasswords = "passwords" // communal passwords and PINs
)

func validKind(k string) bool {
	return k == KindContacts || k == KindDocuments || k == KindPasswords
}

// usesFileTypes: only document libraries take uploads.
func usesFileTypes(kind string) bool { return kind == KindDocuments }

// Access levels for viewing a block and for managing what's in it.
const (
	AccessEveryone = "everyone" // anyone on the crew
	AccessManagers = "managers" // managers and admins
	AccessAdmins   = "admins"   // admins only
)

// Crew ranks for access checks. The original account counts as an admin.
const (
	rankCrew    = 0
	rankManager = 1
	rankAdmin   = 2
)

var accessRanks = map[string]int{
	AccessEveryone: rankCrew,
	AccessManagers: rankManager,
	AccessAdmins:   rankAdmin,
}

func validAccess(a string) bool {
	_, ok := accessRanks[a]
	return ok
}

// rankForRole turns a crew role into a rank. owner = the original account.
func rankForRole(role string, owner bool) int {
	if owner {
		return rankAdmin
	}
	switch role {
	case "admin":
		return rankAdmin
	case "manager":
		return rankManager
	}
	return rankCrew
}

// canEditBlockSettings: admins and managers open Module Settings.
func canEditBlockSettings(rank int) bool { return rank >= rankManager }

// blockAccess says what someone of this rank can do with a block. A hidden
// block is off the hub for everyone; only people who can edit Module Settings
// can still open it (to tidy it up before showing it again).
func blockAccess(viewAccess, manageAccess string, hidden bool, rank int) (canView, canManage bool) {
	canView = rank >= accessRanks[viewAccess]
	if hidden && !canEditBlockSettings(rank) {
		canView = false
	}
	canManage = canView && rank >= accessRanks[manageAccess]
	return canView, canManage
}

// File type groups a document block can accept.
const (
	FileTypePDF   = "pdf"
	FileTypeWord  = "word"
	FileTypeExcel = "excel"
	FileTypeImage = "image"
)

// fileTypeOrder is the order groups are stored and listed in.
var fileTypeOrder = []string{FileTypePDF, FileTypeWord, FileTypeExcel, FileTypeImage}

var fileTypeExts = map[string][]string{
	FileTypePDF:   {".pdf"},
	FileTypeWord:  {".doc", ".docx"},
	FileTypeExcel: {".xls", ".xlsx"},
	FileTypeImage: {".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic", ".heif"},
}

var fileTypeNames = map[string]string{
	FileTypePDF:   "PDF",
	FileTypeWord:  "Word",
	FileTypeExcel: "Excel",
	FileTypeImage: "image (JPG, PNG, GIF, WebP, HEIC)",
}

// allFileTypes is what Policies and Union Docs took before Module Settings.
var allFileTypes = []string{FileTypePDF, FileTypeWord, FileTypeExcel, FileTypeImage}

// normalizeFileTypes drops unknowns and duplicates and puts them in order.
func normalizeFileTypes(in []string) []string {
	want := map[string]bool{}
	for _, t := range in {
		want[strings.ToLower(strings.TrimSpace(t))] = true
	}
	out := []string{}
	for _, t := range fileTypeOrder {
		if want[t] {
			out = append(out, t)
		}
	}
	return out
}

// parseFileTypes reads the stored comma list ("pdf,image").
func parseFileTypes(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	return normalizeFileTypes(strings.Split(s, ","))
}

func joinFileTypes(types []string) string {
	return strings.Join(normalizeFileTypes(types), ",")
}

// fileTypesText: ["pdf","image"] → "PDF and image (JPG, PNG, GIF, WebP, HEIC)".
func fileTypesText(types []string) string {
	names := []string{}
	for _, t := range normalizeFileTypes(types) {
		names = append(names, fileTypeNames[t])
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// fileTypeAllowed checks a file name against a block's accepted groups.
func fileTypeAllowed(name string, types []string) error {
	ext := fileExt(name)
	for _, t := range normalizeFileTypes(types) {
		for _, e := range fileTypeExts[t] {
			if e == ext {
				return nil
			}
		}
	}
	return fmt.Errorf("Only %s files can be uploaded here", fileTypesText(types))
}

// Icons a block can use (the frontend maps each to a picture).
var blockIcons = []string{
	"contacts", "gavel", "handshake", "flight", "map", "folder",
	"description", "book", "fire", "medical", "warning", "build",
	"lock", "key",
}

func validIcon(icon string) bool {
	for _, i := range blockIcons {
		if i == icon {
			return true
		}
	}
	return false
}

const (
	maxBlockTitle = 60
	maxBlockBlurb = 120
	maxBlockKey   = 20 // documents.category is size 20
)

type blockFields struct {
	Kind         string   `json:"kind"` // only read when adding a block
	Title        string   `json:"title"`
	Blurb        string   `json:"blurb"`
	Icon         string   `json:"icon"`
	ViewAccess   string   `json:"viewAccess"`
	ManageAccess string   `json:"manageAccess"`
	FileTypes    []string `json:"fileTypes"`
	Hidden       bool     `json:"hidden"`
}

// normalizeBlock tidies and checks a block's settings. Only document blocks
// have file types.
func normalizeBlock(f blockFields, kind string) (blockFields, error) {
	out := blockFields{
		Title:        collapseSpaces(f.Title),
		Blurb:        collapseSpaces(f.Blurb),
		Icon:         strings.TrimSpace(f.Icon),
		ViewAccess:   strings.TrimSpace(f.ViewAccess),
		ManageAccess: strings.TrimSpace(f.ManageAccess),
		FileTypes:    normalizeFileTypes(f.FileTypes),
		Hidden:       f.Hidden,
	}
	if out.Icon == "" {
		out.Icon = "folder"
	}
	if out.Title == "" {
		return out, errors.New("Name is required")
	}
	if len([]rune(out.Title)) > maxBlockTitle {
		return out, fmt.Errorf("Name can be at most %d characters", maxBlockTitle)
	}
	if len([]rune(out.Blurb)) > maxBlockBlurb {
		return out, fmt.Errorf("Description can be at most %d characters", maxBlockBlurb)
	}
	if !validIcon(out.Icon) {
		return out, errors.New("Pick an icon from the list")
	}
	if !validAccess(out.ViewAccess) || !validAccess(out.ManageAccess) {
		return out, errors.New("Pick who can view and who can manage")
	}
	if accessRanks[out.ManageAccess] < accessRanks[out.ViewAccess] {
		return out, errors.New("Who can manage can't be wider than who can view")
	}
	if !usesFileTypes(kind) {
		out.FileTypes = []string{}
	} else if len(out.FileTypes) == 0 {
		return out, errors.New("Pick at least one file type")
	}
	return out, nil
}

// unionOnly: Union Docs lives in the IAFF Union module, not on the Resources
// hub. Only union members (Settings → Crew Users) can open it, whatever their
// crew role, and it isn't in Resources → Module Settings.
func unionOnly(key string) bool { return key == CategoryUnion }

// Keys that can't be used for a new block: they're pages of their own, or
// (union) belong to the IAFF Union module.
var reservedBlockKeys = map[string]bool{"settings": true, "contacts": true, "new": true, CategoryUnion: true}

// blockKeyFor makes the address of a new block from its name
// ("Crash Charts" → "crash-charts"), unique among `taken`.
func blockKeyFor(title string, taken map[string]bool) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "block"
	}
	key := shortenKey(base, maxBlockKey)
	for n := 2; taken[key] || reservedBlockKeys[key]; n++ {
		suffix := fmt.Sprintf("-%d", n)
		key = shortenKey(base, maxBlockKey-len(suffix)) + suffix
	}
	return key
}

// shortenKey cuts a key to max bytes, at a dash between words if there is one.
func shortenKey(key string, max int) string {
	if len(key) <= max {
		return key
	}
	cut := key[:max]
	if i := strings.LastIndex(cut, "-"); i >= 3 {
		cut = cut[:i]
	}
	return strings.Trim(cut, "-")
}

// defaultBlock is one of the blocks every crew starts with.
type defaultBlock struct {
	Key, Kind, Title, Blurb, Icon string
	ViewAccess, ManageAccess      string
	FileTypes                     []string
}

// defaultBlocks: the three blocks that existed before Module Settings (same
// access as before: anyone edits Contacts, admins + managers manage the
// document libraries) plus Crash Charts (PDFs and pictures). They can be
// deleted once empty, like blocks added later, except Union Docs, which shows
// in the IAFF Union module instead (see unionOnly).
var defaultBlocks = []defaultBlock{
	{contactsBlockKey, KindContacts, "Contacts", "Phone book: names, phone numbers and emails", "contacts",
		AccessEveryone, AccessEveryone, nil},
	{CategoryPolicies, KindDocuments, "Policies", "Department policies, SOGs and procedures", "gavel",
		AccessEveryone, AccessManagers, allFileTypes},
	{CategoryUnion, KindDocuments, "Union Docs", "Union contract (CBA), MOUs and other union documents", "handshake",
		AccessEveryone, AccessManagers, allFileTypes},
	{"crash-charts", KindDocuments, "Crash Charts", "Aircraft crash and rescue charts", "flight",
		AccessEveryone, AccessManagers, []string{FileTypePDF, FileTypeImage}},
}

// contactsBlockKey: the one phone book's key (and its page, /resources/contacts).
const contactsBlockKey = "contacts"
