package shiftinfo

import "testing"

func TestNormalizeDoorLabel(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"  Gate   4 ", "Gate 4", true},
		{"BC East", "BC East", true},
		{"   ", "", false},
		{"1234567890123456789012345678901234567890", "1234567890123456789012345678901234567890", true},
		{"12345678901234567890123456789012345678901", "", false},
	}
	for _, c := range cases {
		got, err := normalizeDoorLabel(c.in)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
	}
}

func TestDoorKeyFor(t *testing.T) {
	taken := map[string]bool{"bc_east": true, "gate_4": true, "gate_4_2": true}
	cases := []struct{ in, want string }{
		{"Gate 4 / Jet Bridge", "gate_4_jet_bridge"},
		{"BC East", "bc_east_2"},
		{"Gate 4", "gate_4_3"},
		{"!!!", "door"},
		{"Very Long Door Name For The Cargo Ramp", "very_long_door_name_for"},
	}
	for _, c := range cases {
		if got := doorKeyFor(c.in, taken); got != c.want {
			t.Errorf("%q: got %q want %q", c.in, got, c.want)
		}
		if got := doorKeyFor(c.in, taken); len(got) > maxDoorKey {
			t.Errorf("%q: key too long %q", c.in, got)
		}
	}
	long := map[string]bool{"very_long_door_name_for": true}
	if got := doorKeyFor("Very Long Door Name For The Cargo Ramp", long); got != "very_long_door_name_fo_2" {
		t.Errorf("long taken: got %q", got)
	}
}

func TestNormalizeClock(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"", "", true},
		{"  ", "", true},
		{"0500", "0500", true},
		{"500", "0500", true},
		{"05:00", "0500", true},
		{"2330", "2330", true},
		{"0000", "0000", true},
		{"2400", "", false},
		{"1260", "", false},
		{"5", "", false},
		{"ab12", "", false},
		{"12345", "", false},
	}
	for _, c := range cases {
		got, err := normalizeClock(c.in)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
	}
}
