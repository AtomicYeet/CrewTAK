package schedule

import (
	"context"
	"testing"

	"donetick.com/core/internal/crewtak/schedule/forcelist"
	"gorm.io/gorm"
)

// Whole-year 2026 totals from the calendar export (hours), in force-list
// order: forced (OT Forced + Hold) and voluntary OT.
var calendar2026Expect = []struct {
	key        string
	forced, ot float64
	total      float64
}{
	{"malueg", 72, 12, 84},
	{"rickert", 178, 24, 202},
	{"printz", 220, 12, 232},
	{"francis", 201, 36, 237},
	{"helbing", 244, 13, 257},
	{"barden", 244, 34, 278},
	{"mullard", 120, 204, 324},
	{"gomez", 156, 180, 336},
	{"wells", 196, 279.5, 475.5},
}

// Todd's Force List tab (photographed 2026-12-01, counting from 2026-05-01):
// force hours and voluntary OT hours.
var sheetFrom0501 = map[string][2]float64{
	"malueg": {72, 12}, "rickert": {122, 24}, "helbing": {176, 12},
	"francis": {157, 36}, "printz": {196, 12}, "barden": {192, 34},
	"mullard": {72, 156}, "gomez": {84, 156}, "wells": {72, 231.5},
}

func TestCalendar2026Data(t *testing.T) {
	forced, ot := map[string]int{}, map[string]int{}
	sheetForced, sheetOT := map[string]int{}, map[string]int{}
	for i, e := range calendar2026Entries {
		if _, ok := forcelist.ParseWorkDate(e.WorkDate); !ok || e.WorkDate[:4] != "2026" || e.WorkDate > calendar2026Exported {
			t.Errorf("entry %d: bad date %q", i, e.WorkDate)
		}
		if e.Minutes <= 0 || e.Minutes > maxEntryMin {
			t.Errorf("entry %d: bad minutes %d", i, e.Minutes)
		}
		if e.StartTime != "" && !startTimeRe.MatchString(e.StartTime) {
			t.Errorf("entry %d: bad start %q", i, e.StartTime)
		}
		inSheet := e.WorkDate >= "2026-05-01" && e.WorkDate <= "2026-12-01"
		switch e.Kind {
		case forcelist.KindForced, forcelist.KindHold:
			forced[e.Key] += e.Minutes
			if inSheet {
				sheetForced[e.Key] += e.Minutes
			}
		case forcelist.KindOT:
			ot[e.Key] += e.Minutes
			if inSheet {
				sheetOT[e.Key] += e.Minutes
			}
		default:
			t.Errorf("entry %d: bad kind %q", i, e.Kind)
		}
	}
	for _, e := range calendar2026Expect {
		if got := float64(forced[e.key]) / 60; got != e.forced {
			t.Errorf("%s forced hours: got %v, want %v", e.key, got, e.forced)
		}
		if got := float64(ot[e.key]) / 60; got != e.ot {
			t.Errorf("%s OT hours: got %v, want %v", e.key, got, e.ot)
		}
		// 1 May – 1 Dec matches Todd's sheet exactly.
		want := sheetFrom0501[e.key]
		if got := float64(sheetForced[e.key]) / 60; got != want[0] {
			t.Errorf("%s force hours since 5/1: got %v, sheet %v", e.key, got, want[0])
		}
		if got := float64(sheetOT[e.key]) / 60; got != want[1] {
			t.Errorf("%s OT hours since 5/1: got %v, sheet %v", e.key, got, want[1])
		}
	}
}

func TestMatchCalendarPerson(t *testing.T) {
	logins := []crewLogin{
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
	people := map[string]calendarPerson{}
	for _, p := range calendar2026People {
		people[p.Key] = p
	}
	for _, c := range cases {
		got, ok := matchCalendarPerson(people[c.key], logins)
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
	if err := db.AutoMigrate(&importMarker{}, &ForceTopLog{}, &ScheduleSettings{}); err != nil {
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

func TestImportCalendar2026(t *testing.T) {
	calendar2026Done.Store(false)
	t.Cleanup(func() { calendar2026Done.Store(false) })
	db := importTestDB(t)
	ctx := context.Background()

	addLogin(t, db, 1, "apsadmin", "", "", "", 0) // the owner account is never matched
	shifts := map[string]string{"gomez": "A", "mullard": "A", "malueg": "A", "helbing": "B", "barden": "B", "francis": "B", "wells": "C", "printz": "C", "rickert": "C"}
	ids := map[string]int{}
	id := 10
	for _, p := range calendar2026People {
		if p.Key == "wells" {
			continue // added later
		}
		addLogin(t, db, id, p.Key, "", p.Email, shifts[p.Key], 1)
		ids[p.Key] = id
		id++
	}
	mustCreate := func(e OTEntry) {
		t.Helper()
		if err := db.Create(&e).Error; err != nil {
			t.Fatal(err)
		}
	}
	// A test entry the import must clear.
	mustCreate(OTEntry{CircleID: 7, UserID: ids["gomez"], WorkDate: "2026-03-01", Minutes: 600, Kind: "OT", IsTest: true})
	// What the earlier force-sheet import left for Mullard: replaced.
	mustCreate(OTEntry{CircleID: 7, UserID: ids["mullard"], WorkDate: "2026-05-01", Minutes: 9360, Kind: "OT",
		Note: "Imported from force sheet: voluntary OT total to date (no dates on the sheet)"})
	mustCreate(OTEntry{CircleID: 7, UserID: ids["mullard"], WorkDate: "2026-05-03", Minutes: 1440, Kind: "OT_FORCED",
		Note: "Imported from force sheet (Force Events row 4)"})
	// Rickert's 12/9 force was already logged by hand: kept, not doubled.
	mustCreate(OTEntry{CircleID: 7, UserID: ids["rickert"], WorkDate: "2026-12-09", Minutes: 480, Kind: "OT_FORCED", Note: "logged on the page"})

	waiting, circles, err := ImportCalendar2026(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 1 || waiting[0] != "Capt Wells" {
		t.Fatalf("waiting: %v", waiting)
	}
	if len(circles) != 1 || circles[0] != 7 {
		t.Errorf("circles: %v", circles)
	}
	var n int64
	db.Model(&OTEntry{}).Where("is_test = ?", true).Count(&n)
	if n != 0 {
		t.Errorf("test entries left: %d", n)
	}
	db.Model(&OTEntry{}).Where("note LIKE ?", "Imported from force sheet%").Count(&n)
	if n != 0 {
		t.Errorf("force sheet entries left: %d", n)
	}
	db.Model(&OTEntry{}).Where("user_id = ? AND work_date = ?", ids["rickert"], "2026-12-09").Count(&n)
	if n != 1 {
		t.Errorf("Rickert 12/9 entries: %d, want 1", n)
	}

	// Running again adds nothing.
	var before, after int64
	db.Model(&OTEntry{}).Count(&before)
	if _, _, err := ImportCalendar2026(ctx, db); err != nil {
		t.Fatal(err)
	}
	db.Model(&OTEntry{}).Count(&after)
	if before != after {
		t.Errorf("second run added %d entries", after-before)
	}

	// Wells gets a login (matched by last name); the next run brings him in.
	addLogin(t, db, 99, "scott", "Scott Wells", "", "C", 1)
	waiting, _, err = ImportCalendar2026(ctx, db)
	if err != nil || len(waiting) != 0 || !calendar2026Done.Load() {
		t.Fatalf("after adding Wells: waiting=%v err=%v done=%v", waiting, err, calendar2026Done.Load())
	}

	// Every calendar entry is in (Rickert's hand-logged one stands in for its copy).
	db.Model(&OTEntry{}).Count(&n)
	if int(n) != len(calendar2026Entries) {
		t.Errorf("entries: got %d, want %d", n, len(calendar2026Entries))
	}
	people, err := loadPeople(db, 7)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := loadEntries(db, 7, 2026)
	if err != nil {
		t.Fatal(err)
	}
	rows := forcelist.BuildForceList(people, toRuleEntries(entries), 2026)
	if len(rows) != 9 {
		t.Fatalf("force list rows: %d", len(rows))
	}
	for i, e := range calendar2026Expect {
		r := rows[i]
		want := e.key
		if e.key == "wells" {
			want = "Scott Wells"
		}
		if r.Name != want {
			t.Errorf("rank %d: got %s, want %s", i+1, r.Name, want)
		}
		if got := float64(r.Minutes) / 60; got != e.total {
			t.Errorf("%s total: got %v, want %v", e.key, got, e.total)
		}
	}
}
