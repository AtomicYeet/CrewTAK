package resources

import (
	"strings"
	"testing"
)

func TestBlockAccess(t *testing.T) {
	cases := []struct {
		view, manage string
		hidden       bool
		rank         int
		canView      bool
		canManage    bool
	}{
		{AccessEveryone, AccessManagers, false, rankCrew, true, false},
		{AccessEveryone, AccessManagers, false, rankManager, true, true},
		{AccessEveryone, AccessEveryone, false, rankCrew, true, true},
		{AccessManagers, AccessManagers, false, rankCrew, false, false},
		{AccessAdmins, AccessAdmins, false, rankManager, false, false},
		{AccessAdmins, AccessAdmins, false, rankAdmin, true, true},
		// Hidden: off for crew even when everyone could see it ...
		{AccessEveryone, AccessEveryone, true, rankCrew, false, false},
		// ... but managers/admins can still open it.
		{AccessEveryone, AccessManagers, true, rankManager, true, true},
	}
	for i, c := range cases {
		v, m := blockAccess(c.view, c.manage, c.hidden, c.rank)
		if v != c.canView || m != c.canManage {
			t.Errorf("case %d: got view=%v manage=%v, want %v %v", i, v, m, c.canView, c.canManage)
		}
	}
}

func TestRankForRole(t *testing.T) {
	if rankForRole("member", true) != rankAdmin {
		t.Error("original account should count as admin")
	}
	if rankForRole("admin", false) != rankAdmin || rankForRole("manager", false) != rankManager || rankForRole("member", false) != rankCrew {
		t.Error("role ranks wrong")
	}
	if canEditBlockSettings(rankCrew) || !canEditBlockSettings(rankManager) {
		t.Error("settings should be managers and admins")
	}
}

func TestFileTypes(t *testing.T) {
	if got := joinFileTypes([]string{"image", "PDF", "bogus", "pdf"}); got != "pdf,image" {
		t.Errorf("join: %q", got)
	}
	if got := parseFileTypes(" pdf, image "); strings.Join(got, ",") != "pdf,image" {
		t.Errorf("parse: %v", got)
	}
	if len(parseFileTypes("")) != 0 {
		t.Error("empty should parse to none")
	}
	crash := []string{FileTypePDF, FileTypeImage}
	if fileTypeAllowed("B737.PDF", crash) != nil || fileTypeAllowed("a320.heic", crash) != nil {
		t.Error("pdf / image should be allowed")
	}
	err := fileTypeAllowed("charts.docx", crash)
	if err == nil || err.Error() != "Only PDF and image (JPG, PNG, GIF, WebP, HEIC) files can be uploaded here" {
		t.Errorf("docx: %v", err)
	}
	if got := fileTypesText(allFileTypes); got != "PDF, Word, Excel and image (JPG, PNG, GIF, WebP, HEIC)" {
		t.Errorf("text: %q", got)
	}
}

func TestNormalizeBlock(t *testing.T) {
	ok := blockFields{Title: "  Crash   Charts ", Icon: "flight", ViewAccess: "everyone", ManageAccess: "managers", FileTypes: []string{"image", "pdf"}}
	got, err := normalizeBlock(ok, KindDocuments)
	if err != nil || got.Title != "Crash Charts" || strings.Join(got.FileTypes, ",") != "pdf,image" {
		t.Fatalf("got %+v %v", got, err)
	}
	bad := []struct {
		f    blockFields
		kind string
		want string
	}{
		{blockFields{Title: " ", ViewAccess: "everyone", ManageAccess: "everyone", FileTypes: []string{"pdf"}}, KindDocuments, "Name"},
		{blockFields{Title: strings.Repeat("x", 61), ViewAccess: "everyone", ManageAccess: "everyone", FileTypes: []string{"pdf"}}, KindDocuments, "60"},
		{blockFields{Title: "x", ViewAccess: "admins", ManageAccess: "managers", FileTypes: []string{"pdf"}}, KindDocuments, "wider"},
		{blockFields{Title: "x", ViewAccess: "nobody", ManageAccess: "everyone", FileTypes: []string{"pdf"}}, KindDocuments, "Pick who"},
		{blockFields{Title: "x", ViewAccess: "everyone", ManageAccess: "everyone"}, KindDocuments, "file type"},
		{blockFields{Title: "x", Icon: "skull", ViewAccess: "everyone", ManageAccess: "everyone", FileTypes: []string{"pdf"}}, KindDocuments, "icon"},
	}
	for i, b := range bad {
		if _, err := normalizeBlock(b.f, b.kind); err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("case %d: %v", i, err)
		}
	}
	// Contacts and Passwords take no file types (and drop any sent).
	for _, kind := range []string{KindContacts, KindPasswords} {
		c, err := normalizeBlock(blockFields{Title: "x", Icon: "lock", ViewAccess: "everyone", ManageAccess: "managers", FileTypes: []string{"pdf"}}, kind)
		if err != nil || len(c.FileTypes) != 0 {
			t.Errorf("%s: %+v %v", kind, c, err)
		}
	}
	if !validKind(KindPasswords) || validKind("bogus") || validKind("") {
		t.Error("validKind")
	}
}

func TestBlockKeyFor(t *testing.T) {
	taken := map[string]bool{"policies": true, "union": true, "crash-charts": true}
	cases := map[string]string{
		"Crash Charts":          "crash-charts-2",
		"Pre-Plans / Buildings": "pre-plans-buildings",
		"!!!":                   "block",
		"Settings":              "settings-2",
		"Hazmat Reference Guides for the Airport": "hazmat-reference",
	}
	for title, want := range cases {
		if got := blockKeyFor(title, taken); got != want {
			t.Errorf("%q: got %q want %q", title, got, want)
		}
		if got := blockKeyFor(title, taken); len(got) > maxBlockKey {
			t.Errorf("%q too long: %q", title, got)
		}
	}
}

func TestDefaultBlocksAreValid(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range defaultBlocks {
		if seen[d.Key] {
			t.Errorf("duplicate key %s", d.Key)
		}
		seen[d.Key] = true
		if _, err := normalizeBlock(blockFields{Title: d.Title, Blurb: d.Blurb, Icon: d.Icon, ViewAccess: d.ViewAccess, ManageAccess: d.ManageAccess, FileTypes: d.FileTypes}, d.Kind); err != nil {
			t.Errorf("%s: %v", d.Key, err)
		}
	}
}
