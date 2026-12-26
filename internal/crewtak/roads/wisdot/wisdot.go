// Package wisdot looks up WisDOT 511WI road data near the airport: traffic
// cameras (Live Map), and incidents, closures and winter road conditions
// (wall display). Plain Go only (no web server or database), so its tests run
// on their own.
//
// The 511WI key stays on the server. Each list is fetched for everyone at
// once and kept a while, well under 511WI's limit of 10 calls a minute.
//
// 511WI's agreement: credit WisDOT wherever this shows, and don't alter the
// data (their wording is passed on word for word). Camera video is not
// relayed or stored here: the browser plays it straight from WisDOT.
package wisdot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Host is the site the key is for, as entered in Settings → API Keys.
	Host = "511wi.gov"
	// KeyVariable is the container variable used when there's no key there.
	KeyVariable = "CREWTAK_511_KEY"

	baseURL = "https://511wi.gov"

	// Appleton International Airport (same point as the frontend's weather.js).
	stationLat = 44.2581
	stationLon = -88.5192

	// How far from the airport each kind of thing can be.
	CameraMiles = 15.0
	EventMiles  = 15.0
	WinterMiles = 30.0

	// How long each list is kept before asking again.
	camerasEvery = 30 * time.Minute
	eventsEvery  = 2 * time.Minute
	winterEvery  = 10 * time.Minute
	// After a failed lookup, wait before asking 511WI again.
	retryAfter = time.Minute
	// The server cuts a page's request off at 5 s, so don't hold it longer
	// than this; the lookup carries on for the next one.
	maxWait = 3 * time.Second
)

// ErrLoading means the first lookup is still running.
var ErrLoading = errors.New("Still loading from 511WI. Try again in a few seconds.")

// Client looks things up and keeps the shared copies.
type Client struct {
	http *http.Client
	base string
	now  func() time.Time
	wait time.Duration

	cameras feed[[]Camera]
	events  feed[[]Event]
	winter  feed[[]WinterRoad]
}

func New() *Client {
	return &Client{
		http: &http.Client{Timeout: 25 * time.Second}, base: baseURL, now: time.Now, wait: maxWait,
		cameras: feed[[]Camera]{every: camerasEvery},
		events:  feed[[]Event]{every: eventsEvery},
		winter:  feed[[]WinterRoad]{every: winterEvery},
	}
}

// Result is a list, when it was fetched, and what went wrong with the latest
// try (Err can be set while an older list is still here).
type Result[T any] struct {
	Data T
	At   time.Time
	Has  bool
	Err  error
}

// feed is one list, shared by every open page.
type feed[T any] struct {
	every time.Duration

	mu     sync.Mutex
	res    Result[T]
	key    string
	failed time.Time
	busy   chan struct{} // closed when the running lookup ends
}

// get returns the list, starting a lookup when it's due. A page only waits
// for the lookup when there's no list yet or it's well out of date.
func (f *feed[T]) get(c *Client, key string, fetch func(context.Context, string) (T, error)) Result[T] {
	f.mu.Lock()
	if key != f.key {
		// A new key gets a try straight away.
		f.key, f.failed = key, time.Time{}
	}
	now := c.now()
	due := !f.res.Has || now.Sub(f.res.At) >= f.every
	mayTry := f.failed.IsZero() || now.Sub(f.failed) >= retryAfter
	if due && mayTry && f.busy == nil {
		f.busy = make(chan struct{})
		go f.run(c, key, fetch)
	}
	busy := f.busy
	mustWait := !f.res.Has || now.Sub(f.res.At) >= 2*f.every
	f.mu.Unlock()

	if busy != nil && mustWait {
		t := time.NewTimer(c.wait)
		defer t.Stop()
		select {
		case <-busy:
		case <-t.C:
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.res
	if !out.Has && out.Err == nil {
		out.Err = ErrLoading
	}
	return out
}

func (f *feed[T]) run(c *Client, key string, fetch func(context.Context, string) (T, error)) {
	// Not tied to one page's request: the answer is shared by everyone.
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	data, err := fetch(ctx, key)
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.busy)
	f.busy = nil
	if err == nil {
		f.res, f.failed = Result[T]{Data: data, At: c.now(), Has: true}, time.Time{}
		return
	}
	log.Printf("crewtak roads: 511WI lookup failed: %v", err)
	if key == f.key {
		f.res.Err, f.failed = err, c.now()
	}
}

// getList asks 511WI for one list. Errors never include the address, because
// the key is part of it. A row that can't be read is skipped rather than
// losing the whole list.
func getList[T any](ctx context.Context, c *Client, key, path string) ([]T, error) {
	q := url.Values{"key": {key}, "format": {"json"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, errors.New("511WI address is not valid")
	}
	req.Header.Set("User-Agent", "CrewTAK station display (self-hosted)")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("Could not reach 511WI: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("511WI refused the request (HTTP %d). Check the 511wi.gov key in Settings → API Keys.", resp.StatusCode)
	default:
		return nil, fmt.Errorf("511WI answered HTTP %d", resp.StatusCode)
	}
	var rows []json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, errors.New("511WI sent something other than a list. Check the 511wi.gov key in Settings → API Keys.")
	}
	out := make([]T, 0, len(rows))
	for _, r := range rows {
		var v T
		if json.Unmarshal(r, &v) == nil {
			out = append(out, v)
		}
	}
	if len(rows) > 0 && len(out) == 0 {
		return nil, errors.New("511WI's answer couldn't be read (their format may have changed)")
	}
	return out, nil
}

// unixTime reads a Unix time sent as a number, a string or null.
type unixTime struct{ time.Time }

func (u *unixTime) UnmarshalJSON(b []byte) error {
	if n, err := strconv.ParseFloat(strings.Trim(string(b), `"`), 64); err == nil && n > 0 {
		u.Time = time.Unix(int64(n), 0).UTC()
	}
	return nil
}

// milesBetween is the straight-line distance between two points.
func milesBetween(lat1, lon1, lat2, lon2 float64) float64 {
	const earthMiles, rad = 3958.8, math.Pi / 180
	dLat, dLon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Pow(math.Sin(dLat/2), 2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Pow(math.Sin(dLon/2), 2)
	return 2 * earthMiles * math.Asin(math.Min(1, math.Sqrt(a)))
}

func fromStation(lat, lon float64) float64 {
	return milesBetween(stationLat, stationLon, lat, lon)
}

func tenth(miles float64) float64 { return math.Round(miles*10) / 10 }
