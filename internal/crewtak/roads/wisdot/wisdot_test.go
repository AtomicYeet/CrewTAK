package wisdot

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const cameraSample = `[
 {"Id":9,"Roadway":"I-94","Latitude":43.03,"Longitude":-87.95,"Location":"Milwaukee",
  "Views":[{"Id":1,"Url":"https://511wi.gov/map/Cctv/1","Status":"Enabled","VideoUrl":"https://cctv1.dot.wi.gov/a.m3u8"}]},
 {"Id":4,"Roadway":"I-41","Latitude":44.36,"Longitude":-88.38,"Location":"Farther",
  "Views":[{"Id":2,"Url":"https://511wi.gov/map/Cctv/2","Status":"Enabled","VideoUrl":"https://cctv1.dot.wi.gov/b.m3u8"},
           {"Id":3,"Url":"https://511wi.gov/map/Cctv/3","Status":"Disabled","VideoUrl":"https://cctv1.dot.wi.gov/c.m3u8"}]},
 {"Id":3,"Roadway":"I-41 ","Latitude":44.299419,"Longitude":-88.446465,"Location":"I-41 at County A",
  "Views":[{"Id":1450,"Url":"https://511wi.gov/map/Cctv/1450","Status":"Enabled","Description":"","VideoUrl":"javascript:alert(1)"}]},
 {"Id":5,"Roadway":"I-41","Latitude":44.26,"Longitude":-88.5,"Location":"All off",
  "Views":[{"Id":6,"Url":"https://511wi.gov/map/Cctv/6","Status":"Disabled","VideoUrl":"https://cctv1.dot.wi.gov/d.m3u8"}]},
 {"Id":"not a number"}
]`

var start = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// clock is a time the test moves by hand; lookups read it from other
// goroutines.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func testClient(t *testing.T, serve http.HandlerFunc) (*Client, *clock) {
	t.Helper()
	srv := httptest.NewServer(serve)
	t.Cleanup(srv.Close)
	k := &clock{t: start}
	c := New()
	c.http, c.base, c.now = srv.Client(), srv.URL, k.now
	return c, k
}

func TestCamerasNearbyNearestFirst(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "secret-key" || r.URL.Path != "/api/v2/get/cameras" {
			t.Errorf("asked for %s", r.URL)
		}
		_, _ = w.Write([]byte(cameraSample))
	})
	r := c.Cameras("secret-key")
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	list := r.Data
	if len(list) != 2 || list[0].ID != 3 || list[1].ID != 4 {
		t.Fatalf("got %+v", list)
	}
	if list[0].Miles < 4 || list[0].Miles > 5 {
		t.Errorf("County A distance = %v", list[0].Miles)
	}
	if list[0].Views[0].VideoURL != "" || list[0].Views[0].PageURL == "" {
		t.Errorf("only https links should be kept: %+v", list[0].Views[0])
	}
	if len(list[1].Views) != 1 {
		t.Errorf("disabled view kept: %+v", list[1].Views)
	}
}

func TestSharedCopyBacksOffAndKeepsOldList(t *testing.T) {
	var mu sync.Mutex
	calls, down := 0, false
	c, k := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if down {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(cameraSample))
	})
	set := func(v bool) { mu.Lock(); down = v; mu.Unlock() }
	count := func() int { mu.Lock(); defer mu.Unlock(); return calls }
	for i := 0; i < 3; i++ {
		if r := c.Cameras("k"); r.Err != nil || !r.Has {
			t.Fatalf("load: %+v", r)
		}
	}
	if count() != 1 {
		t.Fatalf("calls = %d, want 1 (kept)", count())
	}
	set(true)
	k.add(2 * camerasEvery)
	for i := 0; i < 3; i++ {
		if r := c.Cameras("k"); !r.Has || len(r.Data) != 2 || r.Err == nil || !r.At.Equal(start) {
			t.Fatalf("want the old list with the error: %+v", r)
		}
	}
	if count() != 2 {
		t.Fatalf("calls = %d, want 2 (one try a minute)", count())
	}
	// A corrected key doesn't have to wait the minute out.
	set(false)
	if r := c.Cameras("new key"); r.Err != nil || !r.At.Equal(k.now()) {
		t.Fatalf("new key should be tried at once: %+v", r)
	}
}

func TestSlowFirstLookupDoesNotHoldThePage(t *testing.T) {
	release := make(chan struct{})
	c, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = w.Write([]byte(cameraSample))
	})
	c.wait = 20 * time.Millisecond
	if r := c.Cameras("k"); r.Err != ErrLoading {
		t.Fatalf("got %+v", r)
	}
	close(release)
	c.wait = 5 * time.Second
	if r := c.Cameras("k"); r.Err != nil || len(r.Data) != 2 {
		t.Fatalf("the same lookup should finish: %+v", r)
	}
}

func TestErrorsNeverShowTheKey(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`"Invalid Key"`))
	})
	bad := c.Cameras("secret-key").Err
	c.base = "http://127.0.0.1:1"
	unreachable := c.Events("secret-key").Err
	for _, err := range []error{bad, unreachable} {
		if err == nil || strings.Contains(err.Error(), "secret-key") {
			t.Errorf("error = %v", err)
		}
	}
}

func TestEvents(t *testing.T) {
	// Times: 1798286400 = 26 Dec 2026 12:00 UTC (the test's now).
	c, k := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[
 {"ID":1,"RoadwayName":"I-41","Description":"Crash far away","EventType":"accidentsAndIncidents","Latitude":43.0,"Longitude":-88},
 {"ID":2,"RoadwayName":"WIS 15","Description":"Lane closed for roadwork","EventType":"roadwork","IsFullClosure":false,"Latitude":44.28,"Longitude":-88.5},
 {"ID":3,"RoadwayName":"WIS 76","Description":"Old bridge closure","EventType":"roadwork","IsFullClosure":true,"Latitude":44.3,"Longitude":-88.5,"StartDate":1770000000,"PlannedEndDate":1810000000},
 {"ID":4,"RoadwayName":"WIS 96","Description":"New closure","EventType":"closures","IsFullClosure":true,"Latitude":44.3,"Longitude":-88.6,"StartDate":1798280000,"PlannedEndDate":1798290000},
 {"ID":5,"RoadwayName":"US 10","Description":"Starts next week","EventType":"closures","IsFullClosure":true,"Latitude":44.2,"Longitude":-88.5,"StartDate":1799000000,"PlannedEndDate":null},
 {"ID":"6","RoadwayName":"I-41 ","DirectionOfTravel":"Northbound","Description":" Crash. All lanes blocked. ","EventType":"accidentsAndIncidents","IsFullClosure":true,"Latitude":44.29,"Longitude":-88.46,"LastUpdated":1798286000,"PlannedEndDate":1798286100},
 {"ID":7,"RoadwayName":"WIS 441","Description":"Stalled vehicle","EventType":"accidentsAndIncidents","Latitude":44.24,"Longitude":-88.36}]`))
	})
	ids := func() string {
		s := []string{}
		for _, e := range c.Events("k").Data {
			s = append(s, e.ID)
		}
		return strings.Join(s, ",")
	}
	if got := ids(); got != "6,7,4,3" {
		t.Fatalf("events = %s, want incidents nearest first, then newest closures", got)
	}
	e := c.Events("k").Data[0]
	if e.Description != "Crash. All lanes blocked." || e.Kind != "incident" || !e.FullClosure || e.UpdatedAt == nil {
		t.Errorf("got %+v", e)
	}
	// The closure's planned end passes: it drops off even before a refresh.
	k.add(90 * time.Second)
	c.events.res.Data[3].ends = start // [2] is the one starting next week
	if got := ids(); got != "6,7,3" {
		t.Errorf("after the end: %s", got)
	}
}

// encode is the reverse of decodePolyline, for the tests.
func encode(pts ...[2]float64) string {
	var b strings.Builder
	put := func(v int) {
		v <<= 1
		if v < 0 {
			v = ^v
		}
		for v >= 0x20 {
			b.WriteByte(byte((v&0x1f | 0x20) + 63))
			v >>= 5
		}
		b.WriteByte(byte(v + 63))
	}
	lat, lon := 0, 0
	for _, p := range pts {
		y, x := int(p[0]*1e5), int(p[1]*1e5)
		put(y - lat)
		put(x - lon)
		lat, lon = y, x
	}
	return b.String()
}

func TestDecodePolyline(t *testing.T) {
	// Google's own published example.
	got := decodePolyline("_p~iF~ps|U_ulLnnqC_mqNvxq`@")
	want := [][2]float64{{38.5, -120.2}, {40.7, -120.95}, {43.252, -126.453}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if n := len(decodePolyline("_p~")); n != 0 {
		t.Errorf("broken line gave %d points", n)
	}
}

func TestWinter(t *testing.T) {
	near := encode([2]float64{44.3, -88.45}, [2]float64{44.35, -88.4})
	oshkosh := encode([2]float64{44.02, -88.58}, [2]float64{43.95, -88.57})
	milwaukee := encode([2]float64{43.03, -87.95})
	// Both ends are over 30 miles off, but it passes right by the airport.
	through := encode([2]float64{44.26, -89.3}, [2]float64{44.26, -87.7})
	raw := []rawWinter{
		{"Partially Covered", "I-41", polylines{oshkosh}},
		{"Partially Covered", "WIS 15", polylines{near}},
		{"Partially Covered", "WIS 15", polylines{near}},
		{"Normal", "US 45", polylines{near}},
		{"No Report", "WIS 76", polylines{near}},
		{"Travel Not Advised", "US 10", polylines{through}},
		{"Completely Covered", "I-94", polylines{milwaukee}},
		{"Ice Covered", "WIS 96", polylines{near}},
	}
	got := nearbyWinter(raw, WinterMiles)
	want := []WinterRoad{
		{"Travel Not Advised", []string{"US 10"}},
		{"Partially Covered", []string{"WIS 15", "I-41"}},
		{"Ice Covered", []string{"WIS 96"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	// As documented: a key with a space, and the shape as a list or a string.
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/get/winterroads" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(`[{"Id":5,"Overall Condition":"Completely Covered","RoadwayName":"I-41","EncodedPolyline":["LINE"],"LastUpdated":1580827443},
 {"Id":6,"Overall Condition":"Completely Covered","RoadwayName":"US 10","EncodedPolyline":"LINE"}]`, "LINE", strings.ReplaceAll(near, `\`, `\\`))))
	})
	if r := c.Winter("k"); r.Err != nil || len(r.Data) != 1 || len(r.Data[0].Roads) != 2 {
		t.Errorf("got %+v", r)
	}
}
