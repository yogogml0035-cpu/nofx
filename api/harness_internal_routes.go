package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"nofx/harness"
	"nofx/logger"
)

// registerHarnessInternalRoutes mounts the skeleton behind an mTLS identity
// check on the existing router.
func (s *Server) registerHarnessInternalRoutes() {
	h := NewHarnessInternalHandler(newAgentTaskHarnessConfig(s.store))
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

// startHarnessTLSListener serves the same router over mutual TLS when the
// deployment configures a listener. It returns nil when unset, so no listener,
// goroutine or log is created. It is the backend half of the Harness protocol;
// the plain HTTP listener keeps serving the frontend proxy.
func (s *Server) startHarnessTLSListener() error {
	addr := strings.TrimSpace(os.Getenv("NOFX_HARNESS_TLS_LISTEN_ADDR"))
	if addr == "" {
		return nil
	}
	tlsCfg, err := harness.TLSConfig{
		CertFile: os.Getenv("NOFX_HARNESS_CERT_FILE"),
		KeyFile:  os.Getenv("NOFX_HARNESS_KEY_FILE"),
		CAFile:   os.Getenv("NOFX_HARNESS_CA_FILE"),
	}.ServerTLSConfig()
	if err != nil {
		return fmt.Errorf("harness TLS listener config invalid: %w", err)
	}
	ln, err := harness.NewListener(addr, tlsCfg)
	if err != nil {
		return fmt.Errorf("harness TLS listener %s failed: %w", addr, err)
	}
	srv := &http.Server{Handler: s.router}
	s.harnessServer = srv
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Errorf("[harness] TLS listener stopped: %v", err)
		}
	}()
	logger.Infof("[harness] mTLS internal protocol listening on %s", addr)
	return nil
}
