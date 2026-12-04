package shiftinfo

// AWS settings, opened from the gear on the AWS page (crew admins and the
// original account only):
//
//   - The doors an event can be for: add, rename, reorder, remove. Each crew
//     starts with StartingAWSDoors the first time AWS is used. Removing a door
//     only takes it off the picker; events already booked on it keep showing
//     its name. Adding a door with the name of a removed one brings it back.
//   - Earliest event start / latest event end (station time, the same every
//     day). Blank = no limit. Events outside the window are still allowed;
//     the AWS page just makes the person confirm it was intentional. Nothing
//     is logged.

import (
	"errors"
	"strings"
	"time"

	auth "donetick.com/core/internal/auth"
	cModel "donetick.com/core/internal/circle/model"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AWSDoor is one door on a crew's list.
type AWSDoor struct {
	ID        int       `json:"-" gorm:"primary_key"`
	CircleID  int       `json:"-" gorm:"column:circle_id;not null;uniqueIndex:idx_crewtak_aws_door"`
	Key       string    `json:"key" gorm:"column:door_key;size:32;not null;uniqueIndex:idx_crewtak_aws_door"`
	Label     string    `json:"label" gorm:"column:label;size:64;not null"`
	Position  int       `json:"position" gorm:"column:position;not null;default:0"`
	Removed   bool      `json:"removed" gorm:"column:removed;not null;default:false"`
	UpdatedBy int       `json:"-" gorm:"column:updated_by"`
	UpdatedAt time.Time `json:"-" gorm:"column:updated_at"`
}

func (AWSDoor) TableName() string { return "crewtak_aws_doors" }

// AWSSettings holds a crew's AWS window. The row also marks that the crew got
// its starting doors, so removed doors never come back on their own.
type AWSSettings struct {
	CircleID      int       `json:"-" gorm:"column:circle_id;primaryKey;autoIncrement:false"`
	EarliestStart string    `json:"earliestStart" gorm:"column:earliest_start;size:4;not null;default:''"`
	LatestEnd     string    `json:"latestEnd" gorm:"column:latest_end;size:4;not null;default:''"`
	SeededAt      time.Time `json:"-" gorm:"column:seeded_at"`
	UpdatedBy     int       `json:"-" gorm:"column:updated_by"`
	UpdatedAt     time.Time `json:"-" gorm:"column:updated_at"`
}

func (AWSSettings) TableName() string { return "crewtak_aws_settings" }

// ensureAWS gives a crew its starting doors and settings row the first time
// AWS is used, and returns the settings.
func ensureAWS(db *gorm.DB, circleID int) (*AWSSettings, error) {
	var s AWSSettings
	err := db.Where("circle_id = ?", circleID).First(&s).Error
	if err == nil {
		return &s, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	now := time.Now().UTC()
	rows := make([]AWSDoor, 0, len(StartingAWSDoors))
	for i, d := range StartingAWSDoors {
		rows = append(rows, AWSDoor{CircleID: circleID, Key: d.Key, Label: d.Label, Position: i, UpdatedAt: now})
	}
	// Two pages loading at once may both try; the unique keys keep one set.
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
		return nil, err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&AWSSettings{CircleID: circleID, SeededAt: now, UpdatedAt: now}).Error; err != nil {
		return nil, err
	}
	if err := db.Where("circle_id = ?", circleID).First(&s).Error; err != nil {
		return nil, err
	}
	return &s, nil
}

// loadDoors returns every door (removed ones too, last), in page order.
func loadDoors(db *gorm.DB, circleID int) ([]AWSDoor, error) {
	if _, err := ensureAWS(db, circleID); err != nil {
		return nil, err
	}
	list := []AWSDoor{}
	err := db.Where("circle_id = ?", circleID).Order("removed, position, id").Find(&list).Error
	return list, err
}

// activeDoors is the set of door keys a new event can use.
func activeDoors(db *gorm.DB, circleID int) (map[string]bool, error) {
	list, err := loadDoors(db, circleID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, d := range list {
		if !d.Removed {
			out[d.Key] = true
		}
	}
	return out, nil
}

// isAWSAdmin: the original account and crew admins.
func isAWSAdmin(db *gorm.DB, user *uModel.UserDetails) bool {
	if user.UserType == uModel.UserTypeParent {
		return true
	}
	var role string
	err := db.Model(&cModel.UserCircle{}).Select("role").
		Where("circle_id = ? AND user_id = ?", user.CircleID, user.ID).Scan(&role).Error
	return err == nil && role == string(cModel.UserRoleAdmin)
}

const notAdminMsg = "Only admins can change AWS settings"

// adminUser returns the signed-in user if they may change AWS settings,
// writing the error response itself otherwise.
func (h *Handler) adminUser(c *gin.Context) (*uModel.UserDetails, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return nil, false
	}
	if !isAWSAdmin(h.db.WithContext(c), user) {
		c.JSON(403, gin.H{"error": notAdminMsg})
		return nil, false
	}
	return user, true
}

func (h *Handler) awsSettingsBody(c *gin.Context, user *uModel.UserDetails) (gin.H, error) {
	db := h.db.WithContext(c)
	s, err := ensureAWS(db, user.CircleID)
	if err != nil {
		return nil, err
	}
	doors, err := loadDoors(db, user.CircleID)
	if err != nil {
		return nil, err
	}
	return gin.H{
		"doors":           doors,
		"earliestStart":   s.EarliestStart,
		"latestEnd":       s.LatestEnd,
		"canEditSettings": isAWSAdmin(db, user),
	}, nil
}

func (h *Handler) sendAWSSettings(c *gin.Context, user *uModel.UserDetails) {
	body, err := h.awsSettingsBody(c, user)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading AWS settings"})
		return
	}
	c.JSON(200, body)
}

// getAWSSettings: everyone on the crew (the AWS page needs the doors and the
// window); canEditSettings says whether to show the gear.
func (h *Handler) getAWSSettings(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	h.sendAWSSettings(c, user)
}

type awsWindowReq struct {
	EarliestStart string `json:"earliestStart"`
	LatestEnd     string `json:"latestEnd"`
}

func (h *Handler) putAWSWindow(c *gin.Context) {
	user, ok := h.adminUser(c)
	if !ok {
		return
	}
	var req awsWindowReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	earliest, err := normalizeClock(req.EarliestStart)
	if err != nil {
		c.JSON(400, gin.H{"error": "Earliest event start: " + err.Error()})
		return
	}
	latest, err := normalizeClock(req.LatestEnd)
	if err != nil {
		c.JSON(400, gin.H{"error": "Latest event end: " + err.Error()})
		return
	}
	db := h.db.WithContext(c)
	if _, err := ensureAWS(db, user.CircleID); err != nil {
		c.JSON(500, gin.H{"error": "Error saving AWS settings"})
		return
	}
	err = db.Model(&AWSSettings{}).Where("circle_id = ?", user.CircleID).Updates(map[string]interface{}{
		"earliest_start": earliest, "latest_end": latest, "updated_by": user.ID, "updated_at": time.Now().UTC(),
	}).Error
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving AWS settings"})
		return
	}
	h.sendAWSSettings(c, user)
}

type doorReq struct {
	Label string `json:"label"`
}

// labelTaken says whether another door still on the list has this name.
func labelTaken(doors []AWSDoor, label, exceptKey string) bool {
	for _, d := range doors {
		if !d.Removed && d.Key != exceptKey && strings.EqualFold(d.Label, label) {
			return true
		}
	}
	return false
}

func (h *Handler) addAWSDoor(c *gin.Context) {
	user, ok := h.adminUser(c)
	if !ok {
		return
	}
	var req doorReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	label, err := normalizeDoorLabel(req.Label)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	db := h.db.WithContext(c)
	doors, err := loadDoors(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading doors"})
		return
	}
	if labelTaken(doors, label, "") {
		c.JSON(400, gin.H{"error": "There's already a door called " + label})
		return
	}
	last := -1
	taken := map[string]bool{}
	var revive *AWSDoor
	for i, d := range doors {
		taken[d.Key] = true
		if !d.Removed && d.Position > last {
			last = d.Position
		}
		if d.Removed && revive == nil && strings.EqualFold(d.Label, label) {
			revive = &doors[i]
		}
	}
	now := time.Now().UTC()
	if revive != nil {
		// Same name as a removed door: bring it back so its old events match.
		err = db.Model(&AWSDoor{}).Where("id = ?", revive.ID).Updates(map[string]interface{}{
			"label": label, "removed": false, "position": last + 1, "updated_by": user.ID, "updated_at": now,
		}).Error
	} else {
		err = db.Create(&AWSDoor{
			CircleID: user.CircleID, Key: doorKeyFor(label, taken), Label: label,
			Position: last + 1, UpdatedBy: user.ID, UpdatedAt: now,
		}).Error
	}
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving door"})
		return
	}
	h.sendAWSSettings(c, user)
}

// findDoor loads a door still on the list, writing a 404 if there isn't one.
func findDoor(c *gin.Context, db *gorm.DB, circleID int, key string) ([]AWSDoor, *AWSDoor, bool) {
	doors, err := loadDoors(db, circleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading doors"})
		return nil, nil, false
	}
	for i, d := range doors {
		if d.Key == key && !d.Removed {
			return doors, &doors[i], true
		}
	}
	c.JSON(404, gin.H{"error": "That door isn't on the list"})
	return nil, nil, false
}

func (h *Handler) renameAWSDoor(c *gin.Context) {
	user, ok := h.adminUser(c)
	if !ok {
		return
	}
	var req doorReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	label, err := normalizeDoorLabel(req.Label)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	db := h.db.WithContext(c)
	doors, door, ok := findDoor(c, db, user.CircleID, c.Param("key"))
	if !ok {
		return
	}
	if labelTaken(doors, label, door.Key) {
		c.JSON(400, gin.H{"error": "There's already a door called " + label})
		return
	}
	err = db.Model(&AWSDoor{}).Where("id = ?", door.ID).Updates(map[string]interface{}{
		"label": label, "updated_by": user.ID, "updated_at": time.Now().UTC(),
	}).Error
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving door"})
		return
	}
	h.sendAWSSettings(c, user)
}

func (h *Handler) removeAWSDoor(c *gin.Context) {
	user, ok := h.adminUser(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	doors, door, ok := findDoor(c, db, user.CircleID, c.Param("key"))
	if !ok {
		return
	}
	left := 0
	for _, d := range doors {
		if !d.Removed {
			left++
		}
	}
	if left <= 1 {
		c.JSON(400, gin.H{"error": "Keep at least one door on the list"})
		return
	}
	err := db.Model(&AWSDoor{}).Where("id = ?", door.ID).Updates(map[string]interface{}{
		"removed": true, "updated_by": user.ID, "updated_at": time.Now().UTC(),
	}).Error
	if err != nil {
		c.JSON(500, gin.H{"error": "Error removing door"})
		return
	}
	h.sendAWSSettings(c, user)
}

type doorOrderReq struct {
	Keys []string `json:"keys"`
}

func (h *Handler) reorderAWSDoors(c *gin.Context) {
	user, ok := h.adminUser(c)
	if !ok {
		return
	}
	var req doorOrderReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	db := h.db.WithContext(c)
	doors, err := loadDoors(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading doors"})
		return
	}
	active := map[string]int{}
	for _, d := range doors {
		if !d.Removed {
			active[d.Key] = d.ID
		}
	}
	seen := map[string]bool{}
	for _, k := range req.Keys {
		if _, ok := active[k]; !ok || seen[k] {
			c.JSON(400, gin.H{"error": "The door list changed. Reload and try again."})
			return
		}
		seen[k] = true
	}
	if len(seen) != len(active) {
		c.JSON(400, gin.H{"error": "The door list changed. Reload and try again."})
		return
	}
	now := time.Now().UTC()
	err = db.Transaction(func(tx *gorm.DB) error {
		for i, k := range req.Keys {
			if err := tx.Model(&AWSDoor{}).Where("id = ?", active[k]).Updates(map[string]interface{}{
				"position": i, "updated_by": user.ID, "updated_at": now,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving the order"})
		return
	}
	h.sendAWSSettings(c, user)
}
