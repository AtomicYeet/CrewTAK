package shiftinfo

// Rules for AWS settings (doors list and the earliest-start / latest-end
// window). Standard library only so the rules stay easy to test.
// Keep in step with the frontend's src/crewtak/aws.js.

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// AWSDoorSeed is one of the doors every crew starts with.
type AWSDoorSeed struct {
	Key   string
	Label string
}

// StartingAWSDoors are the doors a crew gets the first time AWS is used, in
// page order. The keys match the ones events were stored with before the
// list moved into AWS settings, so older events keep their door.
var StartingAWSDoors = []AWSDoorSeed{
	{"bc_east", "BC East"},
	{"bc_west", "BC West"},
	{"tsa", "TSA"},
	{"ff_door", "FF Door"},
	{"united", "United"},
	{"delta", "Delta"},
	{"american", "American"},
	{"allegiant", "Allegiant"},
	{"salt_room", "Salt Room"},
	{"basement", "Basement"},
}

const (
	maxDoorLabel = 40
	maxDoorKey   = 24
	// Most events one Add can save.
	maxAWSBatch = 20
)

var spaces = regexp.MustCompile(`\s+`)

// normalizeDoorLabel trims and collapses spaces and checks the length.
func normalizeDoorLabel(s string) (string, error) {
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	switch {
	case s == "":
		return "", errors.New("Enter a door name")
	case utf8.RuneCountInString(s) > maxDoorLabel:
		return "", errors.New("Door names can be at most 40 characters")
	}
	return s, nil
}

var nonKey = regexp.MustCompile(`[^a-z0-9]+`)

// doorKeyFor makes a stored key from a door name ("Gate 4 / Jet Bridge" →
// "gate_4_jet_bridge"), adding _2, _3 … if the key is taken. Keys never
// change after that, so renaming a door keeps its events.
func doorKeyFor(label string, taken map[string]bool) string {
	base := strings.Trim(nonKey.ReplaceAllString(strings.ToLower(label), "_"), "_")
	if len(base) > maxDoorKey {
		base = strings.TrimRight(base[:maxDoorKey], "_")
	}
	if base == "" {
		base = "door"
	}
	if !taken[base] {
		return base
	}
	for n := 2; ; n++ {
		suffix := "_" + strconv.Itoa(n)
		stem := base
		if len(stem)+len(suffix) > maxDoorKey {
			stem = strings.TrimRight(stem[:maxDoorKey-len(suffix)], "_")
		}
		if k := stem + suffix; !taken[k] {
			return k
		}
	}
}

// normalizeClock turns "0500", "500" or "05:00" into "0500". Empty means not
// set and stays empty.
func normalizeClock(s string) (string, error) {
	t := strings.ReplaceAll(strings.TrimSpace(s), ":", "")
	if t == "" {
		return "", nil
	}
	if len(t) < 3 || len(t) > 4 {
		return "", errors.New("Use a 24-hour time like 0500")
	}
	n, err := strconv.Atoi(t)
	if err != nil || n < 0 {
		return "", errors.New("Use a 24-hour time like 0500")
	}
	h, m := n/100, n%100
	if h > 23 || m > 59 {
		return "", errors.New("Use a 24-hour time like 0500")
	}
	return pad2(h) + pad2(m), nil
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
