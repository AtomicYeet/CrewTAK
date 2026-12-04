package resources

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestLoadContactsSortedAndScopedToCrew(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "contacts.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.AutoMigrate(&Contact{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, c := range []Contact{
		{CircleID: 1, Name: "tsa", Phone: "9205550100"},
		{CircleID: 1, Name: "Airport Ops", Phone: "9205550142"},
		{CircleID: 2, Name: "Another crew", Phone: "9205550000"},
		{CircleID: 1, Name: "Pam Sanders", Email: "pam@example.com"},
	} {
		c := c
		if err := db.Create(&c).Error; err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	list, err := loadContacts(db, 1)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	got := []string{}
	for _, c := range list {
		got = append(got, c.Name)
	}
	want := []string{"Airport Ops", "Pam Sanders", "tsa"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestContactsSeveralPhonesThroughAPI(t *testing.T) {
	e := newBlockTestEnv(t)
	type phone struct {
		Number string `json:"number"`
		Label  string `json:"label"`
	}
	type contactJSON struct {
		ID     int     `json:"id"`
		Name   string  `json:"name"`
		Phone  string  `json:"phone"`
		Phones []phone `json:"phones"`
		Email  string  `json:"email"`
	}
	body := map[string]interface{}{
		"name":  "Airport Public Safety",
		"email": "aps@example.gov",
		"phones": []phone{
			{"920-867-5309", "Cell"},
			{"19208675310", " Office "},
			{"", ""},
			{"4567", ""},
		},
	}
	w, res := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/contacts", body), crewID)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var made contactJSON
	_ = json.Unmarshal(res["res"], &made)
	if made.Phone != "920-867-5309" || len(made.Phones) != 3 || made.Phones[1].Label != "Office" {
		t.Fatalf("created: %+v", made)
	}

	// An older-style contact (one phone field) lists with one phone.
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/contacts", map[string]string{"name": "Tower", "phone": "4321"}), crewID); w.Code != 200 {
		t.Fatalf("old style: %d %s", w.Code, w.Body.String())
	}
	w, res = e.do(jsonRequest(http.MethodGet, "/api/v1/crewtak/contacts", nil), crewID)
	var list []contactJSON
	_ = json.Unmarshal(res["res"], &list)
	if w.Code != 200 || len(list) != 2 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	if got := list[0]; got.Name != "Airport Public Safety" || len(got.Phones) != 3 || got.Phones[2].Number != "4567" {
		t.Fatalf("listed APS: %+v", got)
	}
	if got := list[1]; len(got.Phones) != 1 || got.Phones[0].Number != "4321" || got.Phones[0].Label != "" {
		t.Fatalf("listed tower: %+v", got)
	}

	// Edit: drop to one number; the first-phone column follows.
	edit := map[string]interface{}{"name": "Airport Public Safety", "email": "aps@example.gov", "phones": []phone{{"19208675310", "Office"}}}
	w, res = e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/contacts/"+strconv.Itoa(made.ID), edit), crewID)
	var edited contactJSON
	_ = json.Unmarshal(res["res"], &edited)
	if w.Code != 200 || edited.Phone != "19208675310" || len(edited.Phones) != 1 {
		t.Fatalf("edit: %d %s", w.Code, w.Body.String())
	}

	// A description with no number is refused, naming the row.
	bad := map[string]interface{}{"name": "X", "phones": []phone{{"1111", ""}, {"", "Office"}}}
	w, _ = e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/contacts", bad), crewID)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Phone 2: Enter the number for Office") {
		t.Fatalf("bad: %d %s", w.Code, w.Body.String())
	}
}
