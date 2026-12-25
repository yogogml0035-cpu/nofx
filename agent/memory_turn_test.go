package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPostResponseMaintenanceUsesTurnClientAndReplacesHistory(t *testing.T) {
	a := New(nil, newWorkspaceTestStore(t), DefaultConfig(), slog.Default())
	userID := int64(31)
	for i := 0; i < recentConversationMessages+2; i++ {
		a.history.Add(userID, "user", fmt.Sprintf("turn %d %s", i, strings.Repeat("细节", 120)))
	}
	require.Greater(t, estimateChatMessagesTokens(a.history.Get(userID)), shortTermCompressThreshold)

	turnClient := &scriptedAIClient{plainResponse: `{"current_goal":"压缩后的目标","active_flow":"","open_loops":[],"important_facts":[]}`}
	pinned := &scriptedAIClient{}
	a.SetAIClient(pinned)

	// thinkAndAct installs the turn context (carrying this turn's client) before
	// the legacy paths hand off to post-response maintenance.
	a.setActiveTurnContext(userID, WithTurnAIClient(context.Background(), turnClient))
	a.runPostResponseMaintenanceAsync(userID)

	require.Eventually(t, func() bool {
		return len(a.history.Get(userID)) == recentConversationMessages
	}, 5*time.Second, 10*time.Millisecond, "history must be Replace()d with the recent window")
	require.GreaterOrEqual(t, turnClient.plainCalls, 2, "incremental update and compression must both run on this turn's model")
	require.Equal(t, 0, pinned.plainCalls, "a pinned client must not serve another turn's maintenance")
	require.Equal(t, "压缩后的目标", a.getTaskState(userID).CurrentGoal)
}
