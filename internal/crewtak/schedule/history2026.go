package schedule

// One-time load of the 2026 force/OT history from Todd's "Force List" Google
// Sheet (see history2026_data.go), so the app's force list starts out matching
// his.
//
// Each sheet person is matched to a crew login by email (the sheet's
// @atwairport.com address, compared without case) or, failing that, by their
// last name appearing as a word in the login's display name or username. A
// match must be unique. Matched people get:
//   - one OT Forced entry per Force Events row, on its date (24 h workday), and
//   - one OT entry carrying their voluntary OT total from the Force List tab,
//     dated 2026-05-01, because the sheet has no dates for voluntary OT.
//
// Each person is loaded once; a marker row in the migrations table
// ("crewtak_force_sheet_2026:<key>") stops a repeat, so deleting an imported
// entry by hand keeps it deleted. People who don't match yet are retried at
// every start and every time the force list loads, so adding their email in
// Crew Users is enough to bring them in. Loading anyone also removes the crew's
// made-up test entries, which would otherwise skew the totals.

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	uModel "donetick.com/core/internal/user/model"
	"donetick.com/core/logging"
	"gorm.io/gorm"
)

const (
	sheet2026MarkerPrefix = "crewtak_force_sheet_2026:"
	sheet2026VoluntaryDay = "2026-05-01"
)

type sheetPerson struct {
	Key              string
	Label            string
	LastName         string
	Email            string
	VoluntaryMinutes int
}

type sheetForce struct {
	Row      int
	Key      string
	WorkDate string
	Minutes  int
}

// sheetMarker mirrors the migrations table (migrations.Migration) without
// importing that package.
type sheetMarker struct {
	ID          string    `gorm:"primary_key"`
	Description string    `gorm:"column:description"`
	AppliedAt   time.Time `gorm:"column:applied_at"`
}

func (sheetMarker) TableName() string { return "migrations" }

// sheetLogin is a crew login the sheet can be matched against.
type sheetLogin struct {
	UserID      int
	CircleID    int
	Email       string
	DisplayName string
	Username    string
}

// nameWords splits a name into lower-case words of letters only.
func nameWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) })
}

func hasWord(s, word string) bool {
	word = strings.ToLower(word)
	for _, w := range nameWords(s) {
		if w == word {
			return true
		}
	}
	return false
}

// matchSheetPerson finds the one login for p: by email first, then by last
// name. ok is false when nothing matches or the name matches more than one.
func matchSheetPerson(p sheetPerson, logins []sheetLogin) (sheetLogin, bool) {
	for _, l := range logins {
		if l.Email != "" && strings.EqualFold(strings.TrimSpace(l.Email), p.Email) {
			return l, true
		}
	}
	var found []sheetLogin
	for _, l := range logins {
		if hasWord(l.DisplayName, p.LastName) || hasWord(l.Username, p.LastName) {
			found = append(found, l)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return sheetLogin{}, false
}

// sheetEntries builds the entries for one sheet person.
func sheetEntries(p sheetPerson, login sheetLogin, stamp time.Time) []OTEntry {
	out := []OTEntry{}
	for _, f := range sheet2026Forces {
		if f.Key != p.Key {
			continue
		}
		out = append(out, OTEntry{
			CircleID: login.CircleID, UserID: login.UserID, WorkDate: f.WorkDate, Minutes: f.Minutes,
			Kind: "OT_FORCED", Note: fmt.Sprintf("Imported from force sheet (Force Events row %d)", f.Row),
			CreatedAt: stamp,
		})
	}
	if p.VoluntaryMinutes > 0 {
		out = append(out, OTEntry{
			CircleID: login.CircleID, UserID: login.UserID, WorkDate: sheet2026VoluntaryDay, Minutes: p.VoluntaryMinutes,
			Kind: "OT", Note: "Imported from force sheet: voluntary OT total to date (no dates on the sheet)",
			CreatedAt: stamp,
		})
	}
	return out
}

// sheet2026Done is set once every sheet person has been loaded, so the force
// list stops checking.
var sheet2026Done atomic.Bool

// ImportSheet2026 loads any sheet people not loaded yet. It returns the labels
// still waiting for a matching login.
func ImportSheet2026(ctx context.Context, db *gorm.DB) ([]string, error) {
	if sheet2026Done.Load() {
		return nil, nil
	}
	if !db.Migrator().HasTable(&OTEntry{}) || !db.Migrator().HasTable("migrations") {
		return nil, nil
	}
	log := logging.FromContext(ctx)

	var doneIDs []string
	if err := db.Model(&sheetMarker{}).Where("id LIKE ?", sheet2026MarkerPrefix+"%").Pluck("id", &doneIDs).Error; err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for _, id := range doneIDs {
		done[strings.TrimPrefix(id, sheet2026MarkerPrefix)] = true
	}

	var logins []sheetLogin
	if err := db.Table("user_circles uc").
		Select("u.id AS user_id, uc.circle_id AS circle_id, u.email AS email, u.display_name AS display_name, u.username AS username").
		Joins("JOIN users u ON u.id = uc.user_id").
		Where("u.user_type <> ?", int(uModel.UserTypeParent)).
		Scan(&logins).Error; err != nil {
		return nil, err
	}

	waiting := []string{}
	stamp := time.Now().UTC()
	for _, p := range sheet2026People {
		if done[p.Key] {
			continue
		}
		login, ok := matchSheetPerson(p, logins)
		if !ok {
			waiting = append(waiting, p.Label)
			continue
		}
		entries := sheetEntries(p, login, stamp)
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("circle_id = ? AND is_test = ?", login.CircleID, true).Delete(&OTEntry{}).Error; err != nil {
				return err
			}
			for i := range entries {
				if err := tx.Create(&entries[i]).Error; err != nil {
					return err
				}
			}
			return tx.Create(&sheetMarker{
				ID:          sheet2026MarkerPrefix + p.Key,
				Description: fmt.Sprintf("CrewTAK: loaded %s's 2026 force sheet history (%d entries) for user %d", p.Label, len(entries), login.UserID),
				AppliedAt:   stamp,
			}).Error
		})
		if err != nil {
			return nil, err
		}
		log.Infof("Force sheet 2026: loaded %s (%d entries) for user %d", p.Label, len(entries), login.UserID)
	}
	if len(waiting) == 0 {
		sheet2026Done.Store(true)
	} else {
		log.Warnf("Force sheet 2026: no unique crew login yet for %s (set their email in Crew Users)", strings.Join(waiting, ", "))
	}
	return waiting, nil
}
