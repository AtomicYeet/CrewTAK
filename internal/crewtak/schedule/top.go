package schedule

// Force list #1 log and the optional "you're now #1" email (replacing Todd's
// Force History tab and emailRankOnePerson script).
//
// Whenever the person at the top of the force list changes, a row is added to
// crewtak_force_top_log: when, who, their hours, and who was #1 before. Test
// entries are left out, so loading test data never adds rows. The check runs
// after OT entries are added or deleted, after the calendar import, when the
// force list is opened, and once an hour in the background (for the 1 Jan
// reset and crew changes).
//
// Email: off by default. Crew admins, managers and the owner account can
// switch it on for the crew. When on, the new #1 gets one email at the email
// set for them in Crew Users. The first row ever logged for a crew is the
// starting point and sends nothing.

import (
	"context"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/schedule/forcelist"
	"github.com/gin-gonic/gin"
	"go.uber.org/fx"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	topLogLimit    = 200
	topCheckEvery  = time.Hour
	emailSending   = "sending"
	emailSent      = "sent"
	emailOff       = "off"
	emailNoAddress = "no email"
	emailStart     = "first entry"
)

// ForceTopLog is one change of who is #1 on the force list.
type ForceTopLog struct {
	ID           int       `json:"id" gorm:"primary_key"`
	CircleID     int       `json:"-" gorm:"column:circle_id;not null;index"`
	Year         int       `json:"year" gorm:"column:year;not null;index"`
	UserID       int       `json:"userId" gorm:"column:user_id;not null"`
	Name         string    `json:"name" gorm:"column:name;size:100"`
	Minutes      int       `json:"minutes" gorm:"column:minutes"`
	PrevUserID   int       `json:"prevUserId" gorm:"column:prev_user_id"`
	PrevName     string    `json:"prevName" gorm:"column:prev_name;size:100"`
	PrevMinutes  int       `json:"prevMinutes" gorm:"column:prev_minutes"`
	ChangedAt    time.Time `json:"changedAt" gorm:"column:changed_at"`
	EmailStatus  string    `json:"emailStatus" gorm:"column:email_status;size:200"`
	EmailAddress string    `json:"-" gorm:"column:email_address;size:200"`
}

func (ForceTopLog) TableName() string { return "crewtak_force_top_log" }

// ScheduleSettings are the crew's Schedule module settings.
type ScheduleSettings struct {
	CircleID  int       `gorm:"column:circle_id;primary_key;autoIncrement:false"`
	EmailTop  bool      `gorm:"column:email_top;not null;default:false"`
	UpdatedBy int       `gorm:"column:updated_by"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (ScheduleSettings) TableName() string { return "crewtak_schedule_settings" }

// NoticeSender sends a plain-text email. ready is false when the server has
// no email settings, so nothing can go out.
type NoticeSender interface {
	SendNotice(to, subject, body string) error
}

type mailer struct {
	send    NoticeSender
	ready   bool
	appHost string
}

// topMu keeps two checks for the same crew from logging the same change twice.
var topMu sync.Mutex

func loadSettings(db *gorm.DB, circleID int) ScheduleSettings {
	s := ScheduleSettings{CircleID: circleID}
	db.Where("circle_id = ?", circleID).Limit(1).Find(&s)
	return s
}

func hoursText(minutes int) string {
	h := math.Round(float64(minutes)/60*100) / 100
	return strconv.FormatFloat(h, 'f', -1, 64)
}

func topEmail(name string, minutes int, year int, appHost string) (string, string) {
	subject := "Force list: you are now #1"
	var b strings.Builder
	fmt.Fprintf(&b, "This is an automated notice from CrewTAK: you are now #1 on the %d force list, ", year)
	b.WriteString("so you are next up to be forced on a day your crew isn't on duty.\n\n")
	fmt.Fprintf(&b, "Name: %s\n", name)
	fmt.Fprintf(&b, "Total OT hours in %d: %s\n\n", year, hoursText(minutes))
	b.WriteString("The list is based on the OT entries logged in CrewTAK.")
	if appHost != "" {
		fmt.Fprintf(&b, " See it on the Schedule page: %s/schedule", strings.TrimRight(appHost, "/"))
	}
	b.WriteString("\n")
	return subject, b.String()
}

// CheckTop logs a new #1 for the crew if it changed, and emails them when the
// crew has that switched on. now is station time.
func CheckTop(db *gorm.DB, m *mailer, circleID int, now time.Time) (*ForceTopLog, error) {
	if !db.Migrator().HasTable(&ForceTopLog{}) {
		return nil, nil
	}
	topMu.Lock()
	defer topMu.Unlock()

	year := now.Year()
	people, err := loadPeople(db, circleID)
	if err != nil {
		return nil, err
	}
	entries, err := loadEntries(db, circleID, year)
	if err != nil {
		return nil, err
	}
	kept := entries[:0:0]
	for _, e := range entries {
		if !e.IsTest {
			kept = append(kept, e)
		}
	}
	rows := forcelist.BuildForceList(people, toRuleEntries(kept), year)
	if len(rows) == 0 {
		return nil, nil
	}
	top := rows[0]

	var last ForceTopLog
	res := db.Where("circle_id = ?", circleID).Order("id DESC").Limit(1).Find(&last)
	if res.Error != nil {
		return nil, res.Error
	}
	first := res.RowsAffected == 0
	if !first && last.Year == year && last.UserID == top.UserID {
		return nil, nil
	}
	row := ForceTopLog{
		CircleID: circleID, Year: year, UserID: top.UserID, Name: top.Name, Minutes: top.Minutes,
		ChangedAt: now.UTC(),
	}
	if !first {
		row.PrevUserID, row.PrevName = last.UserID, last.Name
		if last.Year == year {
			for _, r := range rows {
				if r.UserID == last.UserID {
					row.PrevMinutes = r.Minutes
				}
			}
		}
	}

	var email string
	db.Table("users").Select("email").Where("id = ?", top.UserID).Scan(&email)
	email = strings.TrimSpace(email)
	switch {
	case first:
		row.EmailStatus = emailStart
	case !loadSettings(db, circleID).EmailTop:
		row.EmailStatus = emailOff
	case email == "":
		row.EmailStatus = emailNoAddress
	case m == nil || m.send == nil || !m.ready:
		row.EmailStatus = "not sent: the server has no email settings"
	default:
		row.EmailStatus = emailSending
		row.EmailAddress = email
	}
	if err := db.Create(&row).Error; err != nil {
		return nil, err
	}
	if row.EmailStatus == emailSending {
		subject, body := topEmail(row.Name, row.Minutes, year, m.appHost)
		go func(id int, to string) {
			status := emailSent
			if err := m.send.SendNotice(to, subject, body); err != nil {
				status = "failed: " + err.Error()
				if len(status) > 200 {
					status = status[:200]
				}
				log.Printf("crewtak: force list #1 email to %s failed: %v", to, err)
			}
			db.Model(&ForceTopLog{}).Where("id = ?", id).Update("email_status", status)
		}(row.ID, email)
	}
	return &row, nil
}

// checkTopQuietly runs CheckTop and only logs a failure.
func (h *Handler) checkTopQuietly(circleID int) {
	if _, err := CheckTop(h.db, h.mail, circleID, stationNow()); err != nil {
		log.Printf("crewtak: force list #1 check failed for crew %d: %v", circleID, err)
	}
}

// --- handlers ----------------------------------------------------------------

func (h *Handler) topLog(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	db := h.db.WithContext(c)
	year := queryYear(c, stationNow())
	list := []ForceTopLog{}
	if err := db.Where("circle_id = ? AND year = ?", user.CircleID, year).
		Order("id DESC").Limit(topLogLimit).Find(&list).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error loading the #1 log"})
		return
	}
	manage := canManage(db, user)
	if !manage {
		for i := range list {
			list[i].EmailStatus = ""
		}
	}
	c.JSON(200, gin.H{"res": list, "year": year, "canManage": manage})
}

func (h *Handler) settingsRes(db *gorm.DB, circleID int, manage bool) gin.H {
	s := loadSettings(db, circleID)
	return gin.H{
		"emailTop":   s.EmailTop,
		"emailReady": h.mail != nil && h.mail.ready,
		"canEdit":    manage,
	}
}

func (h *Handler) getSettings(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	db := h.db.WithContext(c)
	c.JSON(200, gin.H{"res": h.settingsRes(db, user.CircleID, canManage(db, user))})
}

func (h *Handler) putSettings(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	db := h.db.WithContext(c)
	if !canManage(db, user) {
		c.JSON(403, gin.H{"error": "Only crew admins and managers can change Schedule settings"})
		return
	}
	var req struct {
		EmailTop *bool `json:"emailTop"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.EmailTop == nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	s := loadSettings(db, user.CircleID)
	s.EmailTop = *req.EmailTop
	s.UpdatedBy = user.ID
	s.UpdatedAt = time.Now().UTC()
	if err := db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&s).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving settings"})
		return
	}
	c.JSON(200, gin.H{"res": h.settingsRes(db, user.CircleID, true)})
}

// --- background --------------------------------------------------------------

// crewIDs returns every crew with at least one login.
func crewIDs(db *gorm.DB) ([]int, error) {
	ids := []int{}
	err := db.Table("user_circles").Distinct("circle_id").Pluck("circle_id", &ids).Error
	return ids, err
}

// StartTopChecks checks each crew's #1 once an hour, so the 1 Jan reset and
// crew changes are logged (and emailed) even with no page open.
func StartTopChecks(lc fx.Lifecycle, h *Handler) {
	ctx, cancel := context.WithCancel(context.Background())
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				ticker := time.NewTicker(topCheckEvery)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						ids, err := crewIDs(h.db.WithContext(ctx))
						if err != nil {
							log.Printf("crewtak: force list #1 check: %v", err)
							continue
						}
						for _, id := range ids {
							h.checkTopQuietly(id)
						}
					}
				}
			}()
			return nil
		},
		OnStop: func(context.Context) error {
			cancel()
			return nil
		},
	})
}
