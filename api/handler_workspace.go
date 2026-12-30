package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"nofx/manager"
	"nofx/store"
)

type WorkspaceEquityHistoryBatchResponse = manager.WorkspaceEquityHistoryBatchResponse
type WorkspaceContributionPoint = manager.WorkspaceContributionPoint
type WorkspaceContributionSegment = manager.WorkspaceContributionSegment

func (s *Server) handleWorkspaceSummary(c *gin.Context) {
	userID := c.GetString("user_id")
	hours := manager.DefaultWorkspaceHours
	if raw, present := c.GetQuery("hours"); present {
		parsed, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || parsed < 0 || parsed > manager.MaxWorkspaceHours {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "hours must be between 0 and 8760 (default 168)",
			})
			return
		}
		hours = parsed
	}
	summary, err := manager.BuildWorkspaceSummaryForWindow(
		s.store, s.traderManager, userID,
		manager.WorkspaceWindow{Hours: hours},
	)
	if err != nil {
		SafeInternalError(c, "Get workspace summary", err)
		return
	}
	c.JSON(http.StatusOK, summary)
}

func (s *Server) handleWorkspaceEquityHistoryBatch(c *gin.Context) {
	userID := c.GetString("user_id")

	var req struct {
		TraderIDs []string `json:"trader_ids"`
		Hours     *int     `json:"hours"`
		To        string   `json:"to"`
		Revision  *int64   `json:"revision"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	hours := manager.DefaultWorkspaceHours
	if req.Hours != nil {
		if *req.Hours < 0 || *req.Hours > manager.MaxWorkspaceHours {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "hours must be between 0 and 8760 (default 168)",
			})
			return
		}
		hours = *req.Hours
	}
	if req.Revision != nil && *req.Revision < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "revision must be non-negative"})
		return
	}
	toMs := time.Now().UTC().UnixMilli()
	if strings.TrimSpace(req.To) != "" {
		parsed, err := parseWorkspaceTo(req.To)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "to must be an RFC3339 timestamp or Unix milliseconds"})
			return
		}
		toMs = parsed
	}

	ownedTraders, err := s.store.Trader().List(userID)
	if err != nil {
		SafeInternalError(c, "Failed to load user traders", err)
		return
	}
	ownedByID := make(map[string]*store.Trader, len(ownedTraders))
	for _, t := range ownedTraders {
		if t != nil {
			ownedByID[t.ID] = t
		}
	}

	selectedIDs := make([]string, 0, len(ownedTraders))
	if len(req.TraderIDs) == 0 {
		for _, trader := range ownedTraders {
			if trader != nil {
				selectedIDs = append(selectedIDs, trader.ID)
			}
		}
	} else {
		seen := make(map[string]struct{}, len(req.TraderIDs))
		for _, rawID := range req.TraderIDs {
			traderID := strings.TrimSpace(rawID)
			if traderID == "" {
				continue
			}
			t, ok := ownedByID[traderID]
			if !ok {
				c.JSON(http.StatusForbidden, gin.H{"error": "Forbidden: trader does not belong to current user"})
				return
			}
			if _, dup := seen[traderID]; dup {
				continue
			}
			seen[traderID] = struct{}{}
			selectedIDs = append(selectedIDs, t.ID)
		}
	}
	resp, conflict, err := manager.BuildWorkspaceEquityHistoryBatchForWindow(
		s.store, s.traderManager, userID, selectedIDs,
		manager.WorkspaceWindow{Hours: hours, ToMs: toMs}, req.Revision,
	)
	if err != nil {
		SafeInternalError(c, "Get workspace equity history batch", err)
		return
	}
	if conflict != nil {
		c.JSON(http.StatusConflict, gin.H{
			"error":    "workspace revision is stale",
			"code":     "WORKSPACE_REVISION_STALE",
			"revision": conflict.Revision,
		})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *Server) handleWorkspaceRecovery(c *gin.Context) {
	userID := c.GetString("user_id")
	resp, err := manager.BuildWorkspaceRecovery(s.store, s.traderManager, userID)
	if err != nil {
		SafeInternalError(c, "Get workspace recovery status", err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *Server) handleWorkspaceRecoveryResolve(c *gin.Context) {
	userID := c.GetString("user_id")
	var req manager.RecoveryResolveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid recovery conflict resolution request")
		return
	}
	resp, err := s.traderManager.ResolveRecoveryConflict(s.store, userID, req)
	if err != nil {
		switch {
		case errors.Is(err, manager.ErrRecoveryConflictNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "recovery conflict not found"})
		case errors.Is(err, manager.ErrRecoveryConflictInvalid):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			SafeInternalError(c, "Resolve workspace recovery conflict", err)
		}
		return
	}
	c.JSON(http.StatusOK, resp)
}

func parseWorkspaceTo(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC().UnixMilli(), nil
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UTC().UnixMilli(), nil
	}
	if ms, err := strconv.ParseInt(trimmed, 10, 64); err == nil && ms > 0 {
		return ms, nil
	}
	return 0, fmt.Errorf("invalid workspace timestamp %q", raw)
}
