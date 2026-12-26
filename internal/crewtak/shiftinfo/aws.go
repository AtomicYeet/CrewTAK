package shiftinfo

// AWS events: a door held for a set window (start and end time). Added and
// deleted from the AWS page; the wall display shows the ones that fall in the
// current 48-hour tour, struck through once they've ended.
//
//   - One door per event; any number of events can overlap, even on the
//     same door. The door list is set in AWS settings (aws_settings.go).
//   - The add form can send several rows at once ({events: [...]}); they're
//     saved together or not at all.
//   - Separate from tasks: nothing here touches chores or the schedule.
//   - At shift change (07:00 at the start of a new tour) events that have
//     already ended drop off the list, and are deleted once Shift History has
//     recorded them. Events still to come, including ones loaded for later
//     tours, stay until they've ended and a shift change passes.
//
// Times are stored in UTC and compared in Go, not SQL, so SQLite's text
// timestamps can't trip us up.

import (
	"errors"
	"sort"
	"strconv"
	"time"

	auth "donetick.com/core/internal/auth"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// The doors an event can be for live in AWS settings (aws_settings.go); each
// crew starts with StartingAWSDoors (aws_rules.go).

// Longest event accepted.
const maxAWSDuration = 24 * time.Hour

type AWSEvent struct {
	ID        int       `json:"id" gorm:"primary_key"`
	CircleID  int       `json:"-" gorm:"column:circle_id;not null;index"`
	Door      string    `json:"door" gorm:"column:door;size:32;not null"`
	StartAt   time.Time `json:"startAt" gorm:"column:start_at;not null"`
	EndAt     time.Time `json:"endAt" gorm:"column:end_at;not null"`
	CreatedBy int       `json:"createdBy" gorm:"column:created_by"`
	CreatedAt time.Time `json:"createdAt" gorm:"column:created_at"`
}

func (AWSEvent) TableName() string { return "crewtak_aws_events" }

// tourStartAt is 07:00 station time on the first day of the tour on duty
// at t.
func tourStartAt(t time.Time) time.Time {
	loc := stationLocation()
	tour, _, _ := tourAndDay(t.In(loc))
	d, err := time.ParseInLocation("2006-01-02", tour, loc)
	if err != nil {
		return t
	}
	return time.Date(d.Year(), d.Month(), d.Day(), shiftChangeHr, 0, 0, 0, loc)
}

// validateAWS checks a new event at time now. doors is the set of door keys
// on the crew's list (removed doors aren't in it).
func validateAWS(door string, start, end, now time.Time, doors map[string]bool) error {
	switch {
	case !doors[door]:
		return errors.New("Pick a door")
	case start.IsZero() || end.IsZero():
		return errors.New("Set a start and end time")
	case !end.After(start):
		return errors.New("End time must be after the start time")
	case end.Sub(start) > maxAWSDuration:
		return errors.New("An AWS event can be at most 24 hours long")
	case !end.After(tourStartAt(now)):
		return errors.New("That event ended before this shift started")
	}
	return nil
}

// clearedAWS returns the events that have ended before the current tour
// started, i.e. completed events from a previous shift.
func clearedAWS(events []AWSEvent, now time.Time) []int {
	start := tourStartAt(now)
	ids := []int{}
	for _, e := range events {
		if !e.EndAt.After(start) {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

// PurgeAWS deletes a crew's events that ended before the tour on duty at now
// started. Shift History calls it once those shifts are recorded, so an event
// is never deleted before it's in the history.
func PurgeAWS(db *gorm.DB, circleID int, now time.Time) error {
	var all []AWSEvent
	if err := db.Where("circle_id = ?", circleID).Find(&all).Error; err != nil {
		return err
	}
	old := clearedAWS(all, now)
	if len(old) == 0 {
		return nil
	}
	return db.Where("circle_id = ? AND id IN ?", circleID, old).Delete(&AWSEvent{}).Error
}

// AWSDoorNames maps a crew's door keys (removed doors too) to their names.
func AWSDoorNames(db *gorm.DB, circleID int) (map[string]string, error) {
	doors, err := loadDoors(db, circleID)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, d := range doors {
		names[d.Key] = d.Label
	}
	return names, nil
}

// loadAWS returns the crew's events, leaving out completed ones from earlier
// shifts (Shift History deletes those once they're recorded).
func loadAWS(db *gorm.DB, circleID int, now time.Time) ([]AWSEvent, error) {
	var all []AWSEvent
	if err := db.Where("circle_id = ?", circleID).Find(&all).Error; err != nil {
		return nil, err
	}
	gone := map[int]bool{}
	for _, id := range clearedAWS(all, now) {
		gone[id] = true
	}
	events := []AWSEvent{}
	for _, e := range all {
		if !gone[e.ID] {
			e.StartAt = e.StartAt.UTC()
			e.EndAt = e.EndAt.UTC()
			events = append(events, e)
		}
	}
	sort.SliceStable(events, func(i, j int) bool {
		if !events[i].StartAt.Equal(events[j].StartAt) {
			return events[i].StartAt.Before(events[j].StartAt)
		}
		return events[i].ID < events[j].ID
	})
	return events, nil
}

func (h *Handler) listAWS(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	events, err := loadAWS(h.db.WithContext(c), user.CircleID, time.Now())
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading AWS events"})
		return
	}
	c.JSON(200, gin.H{"res": events})
}

type awsReq struct {
	Door    string    `json:"door"`
	StartAt time.Time `json:"startAt"`
	EndAt   time.Time `json:"endAt"`
}

// awsCreateReq is either one event (door, startAt, endAt) or several in
// events, from the rows of the AWS page's add form.
type awsCreateReq struct {
	awsReq
	Events []awsReq `json:"events"`
}

// buildAWSEvents checks every row and returns the events to save, or the
// first problem ("Row 2: Pick a door" when there's more than one row).
// Nothing is saved unless every row is good.
func buildAWSEvents(rows []awsReq, now time.Time, doors map[string]bool, circleID, userID int) ([]AWSEvent, error) {
	if len(rows) == 0 {
		return nil, errors.New("Add at least one event")
	}
	if len(rows) > maxAWSBatch {
		return nil, errors.New("Add at most 20 events at a time")
	}
	events := make([]AWSEvent, 0, len(rows))
	for i, r := range rows {
		if err := validateAWS(r.Door, r.StartAt, r.EndAt, now, doors); err != nil {
			if len(rows) > 1 {
				return nil, errors.New("Row " + strconv.Itoa(i+1) + ": " + err.Error())
			}
			return nil, err
		}
		events = append(events, AWSEvent{
			CircleID:  circleID,
			Door:      r.Door,
			StartAt:   r.StartAt.UTC(),
			EndAt:     r.EndAt.UTC(),
			CreatedBy: userID,
			CreatedAt: now.UTC(),
		})
	}
	return events, nil
}

func (h *Handler) createAWS(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	var req awsCreateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	batch := req.Events != nil
	rows := req.Events
	if !batch {
		rows = []awsReq{req.awsReq}
	}
	db := h.db.WithContext(c)
	doors, err := activeDoors(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading doors"})
		return
	}
	events, err := buildAWSEvents(rows, time.Now(), doors, user.CircleID, user.ID)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if err := db.Create(&events).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving AWS event"})
		return
	}
	if batch {
		c.JSON(200, gin.H{"res": events})
		return
	}
	c.JSON(200, gin.H{"res": events[0]})
}

func (h *Handler) deleteAWS(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid event"})
		return
	}
	res := h.db.WithContext(c).Where("circle_id = ? AND id = ?", user.CircleID, id).Delete(&AWSEvent{})
	if res.Error != nil {
		c.JSON(500, gin.H{"error": "Error deleting AWS event"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(404, gin.H{"error": "That event is already gone"})
		return
	}
	c.JSON(200, gin.H{"res": id})
}

func AWSRoutes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/aws")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("", h.listAWS)
		g.POST("", h.createAWS)
		g.DELETE("/:id", h.deleteAWS)
	}
	// AWS settings (aws_settings.go). GET is for everyone on the crew; the
	// rest is admins only.
	sg := r.Group("api/v1/crewtak/aws-settings")
	sg.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		sg.GET("", h.getAWSSettings)
		sg.PUT("", h.putAWSWindow)
		sg.POST("/doors", h.addAWSDoor)
		sg.POST("/doors/order", h.reorderAWSDoors)
		sg.PUT("/doors/:key", h.renameAWSDoor)
		sg.DELETE("/doors/:key", h.removeAWSDoor)
	}
}
