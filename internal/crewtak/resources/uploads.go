package resources

// Upload helpers shared by the document libraries and other CrewTAK modules
// that keep a file (Regulated Garbage).

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// StoredFile is an upload that has been checked and written to storage.
type StoredFile struct {
	Key         string
	Name        string
	ContentType string
	Size        int64
}

// SaveUpload checks the "file" form field against types ("pdf", "image", ...)
// and writes it under dir. It writes the error response itself when it
// returns false.
func SaveUpload(c *gin.Context, store FileStore, dir string, types []string) (*StoredFile, bool) {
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
	if err := fileTypeAllowed(name, types); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return nil, false
	}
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
	key := dir + "/" + uuid.NewString() + fileExt(name)
	if err := store.Save(c.Request.Context(), key, f); err != nil {
		_ = store.Delete(context.Background(), []string{key})
		c.JSON(500, gin.H{"error": "Could not save the file"})
		return nil, false
	}
	return &StoredFile{Key: key, Name: name, ContentType: kind.ContentType, Size: fh.Size}, true
}

// ServeStored sends a stored file: PDFs and pictures open in the browser,
// anything else (or ?dl=1) downloads.
func ServeStored(c *gin.Context, store FileStore, key, name string, uploadedAt time.Time, size int64) {
	rc, err := store.Get(c.Request.Context(), key)
	if err != nil {
		c.JSON(404, gin.H{"error": "That file is missing from storage"})
		return
	}
	defer rc.Close()
	allowSlowTransfer(c)

	kind := kindForFile(name)
	disposition := "attachment"
	if kind.Inline && c.Query("dl") == "" {
		disposition = "inline"
	}
	if cd := mime.FormatMediaType(disposition, map[string]string{"filename": name}); cd != "" {
		c.Header("Content-Disposition", cd)
	} else {
		c.Header("Content-Disposition", disposition)
	}
	c.Header("Content-Type", kind.ContentType)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, max-age=3600")

	// Local files can seek, which also gives range requests (big PDFs).
	if rs, ok := rc.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, name, uploadedAt, rs)
		return
	}
	if size > 0 {
		c.Header("Content-Length", strconv.FormatInt(size, 10))
	}
	c.Status(200)
	_, _ = io.Copy(c.Writer, rc)
}

// FileKind is what the page calls a file: PDF, Image, ...
func FileKind(name string) string { return kindForFile(name).Label }

// UserNames maps user ids to display names (or usernames).
func UserNames(db *gorm.DB, ids []int) map[int]string { return userNames(db, ids) }

// IsAdmin: the original account and crew admins.
func IsAdmin(db *gorm.DB, user *uModel.UserDetails) bool { return userRank(db, user) >= rankAdmin }

// SealSecret encrypts a value for storage with the server's JWT secret (see
// secret_rules.go).
func SealSecret(jwtSecret []byte, plain string) (string, error) { return sealSecret(jwtSecret, plain) }

// OpenSecret decrypts a value from SealSecret.
func OpenSecret(jwtSecret []byte, stored string) (string, error) {
	return openSecret(jwtSecret, stored)
}
