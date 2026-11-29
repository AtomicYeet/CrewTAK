package schedule

import (
	"path/filepath"
	"testing"
	"time"

	"donetick.com/core/internal/crewtak/schedule/forcelist"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

var testNow = time.Date(2026, time.November, 28, 18, 30, 0, 0, time.UTC)

func TestNormalizeOT(t *testing.T) {
	good, err := normalizeOT(otReq{UserID: 3, WorkDate: "2026-11-30", Hours: 24, Kind: "ot", Note: "  covering   vacation "}, testNow)
	if err != nil {
		t.Fatalf("good entry rejected: %v", err)
	}
	if good.Minutes != 24*60 || good.Kind != forcelist.KindOT || good.Note != "covering vacation" {
		t.Errorf("good entry: %+v", good)
	}

	hold, err := normalizeOT(otReq{UserID: 3, WorkDate: "2026-11-30", Hours: 3.5, Kind: "HOLDOVER"}, testNow)
	if err != nil || hold.Kind != forcelist.KindHold || hold.Minutes != 210 {
		t.Errorf("3.5 h holdover: %+v %v", hold, err)
	}
	force, err := normalizeOT(otReq{UserID: 3, WorkDate: "2026-11-30", Hours: 4, Kind: "holdover", StartTime: "07:00"}, testNow)
	if err != nil || force.Kind != forcelist.KindForced || force.StartTime != "07:00" {
		t.Errorf("4 h holdover: %+v %v", force, err)
	}

	bad := []otReq{
		{UserID: 0, WorkDate: "2026-11-30", Hours: 24, Kind: "OT"},
		{UserID: 3, WorkDate: "2026-02-30", Hours: 24, Kind: "OT"},
		{UserID: 3, WorkDate: "2030-01-01", Hours: 24, Kind: "OT"},
		{UserID: 3, WorkDate: "2026-11-30", Hours: 0, Kind: "OT"},
		{UserID: 3, WorkDate: "2026-11-30", Hours: 49, Kind: "OT"},
		{UserID: 3, WorkDate: "2026-11-30", Hours: 24, Kind: "VACATION"},
		{UserID: 3, WorkDate: "2026-11-30", Hours: 24, Kind: "OT", StartTime: "7am"},
	}
	for _, req := range bad {
		if _, err := normalizeOT(req, testNow); err == nil {
			t.Errorf("accepted bad entry %+v", req)
		}
	}
}

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "ot.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.AutoMigrate(&OTEntry{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func TestTestDataReplaceAndClear(t *testing.T) {
	db := testDB(t)
	people := []forcelist.Person{
		{ID: 1, Name: "A1", Shift: "A"},
		{ID: 2, Name: "B1", Shift: "B"},
	}
	kept := OTEntry{CircleID: 1, UserID: 1, WorkDate: "2026-06-01", Minutes: 600, Kind: forcelist.KindOT}
	other := OTEntry{CircleID: 2, UserID: 9, WorkDate: "2026-06-01", Minutes: 600, Kind: forcelist.KindOT, IsTest: true}
	for _, e := range []*OTEntry{&kept, &other} {
		if err := db.Create(e).Error; err != nil {
			t.Fatalf("create: %v", err)
		}
	}

	n1, err := replaceTestEntries(db, 1, 1, people, testNow)
	if err != nil || n1 == 0 {
		t.Fatalf("load test data: %d %v", n1, err)
	}
	// Loading again replaces rather than doubling up.
	n2, err := replaceTestEntries(db, 1, 1, people, testNow)
	if err != nil || n2 != n1 {
		t.Fatalf("reload: %d %v", n2, err)
	}
	list, err := loadEntries(db, 1, 2026)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(list) != n1+1 {
		t.Fatalf("want %d entries, got %d", n1+1, len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].WorkDate < list[i].WorkDate {
			t.Fatalf("not newest first: %s before %s", list[i-1].WorkDate, list[i].WorkDate)
		}
	}

	removed, err := clearTestEntries(db, 1)
	if err != nil || int(removed) != n1 {
		t.Fatalf("clear: %d %v", removed, err)
	}
	left, _ := loadEntries(db, 1, 0)
	if len(left) != 1 || left[0].IsTest {
		t.Fatalf("real entry should stay: %+v", left)
	}
	otherCrew, _ := loadEntries(db, 2, 0)
	if len(otherCrew) != 1 {
		t.Fatalf("other crew's entries touched: %+v", otherCrew)
	}
	if last, _ := loadEntries(db, 1, 2025); len(last) != 0 {
		t.Fatalf("year filter: %+v", last)
	}
}
