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

	"nofx/logger"
	"nofx/manager"
	"nofx/store"
)

const (
	defaultWorkspaceEquityHours = manager.DefaultWorkspaceHours
	maxWorkspaceEquityHours     = manager.MaxWorkspaceHours
	workspaceEquityAllLimit     = 500
)

type WorkspaceEquityPoint struct {
	Timestamp   string  `json:"timestamp"`
	TotalEquity float64 `json:"total_equity"`
	TotalPnL    float64 `json:"total_pnl"`
	TotalPnLPct float64 `json:"total_pnl_pct"`
	Balance     float64 `json:"balance"`
}

type WorkspaceEquityHistoryBatchResponse struct {
	Histories map[string][]WorkspaceEquityPoint `json:"histories"`
	Count     int                               `json:"count"`
	Hours     int                               `json:"hours"`
	Errors    map[string]string                 `json:"errors,omitempty"`
}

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
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	hours := defaultWorkspaceEquityHours
	if req.Hours != nil {
		hours = *req.Hours
		if hours < 0 {
			hours = defaultWorkspaceEquityHours
		} else if hours > maxWorkspaceEquityHours {
			hours = maxWorkspaceEquityHours
		}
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

	selected := make([]*store.Trader, 0, len(ownedTraders))
	if len(req.TraderIDs) == 0 {
		selected = append(selected, ownedTraders...)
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
			selected = append(selected, t)
		}
	}

	now := time.Now().UTC()
	histories := make(map[string][]WorkspaceEquityPoint, len(selected))
	errMap := make(map[string]string)

	for _, t := range selected {
		if t == nil {
			continue
		}
		var snapshots []*store.EquitySnapshot
		if hours > 0 {
			startTime := now.Add(-time.Duration(hours) * time.Hour)
			snapshots, err = s.store.Equity().GetByTimeRange(t.ID, startTime, now)
		} else {
			snapshots, err = s.store.Equity().GetLatest(t.ID, workspaceEquityAllLimit)
		}
		if err != nil {
			logger.Errorf("[API] Failed to get workspace equity history for %s: %v", t.ID, err)
			errMap[t.ID] = "Failed to get historical data"
			continue
		}

		initialBalance := t.InitialBalance
		if initialBalance <= 0 && len(snapshots) > 0 {
			initialBalance = snapshots[0].TotalEquity
		}

		points := make([]WorkspaceEquityPoint, 0, len(snapshots))
		for _, snap := range snapshots {
			pnl := snap.TotalEquity - initialBalance
			pnlPct := 0.0
			if initialBalance > 0 {
				pnlPct = (pnl / initialBalance) * 100
			}
			points = append(points, WorkspaceEquityPoint{
				Timestamp:   snap.Timestamp.UTC().Format(time.RFC3339),
				TotalEquity: snap.TotalEquity,
				TotalPnL:    pnl,
				TotalPnLPct: pnlPct,
				Balance:     snap.Balance,
			})
		}
		histories[t.ID] = points
	}

	resp := WorkspaceEquityHistoryBatchResponse{
		Histories: histories,
		Count:     len(histories),
		Hours:     hours,
	}
	if len(errMap) > 0 {
		resp.Errors = errMap
	}
	c.JSON(http.StatusOK, resp)
}

func (s *Server) handleEquityHistory(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.store.Trader().GetByID(traderID)
	if err != nil || trader == nil {
		SafeNotFound(c, "Trader")
		return
	}

	snapshots, err := s.store.Equity().GetLatest(traderID, 10000)
	if err != nil {
		SafeInternalError(c, "Get historical data", err)
		return
	}

	if len(snapshots) == 0 {
		c.JSON(http.StatusOK, []interface{}{})
		return
	}

	type EquityPoint struct {
		Timestamp        string  `json:"timestamp"`
		TotalEquity      float64 `json:"total_equity"`
		AvailableBalance float64 `json:"available_balance"`
		TotalPnL         float64 `json:"total_pnl"`
		TotalPnLPct      float64 `json:"total_pnl_pct"`
		PositionCount    int     `json:"position_count"`
		MarginUsedPct    float64 `json:"margin_used_pct"`
	}

	initialBalance := trader.InitialBalance
	basis := "trader_initial_balance"
	if initialBalance <= 0 {
		initialBalance = snapshots[0].TotalEquity
		basis = "first_snapshot_equity_fallback"
	}
	if initialBalance == 0 {
		initialBalance = 1
	}

	history := make([]EquityPoint, 0, len(snapshots))
	for _, snap := range snapshots {
		totalPnLPct := 0.0
		if initialBalance > 0 {
			totalPnLPct = (snap.TotalEquity - initialBalance) / initialBalance * 100
		}

		history = append(history, EquityPoint{
			Timestamp:        snap.Timestamp.UTC().Format(time.RFC3339),
			TotalEquity:      snap.TotalEquity,
			AvailableBalance: snap.Balance,
			TotalPnL:         snap.TotalEquity - initialBalance,
			TotalPnLPct:      totalPnLPct,
			PositionCount:    snap.PositionCount,
			MarginUsedPct:    snap.MarginUsedPct,
		})
	}

	c.Header("X-Equity-Baseline", fmt.Sprintf("%s=%v", basis, initialBalance))
	c.JSON(http.StatusOK, history)
}
