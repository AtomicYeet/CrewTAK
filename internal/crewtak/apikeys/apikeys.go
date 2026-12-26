// Package apikeys is Settings → API Keys: keys for outside services that
// CrewTAK features use (server code gets one with Lookup). Admins only, reading included. Keys are
// stored encrypted (resources.SealSecret) and never sent back to a browser;
// the list shows the last four characters.
package apikeys

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/resources"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type APIKey struct {
	ID            int       `json:"id" gorm:"primary_key"`
	CircleID      int       `json:"-" gorm:"column:circle_id;not null;index"`
	Domain        string    `json:"domain" gorm:"column:domain;size:200;not null"`
	Sealed        string    `json:"-" gorm:"column:api_key;type:text;not null"` // encrypted
	Ending        string    `json:"ending" gorm:"column:ending;size:8"`
	Note          string    `json:"note" gorm:"column:note;size:255"`
	CreatedBy     int       `json:"-" gorm:"column:created_by"`
	CreatedAt     time.Time `json:"createdAt" gorm:"column:created_at"`
	UpdatedBy     int       `json:"-" gorm:"column:updated_by"`
	UpdatedAt     time.Time `json:"updatedAt" gorm:"column:updated_at"`
	UpdatedByName string    `json:"updatedByName" gorm:"-"`
	Testable      bool      `json:"testable" gorm:"-"` // has a Test button (check.go)
}

func (APIKey) TableName() string { return "crewtak_api_keys" }

type Handler struct {
	db     *gorm.DB
	secret []byte
}

func NewHandler(db *gorm.DB, cfg *config.Config) *Handler {
	return &Handler{db: db, secret: []byte(cfg.Jwt.Secret)}
}

// Lookup returns a crew's key for host (e.g. "511wi.gov"), or "" when there
// isn't one. The one saved last wins if there are several. For server use
// only: never send it to a browser.
func Lookup(db *gorm.DB, jwtSecret []byte, circleID int, host string) (string, error) {
	var list []APIKey
	if err := db.Where("circle_id = ?", circleID).Order("updated_at DESC, id DESC").Find(&list).Error; err != nil {
		return "", err
	}
	for _, k := range list {
		if isFor(k.Domain, host) {
			return resources.OpenSecret(jwtSecret, k.Sealed)
		}
	}
	return "", nil
}

// admin returns the signed-in user if they're an admin, writing the error
// response itself otherwise.
func (h *Handler) admin(c *gin.Context, db *gorm.DB) (*uModel.UserDetails, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return nil, false
	}
	if !resources.IsAdmin(db, user) {
		c.JSON(403, gin.H{"error": "Only admins can see API keys"})
		return nil, false
	}
	return user, true
}

func (h *Handler) respond(c *gin.Context, db *gorm.DB, circleID int) {
	list := []APIKey{}
	if err := db.Where("circle_id = ?", circleID).Find(&list).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error loading API keys"})
		return
	}
	ids := []int{}
	for _, k := range list {
		ids = append(ids, k.UpdatedBy)
	}
	names := resources.UserNames(db, ids)
	for i := range list {
		list[i].UpdatedByName = names[list[i].UpdatedBy]
		list[i].Testable = serviceFor(list[i].Domain) != nil
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := strings.ToLower(list[i].Domain), strings.ToLower(list[j].Domain)
		if a != b {
			return a < b
		}
		return list[i].ID < list[j].ID
	})
	c.JSON(200, gin.H{"res": list})
}

func (h *Handler) list(c *gin.Context) {
	db := h.db.WithContext(c)
	if user, ok := h.admin(c, db); ok {
		h.respond(c, db, user.CircleID)
	}
}

// save adds an entry (POST) or changes one (PUT /:id).
func (h *Handler) save(c *gin.Context) {
	db := h.db.WithContext(c)
	user, ok := h.admin(c, db)
	if !ok {
		return
	}
	var req fields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	now := time.Now().UTC()
	row := APIKey{CircleID: user.CircleID, CreatedBy: user.ID, CreatedAt: now}
	creating := c.Param("id") == ""
	if !creating {
		found, ok := h.find(c, db, user.CircleID)
		if !ok {
			return
		}
		row = *found
	}
	f, err := normalize(req, creating)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	row.Domain, row.Note = f.Domain, f.Note
	row.UpdatedBy, row.UpdatedAt = user.ID, now
	if f.Key != "" {
		sealed, err := resources.SealSecret(h.secret, f.Key)
		if err != nil {
			c.JSON(500, gin.H{"error": "Error saving"})
			return
		}
		row.Sealed, row.Ending = sealed, ending(f.Key)
	}
	if err := db.Save(&row).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving"})
		return
	}
	h.respond(c, db, user.CircleID)
}

func (h *Handler) find(c *gin.Context, db *gorm.DB, circleID int) (*APIKey, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid API key"})
		return nil, false
	}
	var row APIKey
	if err := db.Where("circle_id = ? AND id = ?", circleID, id).First(&row).Error; err != nil {
		c.JSON(404, gin.H{"error": "That API key is already gone"})
		return nil, false
	}
	return &row, true
}

func (h *Handler) remove(c *gin.Context) {
	db := h.db.WithContext(c)
	user, ok := h.admin(c, db)
	if !ok {
		return
	}
	row, ok := h.find(c, db, user.CircleID)
	if !ok {
		return
	}
	if err := db.Delete(row).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error deleting"})
		return
	}
	h.respond(c, db, user.CircleID)
}

// test asks the service whether it accepts the saved key. A refused key is
// still a 200 here: {res: {ok: false, message}}.
func (h *Handler) test(c *gin.Context) {
	db := h.db.WithContext(c)
	user, ok := h.admin(c, db)
	if !ok {
		return
	}
	row, ok := h.find(c, db, user.CircleID)
	if !ok {
		return
	}
	s := serviceFor(row.Domain)
	if s == nil {
		c.JSON(400, gin.H{"error": "CrewTAK doesn't know how to test this service yet"})
		return
	}
	key, err := resources.OpenSecret(h.secret, row.Sealed)
	if err != nil {
		c.JSON(500, gin.H{"error": "This key can't be read any more. Edit it and enter the key again."})
		return
	}
	// The server normally cuts answers off at 5 s.
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(checkTimeout + 4*time.Second))
	c.JSON(200, gin.H{"res": s.check(c.Request.Context(), http.DefaultClient, key)})
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	register(r, h, multiAuthMiddleware.MiddlewareFunc())
}

func register(r *gin.Engine, h *Handler, authed gin.HandlerFunc) {
	g := r.Group("api/v1/crewtak/api-keys")
	g.Use(authed)
	g.GET("", h.list)
	g.POST("", h.save)
	g.PUT("/:id", h.save)
	g.DELETE("/:id", h.remove)
	g.POST("/:id/test", h.test)
}
