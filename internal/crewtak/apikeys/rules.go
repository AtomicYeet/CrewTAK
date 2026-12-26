package apikeys

// Rules for Settings → API Keys. Standard library only so they're easy to
// test. Keep in step with the frontend's src/crewtak/apiKeyRules.js.

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	maxDomain = 200
	maxKey    = 4000
	maxNote   = 255
)

type fields struct {
	Domain string `json:"domain"`
	// Key is empty when editing to keep the stored one.
	Key  string `json:"key"`
	Note string `json:"note"`
}

// normalize tidies and checks an entry. The domain can be a bare host
// (api.example.com, homeassistant:8123) or an http(s) address.
func normalize(f fields, creating bool) (fields, error) {
	out := fields{
		Domain: strings.TrimRight(strings.TrimSpace(f.Domain), "/"),
		Key:    strings.TrimSpace(f.Key),
		Note:   strings.Join(strings.Fields(f.Note), " "),
	}
	switch {
	case out.Domain == "":
		return out, errors.New("Enter the domain")
	case len([]rune(out.Domain)) > maxDomain:
		return out, fmt.Errorf("Domain can be at most %d characters", maxDomain)
	case !validDomain(out.Domain):
		return out, errors.New("Enter a domain like api.example.com")
	case creating && out.Key == "":
		return out, errors.New("Enter the API key")
	case strings.ContainsAny(out.Key, " \t\r\n"):
		return out, errors.New("API keys can't have spaces in them")
	case len(out.Key) > maxKey:
		return out, fmt.Errorf("API key can be at most %d characters", maxKey)
	case len([]rune(out.Note)) > maxNote:
		return out, fmt.Errorf("Note can be at most %d characters", maxNote)
	}
	return out, nil
}

func parseDomain(d string) (*url.URL, error) {
	if !strings.Contains(d, "://") {
		d = "https://" + d
	}
	return url.Parse(d)
}

// isFor: a saved domain is host or something under it, however it was typed
// (511wi.gov, www.511wi.gov, https://511wi.gov/api/v2).
func isFor(saved, host string) bool {
	u, err := parseDomain(saved)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == host || strings.HasSuffix(h, "."+host)
}

func validDomain(d string) bool {
	if strings.ContainsAny(d, " \t\r\n") {
		return false
	}
	u, err := parseDomain(d)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" &&
		!strings.HasSuffix(u.Host, ":") && u.User == nil
}

// ending is the last four characters, to tell keys apart in the list. Short
// keys show nothing, since four characters would give too much away.
func ending(key string) string {
	r := []rune(key)
	if len(r) < 16 {
		return ""
	}
	return string(r[len(r)-4:])
}
