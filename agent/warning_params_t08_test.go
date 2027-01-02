package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestT08WarningParamsAllowlistKeepsBusinessTraderName(t *testing.T) {
	t08AgentDualStores(t, "warnallow", func(t *testing.T, _ string, st *store.Store) {
		uid := "u-warn-allow"
		now := int64(1798700000000)
		row := &store.ActionProposal{
			ID: "prop-warn-allow", UserID: uid, Channel: "web", SessionGeneration: 0,
			ObjectType: "trader", ObjectID: "tr-warn-1", ObjectVersion: 1,
			ActionKind: "trader.update", ToolName: "manage_trader", ArgsJSON: "{}",
			TargetName: "Alpha", Diff: "[]", Options: `[{"key":"confirm","style":"primary"},{"key":"cancel","style":"secondary"}]`,
			AffectedSet: "[]", ParameterDigest: "d", Risk: "medium", ExpiresAt: now + 300000,
			Status: "pending", CreatedAt: now, UpdatedAt: now,
		}
		row.Warnings = `[{"code":"trader_running_reload","params":{"trader_name":"短线Alpha","account_key":"SECRET-KEY","occupant_owner_user_id":"u-other","error":"raw boom"}},{"code":"strategy_running_version_hold","params":{"trader_name":"网格Beta"}}]`
		require.NoError(t, st.GormDB().Create(row).Error)
		fresh, err := st.ActionProposal().GetForUser(context.Background(), uid, row.ID)
		require.NoError(t, err)

		card, err := ProjectProposalWire(st, fresh, uid)
		require.NoError(t, err)
		require.Len(t, card.Warnings, 2)
		assert.Equal(t, "trader_running_reload", card.Warnings[0].Code)
		assert.Equal(t, "短线Alpha", card.Warnings[0].Params["trader_name"])
		assert.Equal(t, "网格Beta", card.Warnings[1].Params["trader_name"])
		for _, w := range card.Warnings {
			assert.NotContains(t, w.Params, "account_key")
			assert.NotContains(t, w.Params, "occupant_owner_user_id")
			assert.NotContains(t, w.Params, "error")
		}
	})
}
