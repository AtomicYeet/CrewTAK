package resources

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
)

const adminID = 4

// newBlockTestEnv adds an admin plus the Module Settings and Contacts routes
// to the documents test setup (manager = Todd, crew = steven).
func newBlockTestEnv(t *testing.T) *docTestEnv {
	t.Helper()
	e := newDocTestEnv(t)
	if err := e.db.Create(&testUserRow{ID: adminID, Username: "alex"}).Error; err != nil {
		t.Fatalf("user: %v", err)
	}
	if err := e.db.Create(&cModel.UserCircle{UserID: adminID, CircleID: 1, Role: cModel.UserRoleAdmin}).Error; err != nil {
		t.Fatalf("circle user: %v", err)
	}
	setUser := func(c *gin.Context) {
		id, _ := strconv.Atoi(c.GetHeader("X-Test-User"))
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: id, CircleID: 1, UserType: uModel.UserTypeChild}})
		c.Next()
	}
	bh := NewBlocksHandler(e.db)
	g := e.r.Group("api/v1/crewtak/resource-blocks")
	g.Use(setUser)
	g.GET("", bh.listBlocks)
	g.POST("", bh.createBlock)
	g.POST("/order", bh.reorderBlocks)
	g.PUT("/:key", bh.updateBlock)
	g.DELETE("/:key", bh.deleteBlock)
	ch := NewHandler(e.db)
	cg := e.r.Group("api/v1/crewtak/contacts")
	cg.Use(setUser)
	cg.GET("", ch.listContacts)
	cg.POST("", ch.createContact)
	cg.PUT("/:id", ch.updateContact)
	cg.DELETE("/:id", ch.deleteContact)
	sh := &SecretsHandler{db: e.db, key: []byte("secret"), now: time.Now}
	sg := e.r.Group("api/v1/crewtak/secrets")
	sg.Use(setUser)
	sg.GET("", sh.listSecrets)
	sg.POST("", sh.createSecret)
	sg.GET("/views", sh.listViews)
	sg.PUT("/:id", sh.updateSecret)
	sg.DELETE("/:id", sh.deleteSecret)
	sg.POST("/:id/reveal", sh.revealSecret)
	return e
}

func jsonRequest(method, url string, body interface{}) *http.Request {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, url, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	return r
}

type blocksBody struct {
	Res []struct {
		Key       string   `json:"key"`
		Title     string   `json:"title"`
		Hidden    bool     `json:"hidden"`
		CanView   bool     `json:"canView"`
		CanManage bool     `json:"canManage"`
		FileTypes []string `json:"fileTypes"`
		Count     *int64   `json:"count"`
	} `json:"res"`
	CanEditSettings bool `json:"canEditSettings"`
}

func (e *docTestEnv) blocks(user int) blocksBody {
	e.t.Helper()
	w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/resource-blocks", nil), user)
	if w.Code != 200 {
		e.t.Fatalf("blocks: %d %s", w.Code, w.Body.String())
	}
	var out blocksBody
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (b blocksBody) keys() string {
	ks := []string{}
	for _, r := range b.Res {
		ks = append(ks, r.Key)
	}
	return strings.Join(ks, ",")
}

func settings(view, manage string, types ...string) map[string]interface{} {
	return map[string]interface{}{"viewAccess": view, "manageAccess": manage, "fileTypes": types}
}

func withTitle(m map[string]interface{}, title, icon string, hidden bool) map[string]interface{} {
	m["title"] = title
	m["icon"] = icon
	m["hidden"] = hidden
	return m
}

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), []byte("chart")...)

func TestBlocksStartWithCrashCharts(t *testing.T) {
	e := newBlockTestEnv(t)
	crew := e.blocks(crewID)
	if crew.keys() != "contacts,policies,union,crash-charts" || crew.CanEditSettings {
		t.Fatalf("crew blocks: %s edit=%v", crew.keys(), crew.CanEditSettings)
	}
	crash := crew.Res[3]
	if crash.Title != "Crash Charts" || strings.Join(crash.FileTypes, ",") != "pdf,image" || crash.CanManage || crash.Count == nil || *crash.Count != 0 {
		t.Fatalf("crash charts: %+v", crash)
	}
	if !crew.Res[0].CanManage {
		t.Fatal("crew should still manage contacts by default")
	}
	if mgr := e.blocks(managerID); !mgr.CanEditSettings || !mgr.Res[3].CanManage {
		t.Fatalf("manager: %+v", mgr)
	}
	// Seeded once only.
	e.blocks(adminID)
	var n int64
	e.db.Model(&ResourceBlock{}).Count(&n)
	if n != 4 {
		t.Fatalf("want 4 blocks, have %d", n)
	}

	// Crash Charts takes PDFs and pictures only.
	w, _ := e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "crash-charts"}, "B737.docx", []byte("PK\x03\x04x")), managerID)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Only PDF and image") {
		t.Fatalf("docx: %d %s", w.Code, w.Body.String())
	}
	w, _ = e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "crash-charts"}, "A320_Neo.png", pngBytes), managerID)
	if w.Code != 200 {
		t.Fatalf("png: %d %s", w.Code, w.Body.String())
	}
	w, _ = e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "crash-charts"}, "CRJ.pdf", []byte("%PDF-1.4 x")), crewID)
	if w.Code != 403 {
		t.Fatalf("crew upload: want 403 got %d", w.Code)
	}
	list := e.list("crash-charts", crewID)
	if len(list.Res) != 1 || list.Res[0].Title != "A320 Neo" || list.CanManage {
		t.Fatalf("crew list: %+v", list)
	}
}

func TestModuleSettingsOnlyForManagersAndAdmins(t *testing.T) {
	e := newBlockTestEnv(t)
	body := withTitle(settings("everyone", "managers", "pdf"), "Pre-Plans", "map", false)
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks", body), crewID); w.Code != 403 {
		t.Fatalf("crew create: want 403 got %d", w.Code)
	}
	if w, _ := e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/resource-blocks/policies", body), crewID); w.Code != 403 {
		t.Fatalf("crew update: want 403 got %d", w.Code)
	}
	bad := withTitle(settings("admins", "everyone", "pdf"), "Oops", "map", false)
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks", bad), managerID); w.Code != 400 {
		t.Fatalf("manage wider than view: want 400 got %d", w.Code)
	}
}

func TestPerBlockAccess(t *testing.T) {
	e := newBlockTestEnv(t)
	// A managers-only block.
	body := withTitle(settings("managers", "managers", "pdf"), " Pre-Plans ", "map", false)
	w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks", body), managerID)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"key":"pre-plans"`) {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if got := e.blocks(crewID).keys(); got != "contacts,policies,union,crash-charts" {
		t.Fatalf("crew should not see pre-plans: %s", got)
	}
	if got := e.blocks(managerID).keys(); got != "contacts,policies,union,crash-charts,pre-plans" {
		t.Fatalf("manager blocks: %s", got)
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/documents?category=pre-plans", nil), crewID); w.Code != 403 {
		t.Fatalf("crew list pre-plans: want 403 got %d", w.Code)
	}

	// Let the whole crew manage Policies.
	pol := withTitle(settings("everyone", "everyone", "pdf", "word"), "Policies", "gavel", false)
	if w, _ := e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/resource-blocks/policies", pol), adminID); w.Code != 200 {
		t.Fatalf("update policies: %d %s", w.Code, w.Body.String())
	}
	w, _ = e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "policies"}, "SOG A1.pdf", []byte("%PDF-1.4 x")), crewID)
	if w.Code != 200 {
		t.Fatalf("crew upload to policies: %d %s", w.Code, w.Body.String())
	}
	w, _ = e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "policies"}, "photo.png", pngBytes), crewID)
	if w.Code != 400 {
		t.Fatalf("png now refused in policies: want 400 got %d", w.Code)
	}

	// Hide Union Docs: gone for crew, still there for managers.
	uni := withTitle(settings("everyone", "managers", "pdf"), "Union Docs", "handshake", true)
	if w, _ := e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/resource-blocks/union", uni), managerID); w.Code != 200 {
		t.Fatalf("hide union: %d", w.Code)
	}
	if got := e.blocks(crewID).keys(); got != "contacts,policies,crash-charts" {
		t.Fatalf("crew after hide: %s", got)
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/documents?category=union", nil), crewID); w.Code != 403 {
		t.Fatalf("crew open hidden: want 403 got %d", w.Code)
	}
	mgr := e.blocks(managerID)
	if mgr.Res[2].Key != "union" || !mgr.Res[2].Hidden || !mgr.Res[2].CanView {
		t.Fatalf("manager sees hidden union: %+v", mgr.Res[2])
	}

	// Contacts: managers only to change, then admins only to see.
	con := withTitle(settings("everyone", "managers"), "Contacts", "contacts", false)
	if w, _ := e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/resource-blocks/contacts", con), managerID); w.Code != 200 {
		t.Fatalf("update contacts: %d %s", w.Code, w.Body.String())
	}
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/contacts", map[string]string{"name": "Ops", "phone": "9205550142"}), crewID); w.Code != 403 {
		t.Fatalf("crew add contact: want 403 got %d", w.Code)
	}
	w, _ = e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/contacts", nil), crewID)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"canManage":false`) {
		t.Fatalf("crew list contacts: %d %s", w.Code, w.Body.String())
	}
	con = withTitle(settings("admins", "admins"), "Contacts", "contacts", false)
	e.do(jsonRequest(http.MethodPut, "/api/v1/crewtak/resource-blocks/contacts", con), managerID)
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/contacts", nil), managerID); w.Code != 403 {
		t.Fatalf("manager list admin-only contacts: want 403 got %d", w.Code)
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/contacts", nil), adminID); w.Code != 200 {
		t.Fatalf("admin list contacts: %d", w.Code)
	}
}

func TestReorderAndDeleteBlocks(t *testing.T) {
	e := newBlockTestEnv(t)
	order := map[string][]string{"keys": {"crash-charts", "contacts", "union", "policies"}}
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks/order", order), managerID); w.Code != 200 {
		t.Fatalf("reorder: %d %s", w.Code, w.Body.String())
	}
	if got := e.blocks(crewID).keys(); got != "crash-charts,contacts,union,policies" {
		t.Fatalf("order: %s", got)
	}
	short := map[string][]string{"keys": {"contacts", "union"}}
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/resource-blocks/order", short), managerID); w.Code != 400 {
		t.Fatalf("partial order: want 400 got %d", w.Code)
	}

	// Starting blocks delete like any other once empty ...
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/resource-blocks/policies", nil), adminID); w.Code != 200 {
		t.Fatalf("delete empty policies: %d %s", w.Code, w.Body.String())
	}
	// ... but not while the phone book has contacts in it.
	if w, _ := e.do(jsonRequest(http.MethodPost, "/api/v1/crewtak/contacts", map[string]string{"name": "Ops", "phone": "9205550142"}), crewID); w.Code != 200 {
		t.Fatalf("add contact: %d %s", w.Code, w.Body.String())
	}
	w0, _ := e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/resource-blocks/contacts", nil), adminID)
	if w0.Code != 400 || !strings.Contains(w0.Body.String(), "1 contact first") {
		t.Fatalf("delete contacts with one: %d %s", w0.Code, w0.Body.String())
	}
	// A block with documents has to be emptied first.
	w, _ := e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "crash-charts"}, "B737.pdf", []byte("%PDF-1.4 x")), managerID)
	var up struct {
		Res struct {
			ID int `json:"id"`
		} `json:"res"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &up)
	w, _ = e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/resource-blocks/crash-charts", nil), managerID)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "1 document first") {
		t.Fatalf("delete with docs: %d %s", w.Code, w.Body.String())
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/documents/"+strconv.Itoa(up.Res.ID), nil), managerID); w.Code != 200 {
		t.Fatalf("delete doc: %d", w.Code)
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, "/api/v1/crewtak/resource-blocks/crash-charts", nil), managerID); w.Code != 200 {
		t.Fatalf("delete empty block: %d %s", w.Code, w.Body.String())
	}
	if got := e.blocks(adminID).keys(); got != "contacts,union" {
		t.Fatalf("after delete: %s", got)
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/documents?category=crash-charts", nil), adminID); w.Code != 400 {
		t.Fatalf("deleted block docs: want 400 got %d", w.Code)
	}
}
