package apikeys

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	cModel "donetick.com/core/internal/circle/model"
	"donetick.com/core/internal/crewtak/resources"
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

func TestAdminsOnlyAndNeverSentBack(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "k.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&APIKey{}, &cModel.UserCircle{}, &userRow{}); err != nil {
		t.Fatal(err)
	}
	for i, role := range []cModel.UserRole{cModel.UserRoleAdmin, cModel.UserRoleManager, cModel.UserRoleMember} {
		db.Create(&cModel.UserCircle{UserID: i + 1, CircleID: 1, Role: role})
	}
	db.Create(&cModel.UserCircle{UserID: 4, CircleID: 2, Role: cModel.UserRoleAdmin})
	secret := []byte("server secret")
	r := gin.New()
	register(r, &Handler{db: db, secret: secret}, func(c *gin.Context) {
		id, _ := strconv.Atoi(c.GetHeader("X-User"))
		circle := 1
		if id == 4 {
			circle = 2
		}
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: id, CircleID: circle, UserType: uModel.UserTypeChild}})
	})
	do := func(user int, method, path string, v interface{}) (int, string) {
		raw, _ := json.Marshal(v)
		req := httptest.NewRequest(method, "/api/v1/crewtak/api-keys"+path, bytes.NewReader(raw))
		req.Header.Set("X-User", strconv.Itoa(user))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	const key = "sk_live_abcdefgh12345678"
	entry := gin.H{"domain": "api.example.com", "key": key, "note": "radar"}

	for _, user := range []int{2, 3} {
		for _, call := range [][2]string{{"GET", ""}, {"POST", ""}, {"PUT", "/1"}, {"DELETE", "/1"}, {"POST", "/1/test"}} {
			if code, _ := do(user, call[0], call[1], entry); code != 403 {
				t.Errorf("user %d %s: %d", user, call[0], code)
			}
		}
	}
	code, out := do(1, "POST", "", entry)
	if code != 200 || strings.Contains(out, key) || !strings.Contains(out, `"ending":"5678"`) {
		t.Fatalf("add: %d %s", code, out)
	}
	stored := func() string {
		var row APIKey
		db.First(&row)
		if strings.Contains(row.Sealed, "abcdefgh") {
			t.Fatal("stored in the clear")
		}
		plain, err := resources.OpenSecret(secret, row.Sealed)
		if err != nil {
			t.Fatal(err)
		}
		return plain
	}
	if got := stored(); got != key {
		t.Fatalf("stored %q", got)
	}
	// Editing with no key keeps it; with one replaces it.
	if code, out = do(1, "PUT", "/1", gin.H{"domain": "api2.example.com"}); code != 200 || stored() != key || !strings.Contains(out, "api2") {
		t.Fatalf("edit: %d %s", code, out)
	}
	if code, _ = do(1, "PUT", "/1", gin.H{"domain": "api2.example.com", "key": "new"}); code != 200 || stored() != "new" {
		t.Fatalf("replace: %d", code)
	}
	for _, c := range []struct {
		circle int
		host   string
		want   string
	}{{1, "example.com", "new"}, {1, "511wi.gov", ""}, {2, "example.com", ""}} {
		if got, err := Lookup(db, secret, c.circle, c.host); err != nil || got != c.want {
			t.Errorf("lookup %d %s: %q %v", c.circle, c.host, got, err)
		}
	}
	if _, err := Lookup(db, []byte("other secret"), 1, "example.com"); err == nil {
		t.Error("read a key with the wrong server secret")
	}
	// Only services CrewTAK knows can be tested (check_test.go has the rest).
	if code, out = do(1, "POST", "/1/test", nil); code != 400 || !strings.Contains(out, "know how to test") {
		t.Fatalf("test unknown service: %d %s", code, out)
	}
	if code, _ = do(4, "POST", "/1/test", nil); code != 404 {
		t.Fatalf("test by other crew: %d", code)
	}
	if code, out = do(1, "POST", "", gin.H{"domain": "app.emergencynetworking.com", "key": "x"}); code != 200 ||
		strings.Count(out, `"testable":true`) != 1 || strings.Count(out, `"testable":false`) != 1 {
		t.Fatalf("testable: %d %s", code, out)
	}
	if code, _ = do(1, "DELETE", "/2", nil); code != 200 {
		t.Fatalf("delete second: %d", code)
	}
	// Another crew's admin can't touch it.
	if code, _ = do(4, "DELETE", "/1", nil); code != 404 {
		t.Fatalf("other crew: %d", code)
	}
	if code, out = do(1, "DELETE", "/1", nil); code != 200 || out != `{"res":[]}` {
		t.Fatalf("delete: %d %s", code, out)
	}
}
