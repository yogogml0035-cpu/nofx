package manager

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/mcp"
	"nofx/store"
)

func TestLoadUserTradersFromStoreKeepsPersistedProtocol(t *testing.T) {
	// A process restart must rebuild each trader with the protocol persisted
	// on its model row, not the protocol the provider would default to.
	cases := []struct {
		name     string
		provider string
		protocol string
	}{
		{"deepseek row switched to responses", "deepseek", string(mcp.APIProtocolOpenAIResponses)},
		{"openai row switched to chat completions", "openai", string(mcp.APIProtocolOpenAIChatCompletions)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.New(filepath.Join(t.TempDir(), "restart-protocol.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })

			protocol := tc.protocol
			modelID, err := st.AIModel().UpsertWithProvider(
				"user-1", "model-restart", tc.provider, "Restart model", true, "sk-test", "https://relay.example/v1", "relay-model", "low",
				store.ModelCapabilityUpdate{APIProtocol: &protocol},
			)
			require.NoError(t, err)
			require.NoError(t, st.GormDB().Create(&store.Exchange{
				ID: "exchange-restart", UserID: "user-1", Name: "Gate fake", Type: "cex",
				ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
			}).Error)
			cfg := store.GetDefaultStrategyConfig("en")
			raw, err := json.Marshal(cfg)
			require.NoError(t, err)
			require.NoError(t, st.Strategy().Create(&store.Strategy{
				ID: "strategy-restart", UserID: "user-1", Name: "restart", Config: string(raw),
			}))
			require.NoError(t, st.Trader().Create(&store.Trader{
				ID: "trader-restart", UserID: "user-1", Name: "trader-restart", AIModelID: modelID,
				ExchangeID: "exchange-restart", StrategyID: "strategy-restart",
				InitialBalance: 100, ScanIntervalMinutes: 3,
			}))

			tm := newStoppedOnCleanupManager(t)
			require.NoError(t, tm.LoadUserTradersFromStore(st, "user-1"))
			instance, err := tm.GetTrader("trader-restart")
			require.NoError(t, err)
			require.Equal(t, mcp.APIProtocol(tc.protocol), instance.AIProtocol())
		})
	}
}
