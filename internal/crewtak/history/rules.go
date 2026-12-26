package history

// Shift History rules with no database or web code, so they're easy to test.

import (
	"strings"
	"time"
	"unicode"
)

// Watch blocks as Shift Info shows them (SLEEP_BLOCKS in the frontend's
// src/crewtak/shiftSlots.js), by the last part of sleep.<day>.<n>.
var watchLabels = map[string]string{"0": "8p – 1130p", "1": "1130p – 3a", "2": "3a – 7a"}

var phoneLabels = map[string]string{
	"phone.captain": "Captain's",
	"phone.ff1":     "Firefighter 1",
	"phone.ff2":     "Firefighter 2",
	"phone.ops":     "Ops",
}

// Same order as Shift Info.
var phoneOrder = []string{"phone.captain", "phone.ff1", "phone.ff2", "phone.ops"}

var rigLabels = map[string]string{
	"5181": "5181 Crash Truck",
	"5182": "5182 Crash Truck",
	"5184": "5184 Fire/EMS",
	"5132": "5132 EMS",
}

// hold is one person carrying a phone from one time to another.
type hold struct {
	user     int
	from, to time.Time
}

type change struct {
	user *int
	at   time.Time
}

// Picks undone this quickly were a wrong tap, not someone carrying the phone.
const mistap = 2 * time.Minute

// holds turns a phone's changes (oldest first) into who had it and when, up
// to the end of the shift.
func holds(changes []change, end time.Time) []hold {
	out := []hold{}
	for i, c := range changes {
		to := end
		if i+1 < len(changes) {
			to = changes[i+1].at
		}
		if c.user == nil || (i+1 < len(changes) && to.Sub(c.at) < mistap) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].user == *c.user && c.at.Sub(out[n-1].to) < mistap {
			out[n-1].to = to // same person again: one stretch
			continue
		}
		out = append(out, hold{user: *c.user, from: c.at, to: to})
	}
	return out
}

// searchText makes text searchable: lower case, words split on anything that
// isn't a letter or digit, a space around each word. "Day 1" and "A Shift"
// become single words so they don't match every 1 and every a.
func searchText(parts ...string) string {
	words := strings.FieldsFunc(strings.ToLower(strings.Join(parts, " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	var b strings.Builder
	for i := 0; i < len(words); i++ {
		w := words[i]
		if i+1 < len(words) {
			next := words[i+1]
			if (w == "day" && (next == "1" || next == "2")) ||
				(next == "shift" && (w == "a" || w == "b" || w == "c")) {
				w += next
				i++
			}
		}
		b.WriteString(" " + w)
	}
	return b.String() + " "
}

const maxSearchWords = 8

// searchWords splits what someone typed the same way as searchText. Words
// match from their start ("mich" finds Michael), except one- and two-digit
// numbers, which match whole so "nov 3" doesn't find every 3a watch.
func searchWords(q string) []string {
	words := strings.Fields(searchText(q))
	if len(words) > maxSearchWords {
		words = words[:maxSearchWords]
	}
	for i, w := range words {
		if len(w) <= 2 && strings.Trim(w, "0123456789") == "" {
			words[i] = w + " "
		}
	}
	return words
}

// hasWord: text (from searchText) has a word (from searchWords).
func hasWord(text, word string) bool { return strings.Contains(text, " "+word) }

// dateText is a shift's searchable dates: "2026-11-07 Sat Saturday Nov 7 ..."
// for both days.
func dateText(start time.Time) string {
	parts := []string{}
	for i := 0; i < 2; i++ {
		d := start.AddDate(0, 0, i)
		parts = append(parts, d.Format("2006-01-02"), d.Format("Monday January 2 2006"), d.Format("1/2/2006"))
	}
	return strings.Join(parts, " ")
}
