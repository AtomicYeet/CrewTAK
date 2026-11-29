package resources

// Policies and Union Docs: document libraries under Resources. Everyone on
// the crew can view and download; crew admins and managers (and the original
// account) can upload, rename, replace and delete. Replacing a file keeps the
// older versions as history.
//
// Files live in the normal upload storage (on disk next to the SQLite
// database by default); the database only holds titles and file details.

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	cModel "donetick.com/core/internal/circle/model"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Document struct {
	ID        int       `json:"id" gorm:"primary_key"`
	CircleID  int       `json:"-" gorm:"column:circle_id;not null;index"`
	Category  string    `json:"category" gorm:"column:category;size:20;not null;index"`
	Title     string    `json:"title" gorm:"column:title;size:150;not null"`
	Notes     string    `json:"notes" gorm:"column:notes;size:300"`
	CreatedBy int       `json:"createdBy" gorm:"column:created_by"`
	CreatedAt time.Time `json:"createdAt" gorm:"column:created_at"`
	UpdatedBy int       `json:"updatedBy" gorm:"column:updated_by"`
	UpdatedAt time.Time `json:"updatedAt" gorm:"column:updated_at"`
}

func (Document) TableName() string { return "crewtak_documents" }

// DocumentVersion is one uploaded file. The highest Version is current.
type DocumentVersion struct {
	ID          int       `json:"id" gorm:"primary_key"`
	DocumentID  int       `json:"documentId" gorm:"column:document_id;not null;index"`
	CircleID    int       `json:"-" gorm:"column:circle_id;not null;index"`
	Version     int       `json:"version" gorm:"column:version;not null"`
	FileName    string    `json:"fileName" gorm:"column:file_name;size:200;not null"`
	ContentType string    `json:"contentType" gorm:"column:content_type;size:120"`
	Size        int64     `json:"size" gorm:"column:size"`
	StorageKey  string    `json:"-" gorm:"column:storage_key;size:255;not null"`
	UploadedBy  int       `json:"uploadedBy" gorm:"column:uploaded_by"`
	UploadedAt  time.Time `json:"uploadedAt" gorm:"column:uploaded_at"`
}

func (DocumentVersion) TableName() string { return "crewtak_document_versions" }

// FileStore is the part of the upload storage (internal/storage) used here.
// Declared locally because importing internal/storage would loop back through
// internal/database.
type FileStore interface {
	Save(ctx context.Context, path string, file io.Reader) error
	Get(ctx context.Context, path string) (io.ReadCloser, error)
	Delete(ctx context.Context, paths []string) error
}

type DocumentsHandler struct {
	db     *gorm.DB
	store  FileStore
	secret []byte
	now    func() time.Time
}

func NewDocumentsHandler(db *gorm.DB, store FileStore, cfg *config.Config) *DocumentsHandler {
	return &DocumentsHandler{db: db, store: store, secret: []byte(cfg.Jwt.Secret), now: func() time.Time { return time.Now().UTC() }}
}

// --- views ---------------------------------------------------------------------

type versionView struct {
	ID             int       `json:"id"`
	Version        int       `json:"version"`
	FileName       string    `json:"fileName"`
	Kind           string    `json:"kind"`
	Size           int64     `json:"size"`
	UploadedBy     int       `json:"uploadedBy"`
	UploadedByName string    `json:"uploadedByName"`
	UploadedAt     time.Time `json:"uploadedAt"`
	URL            string    `json:"url"`
	DownloadURL    string    `json:"downloadUrl"`
}

type documentView struct {
	Document
	UpdatedByName string        `json:"updatedByName"`
	Current       *versionView  `json:"current"`
	Versions      []versionView `json:"versions"` // newest first, current included
}

func userNames(db *gorm.DB, ids []int) map[int]string {
	names := map[int]string{}
	if len(ids) == 0 {
		return names
	}
	var rows []struct {
		ID          int
		DisplayName string
		Username    string
	}
	if err := db.Table("users").Select("id, display_name, username").Where("id IN ?", ids).Scan(&rows).Error; err != nil {
		return names
	}
	for _, r := range rows {
		n := strings.TrimSpace(r.DisplayName)
		if n == "" {
			n = r.Username
		}
		names[r.ID] = n
	}
	return names
}

func (h *DocumentsHandler) views(db *gorm.DB, docs []Document) ([]documentView, error) {
	out := []documentView{}
	if len(docs) == 0 {
		return out, nil
	}
	ids := make([]int, 0, len(docs))
	for _, d := range docs {
		ids = append(ids, d.ID)
	}
	var versions []DocumentVersion
	if err := db.Where("document_id IN ?", ids).Order("version DESC").Find(&versions).Error; err != nil {
		return nil, err
	}
	people := map[int]bool{}
	for _, d := range docs {
		people[d.UpdatedBy] = true
	}
	for _, v := range versions {
		people[v.UploadedBy] = true
	}
	pids := []int{}
	for id := range people {
		pids = append(pids, id)
	}
	names := userNames(db, pids)
	now := h.now()
	byDoc := map[int][]versionView{}
	for _, v := range versions {
		byDoc[v.DocumentID] = append(byDoc[v.DocumentID], versionView{
			ID:             v.ID,
			Version:        v.Version,
			FileName:       v.FileName,
			Kind:           kindForFile(v.FileName).Label,
			Size:           v.Size,
			UploadedBy:     v.UploadedBy,
			UploadedByName: names[v.UploadedBy],
			UploadedAt:     v.UploadedAt,
			URL:            docFileLink(h.secret, v.ID, now, false),
			DownloadURL:    docFileLink(h.secret, v.ID, now, true),
		})
	}
	for _, d := range docs {
		vs := byDoc[d.ID]
		if vs == nil {
			vs = []versionView{}
		}
		view := documentView{Document: d, UpdatedByName: names[d.UpdatedBy], Versions: vs}
		if len(vs) > 0 {
			cur := vs[0]
			view.Current = &cur
		}
		out = append(out, view)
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
	return out, nil
}

func (h *DocumentsHandler) viewOne(db *gorm.DB, doc Document) (*documentView, error) {
	list, err := h.views(db, []Document{doc})
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// --- access --------------------------------------------------------------------

// canManageDocuments: the original account owner, or a crew admin or manager.
func canManageDocuments(db *gorm.DB, user *uModel.UserDetails) bool {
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

func (h *DocumentsHandler) manager(c *gin.Context) (*uModel.UserDetails, bool) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return nil, false
	}
	if !canManageDocuments(h.db.WithContext(c), user) {
		c.JSON(403, gin.H{"error": "Only admins and managers can change documents"})
		return nil, false
	}
	return user, true
}

func (h *DocumentsHandler) findDocument(c *gin.Context, db *gorm.DB, circleID int) (*Document, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid document"})
		return nil, false
	}
	var doc Document
	if err := db.Where("circle_id = ? AND id = ?", circleID, id).First(&doc).Error; err != nil {
		c.JSON(404, gin.H{"error": "That document is gone"})
		return nil, false
	}
	return &doc, true
}

// --- uploads -------------------------------------------------------------------

// allowSlowTransfer gives big uploads/downloads on station Wi-Fi more time
// than the server-wide read/write timeouts.
func allowSlowTransfer(c *gin.Context) {
	rc := http.NewResponseController(c.Writer)
	deadline := time.Now().UTC().Add(15 * time.Minute)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline)
}

func isTooLarge(err error) bool {
	var mbe *http.MaxBytesError
	return errors.As(err, &mbe) || strings.Contains(err.Error(), "request body too large")
}

type storedFile struct {
	key  string
	name string
	kind docKind
	size int64
}

// saveUpload checks the "file" form field and writes it to storage.
// It writes the error response itself when it returns false.
func (h *DocumentsHandler) saveUpload(c *gin.Context, circleID int) (*storedFile, bool) {
	fh, err := c.FormFile("file")
	if err != nil {
		if isTooLarge(err) {
			c.JSON(413, gin.H{"error": errDocTooBig.Error()})
		} else {
			c.JSON(400, gin.H{"error": "Choose a file to upload"})
		}
		return nil, false
	}
	name := cleanFileName(fh.Filename)
	f, err := fh.Open()
	if err != nil {
		c.JSON(400, gin.H{"error": "Could not read that file"})
		return nil, false
	}
	defer f.Close()
	head := make([]byte, 1024)
	n, _ := io.ReadFull(f, head)
	kind, err := checkDocumentFile(name, fh.Size, head[:n])
	if err != nil {
		status := 400
		if errors.Is(err, errDocTooBig) {
			status = 413
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return nil, false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		c.JSON(500, gin.H{"error": "Could not read that file"})
		return nil, false
	}
	key := "crewtak/documents/" + strconv.Itoa(circleID) + "/" + uuid.NewString() + fileExt(name)
	if err := h.store.Save(c.Request.Context(), key, f); err != nil {
		_ = h.store.Delete(context.Background(), []string{key})
		c.JSON(500, gin.H{"error": "Could not save the file"})
		return nil, false
	}
	return &storedFile{key: key, name: name, kind: kind, size: fh.Size}, true
}

func limitUpload(c *gin.Context) {
	allowSlowTransfer(c)
	// Room for the other form fields on top of the file itself.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxDocumentBytes+(1<<20))
}

// --- handlers ------------------------------------------------------------------

func (h *DocumentsHandler) listDocuments(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	category := c.Query("category")
	if !validCategory(category) {
		c.JSON(400, gin.H{"error": "Unknown document category"})
		return
	}
	db := h.db.WithContext(c)
	var docs []Document
	if err := db.Where("circle_id = ? AND category = ?", user.CircleID, category).Find(&docs).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error loading documents"})
		return
	}
	list, err := h.views(db, docs)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading documents"})
		return
	}
	c.JSON(200, gin.H{"res": list, "canManage": canManageDocuments(db, user)})
}

func (h *DocumentsHandler) createDocument(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	limitUpload(c)
	// Parse the form (and so the file) before reading the text fields, so an
	// oversized body is reported as too large rather than a missing field.
	if _, err := c.FormFile("file"); err != nil && isTooLarge(err) {
		c.JSON(413, gin.H{"error": errDocTooBig.Error()})
		return
	}
	category := c.PostForm("category")
	if !validCategory(category) {
		c.JSON(400, gin.H{"error": "Unknown document category"})
		return
	}
	fileName := ""
	if fh, err := c.FormFile("file"); err == nil {
		fileName = cleanFileName(fh.Filename)
	}
	fields, err := normalizeDocument(documentFields{Title: c.PostForm("title"), Notes: c.PostForm("notes")}, fileName)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	file, ok := h.saveUpload(c, user.CircleID)
	if !ok {
		return
	}
	now := h.now().UTC()
	doc := Document{
		CircleID: user.CircleID, Category: category, Title: fields.Title, Notes: fields.Notes,
		CreatedBy: user.ID, CreatedAt: now, UpdatedBy: user.ID, UpdatedAt: now,
	}
	db := h.db.WithContext(c)
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&doc).Error; err != nil {
			return err
		}
		return tx.Create(&DocumentVersion{
			DocumentID: doc.ID, CircleID: user.CircleID, Version: 1,
			FileName: file.name, ContentType: file.kind.ContentType, Size: file.size,
			StorageKey: file.key, UploadedBy: user.ID, UploadedAt: now,
		}).Error
	})
	if err != nil {
		_ = h.store.Delete(context.Background(), []string{file.key})
		c.JSON(500, gin.H{"error": "Error saving document"})
		return
	}
	view, err := h.viewOne(db, doc)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading document"})
		return
	}
	c.JSON(200, gin.H{"res": view})
}

func (h *DocumentsHandler) updateDocument(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	var req documentFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	fields, err := normalizeDocument(req, "")
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	db := h.db.WithContext(c)
	doc, ok := h.findDocument(c, db, user.CircleID)
	if !ok {
		return
	}
	doc.Title = fields.Title
	doc.Notes = fields.Notes
	doc.UpdatedBy = user.ID
	doc.UpdatedAt = h.now().UTC()
	if err := db.Save(doc).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error saving document"})
		return
	}
	view, err := h.viewOne(db, *doc)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading document"})
		return
	}
	c.JSON(200, gin.H{"res": view})
}

// replaceFile uploads a new version; the old ones stay as history.
func (h *DocumentsHandler) replaceFile(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	doc, ok := h.findDocument(c, db, user.CircleID)
	if !ok {
		return
	}
	limitUpload(c)
	file, ok := h.saveUpload(c, user.CircleID)
	if !ok {
		return
	}
	now := h.now().UTC()
	err := db.Transaction(func(tx *gorm.DB) error {
		var latest int
		if err := tx.Model(&DocumentVersion{}).Select("COALESCE(MAX(version), 0)").
			Where("document_id = ?", doc.ID).Scan(&latest).Error; err != nil {
			return err
		}
		if err := tx.Create(&DocumentVersion{
			DocumentID: doc.ID, CircleID: user.CircleID, Version: latest + 1,
			FileName: file.name, ContentType: file.kind.ContentType, Size: file.size,
			StorageKey: file.key, UploadedBy: user.ID, UploadedAt: now,
		}).Error; err != nil {
			return err
		}
		return tx.Model(doc).Updates(map[string]interface{}{"updated_by": user.ID, "updated_at": now}).Error
	})
	if err != nil {
		_ = h.store.Delete(context.Background(), []string{file.key})
		c.JSON(500, gin.H{"error": "Error saving the new file"})
		return
	}
	view, err := h.viewOne(db, *doc)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading document"})
		return
	}
	c.JSON(200, gin.H{"res": view})
}

func (h *DocumentsHandler) deleteDocument(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	doc, ok := h.findDocument(c, db, user.CircleID)
	if !ok {
		return
	}
	var versions []DocumentVersion
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("document_id = ?", doc.ID).Find(&versions).Error; err != nil {
			return err
		}
		if err := tx.Where("document_id = ?", doc.ID).Delete(&DocumentVersion{}).Error; err != nil {
			return err
		}
		return tx.Delete(doc).Error
	})
	if err != nil {
		c.JSON(500, gin.H{"error": "Error deleting document"})
		return
	}
	keys := []string{}
	for _, v := range versions {
		keys = append(keys, v.StorageKey)
	}
	if len(keys) > 0 {
		_ = h.store.Delete(context.Background(), keys)
	}
	c.JSON(200, gin.H{"res": doc.ID})
}

// deleteVersion removes one file from a document's history. The last
// remaining file can't be removed this way (delete the document instead).
func (h *DocumentsHandler) deleteVersion(c *gin.Context) {
	user, ok := h.manager(c)
	if !ok {
		return
	}
	db := h.db.WithContext(c)
	doc, ok := h.findDocument(c, db, user.CircleID)
	if !ok {
		return
	}
	vid, err := strconv.Atoi(c.Param("versionId"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid version"})
		return
	}
	var version DocumentVersion
	if err := db.Where("document_id = ? AND id = ?", doc.ID, vid).First(&version).Error; err != nil {
		c.JSON(404, gin.H{"error": "That version is gone"})
		return
	}
	var count int64
	if err := db.Model(&DocumentVersion{}).Where("document_id = ?", doc.ID).Count(&count).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error deleting version"})
		return
	}
	if count <= 1 {
		c.JSON(400, gin.H{"error": "This is the only file. Delete the whole document instead."})
		return
	}
	if err := db.Delete(&version).Error; err != nil {
		c.JSON(500, gin.H{"error": "Error deleting version"})
		return
	}
	_ = h.store.Delete(context.Background(), []string{version.StorageKey})
	view, err := h.viewOne(db, *doc)
	if err != nil {
		c.JSON(500, gin.H{"error": "Error loading document"})
		return
	}
	c.JSON(200, gin.H{"res": view})
}

// serveFile streams a file for a signed link from the list. No login header
// is needed (browser tabs can't send one); the signature is the check.
func (h *DocumentsHandler) serveFile(c *gin.Context) {
	vid, err := strconv.Atoi(c.Param("versionId"))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid file"})
		return
	}
	if !validDocLink(h.secret, vid, c.Query("exp"), c.Query("sig"), h.now()) {
		c.JSON(403, gin.H{"error": "This link has expired. Open the document again from Resources."})
		return
	}
	db := h.db.WithContext(c)
	var version DocumentVersion
	if err := db.Where("id = ?", vid).First(&version).Error; err != nil {
		c.JSON(404, gin.H{"error": "That file is gone"})
		return
	}
	rc, err := h.store.Get(c.Request.Context(), version.StorageKey)
	if err != nil {
		c.JSON(404, gin.H{"error": "That file is missing from storage"})
		return
	}
	defer rc.Close()
	allowSlowTransfer(c)

	kind := kindForFile(version.FileName)
	disposition := "attachment"
	if kind.Inline && c.Query("dl") == "" {
		disposition = "inline"
	}
	if cd := mime.FormatMediaType(disposition, map[string]string{"filename": version.FileName}); cd != "" {
		c.Header("Content-Disposition", cd)
	} else {
		c.Header("Content-Disposition", disposition)
	}
	c.Header("Content-Type", kind.ContentType)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, max-age=3600")

	// Local files can seek, which also gives range requests (big PDFs).
	if rs, ok := rc.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, version.FileName, version.UploadedAt, rs)
		return
	}
	if version.Size > 0 {
		c.Header("Content-Length", strconv.FormatInt(version.Size, 10))
	}
	c.Status(200)
	_, _ = io.Copy(c.Writer, rc)
}

func DocumentRoutes(r *gin.Engine, h *DocumentsHandler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/documents")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("", h.listDocuments)
		g.POST("", h.createDocument)
		g.PUT("/:id", h.updateDocument)
		g.POST("/:id/versions", h.replaceFile)
		g.DELETE("/:id", h.deleteDocument)
		g.DELETE("/:id/versions/:versionId", h.deleteVersion)
	}
	// Signed links only (see serveFile).
	r.GET("api/v1/crewtak/document-files/:versionId", h.serveFile)
}
