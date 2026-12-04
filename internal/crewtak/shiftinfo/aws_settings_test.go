package shiftinfo

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	cModel "donetick.com/core/internal/circle/model"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	awsOwnerID   = 1 // the original account (APSadmin)
	awsAdminID   = 2
	awsManagerID = 3
	awsCrewID    = 4
)

type awsTestEnv struct {
	db *gorm.DB
	r  *gin.Engine
}

func newAWSTestEnv(t *testing.T) *awsTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	if err := db.AutoMigrate(&AWSEvent{}, &AWSDoor{}, &AWSSettings{}, &cModel.UserCircle{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, uc := range []cModel.UserCircle{
		{UserID: awsAdminID, CircleID: 1, Role: cModel.UserRoleAdmin},
		{UserID: awsManagerID, CircleID: 1, Role: cModel.UserRoleManager},
		{UserID: awsCrewID, CircleID: 1, Role: cModel.UserRoleMember},
	} {
		if err := db.Create(&uc).Error; err != nil {
			t.Fatalf("circle user: %v", err)
		}
	}
	h := NewHandler(db)
	setUser := func(c *gin.Context) {
		id, _ := strconv.Atoi(c.GetHeader("X-Test-User"))
		kind := uModel.UserTypeChild
		if id == awsOwnerID {
			kind = uModel.UserTypeParent
		}
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: id, CircleID: 1, UserType: kind}})
		c.Next()
	}
	r := gin.New()
	g := r.Group("api/v1/crewtak/aws")
	g.Use(setUser)
	g.GET("", h.listAWS)
	g.POST("", h.createAWS)
	sg := r.Group("api/v1/crewtak/aws-settings")
	sg.Use(setUser)
	sg.GET("", h.getAWSSettings)
	sg.PUT("", h.putAWSWindow)
	sg.POST("/doors", h.addAWSDoor)
	sg.POST("/doors/order", h.reorderAWSDoors)
	sg.PUT("/doors/:key", h.renameAWSDoor)
	sg.DELETE("/doors/:key", h.removeAWSDoor)
	return &awsTestEnv{db: db, r: r}
}

type awsSettingsBody struct {
	Doors []struct {
		Key     string `json:"key"`
		Label   string `json:"label"`
		Removed bool   `json:"removed"`
	} `json:"doors"`
	EarliestStart   string `json:"earliestStart"`
	LatestEnd       string `json:"latestEnd"`
	CanEditSettings bool   `json:"canEditSettings"`
	Error           string `json:"error"`
}

func (e *awsTestEnv) do(t *testing.T, user int, method, url string, body interface{}) (int, []byte) {
	t.Helper()
	var r *http.Request
	if body == nil {
		r = httptest.NewRequest(method, url, nil)
	} else {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, url, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("X-Test-User", strconv.Itoa(user))
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

func (e *awsTestEnv) settings(t *testing.T, user int, method, url string, body interface{}) (int, awsSettingsBody) {
	t.Helper()
	code, raw := e.do(t, user, method, url, body)
	var out awsSettingsBody
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s %s: bad json %s", method, url, raw)
	}
	return code, out
}

// activeLabels lists the doors still on the list, in order.
func activeLabels(b awsSettingsBody) string {
	out := []string{}
	for _, d := range b.Doors {
		if !d.Removed {
			out = append(out, d.Label)
		}
	}
	return strings.Join(out, ",")
}

const settingsURL = "/api/v1/crewtak/aws-settings"

func TestAWSSettingsStartingDoorsAndGear(t *testing.T) {
	e := newAWSTestEnv(t)
	code, body := e.settings(t, awsCrewID, "GET", settingsURL, nil)
	if code != 200 {
		t.Fatalf("crew get: %d %s", code, body.Error)
	}
	if want := "BC East,BC West,TSA,FF Door,United,Delta,American,Allegiant,Salt Room,Basement"; activeLabels(body) != want {
		t.Fatalf("starting doors: %s", activeLabels(body))
	}
	if body.EarliestStart != "" || body.LatestEnd != "" {
		t.Fatalf("window should start blank: %q %q", body.EarliestStart, body.LatestEnd)
	}
	if body.CanEditSettings {
		t.Fatal("crew should not get the gear")
	}
	for user, want := range map[int]bool{awsOwnerID: true, awsAdminID: true, awsManagerID: false, awsCrewID: false} {
		_, b := e.settings(t, user, "GET", settingsURL, nil)
		if b.CanEditSettings != want {
			t.Errorf("user %d canEditSettings = %v, want %v", user, b.CanEditSettings, want)
		}
	}
	// Loading again doesn't seed twice.
	var n int64
	e.db.Model(&AWSDoor{}).Where("circle_id = ?", 1).Count(&n)
	if n != int64(len(StartingAWSDoors)) {
		t.Fatalf("door rows: %d", n)
	}
}

func TestAWSSettingsOnlyAdmins(t *testing.T) {
	e := newAWSTestEnv(t)
	for _, user := range []int{awsManagerID, awsCrewID} {
		calls := []struct {
			method, url string
			body        interface{}
		}{
			{"PUT", settingsURL, awsWindowReq{EarliestStart: "0500"}},
			{"POST", settingsURL + "/doors", doorReq{Label: "Cargo"}},
			{"PUT", settingsURL + "/doors/tsa", doorReq{Label: "TSA Door"}},
			{"DELETE", settingsURL + "/doors/tsa", nil},
			{"POST", settingsURL + "/doors/order", doorOrderReq{Keys: []string{"tsa"}}},
		}
		for _, c := range calls {
			code, b := e.settings(t, user, c.method, c.url, c.body)
			if code != 403 || b.Error != notAdminMsg {
				t.Errorf("user %d %s %s: %d %q", user, c.method, c.url, code, b.Error)
			}
		}
	}
}

func TestAWSWindow(t *testing.T) {
	e := newAWSTestEnv(t)
	code, b := e.settings(t, awsAdminID, "PUT", settingsURL, awsWindowReq{EarliestStart: "5:00", LatestEnd: "23:30"})
	if code != 200 || b.EarliestStart != "0500" || b.LatestEnd != "2330" {
		t.Fatalf("set: %d %+v", code, b)
	}
	code, b = e.settings(t, awsAdminID, "PUT", settingsURL, awsWindowReq{EarliestStart: "2500", LatestEnd: "2330"})
	if code != 400 || !strings.Contains(b.Error, "Earliest") {
		t.Fatalf("bad earliest: %d %q", code, b.Error)
	}
	// Clearing one leaves no limit on that side.
	code, b = e.settings(t, awsOwnerID, "PUT", settingsURL, awsWindowReq{EarliestStart: "0500"})
	if code != 200 || b.EarliestStart != "0500" || b.LatestEnd != "" {
		t.Fatalf("clear latest: %d %+v", code, b)
	}
	// Crew see the window (the AWS page needs it for the warning).
	_, b = e.settings(t, awsCrewID, "GET", settingsURL, nil)
	if b.EarliestStart != "0500" {
		t.Fatalf("crew view: %+v", b)
	}
}

func TestAWSDoorsAddRenameRemoveReorder(t *testing.T) {
	e := newAWSTestEnv(t)
	code, b := e.settings(t, awsAdminID, "POST", settingsURL+"/doors", doorReq{Label: "  Cargo   Ramp "})
	if code != 200 || !strings.HasSuffix(activeLabels(b), ",Basement,Cargo Ramp") {
		t.Fatalf("add: %d %s %q", code, activeLabels(b), b.Error)
	}
	code, b = e.settings(t, awsAdminID, "POST", settingsURL+"/doors", doorReq{Label: "tsa"})
	if code != 400 || !strings.Contains(b.Error, "already") {
		t.Fatalf("duplicate: %d %q", code, b.Error)
	}
	code, b = e.settings(t, awsAdminID, "POST", settingsURL+"/doors", doorReq{Label: " "})
	if code != 400 {
		t.Fatalf("blank: %d", code)
	}

	// Rename keeps the key.
	code, b = e.settings(t, awsAdminID, "PUT", settingsURL+"/doors/ff_door", doorReq{Label: "FF Man Door"})
	if code != 200 || !strings.Contains(activeLabels(b), "FF Man Door") {
		t.Fatalf("rename: %d %q", code, b.Error)
	}
	code, b = e.settings(t, awsAdminID, "PUT", settingsURL+"/doors/ff_door", doorReq{Label: "Delta"})
	if code != 400 {
		t.Fatalf("rename onto another: %d", code)
	}

	// Remove: off the picker, still in the list (flagged) for old events.
	code, b = e.settings(t, awsAdminID, "DELETE", settingsURL+"/doors/salt_room", nil)
	if code != 200 || strings.Contains(activeLabels(b), "Salt Room") {
		t.Fatalf("remove: %d %s", code, activeLabels(b))
	}
	found := false
	for _, d := range b.Doors {
		if d.Key == "salt_room" && d.Removed && d.Label == "Salt Room" {
			found = true
		}
	}
	if !found {
		t.Fatal("removed door should still be returned with removed=true")
	}
	code, _ = e.settings(t, awsAdminID, "DELETE", settingsURL+"/doors/salt_room", nil)
	if code != 404 {
		t.Fatalf("remove again: %d", code)
	}

	// Adding the same name again brings the old door (and key) back.
	code, b = e.settings(t, awsAdminID, "POST", settingsURL+"/doors", doorReq{Label: "salt room"})
	if code != 200 || !strings.HasSuffix(activeLabels(b), ",Cargo Ramp,salt room") {
		t.Fatalf("re-add: %d %s", code, activeLabels(b))
	}
	var n int64
	e.db.Model(&AWSDoor{}).Where("circle_id = 1 AND door_key LIKE ?", "salt_room%").Count(&n)
	if n != 1 {
		t.Fatalf("salt room rows: %d", n)
	}

	// Reorder needs every door on the list exactly once.
	keys := []string{}
	for _, d := range b.Doors {
		if !d.Removed {
			keys = append([]string{d.Key}, keys...) // reversed
		}
	}
	code, b = e.settings(t, awsAdminID, "POST", settingsURL+"/doors/order", doorOrderReq{Keys: keys})
	if code != 200 || !strings.HasPrefix(activeLabels(b), "salt room,Cargo Ramp,Basement") {
		t.Fatalf("reorder: %d %s", code, activeLabels(b))
	}
	code, _ = e.settings(t, awsAdminID, "POST", settingsURL+"/doors/order", doorOrderReq{Keys: keys[1:]})
	if code != 400 {
		t.Fatalf("partial order: %d", code)
	}
}

func TestAWSKeepsOneDoor(t *testing.T) {
	e := newAWSTestEnv(t)
	for i, d := range StartingAWSDoors {
		code, b := e.settings(t, awsAdminID, "DELETE", settingsURL+"/doors/"+d.Key, nil)
		last := i == len(StartingAWSDoors)-1
		if last && (code != 400 || !strings.Contains(b.Error, "at least one")) {
			t.Fatalf("last door: %d %q", code, b.Error)
		}
		if !last && code != 200 {
			t.Fatalf("remove %s: %d", d.Key, code)
		}
	}
}

func TestAWSCreateUsesDoorListAndBatches(t *testing.T) {
	e := newAWSTestEnv(t)
	now := time.Now()
	iso := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	post := func(body interface{}) (int, string) {
		code, raw := e.do(t, awsCrewID, "POST", "/api/v1/crewtak/aws", body)
		return code, string(raw)
	}
	count := func() int64 {
		var n int64
		e.db.Model(&AWSEvent{}).Where("circle_id = 1").Count(&n)
		return n
	}

	// Single event, the old shape, still works.
	code, raw := post(map[string]string{"door": "tsa", "startAt": iso(time.Hour), "endAt": iso(2 * time.Hour)})
	if code != 200 || !strings.Contains(raw, `"door":"tsa"`) {
		t.Fatalf("single: %d %s", code, raw)
	}

	// A new door can be used; a removed one can't.
	e.settings(t, awsAdminID, "POST", settingsURL+"/doors", doorReq{Label: "Cargo Ramp"})
	e.settings(t, awsAdminID, "DELETE", settingsURL+"/doors/basement", nil)
	code, raw = post(map[string]string{"door": "cargo_ramp", "startAt": iso(time.Hour), "endAt": iso(2 * time.Hour)})
	if code != 200 {
		t.Fatalf("new door: %d %s", code, raw)
	}
	code, raw = post(map[string]string{"door": "basement", "startAt": iso(time.Hour), "endAt": iso(2 * time.Hour)})
	if code != 400 || !strings.Contains(raw, "Pick a door") {
		t.Fatalf("removed door: %d %s", code, raw)
	}

	// Batch: all saved together.
	before := count()
	code, raw = post(map[string]interface{}{"events": []map[string]string{
		{"door": "united", "startAt": iso(3 * time.Hour), "endAt": iso(4 * time.Hour)},
		{"door": "delta", "startAt": iso(5 * time.Hour), "endAt": iso(6 * time.Hour)},
	}})
	if code != 200 || count() != before+2 || !strings.Contains(raw, `"door":"delta"`) {
		t.Fatalf("batch: %d %s (rows %d)", code, raw, count())
	}

	// One bad row: nothing saved, and the error names the row.
	before = count()
	code, raw = post(map[string]interface{}{"events": []map[string]string{
		{"door": "united", "startAt": iso(3 * time.Hour), "endAt": iso(4 * time.Hour)},
		{"door": "", "startAt": iso(5 * time.Hour), "endAt": iso(6 * time.Hour)},
	}})
	if code != 400 || !strings.Contains(raw, "Row 2: Pick a door") || count() != before {
		t.Fatalf("bad batch: %d %s (rows %d, before %d)", code, raw, count(), before)
	}

	code, raw = post(map[string]interface{}{"events": []map[string]string{}})
	if code != 400 || !strings.Contains(raw, "at least one") {
		t.Fatalf("empty batch: %d %s", code, raw)
	}
	many := []map[string]string{}
	for i := 0; i < maxAWSBatch+1; i++ {
		many = append(many, map[string]string{"door": "tsa", "startAt": iso(time.Hour), "endAt": iso(2 * time.Hour)})
	}
	code, raw = post(map[string]interface{}{"events": many})
	if code != 400 || !strings.Contains(raw, "at most 20") {
		t.Fatalf("too many: %d %s", code, raw)
	}
}
