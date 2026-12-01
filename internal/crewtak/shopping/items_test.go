package shopping

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestLoadItemsScopedSortedWithCurrentNames(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "shopping.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.AutoMigrate(&ShoppingItem{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// Just the user columns the list reads.
	if err := db.Exec(`CREATE TABLE users (id integer primary key, display_name text, username text)`).Error; err != nil {
		t.Fatalf("users table: %v", err)
	}
	if err := db.Exec(`INSERT INTO users (id, display_name, username) VALUES (7, 'Alex Rickert', 'alex'), (8, '', 'steven')`).Error; err != nil {
		t.Fatalf("users: %v", err)
	}
	base := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	for _, it := range []ShoppingItem{
		{CircleID: 1, Item: "C-batteries", AddedBy: 8, AddedByName: "old name", AddedAt: base.Add(time.Hour)},
		{CircleID: 1, Item: "Rain-X gallon", AddedBy: 7, AddedByName: "Alex", AddedAt: base},
		{CircleID: 2, Item: "Another crew's item", AddedBy: 7, AddedAt: base},
		// Account since deleted: keeps the name saved when it was added.
		{CircleID: 1, Item: "40 W bulb", AddedBy: 99, AddedByName: "Mike", AddedAt: base.Add(2 * time.Hour)},
	} {
		it := it
		if err := db.Create(&it).Error; err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	list, err := loadItems(db, 1)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	got := []string{}
	for _, it := range list {
		got = append(got, it.Item+"/"+it.AddedByName)
	}
	want := "Rain-X gallon/Alex Rickert,C-batteries/steven,40 W bulb/Mike"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestLoadItemsEmpty(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "empty.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.AutoMigrate(&ShoppingItem{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	list, err := loadItems(db, 1)
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("got %v %v", list, err)
	}
}
