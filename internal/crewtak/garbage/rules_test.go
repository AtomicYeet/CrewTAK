package garbage

import (
	"strings"
	"testing"
	"time"
)

var shiftStart = time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)

func TestNormalize(t *testing.T) {
	at := shiftStart.Add(3 * time.Hour)
	got, err := normalize(fields{ArrivalAt: at, Origin: "  Munich,   Germany ", Note: " two\nbags "}, shiftStart)
	if err != nil || got.Origin != "Munich, Germany" || got.Note != "two bags" {
		t.Fatalf("tidy: %+v %v", got, err)
	}
	bad := []struct {
		f    fields
		want string
	}{
		{fields{Origin: "GDL"}, "arrival date"},
		{fields{ArrivalAt: at}, "coming from"},
		{fields{ArrivalAt: at, Origin: strings.Repeat("é", 61)}, "at most 60"},
		{fields{ArrivalAt: at, Origin: "GDL", Note: strings.Repeat("x", 256)}, "at most 255"},
		{fields{ArrivalAt: shiftStart.Add(-time.Minute), Origin: "GDL"}, "before this shift"},
	}
	for _, c := range bad {
		if _, err := normalize(c.f, shiftStart); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want %q got %v", c.want, err)
		}
	}
	if _, err := normalize(fields{ArrivalAt: shiftStart, Origin: strings.Repeat("é", 60), Note: strings.Repeat("é", 255)}, shiftStart); err != nil {
		t.Errorf("limits count characters, not bytes: %v", err)
	}
}

func TestNormalizeAllNamesTheRow(t *testing.T) {
	good := fields{ArrivalAt: shiftStart, Origin: "GDL"}
	if _, err := normalizeAll([]fields{good, {ArrivalAt: shiftStart}}, shiftStart); err == nil || !strings.HasPrefix(err.Error(), "Row 2: ") {
		t.Errorf("row number: %v", err)
	}
	if _, err := normalizeAll(nil, shiftStart); err == nil {
		t.Error("empty batch accepted")
	}
	if _, err := normalizeAll(make([]fields, 21), shiftStart); err == nil {
		t.Error("21 rows accepted")
	}
}

func TestDoneTimeAndList(t *testing.T) {
	arr := shiftStart.Add(47 * time.Hour) // 0600, an hour before the next shift
	if at, manual := doneTime(arr, nil, 4); manual || !at.Equal(arr.Add(4*time.Hour)) {
		t.Errorf("auto: %v %v", at, manual)
	}
	early := arr.Add(time.Hour / 2)
	if at, manual := doneTime(arr, &early, 4); !manual || !at.Equal(early) {
		t.Errorf("tapped: %v %v", at, manual)
	}
	late := arr.Add(9 * time.Hour)
	if _, manual := doneTime(arr, &late, 4); manual {
		t.Error("a tap after it crossed itself out shouldn't count")
	}
	next := shiftStart.Add(48 * time.Hour)
	auto, _ := doneTime(arr, nil, 4)
	if !onList(arr, auto, next) {
		t.Error("not done at shift change: should carry over")
	}
	if onList(arr, early, next) {
		t.Error("done before shift change: should drop off")
	}
	if !onList(next.Add(time.Hour), early, next) {
		t.Error("this shift's arrival stays listed even when done early")
	}
}
