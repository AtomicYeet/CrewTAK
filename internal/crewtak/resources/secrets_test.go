package resources

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

type secretsBody struct {
	Res []struct {
		ID       int    `json:"id"`
		Title    string `json:"title"`
		Username string `json:"username"`
		Notes    string `json:"notes"`
	} `json:"res"`
	CanManage bool `json:"canManage"`
	CanSeeLog bool `json:"canSeeLog"`
}

func (e *docTestEnv) secrets(block string, user int) (secretsBody, string) {
	e.t.Helper()
	w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/secrets?block="+block, nil), user)
	if w.Code != 200 {
		e.t.Fatalf("secrets: %d %s", w.Code, w.Body.String())
	}
	var out secretsBody
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return out, w.Body.String()
}

func (e *docTestEnv) reveal(id, user int) (int, string) {
	e.t.Helper()
	w, _ := e.do(httptest.NewRequest(http.MethodPost, "/api/v1/crewtak/secrets/"+strconv.Itoa(id)+"/reveal", nil), user)
	var out struct {
		Res struct {
			Secret string `json:"secret"`
		} `json:"res"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out.Res.Secret
}

func TestPasswordsBlock(t *testing.T) {
	e := newBlockTestEnv(t)
	body := withTitle(settings("everyone", "everyone"), "Door Codes", "lock", false)
	body["kind"] = "passwords"
	w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks", body), managerID)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"key":"door-codes"`) || !strings.Contains(w.Body.String(), `"kind":"passwords"`) {
		t.Fatalf("create block: %d %s", w.Code, w.Body.String())
	}

	// Anyone on the crew can add (block set to everyone / everyone).
	add := map[string]string{"block": "door-codes", "title": " Gate 3  keypad ", "secret": "8675", "notes": "by hangar 3"}
	w, _ = e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/secrets", add), crewID)
	if w.Code != 200 || strings.Contains(w.Body.String(), "8675") {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	add = map[string]string{"block": "door-codes", "title": "Fuel farm", "username": "ffuser", "secret": "hunter2"}
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/secrets", add), managerID); w.Code != 200 {
		t.Fatalf("add 2: %d", w.Code)
	}
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/secrets", map[string]string{"block": "door-codes", "title": "x"}), crewID); w.Code != 400 {
		t.Fatalf("no password: want 400 got %d", w.Code)
	}
	// Stored encrypted.
	var stored Secret
	e.db.Where("title = ?", "Gate 3 keypad").First(&stored)
	if !strings.HasPrefix(stored.Sealed, "v1:") || strings.Contains(stored.Sealed, "8675") {
		t.Fatalf("stored: %q", stored.Sealed)
	}

	// The list never carries the passwords.
	list, raw := e.secrets("door-codes", crewID)
	if len(list.Res) != 2 || list.Res[0].Title != "Fuel farm" || list.Res[1].Username != "" || !list.CanManage || list.CanSeeLog {
		t.Fatalf("list: %+v", list)
	}
	if strings.Contains(raw, "8675") || strings.Contains(raw, "hunter2") || strings.Contains(raw, "v1:") {
		t.Fatalf("list leaks passwords: %s", raw)
	}
	gate := list.Res[1].ID

	// Reveal, and it's logged.
	if code, got := e.reveal(gate, crewID); code != 200 || got != "8675" {
		t.Fatalf("reveal: %d %q", code, got)
	}
	// Editing without a new password keeps it; with one changes it.
	edit := map[string]string{"title": "Gate 3 keypad", "username": "", "notes": ""}
	if w, _ := e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/secrets/"+strconv.Itoa(gate), edit), crewID); w.Code != 200 {
		t.Fatalf("edit: %d", w.Code)
	}
	if _, got := e.reveal(gate, managerID); got != "8675" {
		t.Fatalf("kept: %q", got)
	}
	edit["secret"] = "0000"
	e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/secrets/"+strconv.Itoa(gate), edit), crewID)
	if _, got := e.reveal(gate, adminID); got != "0000" {
		t.Fatalf("changed: %q", got)
	}

	// Who viewed: admins and managers only, newest first.
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/secrets/views?block=door-codes", nil), crewID); w.Code != 403 {
		t.Fatalf("crew log: want 403 got %d", w.Code)
	}
	w, _ = e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/secrets/views?block=door-codes", nil), managerID)
	var log struct {
		Res []struct {
			Title    string `json:"title"`
			UserName string `json:"userName"`
		} `json:"res"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &log)
	if len(log.Res) != 3 || log.Res[0].UserName != "alex" || log.Res[2].UserName != "steven" || log.Res[2].Title != "Gate 3 keypad" {
		t.Fatalf("log: %s", w.Body.String())
	}

	// Lock it down: managers manage, then managers only.
	lock := withTitle(settings("everyone", "managers"), "Door Codes", "lock", false)
	e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/resource-blocks/door-codes", lock), managerID)
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/secrets/"+strconv.Itoa(gate), nil), crewID); w.Code != 403 {
		t.Fatalf("crew delete: want 403 got %d", w.Code)
	}
	lock = withTitle(settings("managers", "managers"), "Door Codes", "lock", false)
	e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/resource-blocks/door-codes", lock), managerID)
	if code, _ := e.reveal(gate, crewID); code != 403 {
		t.Fatalf("crew reveal locked: want 403 got %d", code)
	}

	// Not a document block.
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/documents?category=door-codes", nil), managerID); w.Code != 400 {
		t.Fatalf("documents on passwords block: want 400 got %d", w.Code)
	}
	// Has to be emptied before deleting.
	w, _ = e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/resource-blocks/door-codes", nil), managerID)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "2 entries first") {
		t.Fatalf("delete full block: %d %s", w.Code, w.Body.String())
	}
	if blocks := e.blocks(managerID); blocks.Res[4].Count == nil || *blocks.Res[4].Count != 2 {
		t.Fatalf("count: %+v", blocks.Res[4])
	}
}

func TestOnePhoneBookAndNoReseed(t *testing.T) {
	e := newBlockTestEnv(t)
	pb := withTitle(settings("everyone", "everyone"), "Vendors", "contacts", false)
	pb["kind"] = "contacts"
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks", pb), managerID); w.Code != 400 {
		t.Fatalf("second phone book: want 400 got %d", w.Code)
	}
	bogus := withTitle(settings("everyone", "everyone"), "X", "folder", false)
	bogus["kind"] = "spreadsheet"
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks", bogus), managerID); w.Code != 400 {
		t.Fatalf("bad kind: want 400 got %d", w.Code)
	}
	// Delete every (empty) starting block: they don't come back.
	for _, k := range []string{"contacts", "policies", "union", "crash-charts"} {
		if w, _ := e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/resource-blocks/"+k, nil), adminID); w.Code != 200 {
			t.Fatalf("delete %s: %d %s", k, w.Code, w.Body.String())
		}
	}
	if got := e.blocks(adminID).keys(); got != "" {
		t.Fatalf("reseeded: %s", got)
	}
	// The phone book can be added back, at /resources/contacts.
	w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks", pb), managerID)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"key":"contacts"`) {
		t.Fatalf("re-add phone book: %d %s", w.Code, w.Body.String())
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/contacts", nil), crewID); w.Code != 200 {
		t.Fatalf("contacts after re-add: %d", w.Code)
	}
}
