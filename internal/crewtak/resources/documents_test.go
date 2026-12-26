package resources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cModel "donetick.com/core/internal/circle/model"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// memStore is an in-memory FileStore.
type memStore struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (m *memStore) Save(_ context.Context, path string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[path] = b
	return nil
}

func (m *memStore) Get(_ context.Context, path string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[path]
	if !ok {
		return nil, errors.New("not found")
	}
	// Seekable like the local disk store, so serveFile takes the same path.
	return seekCloser{bytes.NewReader(b)}, nil
}

type seekCloser struct{ *bytes.Reader }

func (seekCloser) Close() error { return nil }

func (m *memStore) Delete(_ context.Context, paths []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range paths {
		delete(m.files, p)
	}
	return nil
}

type testUserRow struct {
	ID          int
	DisplayName string
	Username    string
	UnionMember bool
}

func (testUserRow) TableName() string { return "users" }

type docTestEnv struct {
	t     *testing.T
	db    *gorm.DB
	store *memStore
	r     *gin.Engine
}

const (
	managerID = 2
	crewID    = 3
)

func newDocTestEnv(t *testing.T) *docTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "docs.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.AutoMigrate(&Document{}, &DocumentVersion{}, &ResourceBlock{}, &ResourceModule{}, &Contact{}, &Secret{}, &SecretView{}, &cModel.UserCircle{}, &testUserRow{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, u := range []testUserRow{{ID: managerID, DisplayName: "Todd", Username: "todd", UnionMember: true}, {ID: crewID, Username: "steven", UnionMember: true}} {
		if err := db.Create(&u).Error; err != nil {
			t.Fatalf("user: %v", err)
		}
	}
	for _, uc := range []cModel.UserCircle{
		{UserID: managerID, CircleID: 1, Role: cModel.UserRoleManager},
		{UserID: crewID, CircleID: 1, Role: cModel.UserRoleMember},
	} {
		if err := db.Create(&uc).Error; err != nil {
			t.Fatalf("circle user: %v", err)
		}
	}
	store := &memStore{files: map[string][]byte{}}
	h := &DocumentsHandler{db: db, store: store, secret: []byte("secret"), now: time.Now}

	r := gin.New()
	authed := r.Group("api/v1/crewtak/documents")
	authed.Use(func(c *gin.Context) {
		id, _ := strconv.Atoi(c.GetHeader("X-Test-User"))
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: id, CircleID: 1, UserType: uModel.UserTypeChild}})
		c.Next()
	})
	authed.GET("", h.listDocuments)
	authed.POST("", h.createDocument)
	authed.PUT("/:id", h.updateDocument)
	authed.POST("/:id/versions", h.replaceFile)
	authed.DELETE("/:id", h.deleteDocument)
	authed.DELETE("/:id/versions/:versionId", h.deleteVersion)
	r.GET("api/v1/crewtak/document-files/:versionId", h.serveFile)
	return &docTestEnv{t: t, db: db, store: store, r: r}
}

func (e *docTestEnv) do(req *http.Request, user int) (*httptest.ResponseRecorder, map[string]json.RawMessage) {
	e.t.Helper()
	if user != 0 {
		req.Header.Set("X-Test-User", strconv.Itoa(user))
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	body := map[string]json.RawMessage{}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w, body
}

func uploadRequest(t *testing.T, url string, fields map[string]string, fileName string, data []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if fileName != "" {
		fw, err := mw.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(data)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, url, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

type listBody struct {
	Res       []documentView `json:"res"`
	CanManage bool           `json:"canManage"`
}

func (e *docTestEnv) list(category string, user int) listBody {
	e.t.Helper()
	w, _ := e.do(httptest.NewRequest(http.MethodGet, "/api/v1/crewtak/documents?category="+category, nil), user)
	if w.Code != 200 {
		e.t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	var out listBody
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *docTestEnv) fetch(link string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1"+link, nil))
	return w
}

func TestDocumentsUploadReplaceAndOpen(t *testing.T) {
	e := newDocTestEnv(t)
	v1 := append([]byte("%PDF-1.7\n"), []byte("first contract")...)

	// Crew members can't upload.
	w, _ := e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "union"}, "CBA.pdf", v1), crewID)
	if w.Code != 403 {
		t.Fatalf("crew upload: want 403 got %d", w.Code)
	}

	// A manager uploads; the title comes from the file name.
	w, _ = e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "union"}, "Local_1234 CBA.pdf", v1), managerID)
	if w.Code != 200 {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}

	// Everyone sees it; only the manager may change it.
	crewList := e.list("union", crewID)
	if crewList.CanManage {
		t.Fatal("crew member should not be able to manage")
	}
	if len(crewList.Res) != 1 || crewList.Res[0].Title != "Local 1234 CBA" {
		t.Fatalf("crew list: %+v", crewList.Res)
	}
	doc := crewList.Res[0]
	if doc.Current == nil || doc.Current.Version != 1 || doc.Current.Kind != "PDF" || doc.Current.UploadedByName != "Todd" {
		t.Fatalf("current version: %+v", doc.Current)
	}
	if !e.list("union", managerID).CanManage {
		t.Fatal("manager should be able to manage")
	}
	if n := len(e.list("policies", crewID).Res); n != 0 {
		t.Fatalf("policies should be empty, got %d", n)
	}

	// The signed link opens the file inline; the download link downloads it.
	got := e.fetch(doc.Current.URL)
	if got.Code != 200 || got.Body.String() != string(v1) {
		t.Fatalf("open: %d %q", got.Code, got.Body.String())
	}
	if ct := got.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("content type %q", ct)
	}
	if cd := got.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Fatalf("disposition %q", cd)
	}
	if cd := e.fetch(doc.Current.DownloadURL).Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
		t.Fatalf("download disposition %q", cd)
	}
	// Tampered links are refused.
	if code := e.fetch(strings.Replace(doc.Current.URL, "sig=", "sig=0", 1)).Code; code != 403 {
		t.Fatalf("tampered link: want 403 got %d", code)
	}

	// Replace: version 2 becomes current, version 1 stays in history.
	idPath := "/api/v1/crewtak/documents/" + strconv.Itoa(doc.ID)
	v2 := append([]byte("%PDF-1.7\n"), []byte("new contract")...)
	w, _ = e.do(uploadRequest(t, idPath+"/versions", nil, "CBA 2026.pdf", v2), crewID)
	if w.Code != 403 {
		t.Fatalf("crew replace: want 403 got %d", w.Code)
	}
	w, _ = e.do(uploadRequest(t, idPath+"/versions", nil, "CBA 2026.pdf", v2), managerID)
	if w.Code != 200 {
		t.Fatalf("replace: %d %s", w.Code, w.Body.String())
	}
	doc = e.list("union", crewID).Res[0]
	if len(doc.Versions) != 2 || doc.Current.Version != 2 || doc.Current.FileName != "CBA 2026.pdf" {
		t.Fatalf("after replace: %+v", doc.Versions)
	}
	if body := e.fetch(doc.Versions[1].URL).Body.String(); body != string(v1) {
		t.Fatalf("old version should still open, got %q", body)
	}

	// Rename.
	req := httptest.NewRequest(http.MethodPut, idPath, strings.NewReader(`{"title":"  Union  Contract ","notes":"2026-2029"}`))
	req.Header.Set("Content-Type", "application/json")
	if w, _ := e.do(req, managerID); w.Code != 200 {
		t.Fatalf("rename: %d %s", w.Code, w.Body.String())
	}
	doc = e.list("union", crewID).Res[0]
	if doc.Title != "Union Contract" || doc.Notes != "2026-2029" {
		t.Fatalf("rename result: %q %q", doc.Title, doc.Notes)
	}

	// Remove the old version; the last one can't be removed on its own.
	oldID := doc.Versions[1].ID
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, idPath+"/versions/"+strconv.Itoa(oldID), nil), managerID); w.Code != 200 {
		t.Fatalf("delete version: %d %s", w.Code, w.Body.String())
	}
	if n := len(e.store.files); n != 1 {
		t.Fatalf("one file should remain in storage, have %d", n)
	}
	curID := e.list("union", crewID).Res[0].Current.ID
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, idPath+"/versions/"+strconv.Itoa(curID), nil), managerID); w.Code != 400 {
		t.Fatalf("deleting the only version: want 400 got %d", w.Code)
	}

	// Delete the document: rows and files go.
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, idPath, nil), crewID); w.Code != 403 {
		t.Fatalf("crew delete: want 403 got %d", w.Code)
	}
	if w, _ := e.do(httptest.NewRequest(http.MethodDelete, idPath, nil), managerID); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if n := len(e.list("union", crewID).Res); n != 0 {
		t.Fatalf("document should be gone, still %d", n)
	}
	if n := len(e.store.files); n != 0 {
		t.Fatalf("files should be gone, still %d", n)
	}
	var versions int64
	e.db.Model(&DocumentVersion{}).Count(&versions)
	if versions != 0 {
		t.Fatalf("version rows should be gone, still %d", versions)
	}
}

func TestDocumentUploadRefusesBadFiles(t *testing.T) {
	e := newDocTestEnv(t)
	cases := []struct {
		name string
		data []byte
	}{
		{"page.html", []byte("<html>")},
		{"fake.pdf", []byte("<html><script>alert(1)</script>")},
		{"empty.pdf", nil},
	}
	for _, tc := range cases {
		w, _ := e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "policies", "title": "x"}, tc.name, tc.data), managerID)
		if w.Code != 400 {
			t.Fatalf("%s: want 400 got %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	w, _ := e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "bogus", "title": "x"}, "a.pdf", []byte("%PDF-1.4")), managerID)
	if w.Code != 400 {
		t.Fatalf("bad category: want 400 got %d", w.Code)
	}
	w, _ = e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "policies", "title": "x"}, "", nil), managerID)
	if w.Code != 400 {
		t.Fatalf("no file: want 400 got %d", w.Code)
	}
	if n := len(e.store.files); n != 0 {
		t.Fatalf("nothing should be stored, have %d", n)
	}
}

func TestDocumentsSortedNaturallyAndScopedToCrew(t *testing.T) {
	e := newDocTestEnv(t)
	pdf := []byte("%PDF-1.4 x")
	for _, title := range []string{"SOG A22", "SOG A3", "Bloodborne pathogens"} {
		w, _ := e.do(uploadRequest(t, "/api/v1/crewtak/documents", map[string]string{"category": "policies", "title": title}, "f.pdf", pdf), managerID)
		if w.Code != 200 {
			t.Fatalf("upload %s: %d %s", title, w.Code, w.Body.String())
		}
	}
	// Another crew's document never shows.
	e.db.Create(&Document{CircleID: 2, Category: CategoryPolicies, Title: "Other crew"})
	got := []string{}
	for _, d := range e.list("policies", crewID).Res {
		got = append(got, d.Title)
	}
	if strings.Join(got, "|") != "Bloodborne pathogens|SOG A3|SOG A22" {
		t.Fatalf("order: %v", got)
	}
}
