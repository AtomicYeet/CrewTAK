// Package roads serves WisDOT 511WI road data to the Live Map (/map): for
// now, the traffic cameras near the airport. The lookup is in cams.
package roads

import (
	"os"

	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/roads/cams"
	"github.com/gin-gonic/gin"
)

type Handler struct {
	cams *cams.Client
}

func NewHandler() *Handler {
	h := &Handler{cams: cams.New(os.Getenv(cams.KeyVariable))}
	if h.cams.Configured() {
		// The whole state's list can take longer than a page request may, so
		// have it ready before anyone opens the map.
		go func() { _, _, _, _ = h.cams.Load() }()
	}
	return h
}

func (h *Handler) cameras(c *gin.Context) {
	if _, ok := auth.CurrentUser(c); !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	if !h.cams.Configured() {
		c.JSON(200, gin.H{"res": []cams.Camera{}, "configured": false, "radiusMiles": cams.RadiusMiles})
		return
	}
	list, at, stale, err := h.cams.Load()
	if err != nil {
		c.JSON(502, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"res": list, "configured": true, "radiusMiles": cams.RadiusMiles, "fetchedAt": at.UTC(), "stale": stale})
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	g := r.Group("api/v1/crewtak/roads")
	g.Use(multiAuthMiddleware.MiddlewareFunc())
	{
		g.GET("cameras", h.cameras)
	}
}
