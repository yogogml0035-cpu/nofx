package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nofx/harness"
)

// registerHarnessInternalRoutes mounts the skeleton behind an mTLS identity
// check on the existing router.
func (s *Server) registerHarnessInternalRoutes() {
	h := NewHarnessInternalHandler(HarnessInternalConfig{})
	internal := s.router.Group("/api/internal/harness")
	internal.Use(func(c *gin.Context) {
		if _, err := harness.IdentityFromRequest(c.Request); err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "mTLS peer identity required"})
			return
		}
		c.Next()
	})
	h.RegisterRoutes(internal)
}
