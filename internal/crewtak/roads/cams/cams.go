// Package cams looks up the WisDOT 511WI traffic cameras near the airport for
// the Live Map. Plain Go only (no web server or database), so its tests run
// on their own.
//
// The 511WI key stays on the server (container variable CREWTAK_511_KEY).
// The server fetches the camera list and shares one cached copy with every
// open page. Video is not relayed or stored here: the browser plays it
// straight from WisDOT.
//
// 511WI's agreement: credit WisDOT wherever this shows, don't alter the data
// (names are passed on word for word), and stay under 10 calls a minute.
package cams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// KeyVariable is the container variable that holds the 511WI key.
	KeyVariable = "CREWTAK_511_KEY"
	camerasURL  = "https://511wi.gov/api/v2/get/cameras"

	// Appleton International Airport (same point as the frontend's weather.js).
	stationLat = 44.2581
	stationLon = -88.5192

	// RadiusMiles is how far from the airport a camera can be.
	RadiusMiles = 15.0

	// Cameras are rarely added or moved, so the list is kept a while.
	cacheFor = 30 * time.Minute
	// After a failed lookup, wait before asking 511WI again.
	retryAfter = time.Minute
)

// View is one picture from a camera (some poles have several).
type View struct {
	ID          int    `json:"id"`
	Description string `json:"description"`
	VideoURL    string `json:"videoUrl"`
	PageURL     string `json:"pageUrl"`
}

// Camera is one camera site, nearest first in the list.
type Camera struct {
	ID        int     `json:"id"`
	Roadway   string  `json:"roadway"`
	Direction string  `json:"direction"`
	Location  string  `json:"location"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Miles     float64 `json:"miles"`
	Views     []View  `json:"views"`
}

// rawCamera is a camera as 511WI sends it.
type rawCamera struct {
	ID        int     `json:"Id"`
	Roadway   string  `json:"Roadway"`
	Direction string  `json:"Direction"`
	Location  string  `json:"Location"`
	Latitude  float64 `json:"Latitude"`
	Longitude float64 `json:"Longitude"`
	Views     []struct {
		ID          int    `json:"Id"`
		URL         string `json:"Url"`
		Status      string `json:"Status"`
		Description string `json:"Description"`
		VideoURL    string `json:"VideoUrl"`
	} `json:"Views"`
}

// milesBetween is the straight-line distance between two points.
func milesBetween(lat1, lon1, lat2, lon2 float64) float64 {
	const earthMiles, rad = 3958.8, math.Pi / 180
	dLat, dLon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Pow(math.Sin(dLat/2), 2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Pow(math.Sin(dLon/2), 2)
	return 2 * earthMiles * math.Asin(math.Min(1, math.Sqrt(a)))
}

// webLink returns s if it's an https address, otherwise "".
func webLink(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return u.String()
}

// nearbyCameras keeps the cameras within `miles` of the airport that have at
// least one view switched on, nearest first.
func nearbyCameras(raw []rawCamera, miles float64) []Camera {
	out := []Camera{}
	for _, r := range raw {
		d := milesBetween(stationLat, stationLon, r.Latitude, r.Longitude)
		if d > miles {
			continue
		}
		cam := Camera{
			ID: r.ID, Roadway: strings.TrimSpace(r.Roadway), Direction: r.Direction,
			Location: strings.TrimSpace(r.Location), Latitude: r.Latitude, Longitude: r.Longitude,
			Miles: math.Round(d*10) / 10, Views: []View{},
		}
		for _, v := range r.Views {
			view := View{ID: v.ID, Description: strings.TrimSpace(v.Description), VideoURL: webLink(v.VideoURL), PageURL: webLink(v.URL)}
			if !strings.EqualFold(v.Status, "Enabled") || (view.VideoURL == "" && view.PageURL == "") {
				continue
			}
			cam.Views = append(cam.Views, view)
		}
		if len(cam.Views) > 0 {
			out = append(out, cam)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Miles < out[j].Miles })
	return out
}

// Client looks cameras up and keeps the shared copy.
type Client struct {
	client  *http.Client
	key     string
	baseURL string
	now     func() time.Time

	mu      sync.Mutex
	cached  []Camera
	fetched time.Time
	failed  time.Time
}

// New makes a client; a blank key means 511WI isn't set up.
func New(key string) *Client {
	return &Client{
		client:  &http.Client{Timeout: 20 * time.Second},
		key:     strings.TrimSpace(key),
		baseURL: camerasURL,
		now:     time.Now,
	}
}

// fetch asks 511WI for every camera. Its errors never include the address,
// because the key is part of it.
func (c *Client) fetch(ctx context.Context) ([]Camera, error) {
	q := url.Values{"key": {c.key}, "format": {"json"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, errors.New("511WI address is not valid")
	}
	req.Header.Set("User-Agent", "CrewTAK station display (self-hosted)")
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("could not reach 511WI: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("511WI answered HTTP %d", resp.StatusCode)
	}
	var raw []rawCamera
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, errors.New("511WI sent something other than a camera list (check the API key)")
	}
	return nearbyCameras(raw, RadiusMiles), nil
}

// Configured says whether there is a key.
func (c *Client) Configured() bool { return c.key != "" }

// Load returns the camera list, when it was fetched, and whether it's an old
// copy kept because 511WI can't be reached.
func (c *Client) Load() (list []Camera, at time.Time, stale bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.cached != nil && now.Sub(c.fetched) < cacheFor {
		return c.cached, c.fetched, false, nil
	}
	if c.failed.IsZero() || now.Sub(c.failed) >= retryAfter {
		// Not tied to one page's request: the answer is shared by everyone.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fresh, ferr := c.fetch(ctx)
		if ferr == nil {
			c.cached, c.fetched, c.failed = fresh, now, time.Time{}
			return fresh, now, false, nil
		}
		c.failed = now
		log.Printf("crewtak roads: camera lookup failed: %v", ferr)
	}
	if c.cached != nil {
		return c.cached, c.fetched, true, nil
	}
	return nil, time.Time{}, false, errors.New("511WI is unavailable right now")
}
