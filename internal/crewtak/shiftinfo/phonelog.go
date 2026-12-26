package shiftinfo

// Every change of a station phone's holder, so Shift History can say who
// carried each phone and when (the slot itself only knows the latest person,
// and the Captain's phone moves at each watch change).

import (
	"strings"
	"time"

	"gorm.io/gorm"
)

// PhoneChange is one phone going to someone (or to nobody).
type PhoneChange struct {
	ID       int       `gorm:"primary_key"`
	CircleID int       `gorm:"column:circle_id;not null;index:idx_crewtak_phone_log"`
	Tour     string    `gorm:"column:tour;size:10;not null;index:idx_crewtak_phone_log"`
	Slot     string    `gorm:"column:slot;size:32;not null"`
	UserID   *int      `gorm:"column:user_id"`
	At       time.Time `gorm:"column:at;not null"`
}

func (PhoneChange) TableName() string { return "crewtak_phone_log" }

func logPhone(tx *gorm.DB, circleID int, tour, slot string, userID *int, at time.Time) error {
	if !strings.HasPrefix(slot, "phone.") {
		return nil
	}
	return tx.Create(&PhoneChange{CircleID: circleID, Tour: tour, Slot: slot, UserID: userID, At: at.UTC()}).Error
}

// SeedPhoneLog starts the log for a tour already under way, from who has each
// phone now. Phones that already have entries are left alone.
func SeedPhoneLog(db *gorm.DB, circleID int, tour string) error {
	var slots []Slot
	if err := db.Where("circle_id = ? AND tour = ? AND slot LIKE ? AND user_id IS NOT NULL", circleID, tour, "phone.%").
		Find(&slots).Error; err != nil {
		return err
	}
	for _, s := range slots {
		var n int64
		if err := db.Model(&PhoneChange{}).Where("circle_id = ? AND tour = ? AND slot = ?", circleID, tour, s.Slot).
			Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if err := logPhone(db, circleID, tour, s.Slot, s.UserID, s.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}
