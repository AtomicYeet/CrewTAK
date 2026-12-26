package history

import (
	"testing"
	"time"
)

func p(n int) *int { return &n }

func TestHolds(t *testing.T) {
	base := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return base.Add(time.Duration(h*60+m) * time.Minute) }
	end := at(48, 0)

	// Steven has Captain's, hands it to Michael at 2000.
	got := holds([]change{{p(1), at(0, 10)}, {p(2), at(13, 0)}}, end)
	if len(got) != 2 || got[0].user != 1 || !got[0].to.Equal(at(13, 0)) || got[1].user != 2 || !got[1].to.Equal(end) {
		t.Fatalf("hand-off: %+v", got)
	}
	// A wrong tap in between doesn't count, and doesn't split the stretch.
	got = holds([]change{{p(1), at(0, 0)}, {p(3), at(1, 0)}, {p(1), at(1, 1)}}, end)
	if len(got) != 1 || got[0].user != 1 || !got[0].from.Equal(at(0, 0)) || !got[0].to.Equal(end) {
		t.Fatalf("wrong tap: %+v", got)
	}
	// Cleared for a while, then given back.
	got = holds([]change{{p(1), at(0, 0)}, {nil, at(2, 0)}, {p(1), at(5, 0)}}, end)
	if len(got) != 2 || !got[0].to.Equal(at(2, 0)) || !got[1].from.Equal(at(5, 0)) {
		t.Fatalf("cleared: %+v", got)
	}
	// Picked in the last minute of the shift still counts.
	if got = holds([]change{{p(1), at(47, 59)}}, end); len(got) != 1 {
		t.Fatalf("last minute: %+v", got)
	}
}

func TestSearch(t *testing.T) {
	text := searchText("watch sleep", "Day 2", "1130p – 3a", "Michael O'Brien")
	for _, q := range []string{"michael 1130p", "Mich day 2", "1130p-3a", "SLEEP 3a", "o'brien"} {
		for _, w := range searchWords(q) {
			if !hasWord(text, w) {
				t.Errorf("%q: %q not found in %q", q, w, text)
			}
		}
	}
	for _, w := range searchWords("day 1") {
		if hasWord(text, w) {
			t.Errorf("day 1 matched %q", text)
		}
	}
	if len(searchWords("50% _ \\ '")) != 1 {
		t.Errorf("wildcards kept: %v", searchWords("50% _ \\ '"))
	}
	for _, w := range searchWords("3") {
		if hasWord(text, w) {
			t.Error("3 matched 3a")
		}
	}
	when := searchText("C Shift", dateText(time.Date(2026, 11, 7, 7, 0, 0, 0, time.UTC)))
	for _, q := range []string{"c shift", "nov 7", "november 8", "2026-11-07", "11/8", "saturday"} {
		for _, w := range searchWords(q) {
			if !hasWord(when, w) {
				t.Errorf("%q: %q not found in %q", q, w, when)
			}
		}
	}
	if hasWord(when, searchWords("a shift")[0]) {
		t.Error("a shift matched C's shift")
	}
}
