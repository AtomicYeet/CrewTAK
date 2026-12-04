package resources

// Field rules for Contacts (the Resources → Contacts phone book). Kept free
// of database and web imports so the rules are easy to test on their own.
// Keep in step with the frontend's src/crewtak/contacts.js.

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"unicode"
)

const (
	maxContactName  = 100
	maxContactPhone = 40
	maxContactEmail = 254
	// Short internal extensions (e.g. 4 digits) are fine; anything with
	// fewer digits than this isn't a phone number.
	minPhoneDigits = 3
	// Phones per contact (e.g. Airport Public Safety has four communal
	// phones) and the length of each one's description ("Cell", "Office").
	maxContactPhones     = 10
	maxContactPhoneLabel = 30
)

// ContactPhone is one number on a contact with an optional typed
// description, e.g. {"920-867-5309", "Cell"}.
type ContactPhone struct {
	Number string `json:"number"`
	Label  string `json:"label"`
}

// ContactPhones is stored as JSON text in crewtak_contacts.phones.
type ContactPhones []ContactPhone

func (p ContactPhones) Value() (driver.Value, error) {
	if len(p) == 0 {
		return "", nil
	}
	b, err := json.Marshal(p)
	return string(b), err
}

func (p *ContactPhones) Scan(v interface{}) error {
	var raw []byte
	switch t := v.(type) {
	case nil:
		*p = nil
		return nil
	case []byte:
		raw = t
	case string:
		raw = []byte(t)
	default:
		return fmt.Errorf("can't read phones from %T", v)
	}
	if strings.TrimSpace(string(raw)) == "" {
		*p = nil
		return nil
	}
	return json.Unmarshal(raw, p)
}

// contactFields is what a person types in for a contact. Phones is the list
// from the form; Phone is the older single number, still accepted when
// Phones isn't sent.
type contactFields struct {
	Name   string         `json:"name"`
	Phone  string         `json:"phone"`
	Email  string         `json:"email"`
	Phones []ContactPhone `json:"phones"`
}

// contactValues is a tidied, checked contact.
type contactValues struct {
	Name   string
	Email  string
	Phones ContactPhones
}

// FirstPhone is the first number, kept in the old phone column.
func (v contactValues) FirstPhone() string {
	if len(v.Phones) == 0 {
		return ""
	}
	return v.Phones[0].Number
}

// collapseSpaces trims and turns any run of whitespace into one space.
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// phoneAllowed: digits, spaces and the punctuation people write phone
// numbers with, plus letters for "ext" / "x" extensions.
func phoneAllowed(r rune) bool {
	if unicode.IsDigit(r) || r == ' ' {
		return true
	}
	if strings.ContainsRune("+()-./#*,", r) {
		return true
	}
	return strings.ContainsRune("extEXT", r)
}

// checkPhone checks one number (already tidied).
func checkPhone(number string) error {
	digits := 0
	for _, r := range number {
		if !phoneAllowed(r) {
			return errors.New("That phone number has characters it shouldn't")
		}
		if unicode.IsDigit(r) {
			digits++
		}
	}
	if digits < minPhoneDigits {
		return errors.New("That phone number is too short")
	}
	if len(number) > maxContactPhone {
		return errors.New("Phone number can be at most 40 characters")
	}
	return nil
}

// normalizeContact tidies a contact and checks it. Name is required, plus at
// least one phone number or an email. Numbers are kept as typed (spaces
// tidied), each with an optional description; rows left completely empty are
// dropped. The email is lowercased.
func normalizeContact(in contactFields) (contactValues, error) {
	out := contactValues{
		Name:  collapseSpaces(in.Name),
		Email: strings.ToLower(strings.TrimSpace(in.Email)),
	}
	rows := in.Phones
	if rows == nil && strings.TrimSpace(in.Phone) != "" {
		rows = []ContactPhone{{Number: in.Phone}}
	}
	for _, r := range rows {
		p := ContactPhone{Number: collapseSpaces(r.Number), Label: collapseSpaces(r.Label)}
		if p.Number == "" && p.Label == "" {
			continue
		}
		out.Phones = append(out.Phones, p)
	}
	switch {
	case out.Name == "":
		return out, errors.New("Enter a name")
	case len([]rune(out.Name)) > maxContactName:
		return out, errors.New("Name can be at most 100 characters")
	case len(out.Phones) == 0 && out.Email == "":
		return out, errors.New("Add a phone number or an email")
	case len(out.Phones) > maxContactPhones:
		return out, errors.New("A contact can have at most 10 phone numbers")
	}
	many := len(out.Phones) > 1
	for i, p := range out.Phones {
		prefix := ""
		if many {
			prefix = "Phone " + strconv.Itoa(i+1) + ": "
		}
		if p.Number == "" {
			return out, errors.New(prefix + "Enter the number for " + p.Label)
		}
		if err := checkPhone(p.Number); err != nil {
			return out, errors.New(prefix + err.Error())
		}
		if len([]rune(p.Label)) > maxContactPhoneLabel {
			return out, errors.New(prefix + "Descriptions can be at most 30 characters")
		}
	}
	if out.Email != "" {
		addr, err := mail.ParseAddress(out.Email)
		domain := out.Email[strings.LastIndex(out.Email, "@")+1:]
		if err != nil || addr.Address != out.Email || !strings.Contains(domain, ".") {
			return out, errors.New("That email address doesn't look right")
		}
		if len(out.Email) > maxContactEmail {
			return out, errors.New("Email can be at most 254 characters")
		}
	}
	return out, nil
}
