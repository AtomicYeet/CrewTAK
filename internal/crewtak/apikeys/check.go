package apikeys

// The Test button on Settings → API Keys: one small read-only request that
// shows whether a service accepts the saved key. Standard library only.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// checkTimeout stays under the browser's own 10 s limit.
const checkTimeout = 8 * time.Second

// service is an outside service whose keys can be tested. The address is
// fixed here, never taken from the saved entry, so a key only ever goes to
// the service it belongs to.
type service struct {
	name  string
	host  string // matched with isFor
	url   string
	param string // query parameter for the key; empty sends a Bearer token
	// explain says what a refusal means, or "" for the general wording.
	explain func(status int) string
}

var services = []service{
	{
		name: "511WI", host: "511wi.gov", param: "key",
		url: "https://511wi.gov/api/v2/get/event?format=json",
		explain: func(status int) string {
			if status == http.StatusBadRequest { // how 511WI answers a wrong key
				return "511WI didn't accept this key"
			}
			return ""
		},
	},
	{
		name: "Emergency Networking", host: "emergencynetworking.com",
		url: "https://app.emergencynetworking.com/department-api/v/events",
		explain: func(status int) string {
			if status == http.StatusForbidden {
				return "Emergency Networking refused to show events. Check that the token has Read Events ticked."
			}
			return ""
		},
	},
}

func serviceFor(domain string) *service {
	for i := range services {
		if isFor(domain, services[i].host) {
			return &services[i]
		}
	}
	return nil
}

type checkResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// check never puts the key, the full address or the service's own answer in
// the message.
func (s *service) check(ctx context.Context, client *http.Client, key string) checkResult {
	fail := func(format string, a ...any) checkResult {
		return checkResult{Message: fmt.Sprintf(format, a...)}
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	u, err := url.Parse(s.url)
	if err != nil {
		return fail("%s's address is not valid", s.name)
	}
	if s.param != "" {
		q := u.Query()
		q.Set(s.param, key)
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fail("%s's address is not valid", s.name)
	}
	if s.param == "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CrewTAK (self-hosted)")

	// Don't follow redirects: the key must not end up at another address.
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return fail("%s took too long to answer. Try again in a minute.", s.name)
		}
		return fail("Could not reach %s", s.name)
	}
	defer resp.Body.Close()

	if s.explain != nil {
		if m := s.explain(resp.StatusCode); m != "" {
			return checkResult{Message: m}
		}
	}
	switch code := resp.StatusCode; {
	case code == http.StatusOK:
		// A sign-in or error page can also come back as 200.
		if !looksLikeJSON(resp.Body) {
			return fail("%s answered, but not with data. The key may be wrong.", s.name)
		}
		return checkResult{OK: true, Message: "Connected to " + s.name}
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return fail("%s didn't accept this key", s.name)
	case code == http.StatusTooManyRequests:
		return fail("%s is getting too many requests right now. Try again in a minute.", s.name)
	default:
		return fail("%s answered HTTP %d, so the key couldn't be checked", s.name, code)
	}
}

func looksLikeJSON(r io.Reader) bool {
	b, _ := io.ReadAll(io.LimitReader(r, 64))
	s := strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff"))
	return strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")
}
