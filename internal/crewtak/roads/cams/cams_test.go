package cams

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sample = `[
 {"Id":9,"Roadway":"I-94","Direction":"Unknown","Latitude":43.03,"Longitude":-87.95,"Location":"Milwaukee",
  "Views":[{"Id":1,"Url":"https://511wi.gov/map/Cctv/1","Status":"Enabled","VideoUrl":"https://cctv1.dot.wi.gov/a.m3u8"}]},
 {"Id":4,"Roadway":"I-41","Direction":"Unknown","Latitude":44.36,"Longitude":-88.38,"Location":"Farther",
  "Views":[{"Id":2,"Url":"https://511wi.gov/map/Cctv/2","Status":"Enabled","VideoUrl":"https://cctv1.dot.wi.gov/b.m3u8"},
           {"Id":3,"Url":"https://511wi.gov/map/Cctv/3","Status":"Disabled","VideoUrl":"https://cctv1.dot.wi.gov/c.m3u8"}]},
 {"Id":3,"Roadway":"I-41 ","Direction":"Unknown","Latitude":44.299419,"Longitude":-88.446465,"Location":"I-41 at County A",
  "Views":[{"Id":1450,"Url":"https://511wi.gov/map/Cctv/1450","Status":"Enabled","Description":"","VideoUrl":"javascript:alert(1)"}]},
 {"Id":5,"Roadway":"I-41","Latitude":44.26,"Longitude":-88.5,"Location":"All off",
  "Views":[{"Id":6,"Url":"https://511wi.gov/map/Cctv/6","Status":"Disabled","VideoUrl":"https://cctv1.dot.wi.gov/d.m3u8"}]}
]`

func testClient(t *testing.T, serve http.HandlerFunc) (*Client, *time.Time) {
	t.Helper()
	srv := httptest.NewServer(serve)
	t.Cleanup(srv.Close)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	return &Client{client: srv.Client(), key: "secret-key", baseURL: srv.URL, now: func() time.Time { return now }}, &now
}

func TestCamerasNearbyNearestFirst(t *testing.T) {
	h, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "secret-key" {
			t.Errorf("key not sent")
		}
		_, _ = w.Write([]byte(sample))
	})
	list, err := h.fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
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

func TestLoadCachesBacksOffAndKeepsOldList(t *testing.T) {
	calls, down := 0, false
	h, now := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if down {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(sample))
	})
	for i := 0; i < 3; i++ {
		if _, _, stale, err := h.Load(); err != nil || stale {
			t.Fatalf("load: %v stale=%v", err, stale)
		}
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (cached)", calls)
	}
	down = true
	*now = now.Add(cacheFor)
	for i := 0; i < 3; i++ {
		list, _, stale, err := h.Load()
		if err != nil || !stale || len(list) != 2 {
			t.Fatalf("want the old list marked stale: %v %v %v", list, stale, err)
		}
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (one retry a minute)", calls)
	}
	down = false
	*now = now.Add(retryAfter)
	if _, _, stale, err := h.Load(); err != nil || stale {
		t.Fatalf("should recover: %v %v", stale, err)
	}
}

func TestErrorsNeverShowTheKey(t *testing.T) {
	h, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`"Invalid Key"`))
	})
	_, bad := h.fetch(context.Background())
	h.baseURL = "http://127.0.0.1:1"
	_, unreachable := h.fetch(context.Background())
	for _, err := range []error{bad, unreachable} {
		if err == nil || strings.Contains(err.Error(), "secret-key") {
			t.Errorf("error = %v", err)
		}
	}
}
