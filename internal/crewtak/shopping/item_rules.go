package shopping

// Field rules for the Shopping List module (station needs: what to buy,
// optional notes, who added it and when). Kept free of database and web
// imports so the rules are easy to test on their own. Keep in step with the
// frontend's src/crewtak/shoppingList.js.

import (
	"errors"
	"sort"
	"strings"
	"time"
)

const (
	maxItemName  = 100
	maxItemNotes = 300
	maxAdderName = 100
)

// ShoppingItem is one thing the station needs. There is no "bought" state:
// once it's bought, someone deletes it.
type ShoppingItem struct {
	ID       int    `json:"id" gorm:"primary_key"`
	CircleID int    `json:"-" gorm:"column:circle_id;not null;index"`
	Item     string `json:"item" gorm:"column:item;size:100;not null"`
	Notes    string `json:"notes" gorm:"column:notes;size:300"`
	// Who added it. The name is saved as it was when added, so it still
	// shows if that account is later deleted; the list swaps in the
	// person's current name when the account still exists.
	AddedBy     int       `json:"addedBy" gorm:"column:added_by"`
	AddedByName string    `json:"addedByName" gorm:"column:added_by_name;size:100"`
	AddedAt     time.Time `json:"addedAt" gorm:"column:added_at"`
	UpdatedBy   int       `json:"updatedBy" gorm:"column:updated_by"`
	UpdatedAt   time.Time `json:"updatedAt" gorm:"column:updated_at"`
}

func (ShoppingItem) TableName() string { return "crewtak_shopping_items" }

// itemFields is what a person types in for an item.
type itemFields struct {
	Item  string `json:"item"`
	Notes string `json:"notes"`
}

// collapseSpaces trims and turns any run of whitespace into one space.
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// normalizeItem tidies an item and checks it. The item is required; notes
// are optional.
func normalizeItem(in itemFields) (itemFields, error) {
	out := itemFields{
		Item:  collapseSpaces(in.Item),
		Notes: collapseSpaces(in.Notes),
	}
	switch {
	case out.Item == "":
		return out, errors.New("Enter what's needed")
	case len([]rune(out.Item)) > maxItemName:
		return out, errors.New("Item can be at most 100 characters")
	case len([]rune(out.Notes)) > maxItemNotes:
		return out, errors.New("Notes can be at most 300 characters")
	}
	return out, nil
}

// adderName is the name shown for whoever added an item: their display
// name, or their username if they have none.
func adderName(displayName, username string) string {
	name := collapseSpaces(displayName)
	if name == "" {
		name = collapseSpaces(username)
	}
	if r := []rune(name); len(r) > maxAdderName {
		name = string(r[:maxAdderName])
	}
	return name
}

// sortItems orders the list the way the whiteboard reads: oldest first, new
// things at the bottom.
func sortItems(list []ShoppingItem) {
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].AddedAt.Equal(list[j].AddedAt) {
			return list[i].AddedAt.Before(list[j].AddedAt)
		}
		return list[i].ID < list[j].ID
	})
}
