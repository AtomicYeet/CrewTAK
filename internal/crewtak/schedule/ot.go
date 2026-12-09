package schedule

// Schedule module: the OT log and the force list built from it.
//
// Every OT entry is one person, one workday (07:00–07:00), a number of hours
// and a kind: OT, OT Forced or Hold. A holdover is sent as HOLDOVER with the
// hours past the end of the person's own shift and is classified here (under
// 4 h Hold, 4 h or more OT Forced; SOG A22). The force list ranks the A/B/C
// crew by this year's hours (see forcelist).
//
// Everyone on the crew can see the list and the log. Crew admins and managers
// (and the account owner) can add or delete entries and load or clear the
// made-up test entries used until the real 2026 numbers are in.

import (
	"errors"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // station time zone even if the image has no zoneinfo
	"unicode/utf8"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	cModel "donetick.com/core/internal/circle/model"
	"donetick.com/core/internal/crewtak/schedule/forcelist"
	"donetick.com/core/internal/email"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	stationTZ   = "America/Chicago"
	maxNoteLen  = 200
	maxEntryMin = 48 * 60
)

type OTEntry struct {
	ID        int       `json:"id" gorm:"primary_key"`
	CircleID  int       `json:"-" gorm:"column:circle_id;not null;index"`
	UserID    int       `json:"userId" gorm:"column:user_id;not null;index"`
	WorkDate  string    `json:"workDate" gorm:"column:work_date;size:10;not null;index"`
	StartTime string    `json:"startTime" gorm:"column:start_time;size:5"`
	Minutes   int       `json:"minutes" gorm:"column:minutes;not null"`
	Kind      string    `json:"kind" gorm:"column:kind;size:12;not null"`
	Note      string    `json:"note" gorm:"column:note;size:200"`
	IsTest    bool      `json:"isTest" gorm:"column:is_test;not null;default:false;index"`
	CreatedBy int       `json:"createdBy" gorm:"column:created_by"`
	CreatedAt time.Time `json:"createdAt" gorm:"column:created_at"`
}

func (OTEntry) TableName() string { return "crewtak_ot_entries" }

type Handler struct {
	db   *gorm.DB
	mail *mailer
}

// NewHandler takes the server's email sender for the optional "you're now #1"
// email. It counts as ready when the config has an email host (SMTP) or key
// (SMTP2Go) and a from address.
func NewHandler(db *gorm.DB, sender email.Sender, cfg *config.Config) *Handler {
	ec := cfg.EmailConfig
	ready := ec.Email != "" && (ec.Host != "" || (ec.Provider == "smtp2go" && ec.Key != ""))
	return &Handler{db: db, mail: &mailer{send: sender, ready: ready, appHost: ec.AppHost}}
}

func stationNow() time.Time {
	if loc, err := time.LoadLocation(stationTZ); err == nil {
		return time.Now().In(loc)
	}
	return time.Now()
}

// --- validation --------------------------------------------------------------

type otReq struct {
	UserID    int     `json:"userId"`
	WorkDate  string  `json:"workDate"`
	StartTime string  `json:"startTime"`
	Hours     float64 `json:"hours"`
	Kind      string  `json:"kind"`
	Note      string  `json:"note"`
}

var startTimeRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// normalizeOT checks a new entry and returns it ready to save (no IDs yet).
// now is station time, used to keep dates sensible.
func normalizeOT(req otReq, now time.Time) (OTEntry, error) {
	kind := strings.ToUpper(strings.TrimSpace(req.Kind))
	if req.UserID <= 0 {
		return OTEntry{}, errors.New("Pick who worked it")
	}
	day, ok := forcelist.ParseWorkDate(req.WorkDate)
	if !ok {
		return OTEntry{}, errors.New("Date must be a real date (YYYY-MM-DD)")
	}
	if day.Year() < 2000 || day.Year() > now.Year()+1 {
		return OTEntry{}, errors.New("Date is out of range")
	}
	if math.IsNaN(req.Hours) || req.Hours <= 0 {
		return OTEntry{}, errors.New("Hours must be more than 0")
	}
	minutes := int(math.Round(req.Hours * 60))
	if minutes < 1 || minutes > maxEntryMin {
		return OTEntry{}, errors.New("Hours must be between 0 and 48")
	}
	switch kind {
	case forcelist.KindHoldover:
		kind = forcelist.ClassifyHoldover(minutes)
	case forcelist.KindOT, forcelist.KindForced, forcelist.KindHold:
	default:
		return OTEntry{}, errors.New("Unknown kind of OT")
	}
	start := strings.TrimSpace(req.StartTime)
	if start != "" && !startTimeRe.MatchString(start) {
		return OTEntry{}, errors.New("Start time must be 24-hour HH:MM")
	}
	note := strings.Join(strings.Fields(req.Note), " ")
	if utf8.RuneCountInString(note) > maxNoteLen {
		return OTEntry{}, errors.New("Note is too long (200 characters max)")
	}
	return OTEntry{
		UserID:    req.UserID,
		WorkDate:  day.Format("2006-01-02"),
		StartTime: start,
		Minutes:   minutes,
		Kind:      kind,
		Note:      note,
	}, nil
}

// --- data --------------------------------------------------------------------

type personRow struct {
	ID          int
	DisplayName string
	Username    string
	CrewShift   string
	CrewRank    string
	HireDate    string
	UserType    int
}

// loadPeople returns the crew logins (not the original owner account).
func loadPeople(db *gorm.DB, circleID int) ([]forcelist.Person, error) {
	rows := []personRow{}
	err := db.Table("user_circles uc").
		Select("u.id AS id, u.display_name AS display_name, u.username AS username, u.crew_shift AS crew_shift, u.crew_rank AS crew_rank, u.hire_date AS hire_date, u.user_type AS user_type").
		Joins("JOIN users u ON u.id = uc.user_id").
		Where("uc.circle_id = ?", circleID).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	people := []forcelist.Person{}
	for _, r := range rows {
		if r.UserType == int(uModel.UserTypeParent) {
			continue
		}
		name := r.DisplayName
		if name == "" {
			name = r.Username
		}
		people = append(people, forcelist.Person{
			ID: r.ID, Name: name, Shift: r.CrewShift, Rank: r.CrewRank, HireDate: r.HireDate,
		})
	}
	return people, nil
}

func yearPrefix(year int) string { return strconv.Itoa(year) + "-" }

// loadEntries returns the crew's entries for year (all years when 0), newest
// workday first.
func loadEntries(db *gorm.DB, circleID, year int) ([]OTEntry, error) {
	q := db.Where("circle_id = ?", circleID)
	if year > 0 {
		q = q.Where("work_date LIKE ?", yearPrefix(year)+"%")
	}
	list := []OTEntry{}
	if err := q.Find(&list).Error; err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].WorkDate != list[j].WorkDate {
			return list[i].WorkDate > list[j].WorkDate
		}
		return list[i].ID > list[j].ID
	})
	return list, nil
}

func toRuleEntries(list []OTEntry) []forcelist.Entry {
	out := make([]forcelist.Entry, 0, len(list))
	for _, e := range list {
		out = append(out, forcelist.Entry{UserID: e.UserID, WorkDate: e.WorkDate, Minutes: e.Minutes, Kind: e.Kind})
	}
	return out
}

// replaceTestEntries removes the crew's test entries and writes new ones.
func replaceTestEntries(db *gorm.DB, circleID, by int, people []forcelist.Person, now time.Time) (int, error) {
	made := forcelist.TestEntries(people, now)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("circle_id = ? AND is_test = ?", circleID, true).Delete(&OTEntry{}).Error; err != nil {
			return err
		}
		stamp := now.UTC()
		for _, e := range made {
			row := OTEntry{
				CircleID: circleID, UserID: e.UserID, WorkDate: e.WorkDate, Minutes: e.Minutes,
				Kind: e.Kind, Note: "Test data", IsTest: true, CreatedBy: by, CreatedAt: stamp,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(made), nil
}

func clearTestEntries(db *gorm.DB, circleID int) (int64, error) {
	res := db.Where("circle_id = ? AND is_test = ?", circleID, true).Delete(&OTEntry{})
	return res.RowsAffected, res.Error
}

// --- access ------------------------------------------------------------------

// canManage: the original account owner, or a crew admin or manager.
func canManage(db *gorm.DB, user *uModel.UserDetails) bool {
	if user.UserType == uModel.UserTypeParent {
		return true
	}
	var role string
	err := db.Model(&cModel.UserCircle{}).Select("role").
		Where("circle_id = ? AND user_id = ?", user.CircleID, user.ID).Scan(&role).Error
	if err != nil {
		return false
	}
	return role == string(cModel.UserRoleAdmin) || role == string(cModel.UserRoleManager)
}

func (h *Handler) manager(c *gin.Context) (*uModel.UserDetails, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return nil, false
	}
	if !canManage(h.db.WithContext(c), user) {
		c.JSON(403, gin.H{"error": "Only crew admins and managers can change the OT log"})
		return nil, false
	}
	return user, true
}

// --- handlers ----------------------------------------------------------------

func queryYear(c *gin.Context, now time.Time) int {
	if y, err := strconv.Atoi(c.Query("year")); err == nil && y >= 2000 && y <= now.Year()+1 {
		return y
	}
	return now.Year()
}

func (h *Handler) forceList(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	db := h.db.WithContext(c)
	now := stationNow()
	year := queryYear(c, now)
	// Bring in anyone from the 2026 calendar who now has a matching login.
	importWaiting, _, err := ImportCalendar2026(c, h.db)
	if err != nil {
		importWaiting = nil
	}
	h.checkTopQuietly(user.CircleID)
	people, err := loadPeople(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading the crew"})
		return
	}
	entries, err := loadEntries(db, user.CircleID, year)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading the OT log"})
		return
	}
	testCount := 0
	for _, e := range entries {
		if e.IsTest {
			testCount++
		}
	}
	rows := forcelist.BuildForceList(people, toRuleEntries(entries), year)

	// The workday to check: ?date=YYYY-MM-DD, default tomorrow (station time).
	day, ok := forcelist.ParseWorkDate(c.Query("date"))
	if !ok {
		tomorrow := now.AddDate(0, 0, 1)
		day = time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 0, 0, 0, 0, time.UTC)
	}
	c.JSON(200, gin.H{"res": gin.H{
		"year":        year,
		"date":        day.Format("2006-01-02"),
		"onDuty":      forcelist.ShiftOnWorkday(day),
		"rows":        rows,
		"nextForced":  forcelist.NextForced(rows, day),
		"testEntries": testCount,
		// Calendar people with no matching login yet (empty when all loaded).
		"importWaiting": importWaiting,
		"canManage":     canManage(db, user),
	}})
}

func (h *Handler) listOT(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	list, err := loadEntries(h.db.WithContext(c), user.CircleID, queryYear(c, stationNow()))
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading the OT log"})
		return
	}
	c.JSON(200, gin.H{"res": list})
}

func (h *Handler) createOT(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	var req otReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	now := stationNow()
	entry, err := normalizeOT(req, now)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	db := h.db.WithContext(c)
	people, err := loadPeople(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading the crew"})
		return
	}
	found := false
	for _, p := range people {
		if p.ID == entry.UserID {
			found = true
			break
		}
	}
	if !found {
		c.JSON(400, gin.H{"error": "That person isn't on the crew"})
		return
	}
	entry.CircleID = user.CircleID
	entry.CreatedBy = user.ID
	entry.CreatedAt = now.UTC()
	if err := db.Create(&entry).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving the entry"})
		return
	}
	h.checkTopQuietly(user.CircleID)
	c.JSON(200, gin.H{"res": entry})
}

func (h *Handler) deleteOT(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid entry"})
		return
	}
	res := h.db.WithContext(c).Where("circle_id = ? AND id = ?", user.CircleID, id).Delete(&OTEntry{})
	if res.Error != nil {
		c.JSON(500, gin.H{"error": "Error deleting the entry"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(404, gin.H{"error": "That entry is already gone"})
		return
	}
	h.checkTopQuietly(user.CircleID)
	c.JSON(200, gin.H{"res": id})
}

func (h *Handler) loadTestData(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	people, err := loadPeople(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading the crew"})
		return
	}
	n, err := replaceTestEntries(db, user.CircleID, user.ID, people, stationNow())
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving test data"})
		return
	}
	c.JSON(200, gin.H{"res": gin.H{"added": n}})
}

func (h *Handler) clearTestData(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	n, err := clearTestEntries(h.db.WithContext(c), user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error clearing test data"})
		return
	}
	c.JSON(200, gin.H{"res": gin.H{"removed": n}})
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/schedule")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("/forcelist", h.forceList)
		g.GET("/ot", h.listOT)
		g.POST("/ot", h.createOT)
		g.DELETE("/ot/:id", h.deleteOT)
		g.POST("/test-data", h.loadTestData)
		g.DELETE("/test-data", h.clearTestData)
		g.GET("/top-log", h.topLog)
		g.GET("/settings", h.getSettings)
		g.PUT("/settings", h.putSettings)
	}
}
