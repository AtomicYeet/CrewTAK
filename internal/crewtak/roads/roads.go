// Package roads serves WisDOT 511WI road data to the Live Map (/map): for
// now, the traffic cameras near the airport. The lookup is in cams; the key
// is the crew's Settings → API Keys entry for 511wi.gov.
package roads

import (
	"log"
	"sync"
	"time"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/apikeys"
	"donetick.com/core/internal/crewtak/roads/cams"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// crewCams is a crew's camera list and the key it was made with.
type crewCams struct {
	key    string
	client *cams.Client
}

type Handler struct {
	db     *gorm.DB
	secret []byte

	mu    sync.Mutex
	crews map[int]crewCams
}

func NewHandler(db *gorm.DB, cfg *config.Config) *Handler {
	return &Handler{db: db, secret: []byte(cfg.Jwt.Secret), crews: map[int]crewCams{}}
}

// clientFor returns the crew's camera client, or nil when there's no 511WI
// key. A changed key starts over with a new one, so it works straight away.
func (h *Handler) clientFor(db *gorm.DB, circleID int) (*cams.Client, error) {
	key, err := apikeys.Lookup(db, h.secret, circleID, cams.Domain)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if key == "" {
		delete(h.crews, circleID)
		return nil, nil
	}
	if have, ok := h.crews[circleID]; ok && have.key == key {
		return have.client, nil
	}
	client := cams.New(key)
	h.crews[circleID] = crewCams{key: key, client: client}
	return client, nil
}

// A page request gets about 10 s, and the whole state's list can take longer.
const pageWait = 8 * time.Second

func (h *Handler) cameras(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	client, err := h.clientFor(h.db.WithContext(c), user.CircleID)
	if err != nil {
		log.Printf("crewtak roads: reading the 511WI key: %v", err)
		c.JSON(500, gin.H{"error": "Could not read the 511WI key. An admin may need to enter it again in Settings → API Keys."})
		return
	}
	if client == nil {
		c.JSON(200, gin.H{"res": []cams.Camera{}, "configured": false, "radiusMiles": cams.RadiusMiles})
		return
	}
	answer := make(chan func(), 1)
	go func() {
		list, at, stale, err := client.Load()
		answer <- func() {
			if err != nil {
				c.JSON(502, gin.H{"error": err.Error()})
				return
			}
			c.JSON(200, gin.H{"res": list, "configured": true, "radiusMiles": cams.RadiusMiles, "fetchedAt": at.UTC(), "stale": stale})
		}
	}()
	select {
	case respond := <-answer:
		respond()
	case <-time.After(pageWait):
		// The lookup carries on and is kept; the page asks again by itself.
		c.JSON(503, gin.H{"error": "511WI is taking a while. Try again in a moment."})
	}
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/roads")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("cameras", h.cameras)
	}
}
