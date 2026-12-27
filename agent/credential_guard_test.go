package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunAgenticTurnBlocksCredentialInputBeforeModelOrHistory(t *testing.T) {
	client := &scriptedAIClient{}
	a := newAgenticTestAgent(client)

	reply, handled, err := a.runAgenticTurn(context.Background(), "user", 1, "zh", "api_key=abcd efgh", nil)
	require.NoError(t, err)
	require.True(t, handled)
	require.Zero(t, client.fullCalls, "credential input must not reach the model")
	require.Zero(t, client.plainCalls, "credential input must not reach the model")
	require.NotContains(t, reply, "abcd")
	require.Contains(t, reply, "交易所配置")
	for _, msg := range a.history.Get(1) {
		require.NotContains(t, msg.Content, "abcd", "credential input must not enter history")
	}
}
