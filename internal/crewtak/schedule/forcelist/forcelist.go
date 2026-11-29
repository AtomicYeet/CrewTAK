package forcelist

// Force list rules (Schedule module). Plain Go with no database or web code,
// so the rules can be tested on their own. Rule IDs (LIST-2, HOLD-1, ...)
// refer to the project's schedule-policy-rules doc.
//
//   - Only full-time ARFF members on A, B or C shift are on the force list
//     (LIST-4). Ops, chiefs and part-timers are not.
//   - The list is ordered by OT hours worked this calendar year, least at the
//     top (LIST-2, A21). Every logged hour counts: OT, OT Forced, Hold, and
//     training paid at OT rate (HRS-1, HOLD-2).
//   - Ties go to the least senior person: latest hire date first (LIST-2).
//   - A holdover past the end of your own shift is a Hold under 4 hours and a
//     Force (OT Forced) at 4 hours or more, automatically (A22, HOLD-1).
//   - The next person forced for a workday is the first on the list whose own
//     crew isn't on duty that day (FORCE-1, FORCE-5).
//
// Not yet: the leave exemption (FORCE-4) needs time off, which isn't built,
// and the full-time / part-time setting doesn't exist yet, so everyone on
// A/B/C counts as full-time.

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	KindOT       = "OT"        // voluntary OT (and training paid at OT rate)
	KindForced   = "OT_FORCED" // forced OT, including a holdover of 4 h or more
	KindHold     = "HOLD"      // holdover under 4 h
	KindHoldover = "HOLDOVER"  // only on requests: classified into HOLD / OT_FORCED

	holdLimitMinutes = 4 * 60  // A22: 4 h or more past shift end is a Force
	maxEntryMinutes  = 48 * 60 // one entry is at most one full tour
)

// StoredKinds are the kinds an entry can be saved as.
var StoredKinds = []string{KindOT, KindForced, KindHold}

// forceListShifts are the crews whose full-time members are on the force list.
var forceListShifts = map[string]bool{"A": true, "B": true, "C": true}

// rotationShifts and rotationAnchor mirror src/crewtak/shifts.js and
// shiftinfo/phoneswap.go: A came on at 07:00 on Friday 16 October 2026,
// 48 on / 96 off.
var rotationShifts = []string{"A", "B", "C"}
var rotationAnchor = time.Date(2026, time.October, 16, 0, 0, 0, 0, time.UTC)

type Person struct {
	ID       int
	Name     string
	Shift    string // A, B, C, OPS, CHIEF or ""
	Rank     string
	HireDate string // YYYY-MM-DD or ""
}

type Entry struct {
	UserID   int
	WorkDate string // YYYY-MM-DD: the 07:00–07:00 workday the OT belongs to
	Minutes  int
	Kind     string
}

type ForceRow struct {
	Position      int    `json:"position"`
	UserID        int    `json:"userId"`
	Name          string `json:"name"`
	Shift         string `json:"shift"`
	Rank          string `json:"rank"`
	HireDate      string `json:"hireDate"`
	Minutes       int    `json:"minutes"`
	OTMinutes     int    `json:"otMinutes"`
	ForcedMinutes int    `json:"forcedMinutes"`
	HoldMinutes   int    `json:"holdMinutes"`
	Entries       int    `json:"entries"`
}

// OnForceList reports whether a person belongs on the force list.
func OnForceList(p Person) bool {
	return forceListShifts[strings.ToUpper(p.Shift)]
}

// ClassifyHoldover turns minutes worked past the end of your own shift into
// HOLD (under 4 h) or OT_FORCED (4 h or more). A22: automatic, no overrides.
func ClassifyHoldover(minutes int) string {
	if minutes >= holdLimitMinutes {
		return KindForced
	}
	return KindHold
}

// ParseWorkDate parses YYYY-MM-DD into a UTC midnight, rejecting impossible
// dates such as 2026-02-30.
func ParseWorkDate(s string) (time.Time, bool) {
	d, err := time.Parse("2006-01-02", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, false
	}
	return d, true
}

func floorMod(a, b int) int { return ((a % b) + b) % b }

// ShiftOnWorkday returns the crew (A, B or C) working the 07:00–07:00 workday
// that starts on date's calendar day.
func ShiftOnWorkday(date time.Time) string {
	day := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
	days := int(day.Sub(rotationAnchor).Hours() / 24)
	return rotationShifts[floorMod(days, 6)/2]
}

// lessSenior reports whether a was hired after b (so is less senior). No hire
// date counts as least senior.
func lessSenior(a, b Person) (less, equal bool) {
	switch {
	case a.HireDate == b.HireDate:
		return false, true
	case a.HireDate == "":
		return true, false
	case b.HireDate == "":
		return false, false
	default:
		return a.HireDate > b.HireDate, false
	}
}

// BuildForceList ranks the force-list members by OT minutes in year (least
// first), ties to the least senior, then by name.
func BuildForceList(people []Person, entries []Entry, year int) []ForceRow {
	prefix := ""
	if year > 0 {
		prefix = fmt.Sprintf("%04d-", year)
	}
	totals := map[int]*ForceRow{}
	for _, e := range entries {
		if prefix != "" && !strings.HasPrefix(e.WorkDate, prefix) {
			continue
		}
		row := totals[e.UserID]
		if row == nil {
			row = &ForceRow{}
			totals[e.UserID] = row
		}
		row.Minutes += e.Minutes
		row.Entries++
		switch e.Kind {
		case KindForced:
			row.ForcedMinutes += e.Minutes
		case KindHold:
			row.HoldMinutes += e.Minutes
		default:
			row.OTMinutes += e.Minutes
		}
	}

	members := []Person{}
	for _, p := range people {
		if OnForceList(p) {
			members = append(members, p)
		}
	}
	minutes := func(p Person) int {
		if r := totals[p.ID]; r != nil {
			return r.Minutes
		}
		return 0
	}
	sort.SliceStable(members, func(i, j int) bool {
		a, b := members[i], members[j]
		if ma, mb := minutes(a), minutes(b); ma != mb {
			return ma < mb
		}
		if less, equal := lessSenior(a, b); !equal {
			return less
		}
		if na, nb := strings.ToLower(a.Name), strings.ToLower(b.Name); na != nb {
			return na < nb
		}
		return a.ID < b.ID
	})

	rows := make([]ForceRow, 0, len(members))
	for i, p := range members {
		row := ForceRow{}
		if r := totals[p.ID]; r != nil {
			row = *r
		}
		row.Position = i + 1
		row.UserID = p.ID
		row.Name = p.Name
		row.Shift = strings.ToUpper(p.Shift)
		row.Rank = p.Rank
		row.HireDate = p.HireDate
		rows = append(rows, row)
	}
	return rows
}

// NextForced returns the first person on the ranked list who is not on duty
// for the workday, or nil when nobody is eligible.
func NextForced(rows []ForceRow, workday time.Time) *ForceRow {
	onDuty := ShiftOnWorkday(workday)
	for i := range rows {
		if rows[i].Shift != onDuty {
			return &rows[i]
		}
	}
	return nil
}

// testPatterns are the made-up OT histories handed out in turn by
// TestEntries. The first and last add up to the same hours, so a tie (and
// the least-senior-first rule) shows up on the list.
var testPatterns = [][]struct {
	minutes int
	kind    string
}{
	{{24 * 60, KindOT}, {210, KindHold}},
	{{24 * 60, KindForced}, {12 * 60, KindOT}},
	{{12 * 60, KindOT}, {6 * 60, KindForced}, {24 * 60, KindOT}},
	{{12 * 60, KindOT}},
	{{24 * 60, KindOT}, {210, KindHold}},
}

// TestEntries makes a repeatable set of made-up OT entries for the force-list
// members, dated between 1 January and today in today's year, each on a day
// the person's own crew is off. Used until the real 2026 numbers are loaded.
func TestEntries(people []Person, today time.Time) []Entry {
	members := []Person{}
	for _, p := range people {
		if OnForceList(p) {
			members = append(members, p)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })

	jan1 := time.Date(today.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	span := int(todayDay.Sub(jan1).Hours()/24) + 1

	out := []Entry{}
	for i, p := range members {
		shift := strings.ToUpper(p.Shift)
		for k, item := range testPatterns[i%len(testPatterns)] {
			offset := floorMod(i*11+k*53+5, span)
			day := jan1.AddDate(0, 0, offset)
			// Move off the person's own duty days (at most two steps back).
			for step := 0; step < 3 && ShiftOnWorkday(day) == shift; step++ {
				if day.After(jan1) {
					day = day.AddDate(0, 0, -1)
				} else {
					day = day.AddDate(0, 0, 2)
				}
			}
			if day.After(todayDay) {
				day = todayDay
			}
			out = append(out, Entry{
				UserID:   p.ID,
				WorkDate: day.Format("2006-01-02"),
				Minutes:  item.minutes,
				Kind:     item.kind,
			})
		}
	}
	return out
}
