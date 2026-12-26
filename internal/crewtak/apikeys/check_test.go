package apikeys

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServiceFor(t *testing.T) {
	for domain, want := range map[string]string{
		"https://511wi.gov":                   "511WI",
		"app.emergencynetworking.com":         "Emergency Networking",
		"emergencynetworking.com":             "Emergency Networking",
		"api.example.com":                     "",
		"emergencynetworking.com.example.com": "",
	} {
		got := ""
		if s := serviceFor(domain); s != nil {
			got = s.name
		}
		if got != want {
			t.Errorf("%s: %q", domain, got)
		}
	}
	for _, s := range services {
		if !strings.HasPrefix(s.url, "https://") || !isFor(s.url, s.host) {
			t.Errorf("%s would send its key to %s", s.name, s.url)
		}
	}
}

func TestCheck(t *testing.T) {
	const key = "secret+key/1234"
	for _, c := range []struct {
		service int
		status  int
		body    string
		ok      bool
		message string
	}{
		{0, 200, "[]", true, "Connected to 511WI"},
		{0, 400, key, false, "didn't accept"},
		{1, 200, ` {"data":[]}`, true, "Connected to Emergency Networking"},
		{1, 200, "<html>Sign in</html>", false, "not with data"},
		{1, 401, key, false, "didn't accept"},
		{1, 403, "{}", false, "Read Events"},
		{1, 429, "", false, "too many"},
		{1, 500, key, false, "HTTP 500"},
		{1, 302, "", false, "HTTP 302"},
	} {
		s := services[c.service]
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			sent := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if s.param != "" {
				sent = r.URL.Query().Get(s.param)
			}
			if sent != key || r.Method != http.MethodGet {
				t.Errorf("%s: sent %q with %s", s.name, sent, r.Method)
			}
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		s.url = srv.URL + "/x?format=json"
		got := s.check(context.Background(), srv.Client(), key)
		srv.Close()
		if got.OK != c.ok || !strings.Contains(got.Message, c.message) || strings.Contains(got.Message, "secret") {
			t.Errorf("%s %d: %+v", s.name, c.status, got)
		}
		if calls != 1 {
			t.Errorf("%s %d: %d requests", s.name, c.status, calls)
		}
		// Unreachable: no address or key in the message.
		if got = s.check(context.Background(), srv.Client(), key); got.OK || got.Message != "Could not reach "+s.name {
			t.Errorf("%s down: %+v", s.name, got)
		}
	}
}
