package resources

import (
	"reflect"
	"strings"
	"testing"
)

// one / v build the expected tidy contact for the table below.
func one(name, phone, email string) contactValues {
	v := contactValues{Name: name, Email: email}
	if phone != "" {
		v.Phones = ContactPhones{{Number: phone}}
	}
	return v
}

func TestNormalizeContact(t *testing.T) {
	cases := []struct {
		name string
		in   contactFields
		want contactValues
		err  string // part of the error message; "" = ok
	}{
		{"phone only", contactFields{Name: "  Airport   Ops ", Phone: " (920) 555-0142 "}, one("Airport Ops", "(920) 555-0142", ""), ""},
		{"email only, lowercased", contactFields{Name: "Pam", Email: " Pam.Sanders@Example.COM "}, one("Pam", "", "pam.sanders@example.com"), ""},
		{"both", contactFields{Name: "TSA", Phone: "920-555-0100 ext 12", Email: "tsa@example.gov"}, one("TSA", "920-555-0100 ext 12", "tsa@example.gov"), ""},
		{"internal extension", contactFields{Name: "Tower", Phone: "4567"}, one("Tower", "4567", ""), ""},
		{"international", contactFields{Name: "Vendor", Phone: "+1 920.555.0199 x3"}, one("Vendor", "+1 920.555.0199 x3", ""), ""},
		{"no name", contactFields{Name: "   ", Phone: "9205550142"}, contactValues{}, "name"},
		{"name too long", contactFields{Name: strings.Repeat("a", 101), Phone: "9205550142"}, contactValues{}, "100"},
		{"nothing to call", contactFields{Name: "Ghost"}, contactValues{}, "phone number or an email"},
		{"phone too short", contactFields{Name: "Short", Phone: "12"}, contactValues{}, "too short"},
		{"phone letters", contactFields{Name: "Letters", Phone: "call me maybe 555"}, contactValues{}, "characters"},
		{"phone too long", contactFields{Name: "Long", Phone: strings.Repeat("9", 41)}, contactValues{}, "40"},
		{"bad email", contactFields{Name: "Bad", Email: "not-an-email"}, contactValues{}, "email"},
		{"email with name", contactFields{Name: "Bad", Email: "Pam <pam@example.com>"}, contactValues{}, "email"},
		{"email no dot", contactFields{Name: "Bad", Email: "pam@localhost"}, contactValues{}, "email"},

		// Several numbers, each with a typed description.
		{"several phones", contactFields{Name: "Airport Public Safety", Email: "aps@example.gov", Phones: []ContactPhone{
			{Number: " 1-920-867-5309 ", Label: " Cell "},
			{Number: "", Label: "  "}, // empty row dropped
			{Number: "19208675310", Label: "Front   Desk"},
			{Number: "4567"},
		}}, contactValues{Name: "Airport Public Safety", Email: "aps@example.gov", Phones: ContactPhones{
			{Number: "1-920-867-5309", Label: "Cell"},
			{Number: "19208675310", Label: "Front Desk"},
			{Number: "4567"},
		}}, ""},
		{"phones win over old phone", contactFields{Name: "X", Phone: "1111", Phones: []ContactPhone{{Number: "2222", Label: "Office"}}},
			contactValues{Name: "X", Phones: ContactPhones{{Number: "2222", Label: "Office"}}}, ""},
		{"phones sent empty, email only", contactFields{Name: "X", Phone: "1111", Phones: []ContactPhone{}, Email: "x@example.com"},
			one("X", "", "x@example.com"), ""},
		{"label without number", contactFields{Name: "X", Phones: []ContactPhone{{Number: "1111"}, {Label: "Office"}}}, contactValues{}, "Phone 2: Enter the number for Office"},
		{"bad second number", contactFields{Name: "X", Phones: []ContactPhone{{Number: "1111"}, {Number: "12", Label: "Desk"}}}, contactValues{}, "Phone 2: That phone number is too short"},
		{"label too long", contactFields{Name: "X", Phones: []ContactPhone{{Number: "1111", Label: strings.Repeat("a", 31)}}}, contactValues{}, "30 characters"},
		{"too many phones", contactFields{Name: "X", Phones: func() []ContactPhone {
			out := []ContactPhone{}
			for i := 0; i < 11; i++ {
				out = append(out, ContactPhone{Number: "1111"})
			}
			return out
		}()}, contactValues{}, "at most 10"},
	}
	for _, c := range cases {
		got, err := normalizeContact(c.in)
		if c.err == "" {
			if err != nil {
				t.Errorf("%s: unexpected error %v", c.name, err)
			} else if !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s: got %+v want %+v", c.name, got, c.want)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: got err %v, want one mentioning %q", c.name, err, c.err)
		}
	}
}

func TestContactPhonesStoredAsJSON(t *testing.T) {
	v, err := ContactPhones{{Number: "4567", Label: "Desk"}}.Value()
	if err != nil || v != `[{"number":"4567","label":"Desk"}]` {
		t.Fatalf("value: %v %v", v, err)
	}
	if v, _ := ContactPhones(nil).Value(); v != "" {
		t.Fatalf("empty value: %q", v)
	}
	var p ContactPhones
	if err := p.Scan([]byte(`[{"number":"4567","label":"Desk"}]`)); err != nil || len(p) != 1 || p[0].Label != "Desk" {
		t.Fatalf("scan: %+v %v", p, err)
	}
	for _, empty := range []interface{}{nil, "", []byte("  ")} {
		p = ContactPhones{{Number: "x"}}
		if err := p.Scan(empty); err != nil || p != nil {
			t.Fatalf("scan %v: %+v %v", empty, p, err)
		}
	}
	// Older rows have only the single phone column.
	c := Contact{Phone: "9205550142"}.withPhones()
	if len(c.Phones) != 1 || c.Phones[0].Number != "9205550142" {
		t.Fatalf("withPhones: %+v", c.Phones)
	}
	if c := (Contact{Email: "a@b.co"}).withPhones(); c.Phones == nil || len(c.Phones) != 0 {
		t.Fatalf("withPhones email only: %#v", c.Phones)
	}
}
