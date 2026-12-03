package resources

// Passwords & PINs blocks under Resources: communal department passwords and
// PIN codes (title, optional username, password / PIN, optional notes).
// The list never includes the passwords themselves; tapping the eye asks
// for one (POST /:id/reveal), and each of those is logged with who and when.
// Who can view and who can add / edit / delete is set per block in Module
// Settings. Rules and encryption are in secret_rules.go.

import (
	"sort"
	"strconv"
	"time"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Secret struct {
	ID        int       `json:"id" gorm:"primary_key"`
	CircleID  int       `json:"-" gorm:"column:circle_id;not null;index"`
	BlockKey  string    `json:"-" gorm:"column:block_key;size:40;not null;index"`
	Title     string    `json:"title" gorm:"column:title;size:100;not null"`
	Username  string    `json:"username" gorm:"column:username;size:150"`
	Sealed    string    `json:"-" gorm:"column:secret;size:512;not null"` // encrypted
	Notes     string    `json:"notes" gorm:"column:notes;size:300"`
	CreatedBy int       `json:"createdBy" gorm:"column:created_by"`
	CreatedAt time.Time `json:"createdAt" gorm:"column:created_at"`
	UpdatedBy int       `json:"updatedBy" gorm:"column:updated_by"`
	UpdatedAt time.Time `json:"updatedAt" gorm:"column:updated_at"`
}

func (Secret) TableName() string { return "crewtak_secrets" }

// SecretView is one "show password" tap. Title is copied so the log still
// reads right after an entry is renamed or deleted.
type SecretView struct {
	ID       int       `gorm:"primary_key"`
	CircleID int       `gorm:"column:circle_id;not null;index"`
	SecretID int       `gorm:"column:secret_id;not null;index"`
	BlockKey string    `gorm:"column:block_key;size:40;not null;index"`
	Title    string    `gorm:"column:title;size:100"`
	UserID   int       `gorm:"column:user_id"`
	ViewedAt time.Time `gorm:"column:viewed_at;index"`
}

func (SecretView) TableName() string { return "crewtak_secret_views" }

type SecretsHandler struct {
	db  *gorm.DB
	key []byte
	now func() time.Time
}

func NewSecretsHandler(db *gorm.DB, cfg *config.Config) *SecretsHandler {
	return &SecretsHandler{db: db, key: []byte(cfg.Jwt.Secret), now: func() time.Time { return time.Now().UTC() }}
}

type secretView struct {
	Secret
	UpdatedByName string `json:"updatedByName"`
}

func (h *SecretsHandler) views(db *gorm.DB, list []Secret) []secretView {
	ids := []int{}
	for _, s := range list {
		ids = append(ids, s.UpdatedBy)
	}
	names := userNames(db, ids)
	out := []secretView{}
	for _, s := range list {
		out = append(out, secretView{Secret: s, UpdatedByName: names[s.UpdatedBy]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if naturalLess(out[i].Title, out[j].Title) {
			return true
		}
		if naturalLess(out[j].Title, out[i].Title) {
			return false
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// findSecret loads the entry in the URL and checks access to its block.
func (h *SecretsHandler) findSecret(c *gin.Context, db *gorm.DB, manage bool) (*uModel.UserDetails, *Secret, bool) {
	user, ok := docUser(c)
	if !ok {
		return nil, nil, false
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid entry"})
		return nil, nil, false
	}
	var s Secret
	if err := db.Where("circle_id = ? AND id = ?", user.CircleID, id).First(&s).Error; err != nil {
		c.JSON(404, gin.H{"error": "That entry is gone"})
		return nil, nil, false
	}
	if _, ok := blockFor(c, db, user, s.BlockKey, KindPasswords, manage); !ok {
		return nil, nil, false
	}
	return user, &s, true
}

func (h *SecretsHandler) listSecrets(c *gin.Context) {
	user, ok := docUser(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	block, ok := blockFor(c, db, user, c.Query("block"), KindPasswords, false)
	if !ok {
		return
	}
	var list []Secret
	if err := db.Where("circle_id = ? AND block_key = ?", user.CircleID, block.Key).Find(&list).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error loading entries"})
		return
	}
	rank := userRank(db, user)
	view := viewOfBlock(*block, rank)
	c.JSON(200, gin.H{
		"res":       h.views(db, list),
		"canManage": view.CanManage,
		"canSeeLog": canEditBlockSettings(rank),
		"block":     view,
	})
}

func (h *SecretsHandler) createSecret(c *gin.Context) {
	user, ok := docUser(c)
	if !ok {
		return
	}
	var req struct {
		secretFields
		Block string `json:"block"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	db := h.db.WithContext(c)
	block, ok := blockFor(c, db, user, req.Block, KindPasswords, true)
	if !ok {
		return
	}
	fields, err := normalizeSecret(req.secretFields, true)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	sealed, err := sealSecret(h.key, fields.Secret)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving entry"})
		return
	}
	now := h.now()
	s := Secret{
		CircleID: user.CircleID, BlockKey: block.Key, Title: fields.Title, Username: fields.Username,
		Sealed: sealed, Notes: fields.Notes,
		CreatedBy: user.ID, CreatedAt: now, UpdatedBy: user.ID, UpdatedAt: now,
	}
	if err := db.Create(&s).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving entry"})
		return
	}
	c.JSON(200, gin.H{"res": h.views(db, []Secret{s})[0]})
}

// updateSecret changes an entry. An empty password / PIN keeps the old one.
func (h *SecretsHandler) updateSecret(c *gin.Context) {
	var req secretFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	fields, err := normalizeSecret(req, false)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	db := h.db.WithContext(c)
	user, s, ok := h.findSecret(c, db, true)
	if !ok {
		return
	}
	if fields.Secret != "" {
		sealed, err := sealSecret(h.key, fields.Secret)
		if err != nil {
			c.JSON(500, gin.H{"error": "Error saving entry"})
			return
		}
		s.Sealed = sealed
	}
	s.Title = fields.Title
	s.Username = fields.Username
	s.Notes = fields.Notes
	s.UpdatedBy = user.ID
	s.UpdatedAt = h.now()
	if err := db.Save(s).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving entry"})
		return
	}
	c.JSON(200, gin.H{"res": h.views(db, []Secret{*s})[0]})
}

func (h *SecretsHandler) deleteSecret(c *gin.Context) {
	db := h.db.WithContext(c)
	_, s, ok := h.findSecret(c, db, true)
	if !ok {
		return
	}
	if err := db.Delete(s).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error deleting entry"})
		return
	}
	c.JSON(200, gin.H{"res": s.ID})
}

// revealSecret returns one password / PIN and logs who looked.
func (h *SecretsHandler) revealSecret(c *gin.Context) {
	db := h.db.WithContext(c)
	user, s, ok := h.findSecret(c, db, false)
	if !ok {
		return
	}
	plain, err := openSecret(h.key, s.Sealed)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	logged := SecretView{
		CircleID: user.CircleID, SecretID: s.ID, BlockKey: s.BlockKey, Title: s.Title,
		UserID: user.ID, ViewedAt: h.now(),
	}
	if err := db.Create(&logged).Error; err != nil {
		// No record, no password.
		c.JSON(500, gin.H{"error": "Could not record the view; try again"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"res": gin.H{"id": s.ID, "secret": plain}})
}

type secretViewLog struct {
	ID       int       `json:"id"`
	SecretID int       `json:"secretId"`
	Title    string    `json:"title"`
	UserID   int       `json:"userId"`
	UserName string    `json:"userName"`
	ViewedAt time.Time `json:"viewedAt"`
}

const viewLogLimit = 100

// listViews: the newest "show password" taps in a block. Admins and
// managers only.
func (h *SecretsHandler) listViews(c *gin.Context) {
	user, ok := docUser(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	if !canEditBlockSettings(userRank(db, user)) {
		c.JSON(403, gin.H{"error": "Only admins and managers can see who viewed passwords"})
		return
	}
	block, err := findBlock(db, user.CircleID, c.Query("block"))
	if err != nil || block.Kind != KindPasswords {
		c.JSON(400, gin.H{"error": errNoBlock.Error()})
		return
	}
	var rows []SecretView
	if err := db.Where("circle_id = ? AND block_key = ?", user.CircleID, block.Key).
		Order("viewed_at DESC, id DESC").Limit(viewLogLimit).Find(&rows).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error loading the log"})
		return
	}
	ids := []int{}
	for _, r := range rows {
		ids = append(ids, r.UserID)
	}
	names := userNames(db, ids)
	out := []secretViewLog{}
	for _, r := range rows {
		out = append(out, secretViewLog{ID: r.ID, SecretID: r.SecretID, Title: r.Title, UserID: r.UserID, UserName: names[r.UserID], ViewedAt: r.ViewedAt})
	}
	c.JSON(200, gin.H{"res": out})
}

func SecretRoutes(r *gin.Engine, h *SecretsHandler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/secrets")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("", h.listSecrets)
		g.POST("", h.createSecret)
		g.GET("/views", h.listViews)
		g.PUT("/:id", h.updateSecret)
		g.DELETE("/:id", h.deleteSecret)
		g.POST("/:id/reveal", h.revealSecret)
	}
}
