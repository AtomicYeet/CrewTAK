package schedule

import (
	"context"
	"testing"

	"donetick.com/core/internal/crewtak/schedule/forcelist"
	"gorm.io/gorm"
)

// The Force List tab as photographed: rank order, force hours and total hours.
var sheet2026Expect = []struct {
	key          string
	force, total float64
}{
	{"malueg", 72, 84}, {"rickert", 122, 146}, {"helbing", 176, 188},
	{"francis", 157, 193}, {"printz", 196, 208}, {"barden", 192, 226},
	{"mullard", 72, 228}, {"gomez", 84, 240}, {"wells", 72, 303.5},
}

func TestSheet2026DataMatchesForceListTab(t *testing.T) {
	if len(sheet2026Forces) != 54 {
		t.Errorf("force events: got %d, want 54", len(sheet2026Forces))
	}
	force := map[string]int{}
	for _, f := range sheet2026Forces {
		if _, ok := forcelist.ParseWorkDate(f.WorkDate); !ok || f.WorkDate[:4] != "2026" {
			t.Errorf("row %d: bad date %q", f.Row, f.WorkDate)
		}
		force[f.Key] += f.Minutes
	}
	people := map[string]sheetPerson{}
	for _, p := range sheet2026People {
		people[p.Key] = p
	}
	for _, e := range sheet2026Expect {
		p, ok := people[e.key]
		if !ok {
			t.Fatalf("%s missing", e.key)
		}
		if got := float64(force[e.key]) / 60; got != e.force {
			t.Errorf("%s force hours: got %v, want %v", e.key, got, e.force)
		}
		if got := float64(force[e.key]+p.VoluntaryMinutes) / 60; got != e.total {
			t.Errorf("%s total hours: got %v, want %v", e.key, got, e.total)
		}
	}
}

func TestMatchSheetPerson(t *testing.T) {
	logins := []sheetLogin{
		{UserID: 1, Email: "ARickert@ATWairport.com", Username: "alex"},
		{UserID: 2, DisplayName: "Nick Helbing", Username: "nick"},
		{UserID: 3, DisplayName: "Mike Malueg", Username: "mike"},
		{UserID: 4, DisplayName: "Matt Malueg", Username: "matt"},
		{UserID: 5, Username: "gomez"},
		{UserID: 6, DisplayName: "Wellsley", Username: "sam"},
	}
	cases := []struct {
		key  string
		want int // 0 = no match
	}{
		{"rickert", 1}, // email, any case
		{"helbing", 2}, // last name in display name
		{"malueg", 0},  // two logins share the name
		{"gomez", 5},   // last name as username
		{"wells", 0},   // "Wellsley" is not the word "Wells"
		{"barden", 0},
	}
	people := map[string]sheetPerson{}
	for _, p := range sheet2026People {
		people[p.Key] = p
	}
	for _, c := range cases {
		got, ok := matchSheetPerson(people[c.key], logins)
		if (c.want == 0) == ok || (ok && got.UserID != c.want) {
			t.Errorf("%s: got user %d ok=%v, want %d", c.key, got.UserID, ok, c.want)
		}
	}
}

func importTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testDB(t)
	for _, sql := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, display_name TEXT, email TEXT, user_type INTEGER, crew_shift TEXT, crew_rank TEXT, hire_date TEXT)`,
		`CREATE TABLE user_circles (id INTEGER PRIMARY KEY, user_id INTEGER, circle_id INTEGER, role TEXT)`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(&sheetMarker{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func addLogin(t *testing.T, db *gorm.DB, id int, username, display, email, shift string, userType int) {
	t.Helper()
	if err := db.Exec(`INSERT INTO users (id, username, display_name, email, user_type, crew_shift, crew_rank, hire_date) VALUES (?, ?, ?, ?, ?, ?, '', '')`,
		id, username, display, email, userType, shift).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO user_circles (user_id, circle_id, role) VALUES (?, 7, 'member')`, id).Error; err != nil {
		t.Fatal(err)
	}
}

func TestImportSheet2026(t *testing.T) {
	sheet2026Done.Store(false)
	t.Cleanup(func() { sheet2026Done.Store(false) })
	db := importTestDB(t)
	ctx := context.Background()

	addLogin(t, db, 1, "apsadmin", "", "", "", 0) // the owner account is never matched
	shifts := map[string]string{"gomez": "A", "mullard": "A", "malueg": "A", "helbing": "B", "barden": "B", "francis": "B", "wells": "C", "printz": "C", "rickert": "C"}
	id := 10
	for _, p := range sheet2026People {
		if p.Key == "wells" {
			continue // added later
		}
		addLogin(t, db, id, p.Key, "", p.Email, shifts[p.Key], 1)
		id++
	}
	// A test entry that the import must clear.
	if err := db.Create(&OTEntry{CircleID: 7, UserID: 10, WorkDate: "2026-03-01", Minutes: 600, Kind: "OT", IsTest: true}).Error; err != nil {
		t.Fatal(err)
	}

	waiting, err := ImportSheet2026(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 1 || waiting[0] != "Capt Wells" {
		t.Fatalf("waiting: %v", waiting)
	}
	var tests int64
	db.Model(&OTEntry{}).Where("is_test = ?", true).Count(&tests)
	if tests != 0 {
		t.Errorf("test entries left: %d", tests)
	}

	// Running again adds nothing.
	var before, after int64
	db.Model(&OTEntry{}).Count(&before)
	if _, err := ImportSheet2026(ctx, db); err != nil {
		t.Fatal(err)
	}
	db.Model(&OTEntry{}).Count(&after)
	if before != after {
		t.Errorf("second run added %d entries", after-before)
	}

	// Wells gets a login (matched by last name); the next run brings him in.
	addLogin(t, db, 99, "scott", "Scott Wells", "", "C", 1)
	waiting, err = ImportSheet2026(ctx, db)
	if err != nil || len(waiting) != 0 || !sheet2026Done.Load() {
		t.Fatalf("after adding Wells: waiting=%v err=%v done=%v", waiting, err, sheet2026Done.Load())
	}

	// The force list now matches the sheet's ranks and totals.
	people, err := loadPeople(db, 7)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := loadEntries(db, 7, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 54+9 {
		t.Errorf("entries: got %d, want 63", len(entries))
	}
	rows := forcelist.BuildForceList(people, toRuleEntries(entries), 2026)
	if len(rows) != 9 {
		t.Fatalf("force list rows: %d", len(rows))
	}
	for i, e := range sheet2026Expect {
		r := rows[i]
		name := r.Name
		if e.key == "wells" {
			name = "wells" // display name "Scott Wells"
			if r.Name != "Scott Wells" {
				t.Errorf("rank %d: got %s, want Scott Wells", i+1, r.Name)
			}
		} else if name != e.key {
			t.Errorf("rank %d: got %s, want %s", i+1, r.Name, e.key)
		}
		if got := float64(r.Minutes) / 60; got != e.total {
			t.Errorf("%s total: got %v, want %v", e.key, got, e.total)
		}
	}
}
