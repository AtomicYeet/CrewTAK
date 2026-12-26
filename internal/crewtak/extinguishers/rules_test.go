package extinguishers

import (
	"strings"
	"testing"
	"time"
)

func TestAreasMatchThePostedSheet(t *testing.T) {
	keys, forms, perShift := map[string]bool{}, map[string]bool{}, map[string]int{}
	for _, a := range Areas {
		if keys[a.Key] || forms[a.Form] || a.Key == "" || a.Name == "" || a.Form == "" {
			t.Errorf("repeated or blank: %+v", a)
		}
		keys[a.Key], forms[a.Form] = true, true
		perShift[a.Shift]++
	}
	if len(Areas) != 18 || perShift["A"] != 10 || perShift["B"] != 3 || perShift["C"] != 5 {
		t.Errorf("areas per shift: %v", perShift)
	}
}

func TestMonthTurnsAtStationMidnight(t *testing.T) {
	loc := time.FixedZone("CST", -6*3600)
	if m := monthAt(time.Date(2027, 1, 1, 5, 59, 0, 0, time.UTC), loc); m != "2026-12" {
		t.Error(m)
	}
	if m := monthAt(time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC), loc); m != "2027-01" {
		t.Error(m)
	}
	for m, want := range map[string]bool{"2026-12": true, "2026-13": false, "2026-1": false, "": false} {
		if validMonth(m) != want {
			t.Errorf("validMonth(%q)", m)
		}
	}
}

func TestNormalize(t *testing.T) {
	c, err := change{Done: true, Issue: true, Note: "  gauge \n in red "}.normalize()
	if err != nil || c.Note != "gauge in red" {
		t.Errorf("%+v %v", c, err)
	}
	if _, err := (change{Done: true, Issue: true, Note: " "}).normalize(); err == nil {
		t.Error("an issue needs a note")
	}
	if _, err := (change{Done: true, Issue: true, Note: strings.Repeat("é", 300)}).normalize(); err != nil {
		t.Error(err)
	}
	if _, err := (change{Done: true, Issue: true, Note: strings.Repeat("é", 301)}).normalize(); err == nil {
		t.Error("301 characters")
	}
	if c, _ := (change{Done: true, Note: "x"}).normalize(); c.Note != "" {
		t.Error("a note without an issue is dropped")
	}
}
