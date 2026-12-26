package shiftinfo

// Tour helpers shared with the other CrewTAK modules (Regulated Garbage,
// Shift History). A tour is one crew's 48 hours, 07:00 to 07:00.

import "time"

// StationLocation is the station's time zone.
func StationLocation() *time.Location { return stationLocation() }

// TourStartAt is 07:00 station time on the first day of the tour on duty at t.
func TourStartAt(t time.Time) time.Time { return tourStartAt(t) }

// TourAt returns the tour key (YYYY-MM-DD) and shift day (1 or 2) at t.
func TourAt(t time.Time) (tour string, day int) {
	tour, day, _ = tourAndDay(t.In(stationLocation()))
	return tour, day
}

// TourBounds returns when a tour starts and ends. ok is false when tour isn't
// a date one of the crews actually came on.
func TourBounds(tour string) (start, end time.Time, ok bool) {
	loc := stationLocation()
	d, err := time.ParseInLocation("2006-01-02", tour, loc)
	if err != nil {
		return start, end, false
	}
	start = time.Date(d.Year(), d.Month(), d.Day(), shiftChangeHr, 0, 0, 0, loc)
	if key, day := TourAt(start); key != tour || day != 1 {
		return start, end, false
	}
	// Calendar days, not 48 h, so the change stays at 07:00 across DST.
	return start, start.AddDate(0, 0, shiftHours/24), true
}

// ShiftFor returns the crew (A, B or C) on duty at t.
func ShiftFor(t time.Time) string {
	start := tourStartAt(t)
	n := floorMod(civilDays(start)/(shiftHours/24), 3)
	return string("ABC"[n])
}
