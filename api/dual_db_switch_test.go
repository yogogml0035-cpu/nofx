package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacyMemoryProposalIsRefusedAfterMigration(t *testing.T) {
	srv, _, tokenA, _ := newAgentProposalAPITestEnv(t)
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/legacy-mem-proposal-001/confirm", tokenA, `{"option":"confirm","session_version":0}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "PROPOSAL_NOT_FOUND")
}
