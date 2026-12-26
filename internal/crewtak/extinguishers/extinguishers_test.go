package extinguishers

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type userRow struct {
	ID          int
	DisplayName string
	Username    string
}

func (userRow) TableName() string { return "users" }

type body struct {
	Res []struct {
		Key   string
		Check *checkView
	}
	Month, CurrentMonth, EarliestMonth, Error string
}

func (b body) check(key string) *checkView {
	for _, a := range b.Res {
		if a.Key == key {
			return a.Check
		}
	}
	return nil
}

func TestCheckOffIssueUndoAndNewMonth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "e.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&Check{}, &userRow{}); err != nil {
		t.Fatal(err)
	}
	db.Create(&[]userRow{{1, "Todd", "todd"}, {2, "", "steven"}})
	now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
	user, circle := 2, 1
	r := gin.New()
	register(r, &Handler{db: db, now: func() time.Time { return now }}, func(c *gin.Context) {
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: user, CircleID: circle, UserType: uModel.UserTypeChild}})
	})
	do := func(method, path string, v interface{}) (int, body) {
		t.Helper()
		raw, _ := json.Marshal(v)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/crewtak/extinguishers"+path, bytes.NewReader(raw)))
		var b body
		_ = json.Unmarshal(w.Body.Bytes(), &b)
		return w.Code, b
	}
	dec := gin.H{"month": "2026-12", "done": true}

	code, b := do("PUT", "/sre", dec)
	if c := b.check("sre"); code != 200 || len(b.Res) != 18 || c == nil || c.By != "steven" || c.Source != "hand" || c.Issue {
		t.Fatalf("check: %d %+v", code, b)
	}
	// Someone else flags an issue: steven still did it. A plain Done after
	// that leaves the issue alone.
	user = 1
	_, _ = do("PUT", "/sre", gin.H{"month": "2026-12", "done": true, "issue": true, "note": "Gauge in red"})
	_, b = do("PUT", "/sre", dec)
	if c := b.check("sre"); c == nil || c.By != "steven" || !c.Issue || c.Note != "Gauge in red" {
		t.Fatalf("issue: %+v", c)
	}
	// Another crew sees none of it.
	circle = 2
	if _, b = do("GET", "", nil); b.check("sre") != nil {
		t.Error("crews share checks")
	}
	circle = 1
	_, _ = do("PUT", "/fuel", dec)
	if _, b = do("PUT", "/fuel", gin.H{"month": "2026-12"}); b.check("fuel") != nil || b.check("sre") == nil {
		t.Error("undo")
	}
	if code, _ = do("PUT", "/nowhere", dec); code != 404 {
		t.Errorf("unknown area: %d", code)
	}
	// 1 January: everything open again, December kept and read-only.
	now = time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC)
	if _, b = do("GET", "", nil); b.Month != "2027-01" || b.EarliestMonth != "2026-12" || b.check("sre") != nil {
		t.Errorf("new month: %+v", b)
	}
	if code, _ = do("PUT", "/fuel", dec); code != 409 {
		t.Errorf("stale page: %d", code)
	}
	if _, b = do("GET", "?month=2026-12", nil); b.check("sre") == nil || b.CurrentMonth != "2027-01" {
		t.Error("past month lost")
	}
	if code, _ = do("GET", "?month=nope", nil); code != 400 {
		t.Errorf("bad month: %d", code)
	}
}
