// Package extinguishers is the Fire Extinguishers module (/extinguishers):
// the areas whose fire extinguishers each shift inspects every month, and
// which ones are done. The list starts over on the 1st; past months are kept.
//
// Areas are crossed off by hand for now. Aerosimple (where the inspection
// forms are filled in) will cross them off too once its API key is in; its
// form names are here for that.
package extinguishers

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Area is one line of the posted "Fire Extinguisher Assignments" sheet.
type Area struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Shift string `json:"shift"`
	Form  string `json:"-"` // the Aerosimple form, word for word
}

// Areas in the order of the posted sheet.
var Areas = []Area{
	{"t-hangars", "T-Hangars", "A", "T-Hangar Fire Extinguishers Inspection Checklist (A - Shift)"},
	{"fbo", "FBO (Appleton Flight Center)", "A", "Appleton Flight Center Fire Extinguishers Inspection (A - Shift)"},
	{"hangar-394", "Hangar 394 (Allegiant)", "A", "Hangar 394 (Allegiant Maintenance Hangar) Fire Extinguishers Inspection (A - Shift)"},
	{"hangar-400", "Hangar 400", "A", "Hangar 400 (Customs-New View-AFC) Fire Extinguishers Inspection (A - Shift)"},
	{"public-safety", "Public Safety Building", "A", "APS Building Fire Extinguishers Inspection (A - Shift)"},
	{"hangar-251", "Hangar 251 (Max Air)", "A", "Hangar 251 (Max Air) Fire Extinguishers Inspection (A - Shift)"},
	{"hangar-201", "Hangar 201", "A", "Hangar 201 AFC Fire Extinguishers Inspection (A - Shift)"},
	{"storage-6400", "Storage 6400", "A", "Storage 6400 Fire Extinguishers Inspection (A - Shift)"},
	{"hangar-740", "Hangar 740 (Air Wisconsin)", "A", "Hangar 740 (Air Wisconsin Out Building) Extinguisher Inspection (A Shift)"},
	{"hangar-760", "Hangar 760 (Air Wisconsin)", "A", "Hangar 760 ( Air Wisconsin Maintenance Hangar) Extinguisher Inspection (A Shift)"},
	{"fuel", "Fuel Farms / Fuel Trucks", "B", "Fuel Farms - Fuel Trucks/Fuel Farm Fire Extinguishers Inspection (B - Shift)"},
	{"sre", "SRE (Building 825)", "B", "N825 Country Road CB Fire Extinguisher Inspections : Building 825 - SRE (B - Shift)"},
	{"vehicles", "Vehicles", "B", "Vehicle Fire Extinguishers Inspection (B - Shift)"},
	{"terminal-exterior", "Exterior of Terminal", "C", "Exterior Of Terminal Fire Extinguishers Inspection (C - Shift)"},
	{"terminal-first", "Terminal First Floor", "C", "Terminal First Floor Fire Extinguishers Inspection (C - Shfit)"},
	{"terminal-second", "Terminal Second Floor", "C", "Terminal Second Floor Fire Extinguishers Inspection (C - Shift)"},
	{"terminal-basement", "Terminal Basement", "C", "Terminal Basement Fire Extinguishers Inspection (C - Shift)"},
	{"rental-cars", "Rental Car Building", "C", "Rental Car Building Fire Extinguishers Inspection (C - Shift)"},
}

const (
	maxNote     = 300
	monthLayout = "2006-01"

	sourceHand = "hand"
)

func knownArea(key string) bool {
	for _, a := range Areas {
		if a.Key == key {
			return true
		}
	}
	return false
}

// monthAt is the month (YYYY-MM) at t, station time.
func monthAt(t time.Time, station *time.Location) string {
	return t.In(station).Format(monthLayout)
}

func validMonth(m string) bool {
	t, err := time.Parse(monthLayout, m)
	return err == nil && t.Format(monthLayout) == m
}

// change is what the page sends for one area.
type change struct {
	Month string `json:"month"` // the month the page was showing
	Done  bool   `json:"done"`
	Issue bool   `json:"issue"`
	Note  string `json:"note"` // what's wrong
}

func (c change) normalize() (change, error) {
	c.Note = strings.Join(strings.Fields(c.Note), " ")
	if !c.Done || !c.Issue {
		c.Issue, c.Note = false, ""
		return c, nil
	}
	if c.Note == "" {
		return c, errors.New("Enter what's wrong")
	}
	if utf8.RuneCountInString(c.Note) > maxNote {
		return c, errors.New("The issue can be at most 300 characters")
	}
	return c, nil
}
