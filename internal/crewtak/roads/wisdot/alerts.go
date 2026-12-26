package wisdot

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
)

// Event is a crash or other incident, or a road that's fully closed.
type Event struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"` // incident | closure
	Roadway     string     `json:"roadway"`
	Direction   string     `json:"direction"`
	Description string     `json:"description"`
	FullClosure bool       `json:"fullClosure"`
	Miles       float64    `json:"miles"`
	UpdatedAt   *time.Time `json:"updatedAt"`

	starts, ends time.Time
}

type rawEvent struct {
	ID          json.RawMessage `json:"ID"`
	Roadway     string          `json:"RoadwayName"`
	Direction   string          `json:"DirectionOfTravel"`
	Description string          `json:"Description"`
	LastUpdated unixTime        `json:"LastUpdated"`
	Start       unixTime        `json:"StartDate"`
	End         unixTime        `json:"PlannedEndDate"`
	Latitude    float64         `json:"Latitude"`
	Longitude   float64         `json:"Longitude"`
	Latitude2   float64         `json:"LatitudeSecondary"`
	Longitude2  float64         `json:"LongitudeSecondary"`
	EventType   string          `json:"EventType"`
	FullClosure bool            `json:"IsFullClosure"`
}

// nearbyEvents keeps every incident, and closures or roadwork only when they
// close the road completely. Incidents come first, then the newest closures,
// so a long-standing one doesn't push out something that just happened.
func nearbyEvents(raw []rawEvent, miles float64) []Event {
	out := []Event{}
	for _, r := range raw {
		incident := strings.EqualFold(r.EventType, "accidentsAndIncidents")
		if !incident && !r.FullClosure {
			continue
		}
		d := fromStation(r.Latitude, r.Longitude)
		if r.Latitude2 != 0 && r.Longitude2 != 0 {
			d = math.Min(d, fromStation(r.Latitude2, r.Longitude2))
		}
		if d > miles {
			continue
		}
		e := Event{
			ID: strings.Trim(string(r.ID), `"`), Kind: "closure", Roadway: strings.TrimSpace(r.Roadway),
			Direction: r.Direction, Description: strings.TrimSpace(r.Description),
			FullClosure: r.FullClosure, Miles: tenth(d), starts: r.Start.Time, ends: r.End.Time,
		}
		if incident {
			e.Kind = "incident"
		}
		if !r.LastUpdated.IsZero() {
			at := r.LastUpdated.Time
			e.UpdatedAt = &at
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Kind != b.Kind {
			return a.Kind == "incident"
		}
		if a.Kind == "incident" {
			return a.Miles < b.Miles
		}
		return a.starts.After(b.starts)
	})
	return out
}

// current drops closures that haven't started or whose planned end has
// passed. Incidents stay for as long as 511WI lists them, since their end
// time is only a guess.
func current(list []Event, now time.Time) []Event {
	out := []Event{}
	for _, e := range list {
		if e.Kind == "closure" && (e.starts.After(now) || (!e.ends.IsZero() && e.ends.Before(now))) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// Events near the airport that are happening now.
func (c *Client) Events(key string) Result[[]Event] {
	r := c.events.get(c, key, func(ctx context.Context, key string) ([]Event, error) {
		raw, err := getList[rawEvent](ctx, c, key, "/api/v2/get/event")
		if err != nil {
			return nil, err
		}
		return nearbyEvents(raw, EventMiles), nil
	})
	r.Data = current(r.Data, c.now())
	return r
}

// WinterRoad is one winter condition and the roads that have it.
type WinterRoad struct {
	Condition string   `json:"condition"`
	Roads     []string `json:"roads"` // nearest first
}

// polylines reads the road's shape, sent as a list or as one string.
type polylines []string

func (p *polylines) UnmarshalJSON(b []byte) error {
	var many []string
	if json.Unmarshal(b, &many) == nil {
		*p = many
		return nil
	}
	var one string
	if json.Unmarshal(b, &one) == nil && one != "" {
		*p = polylines{one}
	}
	return nil
}

type rawWinter struct {
	Condition string    `json:"Overall Condition"`
	Roadway   string    `json:"RoadwayName"`
	Lines     polylines `json:"EncodedPolyline"`
}

// decodePolyline reads Google's encoded polyline format.
func decodePolyline(s string) [][2]float64 {
	out := [][2]float64{}
	i, lat, lon := 0, 0, 0
	next := func() (int, bool) {
		shift, v := 0, 0
		for i < len(s) && shift < 35 {
			b := int(s[i]) - 63
			i++
			if b < 0 {
				return 0, false
			}
			v |= (b & 0x1f) << shift
			if b < 0x20 {
				if v&1 != 0 {
					return ^(v >> 1), true
				}
				return v >> 1, true
			}
			shift += 5
		}
		return 0, false
	}
	for i < len(s) {
		dLat, ok1 := next()
		dLon, ok2 := next()
		if !ok1 || !ok2 {
			break
		}
		lat, lon = lat+dLat, lon+dLon
		out = append(out, [2]float64{float64(lat) / 1e5, float64(lon) / 1e5})
	}
	return out
}

// lineMiles is how close a road comes to the airport.
func lineMiles(lines []string) float64 {
	best := math.Inf(1)
	for _, l := range lines {
		pts := decodePolyline(l)
		for i, p := range pts {
			best = math.Min(best, fromStation(p[0], p[1]))
			if i == 0 {
				continue
			}
			// Straight stretches have few points, so check between them too.
			a := pts[i-1]
			steps := int(milesBetween(a[0], a[1], p[0], p[1]))
			for n := 1; n <= steps && n < 200; n++ {
				t := float64(n) / float64(steps+1)
				best = math.Min(best, fromStation(a[0]+(p[0]-a[0])*t, a[1]+(p[1]-a[1])*t))
			}
		}
	}
	return best
}

// WisDOT's categories, worst first. Anything new they add sorts after these
// and still shows; Normal and No Report don't.
var winterRank = map[string]int{"travel not advised": 0, "completely covered": 1, "partially covered": 2}

func nearbyWinter(raw []rawWinter, miles float64) []WinterRoad {
	type stretch struct {
		condition, road string
		miles           float64
	}
	near := []stretch{}
	for _, r := range raw {
		cond, road := strings.TrimSpace(r.Condition), strings.TrimSpace(r.Roadway)
		switch strings.ToLower(cond) {
		case "", "normal", "no report":
			continue
		}
		if d := lineMiles(r.Lines); road != "" && d <= miles {
			near = append(near, stretch{cond, road, d})
		}
	}
	sort.SliceStable(near, func(i, j int) bool { return near[i].miles < near[j].miles })
	out := []WinterRoad{}
	at, seen := map[string]int{}, map[string]bool{}
	for _, s := range near {
		k := strings.ToLower(s.condition)
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, WinterRoad{Condition: s.condition, Roads: []string{}})
		}
		if !seen[k+"|"+s.road] {
			seen[k+"|"+s.road] = true
			out[i].Roads = append(out[i].Roads, s.road)
		}
	}
	rank := func(w WinterRoad) int {
		if r, ok := winterRank[strings.ToLower(w.Condition)]; ok {
			return r
		}
		return len(winterRank)
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

// Winter road conditions near the airport, worst first.
func (c *Client) Winter(key string) Result[[]WinterRoad] {
	return c.winter.get(c, key, func(ctx context.Context, key string) ([]WinterRoad, error) {
		raw, err := getList[rawWinter](ctx, c, key, "/api/v3/get/winterroads")
		if err != nil {
			return nil, err
		}
		return nearbyWinter(raw, WinterMiles), nil
	})
}
