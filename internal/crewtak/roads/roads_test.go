package roads

import (
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"donetick.com/core/internal/crewtak/apikeys"
	"donetick.com/core/internal/crewtak/resources"
	"donetick.com/core/internal/crewtak/roads/wisdot"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestKeyComesFromAPIKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "r.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&apikeys.APIKey{}); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db, secret: []byte("s"), wisdot: wisdot.New()}
	save := func(id int, domain, key string) {
		t.Helper()
		sealed, err := resources.SealSecret(h.secret, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Save(&apikeys.APIKey{ID: id, CircleID: 1, Domain: domain, Sealed: sealed}).Error; err != nil {
			t.Fatal(err)
		}
	}
	want := func(circle int, key string) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/", nil)
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: 1, CircleID: circle}})
		if got, ok := h.key(c); !ok || got != key {
			t.Errorf("crew %d: got %q %v, want %q", circle, got, ok, key)
		}
	}
	save(1, "example.com", "other")
	want(1, "")
	save(2, "https://511wi.gov", "first")
	want(1, "first")
	save(2, "511wi.gov", "second")
	want(1, "second")
	want(2, "")
	db.Delete(&apikeys.APIKey{}, 2)
	want(1, "")
}

func TestPartSaysWhenItIsNotCurrent(t *testing.T) {
	road := []wisdot.WinterRoad{{Condition: "Partially Covered", Roads: []string{"I-41"}}}
	fresh := part(wisdot.Result[[]wisdot.WinterRoad]{Data: road, Has: true, At: time.Now()})
	if fresh["available"] != true {
		t.Errorf("fresh: %v", fresh)
	}
	old := part(wisdot.Result[[]wisdot.WinterRoad]{Data: road, Has: true, At: time.Now().Add(-tooOld - time.Minute)})
	if old["available"] != false || len(old["list"].([]wisdot.WinterRoad)) != 0 {
		t.Errorf("old news shown as current: %v", old)
	}
	first := part(wisdot.Result[[]wisdot.WinterRoad]{Err: wisdot.ErrLoading})
	if first["available"] != false || first["loading"] != true {
		t.Errorf("first load: %v", first)
	}
}
