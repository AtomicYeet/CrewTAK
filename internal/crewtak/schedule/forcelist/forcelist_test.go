package forcelist

import (
	"strings"
	"testing"
	"time"
)

func day(s string) time.Time {
	d, ok := ParseWorkDate(s)
	if !ok {
		panic(s)
	}
	return d
}

func names(rows []ForceRow) string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return strings.Join(out, ",")
}

func TestShiftOnWorkday(t *testing.T) {
	cases := map[string]string{
		"2026-10-16": "A", "2026-10-17": "A",
		"2026-10-18": "B", "2026-10-19": "B",
		"2026-10-20": "C", "2026-10-21": "C",
		"2026-10-22": "A",
		"2026-10-15": "C", "2026-10-14": "C", "2026-10-13": "B",
		// Checked against shiftAt() in the frontend's src/crewtak/shifts.js.
		"2026-11-28": "A", "2026-11-26": "C", "2026-11-30": "B",
		"2026-11-02": "C", "2026-01-01": "A",
	}
	for date, want := range cases {
		if got := ShiftOnWorkday(day(date)); got != want {
			t.Errorf("%s: got %s want %s", date, got, want)
		}
	}
}

func TestClassifyHoldover(t *testing.T) {
	cases := map[int]string{0: KindHold, 210: KindHold, 239: KindHold, 240: KindForced, 300: KindForced}
	for minutes, want := range cases {
		if got := ClassifyHoldover(minutes); got != want {
			t.Errorf("%d min: got %s want %s", minutes, got, want)
		}
	}
}

func TestParseWorkDate(t *testing.T) {
	if _, ok := ParseWorkDate("2026-02-30"); ok {
		t.Error("2026-02-30 accepted")
	}
	if _, ok := ParseWorkDate("11/28/2026"); ok {
		t.Error("US date accepted")
	}
	if d, ok := ParseWorkDate(" 2026-11-28 "); !ok || d.Day() != 28 {
		t.Error("good date rejected")
	}
}

func TestBuildForceListOrder(t *testing.T) {
	people := []Person{
		{ID: 1, Name: "Senior Sam", Shift: "A", HireDate: "2010-05-01"},
		{ID: 2, Name: "Junior Jo", Shift: "B", HireDate: "2022-03-01"},
		{ID: 3, Name: "Busy Bea", Shift: "C", HireDate: "2015-01-01"},
		{ID: 4, Name: "Ops Olly", Shift: "OPS", HireDate: "2001-01-01"},
		{ID: 5, Name: "Chief Cy", Shift: "CHIEF", HireDate: "2000-01-01"},
		{ID: 6, Name: "New Ned", Shift: "a", HireDate: ""},
		{ID: 7, Name: "Middle Mo", Shift: "B", HireDate: "2018-06-01"},
	}
	entries := []Entry{
		{UserID: 1, WorkDate: "2026-02-01", Minutes: 24 * 60, Kind: KindOT},
		{UserID: 2, WorkDate: "2026-03-01", Minutes: 24 * 60, Kind: KindForced},
		{UserID: 3, WorkDate: "2026-04-01", Minutes: 24 * 60, Kind: KindOT},
		{UserID: 3, WorkDate: "2026-04-09", Minutes: 210, Kind: KindHold},   // hold hours count
		{UserID: 4, WorkDate: "2026-04-01", Minutes: 600, Kind: KindOT},     // Ops: not listed
		{UserID: 7, WorkDate: "2025-12-31", Minutes: 48 * 60, Kind: KindOT}, // last year: ignored
		{UserID: 6, WorkDate: "2026-05-01", Minutes: 12 * 60, Kind: KindOT},
	}
	rows := BuildForceList(people, entries, 2026)
	// Mo 0 h; Ned 12 h; Jo and Sam 24 h (Jo less senior first); Bea 27.5 h.
	want := "Middle Mo,New Ned,Junior Jo,Senior Sam,Busy Bea"
	if got := names(rows); got != want {
		t.Fatalf("order: got %s want %s", got, want)
	}
	if rows[0].Position != 1 || rows[4].Position != 5 {
		t.Errorf("positions: %+v", rows)
	}
	bea := rows[4]
	if bea.Minutes != 24*60+210 || bea.HoldMinutes != 210 || bea.OTMinutes != 24*60 || bea.Entries != 2 {
		t.Errorf("Bea totals: %+v", bea)
	}
	if rows[2].ForcedMinutes != 24*60 {
		t.Errorf("Jo forced: %+v", rows[2])
	}
	if rows[1].Shift != "A" {
		t.Errorf("shift not upper-cased: %+v", rows[1])
	}
}

func TestTiesNoHireDateIsLeastSenior(t *testing.T) {
	people := []Person{
		{ID: 1, Name: "Dated", Shift: "A", HireDate: "2024-01-01"},
		{ID: 2, Name: "Undated", Shift: "B"},
		{ID: 3, Name: "Also Dated", Shift: "C", HireDate: "2024-01-01"},
	}
	// Equal hire dates fall back to name.
	if got := names(BuildForceList(people, nil, 2026)); got != "Undated,Also Dated,Dated" {
		t.Fatalf("got %s", got)
	}
}

func TestNextForcedSkipsCrewOnDuty(t *testing.T) {
	rows := BuildForceList([]Person{
		{ID: 1, Name: "Bee", Shift: "B", HireDate: "2020-01-01"},
		{ID: 2, Name: "Cee", Shift: "C", HireDate: "2010-01-01"},
	}, nil, 2026)
	// 2026-11-30 is B's workday, so B's member is skipped.
	if got := NextForced(rows, day("2026-11-30")); got == nil || got.Name != "Cee" {
		t.Fatalf("got %+v", got)
	}
	// 2026-11-28 is A's workday: the top of the list is free.
	if got := NextForced(rows, day("2026-11-28")); got == nil || got.Name != "Bee" {
		t.Fatalf("got %+v", got)
	}
	only := rows[:1]
	if got := NextForced(only, day("2026-11-30")); got != nil {
		t.Fatalf("expected nobody, got %+v", got)
	}
}

func TestTestEntries(t *testing.T) {
	people := []Person{
		{ID: 10, Name: "A1", Shift: "A"},
		{ID: 11, Name: "B1", Shift: "B"},
		{ID: 12, Name: "C1", Shift: "C"},
		{ID: 13, Name: "Ops", Shift: "OPS"},
	}
	today := day("2026-11-28")
	got := TestEntries(people, today)
	again := TestEntries(people, today)
	if len(got) == 0 || len(got) != len(again) {
		t.Fatalf("not repeatable: %d vs %d", len(got), len(again))
	}
	shiftOf := map[int]string{10: "A", 11: "B", 12: "C"}
	for i, e := range got {
		if e != again[i] {
			t.Fatalf("entry %d differs: %+v vs %+v", i, e, again[i])
		}
		if e.UserID == 13 {
			t.Fatalf("Ops member got test entries")
		}
		d, ok := ParseWorkDate(e.WorkDate)
		if !ok || d.Year() != 2026 || d.After(today) {
			t.Errorf("bad date %s", e.WorkDate)
		}
		if ShiftOnWorkday(d) == shiftOf[e.UserID] {
			t.Errorf("entry on own duty day: %+v", e)
		}
		if e.Kind == KindHold && e.Minutes >= holdLimitMinutes {
			t.Errorf("hold too long: %+v", e)
		}
	}
	// Works on 1 January too (span of one day).
	if len(TestEntries(people, day("2027-01-01"))) == 0 {
		t.Error("no entries on 1 January")
	}
}
