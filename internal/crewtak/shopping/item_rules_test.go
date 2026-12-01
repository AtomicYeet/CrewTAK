package shopping

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeItem(t *testing.T) {
	got, err := normalizeItem(itemFields{Item: "  USB-C   charger ", Notes: " for tablet\n in 31 "})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Item != "USB-C charger" || got.Notes != "for tablet in 31" {
		t.Fatalf("got %+v", got)
	}
	if got, err := normalizeItem(itemFields{Item: "C-batteries"}); err != nil || got.Notes != "" {
		t.Fatalf("notes should be optional: %+v %v", got, err)
	}
}

func TestNormalizeItemErrors(t *testing.T) {
	cases := []struct {
		in   itemFields
		want string
	}{
		{itemFields{Item: "   "}, "Enter what's needed"},
		{itemFields{Item: "", Notes: "just notes"}, "Enter what's needed"},
		{itemFields{Item: strings.Repeat("a", 101)}, "at most 100"},
		{itemFields{Item: "Rain-X", Notes: strings.Repeat("n", 301)}, "at most 300"},
	}
	for _, tc := range cases {
		_, err := normalizeItem(tc.in)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: got %v, want %q", tc.in, err, tc.want)
		}
	}
	// Limits count characters, not bytes.
	if _, err := normalizeItem(itemFields{Item: strings.Repeat("é", 100)}); err != nil {
		t.Fatalf("100 accented characters should be fine: %v", err)
	}
}

func TestAdderName(t *testing.T) {
	if got := adderName(" Alex  Rickert ", "alex"); got != "Alex Rickert" {
		t.Fatalf("got %q", got)
	}
	if got := adderName("", "steven"); got != "steven" {
		t.Fatalf("got %q", got)
	}
	if got := adderName(strings.Repeat("x", 150), ""); len(got) != maxAdderName {
		t.Fatalf("got %d chars", len(got))
	}
}

func TestSortItemsOldestFirst(t *testing.T) {
	base := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	list := []ShoppingItem{
		{ID: 3, Item: "C-batteries", AddedAt: base.Add(2 * time.Hour)},
		{ID: 2, Item: "Rain-X", AddedAt: base},
		{ID: 1, Item: "40 W bulb", AddedAt: base},
	}
	sortItems(list)
	got := []string{}
	for _, it := range list {
		got = append(got, it.Item)
	}
	if strings.Join(got, ",") != "40 W bulb,Rain-X,C-batteries" {
		t.Fatalf("got %v", got)
	}
}
