// Package garbage is the Regulated Garbage module (/garbage): international
// flights whose garbage the crew has to handle. Each arrival has a date and
// time, where the flight is coming from, an optional note and an optional
// file (the notice email, as a PDF or picture).
//
// An arrival is crossed out when someone taps Done, or by itself a set number
// of hours after it lands. Once its shift is over it drops off the list (when
// it's done) and stays on in Shift History; the row is never deleted then,
// because the history links to its file.
package garbage

import (
	"context"
	"sort"
	"strconv"
	"time"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/resources"
	"donetick.com/core/internal/crewtak/shiftinfo"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Arrival is one flight.
type Arrival struct {
	ID         int        `gorm:"primary_key"`
	CircleID   int        `gorm:"column:circle_id;not null;index"`
	ArrivalAt  time.Time  `gorm:"column:arrival_at;not null"`
	Origin     string     `gorm:"column:origin;size:60;not null"`
	Note       string     `gorm:"column:note;size:255"`
	DoneAt     *time.Time `gorm:"column:done_at"` // someone tapped Done
	DoneBy     int        `gorm:"column:done_by"`
	FileKey    string     `gorm:"column:file_key;size:255"`
	FileName   string     `gorm:"column:file_name;size:200"`
	FileSize   int64      `gorm:"column:file_size"`
	UploadedAt *time.Time `gorm:"column:uploaded_at"`
	CreatedBy  int        `gorm:"column:created_by"`
	CreatedAt  time.Time  `gorm:"column:created_at"`
	UpdatedBy  int        `gorm:"column:updated_by"`
	UpdatedAt  time.Time  `gorm:"column:updated_at"`
}

func (Arrival) TableName() string { return "crewtak_garbage" }

// Settings: one row per crew once an admin changes something.
type Settings struct {
	CircleID       int       `gorm:"column:circle_id;primaryKey;autoIncrement:false"`
	DoneAfterHours int       `gorm:"column:done_after_hours;not null"`
	UpdatedBy      int       `gorm:"column:updated_by"`
	UpdatedAt      time.Time `gorm:"column:updated_at"`
}

func (Settings) TableName() string { return "crewtak_garbage_settings" }

type Handler struct {
	db     *gorm.DB
	store  resources.FileStore
	secret []byte
	now    func() time.Time
}

func NewHandler(db *gorm.DB, store resources.FileStore, cfg *config.Config) *Handler {
	return &Handler{db: db, store: store, secret: []byte(cfg.Jwt.Secret), now: func() time.Time { return time.Now().UTC() }}
}

// The notice email comes as a PDF or a screenshot / photo.
var fileTypes = []string{"pdf", "image"}

const linkScope = "crewtak-garbage"

// FileView is an uploaded file with its links.
type FileView struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Size        int64  `json:"size"`
	URL         string `json:"url"`
	DownloadURL string `json:"downloadUrl"`
}

type arrivalView struct {
	ID         int       `json:"id"`
	ArrivalAt  time.Time `json:"arrivalAt"`
	Origin     string    `json:"origin"`
	Note       string    `json:"note"`
	DoneAt     time.Time `json:"doneAt"`     // when it is, or will be, crossed out
	Tapped     bool      `json:"tapped"`     // someone tapped Done (rather than by itself)
	DoneByName string    `json:"doneByName"` // who tapped it
	Locked     bool      `json:"locked"`     // from a shift that's in Shift History
	File       *FileView `json:"file"`
}

func (h *Handler) fileView(a Arrival) *FileView {
	if a.FileKey == "" {
		return nil
	}
	now := h.now()
	link := func(dl bool) string {
		return resources.SignedFileLink(h.secret, linkScope, "/crewtak/garbage-files", a.ID, now, dl)
	}
	return &FileView{
		Name: a.FileName, Kind: resources.FileKind(a.FileName), Size: a.FileSize,
		URL: link(false), DownloadURL: link(true),
	}
}

// Files returns the uploaded files of the given arrivals, by arrival id (for
// Shift History).
func (h *Handler) Files(db *gorm.DB, circleID int, ids []int) (map[int]*FileView, error) {
	out := map[int]*FileView{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []Arrival
	if err := db.Where("circle_id = ? AND id IN ?", circleID, ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, a := range rows {
		if f := h.fileView(a); f != nil {
			out[a.ID] = f
		}
	}
	return out, nil
}

// DoneAfter is how many hours after landing a crew's arrivals cross
// themselves out.
func DoneAfter(db *gorm.DB, circleID int) (int, error) {
	var rows []Settings
	if err := db.Where("circle_id = ?", circleID).Limit(1).Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return DefaultDoneAfterHours, nil
	}
	return rows[0].DoneAfterHours, nil
}

// Done is when an arrival is crossed out, and whether someone tapped it.
func (a Arrival) Done(afterHours int) (time.Time, bool) {
	return doneTime(a.ArrivalAt, a.DoneAt, afterHours)
}

// Arrivals returns all of a crew's arrivals, earliest first.
func Arrivals(db *gorm.DB, circleID int) ([]Arrival, error) {
	rows := []Arrival{}
	if err := db.Where("circle_id = ?", circleID).Find(&rows).Error; err != nil {
		return nil, err
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].ArrivalAt.Equal(rows[j].ArrivalAt) {
			return rows[i].ArrivalAt.Before(rows[j].ArrivalAt)
		}
		return rows[i].ID < rows[j].ID
	})
	return rows, nil
}

func currentUser(c *gin.Context) (*uModel.UserDetails, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
	}
	return user, ok
}

// respond sends the whole list, which every change returns.
func (h *Handler) respond(c *gin.Context, db *gorm.DB, user *uModel.UserDetails) {
	hours, err := DoneAfter(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading regulated garbage"})
		return
	}
	rows, err := Arrivals(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading regulated garbage"})
		return
	}
	start := shiftinfo.TourStartAt(h.now())
	ids := []int{}
	for _, a := range rows {
		ids = append(ids, a.DoneBy)
	}
	names := resources.UserNames(db, ids)
	list := []arrivalView{}
	for _, a := range rows {
		done, tapped := a.Done(hours)
		if !onList(a.ArrivalAt, done, start) {
			continue
		}
		v := arrivalView{
			ID: a.ID, ArrivalAt: a.ArrivalAt.UTC(), Origin: a.Origin, Note: a.Note,
			DoneAt: done.UTC(), Tapped: tapped, Locked: a.ArrivalAt.Before(start), File: h.fileView(a),
		}
		if tapped {
			v.DoneByName = names[a.DoneBy]
		}
		list = append(list, v)
	}
	c.JSON(200, gin.H{"res": list, "doneAfterHours": hours, "canEditSettings": resources.IsAdmin(db, user)})
}

func (h *Handler) list(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	h.respond(c, h.db.WithContext(c), user)
}

func (h *Handler) create(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	var req struct {
		Events []fields `json:"events"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	now := h.now()
	rows, err := normalizeAll(req.Events, shiftinfo.TourStartAt(now))
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	list := make([]Arrival, 0, len(rows))
	for _, f := range rows {
		list = append(list, Arrival{
			CircleID: user.CircleID, ArrivalAt: f.ArrivalAt, Origin: f.Origin, Note: f.Note,
			CreatedBy: user.ID, CreatedAt: now, UpdatedBy: user.ID, UpdatedAt: now,
		})
	}
	if err := h.db.WithContext(c).Create(&list).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving"})
		return
	}
	// The page uploads each row's file next, so it needs the ids in order.
	ids := []int{}
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	c.JSON(200, gin.H{"ids": ids})
}

const lockedMsg = "That shift is already in Shift History, so this can't be changed"

// find loads the arrival in the URL. unlocked: refuse one whose shift is over.
func (h *Handler) find(c *gin.Context, db *gorm.DB, user *uModel.UserDetails, unlocked bool) (*Arrival, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid arrival"})
		return nil, false
	}
	var a Arrival
	if err := db.Where("circle_id = ? AND id = ?", user.CircleID, id).First(&a).Error; err != nil {
		c.JSON(404, gin.H{"error": "That arrival is already gone"})
		return nil, false
	}
	if unlocked && h.locked(a) {
		c.JSON(409, gin.H{"error": lockedMsg})
		return nil, false
	}
	return &a, true
}

func (h *Handler) locked(a Arrival) bool {
	return a.ArrivalAt.Before(shiftinfo.TourStartAt(h.now()))
}

func (h *Handler) save(c *gin.Context, db *gorm.DB, user *uModel.UserDetails, a *Arrival, changes map[string]interface{}) bool {
	changes["updated_by"] = user.ID
	changes["updated_at"] = h.now()
	if err := db.Model(&Arrival{}).Where("id = ?", a.ID).Updates(changes).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving"})
		return false
	}
	return true
}

func (h *Handler) update(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	var req fields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	db := h.db.WithContext(c)
	a, ok := h.find(c, db, user, true)
	if !ok {
		return
	}
	f, err := normalize(req, shiftinfo.TourStartAt(h.now()))
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if h.save(c, db, user, a, map[string]interface{}{"arrival_at": f.ArrivalAt, "origin": f.Origin, "note": f.Note}) {
		h.respond(c, db, user)
	}
}

// setDone crosses an arrival out, or puts it back ({done: false}). It can't be
// put back once its time to cross itself out has passed.
func (h *Handler) setDone(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	var req struct {
		Done bool `json:"done"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	db := h.db.WithContext(c)
	a, ok := h.find(c, db, user, false)
	if !ok {
		return
	}
	changes := map[string]interface{}{"done_at": nil, "done_by": 0}
	if req.Done {
		if a.DoneAt != nil { // someone else got there first; keep theirs
			h.respond(c, db, user)
			return
		}
		changes = map[string]interface{}{"done_at": h.now(), "done_by": user.ID}
	}
	if h.save(c, db, user, a, changes) {
		h.respond(c, db, user)
	}
}

func (h *Handler) remove(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	a, ok := h.find(c, db, user, true)
	if !ok {
		return
	}
	if err := db.Delete(a).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error deleting"})
		return
	}
	h.dropFile(a.FileKey)
	h.respond(c, db, user)
}

func (h *Handler) dropFile(key string) {
	if key != "" {
		_ = h.store.Delete(context.Background(), []string{key})
	}
}

// upload adds the notice email, or replaces it. Once the shift is in Shift
// History a missing file can still be added, but not swapped.
func (h *Handler) upload(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	a, ok := h.find(c, db, user, false)
	if !ok {
		return
	}
	if a.FileKey != "" && h.locked(*a) {
		c.JSON(409, gin.H{"error": lockedMsg})
		return
	}
	resources.LimitUpload(c)
	file, ok := resources.SaveUpload(c, h.store, "crewtak/garbage/"+strconv.Itoa(user.CircleID), fileTypes)
	if !ok {
		return
	}
	if !h.save(c, db, user, a, map[string]interface{}{
		"file_key": file.Key, "file_name": file.Name, "file_size": file.Size, "uploaded_at": h.now(),
	}) {
		h.dropFile(file.Key)
		return
	}
	h.dropFile(a.FileKey)
	h.respond(c, db, user)
}

func (h *Handler) removeFile(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	a, ok := h.find(c, db, user, true)
	if !ok {
		return
	}
	if h.save(c, db, user, a, map[string]interface{}{"file_key": "", "file_name": "", "file_size": 0, "uploaded_at": nil}) {
		h.dropFile(a.FileKey)
		h.respond(c, db, user)
	}
}

// serveFile opens a signed link from the list; a browser tab can't send the
// login token, so the signature is the check.
func (h *Handler) serveFile(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid file"})
		return
	}
	if !resources.ValidFileLink(h.secret, linkScope, id, c.Query("exp"), c.Query("sig"), h.now()) {
		c.JSON(403, gin.H{"error": "This link has expired. Open the file again from CrewTAK."})
		return
	}
	var a Arrival
	if err := h.db.WithContext(c).Where("id = ?", id).First(&a).Error; err != nil || a.FileKey == "" {
		c.JSON(404, gin.H{"error": "That file is gone"})
		return
	}
	at := a.CreatedAt
	if a.UploadedAt != nil {
		at = *a.UploadedAt
	}
	resources.ServeStored(c, h.store, a.FileKey, a.FileName, at, a.FileSize)
}

func (h *Handler) putSettings(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	if !resources.IsAdmin(db, user) {
		c.JSON(403, gin.H{"error": "Only admins can change Regulated Garbage settings"})
		return
	}
	var req struct {
		DoneAfterHours int `json:"doneAfterHours"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Enter a whole number of hours"})
		return
	}
	if err := checkDoneAfter(req.DoneAfterHours); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	row := Settings{CircleID: user.CircleID, DoneAfterHours: req.DoneAfterHours, UpdatedBy: user.ID, UpdatedAt: h.now()}
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "circle_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"done_after_hours", "updated_by", "updated_at"}),
	}).Create(&row).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving"})
		return
	}
	h.respond(c, db, user)
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	register(r, h, multiAuthMiddleware.MiddlewareFunc())
}

func register(r *gin.Engine, h *Handler, authed gin.HandlerFunc) {
	g := r.Group("api/v1/crewtak/garbage")
	g.Use(authed)
	{
		g.GET("", h.list)
		g.POST("", h.create)
		g.PUT("/:id", h.update)
		g.DELETE("/:id", h.remove)
		g.POST("/:id/done", h.setDone)
		g.POST("/:id/file", h.upload)
		g.DELETE("/:id/file", h.removeFile)
	}
	sg := r.Group("api/v1/crewtak/garbage-settings")
	sg.Use(authed)
	sg.PUT("", h.putSettings)
	// Signed links only (see serveFile).
	r.GET("api/v1/crewtak/garbage-files/:id", h.serveFile)
}
