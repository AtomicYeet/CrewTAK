package garbage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cModel "donetick.com/core/internal/circle/model"
	"donetick.com/core/internal/crewtak/shiftinfo"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type memStore map[string][]byte

func (m memStore) Save(_ context.Context, p string, r io.Reader) error {
	b, err := io.ReadAll(r)
	m[p] = b
	return err
}
func (m memStore) Get(_ context.Context, p string) (io.ReadCloser, error) {
	b, ok := m[p]
	if !ok {
		return nil, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (m memStore) Delete(_ context.Context, paths []string) error {
	for _, p := range paths {
		delete(m, p)
	}
	return nil
}

type userRow struct {
	ID          int
	DisplayName string
	Username    string
}

func (userRow) TableName() string { return "users" }

type env struct {
	t     *testing.T
	r     *gin.Engine
	store memStore
	h     *Handler
	now   time.Time
	user  int // 1 admin, 2 crew
}

func newEnv(t *testing.T) *env {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "g.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&Arrival{}, &Settings{}, &cModel.UserCircle{}, &userRow{}); err != nil {
		t.Fatal(err)
	}
	db.Create(&[]userRow{{1, "Todd", "todd"}, {2, "", "steven"}})
	db.Create(&[]cModel.UserCircle{{UserID: 1, CircleID: 1, Role: cModel.UserRoleAdmin}, {UserID: 2, CircleID: 1, Role: cModel.UserRoleMember}})
	e := &env{t: t, store: memStore{}, user: 2, r: gin.New()}
	// 10:00 on Day 1.
	start := shiftinfo.TourStartAt(time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC))
	e.now = start.Add(3 * time.Hour).UTC()
	e.h = &Handler{db: db, store: e.store, secret: []byte("s"), now: func() time.Time { return e.now }}
	register(e.r, e.h, func(c *gin.Context) {
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: e.user, CircleID: 1, UserType: uModel.UserTypeChild}})
	})
	return e
}

type body struct {
	Res             []arrivalView
	DoneAfterHours  int
	CanEditSettings bool
	IDs             []int `json:"ids"`
	Error           string
}

func (e *env) send(req *http.Request) (int, body) {
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	var b body
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	return w.Code, b
}

func (e *env) do(method, path string, v interface{}) (int, body) {
	raw, _ := json.Marshal(v)
	return e.send(httptest.NewRequest(method, "/api/v1/crewtak/"+path, bytes.NewReader(raw)))
}

func (e *env) upload(id int, name, data string) (int, body) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write([]byte(data))
	mw.Close()
	req := httptest.NewRequest("POST", fmt.Sprintf("/api/v1/crewtak/garbage/%d/file", id), &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return e.send(req)
}

func (e *env) add(at time.Time, origin string) int {
	e.t.Helper()
	code, b := e.do("POST", "garbage", gin.H{"events": []gin.H{{"arrivalAt": at, "origin": origin}}})
	if code != 200 || len(b.IDs) != 1 {
		e.t.Fatalf("add %s: %d %+v", origin, code, b)
	}
	return b.IDs[0]
}

func TestArrivalLifecycle(t *testing.T) {
	e := newEnv(t)
	gdl := e.add(e.now.Add(2*time.Hour), "GDL")
	muc := e.add(e.now.Add(time.Hour), "Munich, Germany")

	code, b := e.do("POST", "garbage", gin.H{"events": []gin.H{{"arrivalAt": e.now, "origin": "OK"}, {"arrivalAt": e.now}}})
	if code != 400 || !strings.HasPrefix(b.Error, "Row 2") {
		t.Fatalf("bad row: %d %q", code, b.Error)
	}
	_, b = e.do("GET", "garbage", nil)
	if len(b.Res) != 2 || b.Res[0].ID != muc || b.DoneAfterHours != 4 || b.CanEditSettings {
		t.Fatalf("list: %+v", b)
	}
	if want := e.now.Add(5 * time.Hour); !b.Res[0].DoneAt.Equal(want) || b.Res[0].Tapped {
		t.Fatalf("crosses out at %v want %v", b.Res[0].DoneAt, want)
	}

	// Done and back again.
	_, b = e.do("POST", fmt.Sprintf("garbage/%d/done", muc), gin.H{"done": true})
	if !b.Res[0].Tapped || b.Res[0].DoneByName != "steven" || !b.Res[0].DoneAt.Equal(e.now) {
		t.Fatalf("done: %+v", b.Res[0])
	}
	_, b = e.do("POST", fmt.Sprintf("garbage/%d/done", muc), gin.H{"done": false})
	if b.Res[0].Tapped {
		t.Fatal("undo didn't work")
	}

	// Edit, delete.
	_, b = e.do("PUT", fmt.Sprintf("garbage/%d", gdl), gin.H{"arrivalAt": e.now.Add(3 * time.Hour), "origin": "Bahamas", "note": "late"})
	if b.Res[1].Origin != "Bahamas" || b.Res[1].Note != "late" {
		t.Fatalf("edit: %+v", b.Res)
	}
	if _, b = e.do("DELETE", fmt.Sprintf("garbage/%d", gdl), nil); len(b.Res) != 1 {
		t.Fatalf("delete: %+v", b.Res)
	}
	if code, _ = e.do("DELETE", fmt.Sprintf("garbage/%d", gdl), nil); code != 404 {
		t.Fatalf("second delete: %d", code)
	}
}

func TestFile(t *testing.T) {
	e := newEnv(t)
	id := e.add(e.now, "GDL")
	if code, b := e.upload(id, "email.eml", "Subject: x"); code != 400 || !strings.Contains(b.Error, "PDF") {
		t.Fatalf("eml: %d %q", code, b.Error)
	}
	if code, b := e.upload(id, "email.pdf", "%PDF-1.7 one"); code != 200 || b.Res[0].File == nil || b.Res[0].File.Name != "email.pdf" {
		t.Fatalf("upload: %d %+v", code, b)
	}
	_, b := e.upload(id, "email2.pdf", "%PDF-1.7 two")
	if len(e.store) != 1 {
		t.Fatalf("replacing left %d files", len(e.store))
	}
	open := func(link string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1"+link, nil))
		return w
	}
	link := b.Res[0].File.URL
	if w := open(link); w.Code != 200 || w.Body.String() != "%PDF-1.7 two" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("open: %d %q", w.Code, w.Body.String())
	}
	if w := open(strings.Replace(link, "sig=", "sig=0", 1)); w.Code != 403 {
		t.Fatalf("tampered link: %d", w.Code)
	}
	if _, b = e.do("DELETE", fmt.Sprintf("garbage/%d/file", id), nil); b.Res[0].File != nil || len(e.store) != 0 {
		t.Fatalf("remove file: %+v, %d left", b.Res[0].File, len(e.store))
	}
}

func TestShiftChange(t *testing.T) {
	e := newEnv(t)
	start := shiftinfo.TourStartAt(e.now)
	next := start.AddDate(0, 0, 2)
	done := e.add(start.Add(4*time.Hour), "Done")
	carry := e.add(next.Add(-time.Hour), "Carry")
	e.add(next.Add(5*time.Hour), "Next")
	e.upload(carry, "a.pdf", "%PDF-1.7")

	e.now = next.Add(10 * time.Minute).UTC()
	_, b := e.do("GET", "garbage", nil)
	if len(b.Res) != 2 || b.Res[0].Origin != "Carry" || !b.Res[0].Locked || b.Res[1].Locked {
		t.Fatalf("after change: %+v", b.Res)
	}
	for _, r := range [][2]string{{"DELETE", ""}, {"PUT", ""}, {"DELETE", "/file"}} {
		if code, _ := e.do(r[0], fmt.Sprintf("garbage/%d%s", carry, r[1]), gin.H{"arrivalAt": e.now, "origin": "x"}); code != 409 {
			t.Errorf("%s%s on a recorded arrival: %d", r[0], r[1], code)
		}
	}
	if code, _ := e.upload(carry, "b.pdf", "%PDF-1.7"); code != 409 {
		t.Errorf("swap file on a recorded arrival: %d", code)
	}
	if code, b := e.do("POST", fmt.Sprintf("garbage/%d/done", carry), gin.H{"done": true}); code != 200 || !b.Res[0].Tapped {
		t.Errorf("done after the change: %d %+v", code, b)
	}
	// Off the list, but still there for the history's file link.
	files, err := e.h.Files(e.h.db, 1, []int{done, carry})
	if err != nil || len(files) != 1 || files[carry] == nil {
		t.Errorf("files: %v %v", files, err)
	}
}

func TestSettingsAdminsOnly(t *testing.T) {
	e := newEnv(t)
	if code, _ := e.do("PUT", "garbage-settings", gin.H{"doneAfterHours": 6}); code != 403 {
		t.Fatalf("crew: %d", code)
	}
	e.user = 1
	if code, _ := e.do("PUT", "garbage-settings", gin.H{"doneAfterHours": 49}); code != 400 {
		t.Fatalf("49 h: %d", code)
	}
	for _, h := range []int{6, 2} {
		if code, b := e.do("PUT", "garbage-settings", gin.H{"doneAfterHours": h}); code != 200 || b.DoneAfterHours != h || !b.CanEditSettings {
			t.Fatalf("admin: %d %+v", code, b)
		}
	}
}
