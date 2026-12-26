package roads

import (
	"path/filepath"
	"testing"

	"donetick.com/core/internal/crewtak/apikeys"
	"donetick.com/core/internal/crewtak/resources"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestKeyComesFromAPIKeys(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "r.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&apikeys.APIKey{}); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db, secret: []byte("s"), crews: map[int]crewCams{}}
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
	save(1, "example.com", "other")
	if c, err := h.clientFor(db, 1); c != nil || err != nil {
		t.Fatalf("no 511WI key: %v %v", c, err)
	}
	save(2, "https://511wi.gov", "first")
	a, err := h.clientFor(db, 1)
	if a == nil || err != nil || h.crews[1].key != "first" {
		t.Fatalf("key added: %v %v", a, err)
	}
	if b, _ := h.clientFor(db, 1); b != a {
		t.Error("same key should share one camera list")
	}
	save(2, "511wi.gov", "second")
	if b, _ := h.clientFor(db, 1); b == a || h.crews[1].key != "second" {
		t.Error("changed key not picked up")
	}
	if c, _ := h.clientFor(db, 2); c != nil {
		t.Error("another crew got the key")
	}
	db.Delete(&apikeys.APIKey{}, 2)
	if c, _ := h.clientFor(db, 1); c != nil {
		t.Error("removed key still used")
	}
}
