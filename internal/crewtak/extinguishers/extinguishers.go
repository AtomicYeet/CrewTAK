package extinguishers

import (
	"time"

	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/resources"
	"donetick.com/core/internal/crewtak/shiftinfo"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Check is one area done for one month.
type Check struct {
	ID            int       `gorm:"primary_key"`
	CircleID      int       `gorm:"column:circle_id;not null;uniqueIndex:idx_crewtak_ext_check"`
	Month         string    `gorm:"column:month;size:7;not null;uniqueIndex:idx_crewtak_ext_check"`
	AreaKey       string    `gorm:"column:area_key;size:40;not null;uniqueIndex:idx_crewtak_ext_check"`
	Source        string    `gorm:"column:source;size:20;not null"`
	CheckedAt     time.Time `gorm:"column:checked_at;not null"`
	CheckedBy     int       `gorm:"column:checked_by"`
	CheckedByName string    `gorm:"column:checked_by_name;size:150"` // the name then, if the account is deleted
	Issue         bool      `gorm:"column:issue;not null"`
	Note          string    `gorm:"column:note;size:300"`
	UpdatedBy     int       `gorm:"column:updated_by"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

func (Check) TableName() string { return "crewtak_extinguisher_checks" }

type Handler struct {
	db  *gorm.DB
	now func() time.Time
}

func NewHandler(db *gorm.DB) *Handler {
	return &Handler{db: db, now: func() time.Time { return time.Now().UTC() }}
}

type checkView struct {
	Source string    `json:"source"`
	At     time.Time `json:"at"`
	By     string    `json:"by"`
	Issue  bool      `json:"issue"`
	Note   string    `json:"note"`
}

type areaView struct {
	Area
	Check *checkView `json:"check"`
}

func currentUser(c *gin.Context) (*uModel.UserDetails, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
	}
	return user, ok
}

func (h *Handler) thisMonth() string {
	return monthAt(h.now(), shiftinfo.StationLocation())
}

// respond sends every area with its check for a month. Changes return it too.
func (h *Handler) respond(c *gin.Context, db *gorm.DB, circleID int, month string) {
	var rows, first []Check
	err := db.Where("circle_id = ? AND month = ?", circleID, month).Find(&rows).Error
	if err == nil {
		err = db.Where("circle_id = ?", circleID).Order("month").Limit(1).Find(&first).Error
	}
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading fire extinguishers"})
		return
	}
	current := h.thisMonth()
	earliest := current
	if len(first) > 0 {
		earliest = first[0].Month
	}
	ids := []int{}
	byArea := map[string]Check{}
	for _, r := range rows {
		ids = append(ids, r.CheckedBy)
		byArea[r.AreaKey] = r
	}
	names := resources.UserNames(db, ids)
	list := []areaView{}
	for _, a := range Areas {
		v := areaView{Area: a}
		if r, ok := byArea[a.Key]; ok {
			by := names[r.CheckedBy]
			if by == "" {
				by = r.CheckedByName
			}
			v.Check = &checkView{Source: r.Source, At: r.CheckedAt.UTC(), By: by, Issue: r.Issue, Note: r.Note}
		}
		list = append(list, v)
	}
	c.JSON(200, gin.H{"res": list, "month": month, "currentMonth": current, "earliestMonth": earliest})
}

func (h *Handler) list(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	month := c.DefaultQuery("month", h.thisMonth())
	if !validMonth(month) {
		c.JSON(400, gin.H{"error": "Invalid month"})
		return
	}
	h.respond(c, h.db.WithContext(c), user.CircleID, month)
}

// set crosses an area off by hand, flags an issue on it, or undoes it.
func (h *Handler) set(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	key := c.Param("key")
	if !knownArea(key) {
		c.JSON(404, gin.H{"error": "That area isn't on the list"})
		return
	}
	var req change
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	req, err := req.normalize()
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	// A page left open over the 1st must not cross off the new month.
	month := h.thisMonth()
	if req.Month != month {
		c.JSON(409, gin.H{"error": "Only this month can be changed. Refresh the page."})
		return
	}
	db := h.db.WithContext(c)
	if req.Done {
		err = h.cross(db, user, key, month, req)
	} else {
		// Only by-hand ones: a submitted form isn't undone here.
		err = db.Where("circle_id = ? AND month = ? AND area_key = ? AND source = ?",
			user.CircleID, month, key, sourceHand).Delete(&Check{}).Error
	}
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving"})
		return
	}
	h.respond(c, db, user.CircleID, month)
}

// cross keeps whoever crossed the area off first. Flagging an issue later
// only adds the issue, and a second plain "Done" never clears one.
func (h *Handler) cross(db *gorm.DB, user *uModel.UserDetails, key, month string, req change) error {
	name := user.DisplayName
	if name == "" {
		name = user.Username
	}
	now := h.now()
	conflict := clause.OnConflict{
		Columns:   []clause.Column{{Name: "circle_id"}, {Name: "month"}, {Name: "area_key"}},
		DoNothing: true,
	}
	if req.Issue {
		conflict.DoNothing = false
		conflict.DoUpdates = clause.AssignmentColumns([]string{"issue", "note", "updated_by", "updated_at"})
	}
	return db.Clauses(conflict).Create(&Check{
		CircleID: user.CircleID, Month: month, AreaKey: key, Source: sourceHand,
		CheckedAt: now, CheckedBy: user.ID, CheckedByName: name,
		Issue: req.Issue, Note: req.Note, UpdatedBy: user.ID, UpdatedAt: now,
	}).Error
}

func register(r *gin.Engine, h *Handler, mw gin.HandlerFunc) {
	g := r.Group("api/v1/crewtak/extinguishers")
	g.Use(mw)
	g.GET("", h.list)
	g.PUT("/:key", h.set)
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	register(r, h, multiAuthMiddleware.MiddlewareFunc())
}
