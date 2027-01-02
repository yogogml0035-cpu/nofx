package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/agent"
	"nofx/store"
)

type staleConfirmBody struct {
	Error    string                `json:"error"`
	Code     string                `json:"code"`
	Params   map[string]any        `json:"params"`
	Proposal *agent.ActionProposal `json:"proposal"`
}

type sessionBody struct {
	SessionVersion   int64                  `json:"session_version"`
	Channel          string                 `json:"channel"`
	Tasks            []json.RawMessage      `json:"tasks"`
	PendingProposals []agent.ActionProposal `json:"pending_proposals"`
}

func decodeStaleConfirmBody(t *testing.T, w *httptest.ResponseRecorder) staleConfirmBody {
	t.Helper()
	var body staleConfirmBody
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), "body: %s", w.Body.String())
	return body
}

func decodeSessionBody(t *testing.T, raw []byte) sessionBody {
	t.Helper()
	var body sessionBody
	require.NoError(t, json.Unmarshal(raw, &body), "body: %s", raw)
	return body
}

func proposalIDs(cards []agent.ActionProposal) []string {
	out := make([]string, 0, len(cards))
	for _, card := range cards {
		out = append(out, card.ProposalID)
	}
	return out
}

func saveStrategyLeverage(t *testing.T, srv *Server, uid, strategyID string, leverage int) int64 {
	t.Helper()
	current, err := srv.store.Strategy().Get(uid, strategyID)
	require.NoError(t, err)
	cfg, err := current.ParseConfig()
	require.NoError(t, err)
	cfg.RiskControl.BTCETHMaxLeverage = leverage
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	current.Config = string(raw)
	saved, err := srv.store.Strategy().SaveVersion(current, current.Version)
	require.NoError(t, err)
	return saved
}

func strategyLeverage(t *testing.T, srv *Server, uid, strategyID string) int {
	t.Helper()
	current, err := srv.store.Strategy().Get(uid, strategyID)
	require.NoError(t, err)
	cfg, err := current.ParseConfig()
	require.NoError(t, err)
	return cfg.RiskControl.BTCETHMaxLeverage
}

// AC-05: a stale confirm answers 409 with the CURRENT card, the stale row is
// superseded and never executes, a rebuilt API restores the pending card from
// the session read model without extending its expiry, and only a fresh
// confirmation of the re-displayed content executes (T5b).
func TestAgentProposalEndpoints_Stale409RedisplaysCurrentCardAndSessionRestoresIt(t *testing.T) {
	srv, ag, tokenA, _ := newAgentProposalAPITestEnv(t)
	prop := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	require.Len(t, prop.Diff, 1)
	assert.Equal(t, "5", prop.Diff[0].Before)

	// The web saves 7 after the card was drawn (5 -> 12).
	savedVersion := saveStrategyLeverage(t, srv, "user-a", "strat-user-a", 7)

	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	body := decodeStaleConfirmBody(t, w)
	t.Logf("DECISIVE AC-05 409 body: %s", w.Body.String())
	assert.Equal(t, "PROPOSAL_STALE", body.Code)
	assert.NotNil(t, body.Params)
	assert.Empty(t, body.Error, "v2 stale error body must not carry v1 error string")
	require.NotNil(t, body.Proposal, "the 409 body must re-display the current card")
	assert.Equal(t, agent.ProposalActionStrategyUpdate, body.Proposal.ActionKind)
	assert.Equal(t, agent.ProposalStatusPending, body.Proposal.Status)
	assert.Equal(t, "web", body.Proposal.Channel)
	assert.NotEqual(t, prop.ProposalID, body.Proposal.ProposalID, "the re-displayed card is a fresh confirmation")
	assert.Equal(t, savedVersion, body.Proposal.ObjectVersion, "the card shows the current object version")
	require.Len(t, body.Proposal.Diff, 1)
	assert.Equal(t, "7", body.Proposal.Diff[0].Before, "the diff shows the current value, not the one the stale card saw")
	assert.Equal(t, "12", body.Proposal.Diff[0].After)
	assert.False(t, body.Proposal.ExpiresAt.IsZero())

	staleRow, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", prop.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusSuperseded, staleRow.Status)
	assert.Equal(t, 7, strategyLeverage(t, srv, "user-a", "strat-user-a"), "a stale confirm must not write")

	// The stale card never executes on a later confirm.
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "PROPOSAL_ALREADY_RESOLVED")
	assert.Equal(t, 7, strategyLeverage(t, srv, "user-a", "strat-user-a"))

	// A rebuilt API restores the pending card from the session read model.
	rebuilt := agent.NewWebHandler(agent.New(srv.traderManager, srv.store, agent.DefaultConfig(), slog.Default()), slog.Default())
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/agent/session", nil).
		WithContext(agent.WithStoreUserID(context.Background(), "user-a"))
	rebuilt.HandleGetSession(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	t.Logf("DECISIVE AC-05 rebuilt session: %s", rec.Body.String())
	session := decodeSessionBody(t, rec.Body.Bytes())
	assert.Equal(t, staleRow.SessionGeneration, session.SessionVersion)
	assert.Equal(t, "web", session.Channel)
	assert.NotNil(t, session.Tasks)
	require.Len(t, session.PendingProposals, 1)
	assert.Equal(t, body.Proposal.ProposalID, session.PendingProposals[0].ProposalID)
	assert.Equal(t, body.Proposal.ExpiresAt.UnixMilli(), session.PendingProposals[0].ExpiresAt.UnixMilli(), "the read model must not extend the card's expiry")
	require.Len(t, session.PendingProposals[0].Diff, 1)
	assert.Equal(t, "7", session.PendingProposals[0].Diff[0].Before)

	// Only a fresh confirmation of the re-displayed content executes.
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+body.Proposal.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 12, strategyLeverage(t, srv, "user-a", "strat-user-a"))
}

// AC-05/AC-06: the session read model lists only the caller's own unexpired
// pending cards on the caller's channel.
func TestAgentProposalEndpoints_SessionListsOnlyOwnUnexpiredPendingCards(t *testing.T) {
	srv, ag, tokenA, tokenB := newAgentProposalAPITestEnv(t)
	propA := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	propB := triggerProposalViaTurnAs(t, ag, "user-b", "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-b","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	require.NotEqual(t, propA.ProposalID, propB.ProposalID)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	t.Logf("DECISIVE AC-05 session user-a: %s", w.Body.String())
	sessionA := decodeSessionBody(t, w.Body.Bytes())
	assert.Equal(t, "web", sessionA.Channel)
	assert.Contains(t, proposalIDs(sessionA.PendingProposals), propA.ProposalID)
	assert.NotContains(t, proposalIDs(sessionA.PendingProposals), propB.ProposalID, "another user's card is never listed")
	sessionB := decodeSessionBody(t, performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", tokenB, "").Body.Bytes())
	assert.Contains(t, proposalIDs(sessionB.PendingProposals), propB.ProposalID)
	assert.NotContains(t, proposalIDs(sessionB.PendingProposals), propA.ProposalID)

	// An expired card leaves the read model; its expiry stays the one fixed at creation.
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	ag.SetProposalClock(func() time.Time { return base })
	expiring := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"btc_eth_max_leverage":13}}}`)
	require.Equal(t, base.Add(5*time.Minute).UnixMilli(), expiring.ExpiresAt.UnixMilli())
	ag.SetProposalClock(func() time.Time { return base.Add(5*time.Minute + time.Second) })
	sessionA = decodeSessionBody(t, performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", tokenA, "").Body.Bytes())
	assert.NotContains(t, proposalIDs(sessionA.PendingProposals), expiring.ProposalID, "an expired card is not pending")
	row, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", expiring.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusExpired, row.Status)
}

// AC-05: an object the user can no longer read (re-owned after the card was
// drawn) makes the confirm 409 stale, supersedes the row, executes nothing and
// re-displays nothing. Another user's proposal stays 404.
func TestAgentProposalEndpoints_OwnershipLossIsStaleWithoutRedisplay(t *testing.T) {
	srv, ag, tokenA, tokenB := newAgentProposalAPITestEnv(t)
	prop := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a-unused","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	require.NoError(t, srv.store.GormDB().Model(&store.Strategy{}).Where("id = ?", "strat-user-a-unused").
		Update("user_id", "user-b").Error)

	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	body := decodeStaleConfirmBody(t, w)
	t.Logf("DECISIVE AC-05 ownership 409 body: %s", w.Body.String())
	assert.Equal(t, "PROPOSAL_STALE", body.Code)
	assert.Nil(t, body.Proposal, "an object the user cannot read is not re-displayed")
	row, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", prop.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusSuperseded, row.Status)
	assert.Equal(t, 5, strategyLeverage(t, srv, "user-b", "strat-user-a-unused"))
	assert.Equal(t, http.StatusNotFound,
		performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenB, `{"option":"confirm","session_version":0}`).Code)
}
