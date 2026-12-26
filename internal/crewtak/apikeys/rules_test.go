package apikeys

import (
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	for _, d := range []string{"api.example.com", "https://api.example.com/v2/", "homeassistant:8123", "192.168.1.5:80", "FlightAware"} {
		if _, err := normalize(fields{Domain: d, Key: "k"}, true); err != nil {
			t.Errorf("%s refused: %v", d, err)
		}
	}
	for _, d := range []string{"", "  ", "two words", "ftp://example.com", "https://", "https://user:pw@example.com", strings.Repeat("a", 201)} {
		if _, err := normalize(fields{Domain: d, Key: "k"}, true); err == nil {
			t.Errorf("%q accepted", d)
		}
	}
	got, err := normalize(fields{Domain: " api.example.com/ ", Key: " abc\n", Note: " a  b "}, true)
	if err != nil || got.Domain != "api.example.com" || got.Key != "abc" || got.Note != "a b" {
		t.Errorf("tidy: %+v %v", got, err)
	}
	if _, err := normalize(fields{Domain: "x.com"}, true); err == nil {
		t.Error("new entry without a key accepted")
	}
	if _, err := normalize(fields{Domain: "x.com"}, false); err != nil {
		t.Errorf("editing without a key keeps the old one: %v", err)
	}
	if _, err := normalize(fields{Domain: "x.com", Key: "a b"}, true); err == nil {
		t.Error("key with a space accepted")
	}
	if _, err := normalize(fields{Domain: "x.com", Key: "k", Note: strings.Repeat("n", 256)}, true); err == nil {
		t.Error("long note accepted")
	}
}

func TestEnding(t *testing.T) {
	if got := ending("sk_live_1234567890"); got != "7890" {
		t.Errorf("got %q", got)
	}
	if got := ending("short-key"); got != "" {
		t.Errorf("short key shows %q", got)
	}
}

func TestForHost(t *testing.T) {
	for d, want := range map[string]bool{
		"511wi.gov": true, "WWW.511WI.gov": true, "https://511wi.gov/api/v2": true, "511wi.gov:443": true,
		"not511wi.gov": false, "511wi.gov.example.com": false, "api.example.com": false, "": false,
	} {
		if got := forHost(d, "511wi.gov"); got != want {
			t.Errorf("forHost(%q) = %v", d, got)
		}
	}
}
