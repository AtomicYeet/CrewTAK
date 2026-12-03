package resources

import (
	"strings"
	"testing"
)

func TestNormalizeSecret(t *testing.T) {
	got, err := normalizeSecret(secretFields{Title: "  Gate 3   keypad ", Username: " ", Secret: " 12 34 \n", Notes: " by hangar "}, true)
	if err != nil || got.Title != "Gate 3 keypad" || got.Username != "" || got.Secret != " 12 34 " || got.Notes != "by hangar" {
		t.Fatalf("got %+v %v", got, err)
	}
	bad := []struct {
		f        secretFields
		creating bool
		want     string
	}{
		{secretFields{Title: " ", Secret: "1"}, true, "Title"},
		{secretFields{Title: "x"}, true, "password or PIN"},
		{secretFields{Title: "x", Secret: "a\nb"}, true, "one line"},
		{secretFields{Title: strings.Repeat("x", 101), Secret: "1"}, true, "100"},
		{secretFields{Title: "x", Username: strings.Repeat("u", 151), Secret: "1"}, true, "150"},
		{secretFields{Title: "x", Secret: strings.Repeat("p", 201)}, true, "200"},
		{secretFields{Title: "x", Secret: "1", Notes: strings.Repeat("n", 301)}, true, "300"},
	}
	for i, b := range bad {
		if _, err := normalizeSecret(b.f, b.creating); err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("case %d: %v", i, err)
		}
	}
	// Editing without a new password keeps the old one.
	if got, err := normalizeSecret(secretFields{Title: "x"}, false); err != nil || got.Secret != "" {
		t.Errorf("edit: %+v %v", got, err)
	}
}

func TestSealAndOpenSecret(t *testing.T) {
	key := []byte("jwt-secret")
	a, err := sealSecret(key, "8675309")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := sealSecret(key, "8675309")
	if a == b || strings.Contains(a, "8675309") || !strings.HasPrefix(a, "v1:") {
		t.Fatalf("sealed: %q %q", a, b)
	}
	if got, err := openSecret(key, a); err != nil || got != "8675309" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := openSecret([]byte("other"), a); err != errSecretUnreadable {
		t.Fatalf("wrong key: %v", err)
	}
	for _, junk := range []string{"", "8675309", "v1:!!", "v1:AAAA"} {
		if _, err := openSecret(key, junk); err == nil {
			t.Errorf("junk %q opened", junk)
		}
	}
}
