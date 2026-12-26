package history

import (
	"path/filepath"
	"testing"
	"time"

	"donetick.com/core/internal/crewtak/garbage"
	"donetick.com/core/internal/crewtak/schedule"
	"donetick.com/core/internal/crewtak/shiftinfo"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type userRow struct {
	ID          int
	DisplayName string
	Username    string
}

func (userRow) TableName() string { return "users" }

const (
	steven = 1
	mike   = 2
	anna   = 3
)

func at(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, shiftinfo.StationLocation())
}

func newDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "h.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&userRow{}, &shiftinfo.Slot{}, &shiftinfo.PhoneChange{}, &shiftinfo.AWSEvent{},
		&shiftinfo.AWSDoor{}, &shiftinfo.AWSSettings{}, &garbage.Arrival{}, &garbage.Settings{},
		&schedule.OTEntry{}, &Record{}, &Entry{}, &State{}); err != nil {
		t.Fatal(err)
	}
	db.Create(&[]userRow{{steven, "Steven", "steven"}, {mike, "Michael", "mike"}, {anna, "", "anna"}})
	return db
}

func slot(t *testing.T, db *gorm.DB, tour, key string, user int) {
	t.Helper()
	if err := db.Create(&shiftinfo.Slot{CircleID: 1, Tour: tour, Slot: key, UserID: &user, UpdatedAt: at(2026, 11, 7, 7, 30).UTC()}).Error; err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, db *gorm.DB, now time.Time, want int) {
	t.Helper()
	n, err := RecordDue(db, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("recorded %d shifts at %v, want %d", n, now, want)
	}
}

func find(t *testing.T, db *gorm.DB, q string) (shifts, hits int64, list []recordView) {
	t.Helper()
	list, shifts, hits, err := search(db, 1, q, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return shifts, hits, list
}

// C shift is on Sat 7 Nov 07:00 → Mon 9 Nov 07:00 2026.
func TestRecordsAShiftWhenItEnds(t *testing.T) {
	db := newDB(t)
	const tour = "2026-11-07"
	slot(t, db, "2026-11-01", "sleep.2.0", anna) // an earlier shift, from before the history
	slot(t, db, tour, "phone.captain", steven)
	slot(t, db, tour, "sleep.1.2", mike)
	slot(t, db, tour, "officer", steven)
	slot(t, db, tour, "company.5184.u3", anna)
	note := "Tacos"
	db.Create(&shiftinfo.Slot{CircleID: 1, Tour: tour, Slot: "dinner.1.note", Note: &note})
	aws := func(start, end time.Time) {
		db.Create(&shiftinfo.AWSEvent{CircleID: 1, Door: "bc_east", StartAt: start.UTC(), EndAt: end.UTC()})
	}
	aws(at(2026, 11, 8, 10, 0), at(2026, 11, 8, 11, 0))
	aws(at(2026, 11, 9, 6, 0), at(2026, 11, 9, 8, 0)) // across the change
	db.Create(&garbage.Arrival{CircleID: 1, ArrivalAt: at(2026, 11, 9, 5, 0).UTC(), Origin: "Munich, Germany"})

	// First run, mid-shift: only the earlier shift, marked as filled in.
	run(t, db, at(2026, 11, 7, 12, 0), 1)
	_, _, list := find(t, db, "")
	if len(list) != 1 || !list[0].Backfilled || list[0].Tour != "2026-11-01" || len(list[0].Entries) != 1 {
		t.Fatalf("backfill: %+v", list)
	}
	// Captain's goes to Michael at 2000 (as the watch hand-off does).
	db.Model(&shiftinfo.Slot{}).Where("tour = ? AND slot = ?", tour, "phone.captain").Update("user_id", mike)
	db.Create(&shiftinfo.PhoneChange{CircleID: 1, Tour: tour, Slot: "phone.captain", UserID: ptr(mike), At: at(2026, 11, 7, 20, 0).UTC()})

	run(t, db, at(2026, 11, 9, 6, 59), 0)
	run(t, db, at(2026, 11, 9, 7, 0), 1)
	run(t, db, at(2026, 11, 9, 7, 1), 0)

	_, _, list = find(t, db, "")
	r := list[0]
	if r.Tour != tour || r.Shift != "C" || r.Backfilled || !r.EndAt.Equal(at(2026, 11, 9, 7, 0)) {
		t.Fatalf("record: %+v", r.Record)
	}
	got := map[string][]Entry{}
	for _, e := range r.Entries {
		got[e.Kind] = append(got[e.Kind], e)
	}
	if ph := got[KindPhone]; len(ph) != 2 || ph[0].Name != "Steven" || ph[1].Name != "Michael" || !ph[1].StartAt.Equal(at(2026, 11, 7, 20, 0)) {
		t.Errorf("phones: %+v", ph)
	}
	if w := got[KindWatch]; len(w) != 1 || w[0].Name != "Michael" || w[0].Day != 1 || w[0].Label != "3a – 7a" {
		t.Errorf("watch: %+v", w)
	}
	if rig := got[KindRig]; len(rig) != 1 || rig[0].Name != "anna" || rig[0].Label != "5184 Fire/EMS" {
		t.Errorf("rig: %+v", rig)
	}
	if d := got[KindDinner]; len(d) != 1 || d[0].Note != "Tacos" {
		t.Errorf("dinner: %+v", d)
	}
	if a := got[KindAWS]; len(a) != 2 || a[0].Label != "BC East" || a[0].Day != 2 {
		t.Errorf("aws: %+v", a)
	}
	if g := got[KindGarbage]; len(g) != 1 || g[0].Day != 2 || !g[0].EndAt.Equal(at(2026, 11, 9, 9, 0)) || g[0].Name != "" {
		t.Errorf("garbage: %+v", g)
	}
	// Only the event that ended is deleted.
	var left int64
	db.Model(&shiftinfo.AWSEvent{}).Count(&left)
	if left != 1 {
		t.Errorf("AWS events left: %d", left)
	}

	// The carried-over arrival is tapped Done on the next shift.
	db.Model(&garbage.Arrival{}).Where("1 = 1").Updates(map[string]interface{}{"done_at": at(2026, 11, 9, 7, 30).UTC(), "done_by": anna})
	if err := syncGarbage(db, 1, at(2026, 11, 9, 8, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, l := find(t, db, "garbage anna"); len(l) != 1 || len(l[0].Matches) != 1 {
		t.Errorf("late Done isn't in the history: %+v", l)
	}
}

func TestMissedShiftsAreCaughtUp(t *testing.T) {
	db := newDB(t)
	slot(t, db, "2026-11-07", "officer", steven)
	run(t, db, at(2026, 11, 7, 12, 0), 0)
	// Server down for five days, DST-free: 7, 9 and 11 Nov have ended.
	run(t, db, at(2026, 11, 13, 8, 0), 3)
	if n, _, l := find(t, db, ""); n != 3 || l[0].Shift != "B" || len(l[0].Entries) != 0 {
		t.Errorf("caught up: %d %+v", n, l)
	}
}

func TestOTCatchesUp(t *testing.T) {
	db := newDB(t)
	slot(t, db, "2026-11-07", "officer", steven)
	run(t, db, at(2026, 11, 7, 12, 0), 0)
	run(t, db, at(2026, 11, 9, 8, 0), 1)
	ot := schedule.OTEntry{CircleID: 1, UserID: anna, WorkDate: "2026-11-08", Minutes: 1440, Kind: "OT_FORCED"}
	db.Create(&ot)
	db.Create(&schedule.OTEntry{CircleID: 1, UserID: mike, WorkDate: "2026-11-08", Minutes: 60, Kind: "OT", IsTest: true})
	db.Create(&schedule.OTEntry{CircleID: 1, UserID: mike, WorkDate: "2026-11-09", Minutes: 60, Kind: "OT"}) // shift not over
	for i := 0; i < 2; i++ {                                                                                 // again changes nothing
		if err := syncOT(db, 1); err != nil {
			t.Fatal(err)
		}
	}
	_, hits, l := find(t, db, "forced anna")
	if hits != 1 || l[0].Entries[len(l[0].Entries)-1].Day != 2 || len(l[0].Entries) != 2 {
		t.Fatalf("OT: %d %+v", hits, l)
	}
	db.Delete(&ot)
	if err := syncOT(db, 1); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := find(t, db, "forced"); n != 0 {
		t.Error("deleted OT still in the history")
	}
}

func TestSearchCounts(t *testing.T) {
	db := newDB(t)
	// Michael has the 3a – 7a watch on two of three shifts, and FF1 on the third.
	slot(t, db, "2026-10-26", "sleep.1.2", mike)
	slot(t, db, "2026-10-26", "sleep.2.2", mike)
	slot(t, db, "2026-11-01", "sleep.1.2", mike)
	slot(t, db, "2026-11-01", "sleep.2.0", steven)
	slot(t, db, "2026-11-03", "phone.ff1", mike)
	slot(t, db, "2026-11-03", "sleep.1.2", steven)
	slot(t, db, "2026-11-02", "officer", steven) // not a day a crew came on
	run(t, db, at(2026, 11, 7, 12, 0), 3)

	cases := []struct {
		q            string
		shifts, hits int64
	}{
		{"", 3, 0},
		{"michael 3a", 2, 3},
		{"michael 3a day 1", 2, 2},
		{"michael sleep", 2, 3},
		{"michael", 3, 4},
		{"michael october", 1, 2},
		{"nov 3", 1, 0}, // the shift itself, not entries
		{"100% nobody", 0, 0},
	}
	for _, c := range cases {
		if n, hits, _ := find(t, db, c.q); n != c.shifts || hits != c.hits {
			t.Errorf("%q: %d shifts %d entries, want %d and %d", c.q, n, hits, c.shifts, c.hits)
		}
	}
	_, _, l := find(t, db, "michael october")
	if len(l) != 1 || len(l[0].Matches) != 2 {
		t.Errorf("matches: %+v", l)
	}
	// Paging back from a shift, and one crew only.
	older, total, _, err := search(db, 1, "", "", "2026-11-01")
	if err != nil || total != 3 || len(older) != 1 || older[0].Tour != "2026-10-26" {
		t.Errorf("paging: %d %+v %v", total, older, err)
	}
	if only, n, _, _ := search(db, 1, "", l[0].Shift, ""); int(n) != len(only) || n == 3 {
		t.Errorf("one crew: %d", n)
	}
	// Another crew sees nothing.
	if _, n, _, _ := search(db, 2, "", "", ""); n != 0 {
		t.Errorf("other crew sees %d", n)
	}
}
