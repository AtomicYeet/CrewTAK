package resources

// Resources → Module Settings: the blocks on the Resources hub. Each crew
// starts with Contacts, Policies, Union Docs and Crash Charts; admins and
// managers (from the gear icon on the Resources page) can add blocks of a
// type (document library, passwords & PINs, or the one phone book), rename,
// reorder, hide, delete any block once it's empty, and set per block who can
// view it and who can change what's in it. Rules are in block_rules.go.
// Union Docs is stored as a block too, but belongs to the IAFF Union module.

import (
	"errors"
	"fmt"
	"time"

	auth "donetick.com/core/internal/auth"
	cModel "donetick.com/core/internal/circle/model"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ResourceBlock is one block on the Resources hub. For a document library
// the Key is also the documents' category.
type ResourceBlock struct {
	ID           int       `json:"id" gorm:"primary_key"`
	CircleID     int       `json:"-" gorm:"column:circle_id;not null;uniqueIndex:idx_crewtak_block_key"`
	Key          string    `json:"key" gorm:"column:block_key;size:40;not null;uniqueIndex:idx_crewtak_block_key"`
	Kind         string    `json:"kind" gorm:"column:kind;size:20;not null"`
	Title        string    `json:"title" gorm:"column:title;size:60;not null"`
	Blurb        string    `json:"blurb" gorm:"column:blurb;size:120"`
	Icon         string    `json:"icon" gorm:"column:icon;size:30"`
	Position     int       `json:"position" gorm:"column:position"`
	ViewAccess   string    `json:"viewAccess" gorm:"column:view_access;size:10;not null"`
	ManageAccess string    `json:"manageAccess" gorm:"column:manage_access;size:10;not null"`
	FileTypes    string    `json:"-" gorm:"column:file_types;size:60"`
	Hidden       bool      `json:"hidden" gorm:"column:hidden"`
	Builtin      bool      `json:"-" gorm:"column:builtin"` // no longer used (all blocks delete the same way)
	CreatedBy    int       `json:"-" gorm:"column:created_by"`
	CreatedAt    time.Time `json:"-" gorm:"column:created_at"`
	UpdatedBy    int       `json:"-" gorm:"column:updated_by"`
	UpdatedAt    time.Time `json:"-" gorm:"column:updated_at"`
}

func (ResourceBlock) TableName() string { return "crewtak_resource_blocks" }

// ResourceModule marks that a crew has been given its starting blocks, so
// deleting every block doesn't bring them back.
type ResourceModule struct {
	CircleID int       `gorm:"column:circle_id;primaryKey;autoIncrement:false"`
	SeededAt time.Time `gorm:"column:seeded_at"`
}

func (ResourceModule) TableName() string { return "crewtak_resource_modules" }

func (b ResourceBlock) access(rank int) (canView, canManage bool) {
	// Hiding is about the Resources hub, which Union Docs isn't on.
	return blockAccess(b.ViewAccess, b.ManageAccess, b.Hidden && !unionOnly(b.Key), rank)
}

// ensureBlocks gives a crew its starting blocks the first time Resources is
// used, once only (marked in crewtak_resource_modules), so deleted blocks
// don't come back. A crew that already had blocks before the marker existed
// just gets the marker.
func ensureBlocks(db *gorm.DB, circleID int) error {
	var marked int64
	if err := db.Model(&ResourceModule{}).Where("circle_id = ?", circleID).Count(&marked).Error; err != nil {
		return err
	}
	if marked > 0 {
		return nil
	}
	var n int64
	if err := db.Model(&ResourceBlock{}).Where("circle_id = ?", circleID).Count(&n).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	if n == 0 {
		rows := make([]ResourceBlock, 0, len(defaultBlocks))
		for i, d := range defaultBlocks {
			rows = append(rows, ResourceBlock{
				CircleID: circleID, Key: d.Key, Kind: d.Kind, Title: d.Title, Blurb: d.Blurb, Icon: d.Icon,
				Position: i, ViewAccess: d.ViewAccess, ManageAccess: d.ManageAccess,
				FileTypes: joinFileTypes(d.FileTypes), CreatedAt: now, UpdatedAt: now,
			})
		}
		// Two pages loading at once may both try; the unique key keeps one set.
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
			return err
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&ResourceModule{CircleID: circleID, SeededAt: now}).Error
}

func loadBlocks(db *gorm.DB, circleID int) ([]ResourceBlock, error) {
	if err := ensureBlocks(db, circleID); err != nil {
		return nil, err
	}
	list := []ResourceBlock{}
	err := db.Where("circle_id = ?", circleID).Order("position, id").Find(&list).Error
	return list, err
}

// loadHubBlocks: the blocks that belong to the Resources module (Union Docs
// is in the IAFF Union module).
func loadHubBlocks(db *gorm.DB, circleID int) ([]ResourceBlock, error) {
	all, err := loadBlocks(db, circleID)
	if err != nil {
		return nil, err
	}
	hub := make([]ResourceBlock, 0, len(all))
	for _, b := range all {
		if !unionOnly(b.Key) {
			hub = append(hub, b)
		}
	}
	return hub, nil
}

var errNoBlock = errors.New("Unknown Resources block")

func findBlock(db *gorm.DB, circleID int, key string) (*ResourceBlock, error) {
	if err := ensureBlocks(db, circleID); err != nil {
		return nil, err
	}
	var b ResourceBlock
	err := db.Where("circle_id = ? AND block_key = ?", circleID, key).First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errNoBlock
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// userRank: the original account and crew admins are admins, then managers,
// then everyone else on the crew.
func userRank(db *gorm.DB, user *uModel.UserDetails) int {
	if user.UserType == uModel.UserTypeParent {
		return rankAdmin
	}
	var role string
	err := db.Model(&cModel.UserCircle{}).Select("role").
		Where("circle_id = ? AND user_id = ?", user.CircleID, user.ID).Scan(&role).Error
	if err != nil {
		return rankCrew
	}
	return rankForRole(role, false)
}

// isUnionMember reads the "Union member" box fresh, so unticking someone
// takes effect right away.
func isUnionMember(db *gorm.DB, userID int) (bool, error) {
	var n int64
	err := db.Table("users").Where("id = ? AND union_member = ?", userID, true).Count(&n).Error
	return n > 0, err
}

func accessWho(level string) string {
	switch level {
	case AccessAdmins:
		return "admins"
	case AccessManagers:
		return "admins and managers"
	}
	return "the crew"
}

// blockFor loads a block for a documents/contacts request and checks the
// user may view it (and manage it, when manage is set). It writes the error
// response itself when it returns false.
func blockFor(c *gin.Context, db *gorm.DB, user *uModel.UserDetails, key, kind string, manage bool) (*ResourceBlock, bool) {
	block, err := findBlock(db, user.CircleID, key)
	if err != nil {
		if errors.Is(err, errNoBlock) {
			c.JSON(400, gin.H{"error": errNoBlock.Error()})
		} else {
			c.JSON(500, gin.H{"error": "Error loading Resources"})
		}
		return nil, false
	}
	if block.Kind != kind {
		c.JSON(400, gin.H{"error": errNoBlock.Error()})
		return nil, false
	}
	if unionOnly(block.Key) {
		member, err := isUnionMember(db, user.ID)
		if err != nil {
			c.JSON(500, gin.H{"error": "Error loading documents"})
			return nil, false
		}
		if !member {
			c.JSON(403, gin.H{"error": fmt.Sprintf("Only union members can open %s", block.Title)})
			return nil, false
		}
	}
	canView, canManage := block.access(userRank(db, user))
	if !canView {
		c.JSON(403, gin.H{"error": fmt.Sprintf("You don't have access to %s", block.Title)})
		return nil, false
	}
	if manage && !canManage {
		c.JSON(403, gin.H{"error": fmt.Sprintf("Only %s can change %s", accessWho(block.ManageAccess), block.Title)})
		return nil, false
	}
	return block, true
}

// --- Module Settings API --------------------------------------------------------

type BlocksHandler struct {
	db *gorm.DB
}

func NewBlocksHandler(db *gorm.DB) *BlocksHandler {
	return &BlocksHandler{db: db}
}

type blockView struct {
	ResourceBlock
	FileTypes []string `json:"fileTypes"`
	CanView   bool     `json:"canView"`
	CanManage bool     `json:"canManage"`
	Count     *int64   `json:"count"` // documents, contacts or entries; only when canView
}

func viewOfBlock(b ResourceBlock, rank int) blockView {
	v := blockView{ResourceBlock: b, FileTypes: parseFileTypes(b.FileTypes)}
	v.CanView, v.CanManage = b.access(rank)
	return v
}

// blockCounts: how many items each block holds, by block key.
func blockCounts(db *gorm.DB, circleID int) (map[string]int64, error) {
	counts := map[string]int64{}
	var rows []struct {
		Category string
		N        int64
	}
	if err := db.Model(&Document{}).Select("category, COUNT(*) AS n").
		Where("circle_id = ?", circleID).Group("category").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		counts[r.Category] = r.N
	}
	var srows []struct {
		BlockKey string
		N        int64
	}
	if err := db.Model(&Secret{}).Select("block_key, COUNT(*) AS n").
		Where("circle_id = ?", circleID).Group("block_key").Scan(&srows).Error; err != nil {
		return nil, err
	}
	for _, r := range srows {
		counts[r.BlockKey] = r.N
	}
	var contacts int64
	if err := db.Model(&Contact{}).Where("circle_id = ?", circleID).Count(&contacts).Error; err != nil {
		return nil, err
	}
	counts[contactsBlockKey] = contacts
	return counts, nil
}

// blockItemCount: what's in one block (documents, contacts or entries).
func blockItemCount(db *gorm.DB, circleID int, b *ResourceBlock) (int64, error) {
	var n int64
	var err error
	switch b.Kind {
	case KindContacts:
		err = db.Model(&Contact{}).Where("circle_id = ?", circleID).Count(&n).Error
	case KindPasswords:
		err = db.Model(&Secret{}).Where("circle_id = ? AND block_key = ?", circleID, b.Key).Count(&n).Error
	default:
		err = db.Model(&Document{}).Where("circle_id = ? AND category = ?", circleID, b.Key).Count(&n).Error
	}
	return n, err
}

// itemNoun: "3 documents", "1 contact", "2 entries".
func itemNoun(kind string, n int64) string {
	switch kind {
	case KindContacts:
		if n == 1 {
			return "contact"
		}
		return "contacts"
	case KindPasswords:
		if n == 1 {
			return "entry"
		}
		return "entries"
	}
	if n == 1 {
		return "document"
	}
	return "documents"
}

// settingsEditor returns the user when they may change Module Settings.
func (h *BlocksHandler) settingsEditor(c *gin.Context) (*uModel.UserDetails, *gorm.DB, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return nil, nil, false
	}
	db := h.db.WithContext(c)
	if !canEditBlockSettings(userRank(db, user)) {
		c.JSON(403, gin.H{"error": "Only admins and managers can change Resources settings"})
		return nil, nil, false
	}
	return user, db, true
}

// listBlocks: the hub's blocks. Crew get the ones they can see (not hidden);
// admins and managers get every block, for Module Settings.
func (h *BlocksHandler) listBlocks(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	db := h.db.WithContext(c)
	blocks, err := loadHubBlocks(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading Resources"})
		return
	}
	counts, err := blockCounts(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading Resources"})
		return
	}
	rank := userRank(db, user)
	editor := canEditBlockSettings(rank)
	out := []blockView{}
	for _, b := range blocks {
		v := viewOfBlock(b, rank)
		if !editor && (!v.CanView || b.Hidden) {
			continue
		}
		if v.CanView {
			n := counts[b.Key]
			v.Count = &n
		}
		out = append(out, v)
	}
	c.JSON(200, gin.H{"res": out, "canEditSettings": editor})
}

// createBlock adds a block of the chosen type at the bottom of the hub.
func (h *BlocksHandler) createBlock(c *gin.Context) {
	user, db, ok := h.settingsEditor(c)
	if !ok {
		return
	}
	var req blockFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	kind := req.Kind
	if kind == "" {
		kind = KindDocuments
	}
	if !validKind(kind) {
		c.JSON(400, gin.H{"error": "Pick a type for the block"})
		return
	}
	fields, err := normalizeBlock(req, kind)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	blocks, err := loadBlocks(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading Resources"})
		return
	}
	taken := map[string]bool{}
	last := -1
	for _, b := range blocks {
		taken[b.Key] = true
		if b.Position > last {
			last = b.Position
		}
	}
	// Documents from a deleted block are gone, but don't reuse its address.
	var categories []string
	if err := db.Model(&Document{}).Where("circle_id = ?", user.CircleID).Distinct().Pluck("category", &categories).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error loading Resources"})
		return
	}
	for _, k := range categories {
		taken[k] = true
	}
	var secretKeys []string
	if err := db.Model(&Secret{}).Where("circle_id = ?", user.CircleID).Distinct().Pluck("block_key", &secretKeys).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error loading Resources"})
		return
	}
	for _, k := range secretKeys {
		taken[k] = true
	}
	key := blockKeyFor(fields.Title, taken)
	if kind == KindContacts {
		// One phone book only, always at /resources/contacts.
		if taken[contactsBlockKey] {
			c.JSON(400, gin.H{"error": "There's already a phone book. Only one is allowed."})
			return
		}
		key = contactsBlockKey
	}
	now := time.Now().UTC()
	block := ResourceBlock{
		CircleID: user.CircleID, Key: key, Kind: kind,
		Title: fields.Title, Blurb: fields.Blurb, Icon: fields.Icon, Position: last + 1,
		ViewAccess: fields.ViewAccess, ManageAccess: fields.ManageAccess,
		FileTypes: joinFileTypes(fields.FileTypes), Hidden: fields.Hidden,
		CreatedBy: user.ID, CreatedAt: now, UpdatedBy: user.ID, UpdatedAt: now,
	}
	if err := db.Create(&block).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving block"})
		return
	}
	c.JSON(200, gin.H{"res": viewOfBlock(block, userRank(db, user))})
}

func (h *BlocksHandler) updateBlock(c *gin.Context) {
	user, db, ok := h.settingsEditor(c)
	if !ok {
		return
	}
	var req blockFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	block, err := findBlock(db, user.CircleID, c.Param("key"))
	if err != nil || unionOnly(block.Key) {
		c.JSON(404, gin.H{"error": "That block is gone"})
		return
	}
	fields, err := normalizeBlock(req, block.Kind)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	block.Title = fields.Title
	block.Blurb = fields.Blurb
	block.Icon = fields.Icon
	block.ViewAccess = fields.ViewAccess
	block.ManageAccess = fields.ManageAccess
	block.FileTypes = joinFileTypes(fields.FileTypes)
	block.Hidden = fields.Hidden
	block.UpdatedBy = user.ID
	block.UpdatedAt = time.Now().UTC()
	if err := db.Save(block).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving block"})
		return
	}
	c.JSON(200, gin.H{"res": viewOfBlock(*block, userRank(db, user))})
}

// reorderBlocks takes every block's key in the new order.
func (h *BlocksHandler) reorderBlocks(c *gin.Context) {
	user, db, ok := h.settingsEditor(c)
	if !ok {
		return
	}
	var req struct {
		Keys []string `json:"keys"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	blocks, err := loadHubBlocks(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading Resources"})
		return
	}
	byKey := map[string]ResourceBlock{}
	for _, b := range blocks {
		byKey[b.Key] = b
	}
	seen := map[string]bool{}
	for _, k := range req.Keys {
		if _, ok := byKey[k]; !ok || seen[k] {
			seen = nil
			break
		}
		seen[k] = true
	}
	if seen == nil || len(req.Keys) != len(blocks) {
		c.JSON(400, gin.H{"error": "The list changed. Refresh and try again."})
		return
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		for i, k := range req.Keys {
			if err := tx.Model(&ResourceBlock{}).Where("id = ?", byKey[k].ID).Update("position", i).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(500, gin.H{"error": "Error saving the order"})
		return
	}
	c.JSON(200, gin.H{"res": req.Keys})
}

// deleteBlock removes a block. It has to be empty first (no documents,
// contacts or entries) so nothing is lost by accident.
func (h *BlocksHandler) deleteBlock(c *gin.Context) {
	user, db, ok := h.settingsEditor(c)
	if !ok {
		return
	}
	block, err := findBlock(db, user.CircleID, c.Param("key"))
	if err != nil || unionOnly(block.Key) {
		c.JSON(404, gin.H{"error": "That block is already gone"})
		return
	}
	n, err := blockItemCount(db, user.CircleID, block)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error deleting block"})
		return
	}
	if n > 0 {
		c.JSON(400, gin.H{"error": fmt.Sprintf("Delete its %d %s first, or hide the block instead.", n, itemNoun(block.Kind, n))})
		return
	}
	if err := db.Delete(block).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error deleting block"})
		return
	}
	c.JSON(200, gin.H{"res": block.Key})
}

func BlockRoutes(r *gin.Engine, h *BlocksHandler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/resource-blocks")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("", h.listBlocks)
		g.POST("", h.createBlock)
		g.POST("/order", h.reorderBlocks)
		g.PUT("/:key", h.updateBlock)
		g.DELETE("/:key", h.deleteBlock)
	}
}
