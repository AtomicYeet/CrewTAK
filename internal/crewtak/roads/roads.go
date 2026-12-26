// Package roads serves WisDOT 511WI road data: traffic cameras for the Live
// Map (/map), and incidents, closures and winter road conditions for the wall
// display (/display). The lookups are in wisdot.
//
// The 511WI key comes from Settings → API Keys (the 511wi.gov entry), or the
// container variable CREWTAK_511_KEY when there isn't one there.
package roads

import (
	"os"
	"strings"
	"time"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/apikeys"
	"donetick.com/core/internal/crewtak/roads/wisdot"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Road news older than this isn't shown as current.
const tooOld = 30 * time.Minute

type Handler struct {
	db     *gorm.DB
	secret string
	envKey string
	wisdot *wisdot.Client
}

func NewHandler(db *gorm.DB, cfg *config.Config) *Handler {
	return &Handler{
		db: db, secret: cfg.Jwt.Secret,
		envKey: strings.TrimSpace(os.Getenv(wisdot.KeyVariable)),
		wisdot: wisdot.New(),
	}
}

// key finds the 511WI key for the signed-in person's crew ("" when there
// isn't one). It writes the error response itself when ok is false.
func (h *Handler) key(c *gin.Context) (key string, ok bool) {
	user, signedIn := auth.CurrentUser(c)
	if !signedIn {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return "", false
	}
	key, err := apikeys.KeyFor(h.db.WithContext(c), h.secret, user.CircleID, wisdot.Host)
	if err != nil {
		if h.envKey != "" {
			return h.envKey, true
		}
		c.JSON(502, gin.H{"error": "The 511wi.gov key can't be read. Enter it again in Settings → API Keys."})
		return "", false
	}
	if key == "" {
		key = h.envKey
	}
	return key, true
}

func (h *Handler) cameras(c *gin.Context) {
	key, ok := h.key(c)
	if !ok {
		return
	}
	if key == "" {
		c.JSON(200, gin.H{"res": []wisdot.Camera{}, "configured": false, "radiusMiles": wisdot.CameraMiles})
		return
	}
	r := h.wisdot.Cameras(key)
	if !r.Has {
		c.JSON(502, gin.H{"error": r.Err.Error()})
		return
	}
	c.JSON(200, gin.H{"res": r.Data, "configured": true, "radiusMiles": wisdot.CameraMiles, "fetchedAt": r.At.UTC(), "stale": r.Err != nil})
}

// alerts is what the wall display's Roads panel shows. Each half says for
// itself whether it's current, so one failing doesn't hide the other.
func (h *Handler) alerts(c *gin.Context) {
	key, ok := h.key(c)
	if !ok {
		return
	}
	if key == "" {
		c.JSON(200, gin.H{"configured": false})
		return
	}
	// Ask for both at once so the page waits for the slower one, not the sum.
	winterCh := make(chan wisdot.Result[[]wisdot.WinterRoad], 1)
	go func() { winterCh <- h.wisdot.Winter(key) }()
	events, winter := h.wisdot.Events(key), <-winterCh
	c.JSON(200, gin.H{
		"configured":  true,
		"events":      part(events),
		"winter":      part(winter),
		"eventMiles":  wisdot.EventMiles,
		"winterMiles": wisdot.WinterMiles,
	})
}

func part[T any](r wisdot.Result[[]T]) gin.H {
	if !r.Has || time.Since(r.At) > tooOld {
		return gin.H{"available": false, "loading": r.Err == wisdot.ErrLoading, "list": []T{}}
	}
	list := r.Data
	if list == nil {
		list = []T{}
	}
	return gin.H{"available": true, "list": list, "fetchedAt": r.At.UTC()}
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/roads")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("cameras", h.cameras)
		g.GET("alerts", h.alerts)
	}
}
