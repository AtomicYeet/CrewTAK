package garbage

// Rules for Regulated Garbage arrivals. Standard library only so they're easy
// to test. Keep in step with the frontend's src/crewtak/garbageRules.js.

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	maxOrigin = 60
	maxNote   = 255
	maxBatch  = 20

	// An arrival crosses itself out this long after it lands unless someone
	// taps Done first. Admins can change it.
	DefaultDoneAfterHours = 4
	minDoneAfterHours     = 1
	maxDoneAfterHours     = 48
)

type fields struct {
	ArrivalAt time.Time `json:"arrivalAt"`
	Origin    string    `json:"origin"`
	Note      string    `json:"note"`
}

// normalize tidies and checks one arrival. tourStart is when the shift on
// duty started: earlier arrivals belong to a shift already in Shift History.
func normalize(f fields, tourStart time.Time) (fields, error) {
	out := fields{
		ArrivalAt: f.ArrivalAt.UTC(),
		Origin:    strings.Join(strings.Fields(f.Origin), " "),
		Note:      strings.Join(strings.Fields(f.Note), " "),
	}
	switch {
	case f.ArrivalAt.IsZero():
		return out, errors.New("Set the arrival date and time")
	case out.Origin == "":
		return out, errors.New("Enter where the flight is coming from")
	case len([]rune(out.Origin)) > maxOrigin:
		return out, fmt.Errorf("Flight origin can be at most %d characters", maxOrigin)
	case len([]rune(out.Note)) > maxNote:
		return out, fmt.Errorf("Notes can be at most %d characters", maxNote)
	case out.ArrivalAt.Before(tourStart):
		return out, errors.New("That arrival was before this shift started")
	}
	return out, nil
}

// normalizeAll checks every row; nothing is saved unless they're all good.
func normalizeAll(rows []fields, tourStart time.Time) ([]fields, error) {
	if len(rows) == 0 {
		return nil, errors.New("Add at least one arrival")
	}
	if len(rows) > maxBatch {
		return nil, fmt.Errorf("Add at most %d arrivals at a time", maxBatch)
	}
	out := make([]fields, 0, len(rows))
	for i, r := range rows {
		f, err := normalize(r, tourStart)
		if err != nil {
			if len(rows) > 1 {
				err = fmt.Errorf("Row %d: %w", i+1, err)
			}
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func checkDoneAfter(hours int) error {
	if hours < minDoneAfterHours || hours > maxDoneAfterHours {
		return fmt.Errorf("Enter %d to %d hours", minDoneAfterHours, maxDoneAfterHours)
	}
	return nil
}

// doneTime is when an arrival counts as done: when someone tapped Done, or
// afterHours after it landed, whichever came first. manual says which.
func doneTime(arrival time.Time, tapped *time.Time, afterHours int) (at time.Time, manual bool) {
	auto := arrival.Add(time.Duration(afterHours) * time.Hour)
	if tapped != nil && tapped.Before(auto) {
		return *tapped, true
	}
	return auto, false
}

// onList: arrivals from this shift on, plus ones from the shift before that
// weren't done yet when it ended.
func onList(arrival, done, tourStart time.Time) bool {
	return !arrival.Before(tourStart) || done.After(tourStart)
}
