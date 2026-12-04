package resources

// Contacts: the station phone book under Resources (name, any number of
// phone numbers each with a typed description, and an email).
// Who can view it and who can add, edit and delete is set on its block in
// Module Settings (blocks.go); it starts as anyone on the crew for both. Stored only in CrewTAK
// for now; not synced with any other address book.

import (
	"sort"
	"strconv"
	"strings"
	"time"

	auth "donetick.com/core/internal/auth"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Contact struct {
	ID       int    `json:"id" gorm:"primary_key"`
	CircleID int    `json:"-" gorm:"column:circle_id;not null;index"`
	Name     string `json:"name" gorm:"column:name;size:100;not null"`
	// Phone is the first number (kept for older rows and callers); Phones
	// holds them all with their descriptions.
	Phone     string        `json:"phone" gorm:"column:phone;size:40"`
	Phones    ContactPhones `json:"phones" gorm:"column:phones;type:text"`
	Email     string        `json:"email" gorm:"column:email;size:254"`
	CreatedBy int           `json:"createdBy" gorm:"column:created_by"`
	CreatedAt time.Time     `json:"createdAt" gorm:"column:created_at"`
	UpdatedBy int           `json:"updatedBy" gorm:"column:updated_by"`
	UpdatedAt time.Time     `json:"updatedAt" gorm:"column:updated_at"`
}

func (Contact) TableName() string { return "crewtak_contacts" }

// withPhones fills Phones from the old single number for contacts saved
// before a contact could have several.
func (c Contact) withPhones() Contact {
	if len(c.Phones) == 0 && c.Phone != "" {
		c.Phones = ContactPhones{{Number: c.Phone}}
	}
	if c.Phones == nil {
		c.Phones = ContactPhones{}
	}
	return c
}

type Handler struct {
	db *gorm.DB
}

func NewHandler(db *gorm.DB) *Handler {
	return &Handler{db: db}
}

// sortContacts orders by name (ignoring case), then by id.
func sortContacts(list []Contact) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
		if a != b {
			return a < b
		}
		return list[i].ID < list[j].ID
	})
}

func loadContacts(db *gorm.DB, circleID int) ([]Contact, error) {
	list := []Contact{}
	if err := db.Where("circle_id = ?", circleID).Find(&list).Error; err != nil {
		return nil, err
	}
	for i := range list {
		list[i] = list[i].withPhones()
	}
	sortContacts(list)
	return list, nil
}

// contactsUser checks the signed-in user against the Contacts block: view to
// list, manage to add / edit / delete. Writes the error response itself.
func (h *Handler) contactsUser(c *gin.Context, manage bool) (*uModel.UserDetails, *ResourceBlock, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return nil, nil, false
	}
	block, ok := blockFor(c, h.db.WithContext(c), user, contactsBlockKey, KindContacts, manage)
	if !ok {
		return nil, nil, false
	}
	return user, block, true
}

func (h *Handler) listContacts(c *gin.Context) {
	user, block, ok := h.contactsUser(c, false)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	list, err := loadContacts(db, user.CircleID)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading contacts"})
		return
	}
	_, canManage := block.access(userRank(db, user))
	c.JSON(200, gin.H{"res": list, "canManage": canManage})
}

func (h *Handler) createContact(c *gin.Context) {
	user, _, ok := h.contactsUser(c, true)
	if !ok {
		return
	}
	var req contactFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	fields, err := normalizeContact(req)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	now := time.Now().UTC()
	contact := Contact{
		CircleID:  user.CircleID,
		Name:      fields.Name,
		Phone:     fields.FirstPhone(),
		Phones:    fields.Phones,
		Email:     fields.Email,
		CreatedBy: user.ID,
		CreatedAt: now,
		UpdatedBy: user.ID,
		UpdatedAt: now,
	}
	if err := h.db.WithContext(c).Create(&contact).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving contact"})
		return
	}
	c.JSON(200, gin.H{"res": contact.withPhones()})
}

func (h *Handler) updateContact(c *gin.Context) {
	user, _, ok := h.contactsUser(c, true)
	if !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid contact"})
		return
	}
	var req contactFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	fields, err := normalizeContact(req)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	db := h.db.WithContext(c)
	var contact Contact
	if err := db.Where("circle_id = ? AND id = ?", user.CircleID, id).First(&contact).Error; err != nil {
		c.JSON(404, gin.H{"error": "That contact is gone"})
		return
	}
	contact.Name = fields.Name
	contact.Phone = fields.FirstPhone()
	contact.Phones = fields.Phones
	contact.Email = fields.Email
	contact.UpdatedBy = user.ID
	contact.UpdatedAt = time.Now().UTC()
	if err := db.Save(&contact).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving contact"})
		return
	}
	c.JSON(200, gin.H{"res": contact.withPhones()})
}

func (h *Handler) deleteContact(c *gin.Context) {
	user, _, ok := h.contactsUser(c, true)
	if !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid contact"})
		return
	}
	res := h.db.WithContext(c).Where("circle_id = ? AND id = ?", user.CircleID, id).Delete(&Contact{})
	if res.Error != nil {
		c.JSON(500, gin.H{"error": "Error deleting contact"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(404, gin.H{"error": "That contact is already gone"})
		return
	}
	c.JSON(200, gin.H{"res": id})
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/contacts")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("", h.listContacts)
		g.POST("", h.createContact)
		g.PUT("/:id", h.updateContact)
		g.DELETE("/:id", h.deleteContact)
	}
}
