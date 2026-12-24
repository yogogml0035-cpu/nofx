package api

import (
	"net/http"
	"nofx/agent"

	"github.com/gin-gonic/gin"
)

// RegisterAgentHandler registers NOFXi agent API routes on the main router.
// Chat and proposal endpoints require authentication; market data endpoints are public.
func (s *Server) RegisterAgentHandler(h *agent.WebHandler) {
	wrapAuthed := func(fn func(http.ResponseWriter, *http.Request)) gin.HandlerFunc {
		return func(c *gin.Context) {
			isAdmin := c.GetString("user_id") == "admin"
			ctx := agent.WithStoreUserID(c.Request.Context(), c.GetString("user_id"))
			ctx = agent.WithSessionPolicy(ctx, agent.SessionPolicy{
				Authenticated:           true,
				IsAdmin:                 isAdmin,
				CanExecuteTrade:         true,
				CanViewSensitiveSecrets: false,
			})
			req := c.Request.WithContext(ctx)
			fn(c.Writer, req)
		}
	}

	// Chat & proposal actions require auth — can trigger writes/trades and access account data
	s.router.POST("/api/agent/chat", s.authMiddleware(), wrapAuthed(h.HandleChat))
	s.router.POST("/api/agent/chat/stream", s.authMiddleware(), wrapAuthed(h.HandleChatStream))
	s.router.POST("/api/agent/proposals/:id/confirm", s.authMiddleware(), wrapAuthed(h.HandleConfirmProposal))
	s.router.POST("/api/agent/proposals/:id/cancel", s.authMiddleware(), wrapAuthed(h.HandleCancelProposal))
	// Public endpoints — read-only market data
	s.router.GET("/api/agent/health", gin.WrapF(h.HandleHealth))
	s.router.GET("/api/agent/tickers", gin.WrapF(h.HandleTickers))
}
