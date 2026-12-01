package shopping

// Shopping List module (/shopping): the station needs board. Anyone on the
// crew can view, add, edit and delete. Each item records who added it and
// when. Bought items are simply deleted (no history).

import (
	"strconv"
	"time"

	auth "donetick.com/core/internal/auth"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Handler struct {
	db *gorm.DB
}

func NewHandler(db *gorm.DB) *Handler {
	return &Handler{db: db}
}

type userName struct {
	ID          int
	DisplayName string
	Username    string
}

// loadItems returns the crew's list, oldest first, with each adder's
// current name (or the name saved when the item was added, if that account
// is gone).
func loadItems(db *gorm.DB, circleID int) ([]ShoppingItem, error) {
	list := []ShoppingItem{}
	if err := db.Where("circle_id = ?", circleID).Find(&list).Error; err != nil {
		return nil, err
	}
	ids := []int{}
	seen := map[int]bool{}
	for _, it := range list {
		if it.AddedBy != 0 && !seen[it.AddedBy] {
			seen[it.AddedBy] = true
			ids = append(ids, it.AddedBy)
		}
	}
	if len(ids) > 0 {
		names := []userName{}
		if err := db.Table("users").Select("id, display_name, username").
			Where("id IN ?", ids).Scan(&names).Error; err != nil {
			return nil, err
		}
		current := map[int]string{}
		for _, n := range names {
			if name := adderName(n.DisplayName, n.Username); name != "" {
				current[n.ID] = name
			}
		}
		for i := range list {
			if name, ok := current[list[i].AddedBy]; ok {
				list[i].AddedByName = name
			}
		}
	}
	sortItems(list)
	return list, nil
}

func (h *Handler) listItems(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	list, err := loadItems(h.db.WithContext(c), user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading the shopping list"})
		return
	}
	c.JSON(200, gin.H{"res": list})
}

func (h *Handler) createItem(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	var req itemFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	fields, err := normalizeItem(req)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	now := time.Now().UTC()
	item := ShoppingItem{
		CircleID:    user.CircleID,
		Item:        fields.Item,
		Notes:       fields.Notes,
		AddedBy:     user.ID,
		AddedByName: adderName(user.DisplayName, user.Username),
		AddedAt:     now,
		UpdatedBy:   user.ID,
		UpdatedAt:   now,
	}
	if err := h.db.WithContext(c).Create(&item).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving item"})
		return
	}
	c.JSON(200, gin.H{"res": item})
}

// updateItem changes the item and notes. Who added it and when stay as they
// were.
func (h *Handler) updateItem(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid item"})
		return
	}
	var req itemFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	fields, err := normalizeItem(req)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	db := h.db.WithContext(c)
	var item ShoppingItem
	if err := db.Where("circle_id = ? AND id = ?", user.CircleID, id).First(&item).Error; err != nil {
		c.JSON(404, gin.H{"error": "That item is gone"})
		return
	}
	item.Item = fields.Item
	item.Notes = fields.Notes
	item.UpdatedBy = user.ID
	item.UpdatedAt = time.Now().UTC()
	if err := db.Save(&item).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving item"})
		return
	}
	c.JSON(200, gin.H{"res": item})
}

func (h *Handler) deleteItem(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid item"})
		return
	}
	res := h.db.WithContext(c).Where("circle_id = ? AND id = ?", user.CircleID, id).Delete(&ShoppingItem{})
	if res.Error != nil {
		c.JSON(500, gin.H{"error": "Error deleting item"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(404, gin.H{"error": "That item is already gone"})
		return
	}
	c.JSON(200, gin.H{"res": id})
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/shopping")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("", h.listItems)
		g.POST("", h.createItem)
		g.PUT("/:id", h.updateItem)
		g.DELETE("/:id", h.deleteItem)
	}
}
