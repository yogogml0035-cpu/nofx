package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestT08StoreProposalDropsLegacyFieldsAndHidesInternalJSON(t *testing.T) {
	t08OpenDualStores(t, "fld", func(t *testing.T, dialect string, st *Store) {
		_ = dialect
		typ := reflect.TypeOf(ActionProposal{})
		for _, f := range []string{"Title", "Summary", "DataReliability", "Lang"} {
			_, ok := typ.FieldByName(f)
			assert.Falsef(t, ok, "store.ActionProposal legacy field %s must be removed", f)
		}
		_, hasTarget := typ.FieldByName("TargetName")
		assert.True(t, hasTarget, "store.ActionProposal must have TargetName")

		now := time.Now().UTC().UnixMilli()
		row := &ActionProposal{
			ID: "prop_json_hide_1", UserID: "user-a", Channel: "web", SessionGeneration: 0,
			ObjectType: "trader", ObjectID: "trader-1", ActionKind: "trader.start", TargetName: "长线",
			Status: ProposalStatusFailed, ExpiresAt: now + 60000, CreatedAt: now, UpdatedAt: now,
			ParameterDigest: strings.Repeat("b", 64),
			Result:          `{"operation_id":"op_1","payload":{"occupant_owner_user_id":"secret-owner-id","occupant_name_at_failure":"长线"}}`,
		}
		require.NoError(t, st.ActionProposal().Create(context.Background(), row))
		got, err := st.ActionProposal().GetForUser(context.Background(), "user-a", row.ID)
		require.NoError(t, err)
		raw, err := json.Marshal(got)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		for _, k := range []string{"result", "parameter_digest", "args_json", "user_id", "title", "summary", "lang"} {
			assert.NotContains(t, m, k, "direct DB row JSON must not expose internal field %s", k)
		}
		assert.NotContains(t, string(raw), "secret-owner-id")
		assert.True(t, st.GormDB().Migrator().HasColumn("action_proposals", "target_name"))
	})
}

func TestT08SanitizeStoredProposalResultAllowlist(t *testing.T) {
	const hexKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	in := ProposalResult{
		OperationID: "op_san_1", Stage: "close_incomplete", Code: "",
		RefreshScopes: []string{"positions", "account"}, ProcessedAt: 12345,
		Payload: map[string]any{
			"account_key": hexKey, "error": "RAW_ADAPTER_SECRET dispatch timeout", "error_code": "ACCOUNT_BUSY",
			"protection_error": "RAW_PROT", "intent_error": "RAW_INTENT", "read_error": "RAW_READ",
			"risk_trader_id": "trader-internal", "unknown_junk": "junk",
			"warning":                "已提交委托仍可能成交（不可撤回）",
			"warnings":               []string{"旧警告"},
			"occupant_owner_user_id": "owner-internal-1", "occupant_name_at_failure": "长线", "occupant_trader_id": "tr-occ-1",
			"symbol": "BTCUSDT", "action": "close_long", "side": "long",
			"requested_quantity": 1.5, "remaining_quantity": 0.25,
			"remaining":       map[string]any{"remaining_quantity": 0.25, "filled_quantity": 1.25, "read_error": "RAW_NESTED_READ"},
			"verification":    map[string]any{"checked": true, "resent": false, "orders_error": "RAW_ORD", "positions_error": "RAW_POS"},
			"emergency_close": map[string]any{"stage": "closed", "resent": true, "error": "RAW_EMERGENCY"},
		},
	}
	out := SanitizeStoredProposalResult(in)
	assert.Equal(t, "op_san_1", out.OperationID)
	assert.Equal(t, "close_incomplete", out.Stage, "real non-failed stage must not be flattened to failed")
	assert.Equal(t, []string{"positions", "account"}, out.RefreshScopes)
	p := out.Payload
	for _, k := range []string{"account_key", "protection_error", "intent_error", "read_error", "risk_trader_id", "unknown_junk", "warning", "warnings", "error_code"} {
		assert.NotContains(t, p, k, "unsafe/legacy key %s must be stripped", k)
	}
	assert.Equal(t, "owner-internal-1", p["occupant_owner_user_id"], "internal owner kept only in DB result")
	assert.Equal(t, "长线", p["occupant_name_at_failure"])
	assert.Equal(t, "ACCOUNT_BUSY", out.Code, "safe error_code lifted to Code")
	assert.Equal(t, true, p["in_flight_cancel_risk"], "stop warning converted to structured bool")
	assert.Equal(t, "BTCUSDT", p["symbol"])
	assert.EqualValues(t, 0.25, p["remaining_quantity"])
	rem, ok := p["remaining"].(map[string]any)
	require.True(t, ok)
	assert.EqualValues(t, 0.25, rem["remaining_quantity"])
	assert.NotContains(t, rem, "read_error")
	ver, ok := p["verification"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, ver["checked"])
	assert.NotContains(t, ver, "orders_error")
	em, ok := p["emergency_close"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, em, "error")
	encoded, _ := json.Marshal(out)
	for _, marker := range []string{hexKey, "RAW_ADAPTER_SECRET", "RAW_PROT", "RAW_INTENT", "RAW_NESTED_READ", "RAW_ORD", "RAW_EMERGENCY"} {
		assert.NotContains(t, string(encoded), marker)
	}

	safeIn := ProposalResult{
		OperationID: "op_safe_1", Stage: "failed", Code: "delivery_unconfirmed",
		Payload: map[string]any{
			"code": "delivery_unconfirmed", "error": "卡片投递未确认，本次操作未生效。", "error_user_safe": true,
			"account_key": hexKey,
		},
	}
	safeOut := SanitizeStoredProposalResult(safeIn)
	assert.Equal(t, "delivery_unconfirmed", safeOut.Code)
	assert.Equal(t, "delivery_unconfirmed", safeOut.Payload["code"])
	assert.NotContains(t, safeOut.Payload, "account_key")
	capIn := ProposalResult{
		OperationID: "op_cap_1", Stage: "not_sent",
		Payload: map[string]any{"safe_reason": "loss at stop 100 USDT exceeds 2% cap", "error": "raw exchange body"},
	}
	capOut := SanitizeStoredProposalResult(capIn)
	assert.Contains(t, capOut.Payload["safe_reason"], "exceeds")
	assert.Equal(t, "loss at stop 100 USDT exceeds 2% cap", capOut.Payload["error"], "typed safe_reason overrides unsafe error text")
}

func TestT08StoreConfirmAndFinalizeSanitizeResults(t *testing.T) {
	t08OpenDualStores(t, "csan", func(t *testing.T, dialect string, st *Store) {
		_ = dialect
		ctx := context.Background()
		now := time.Now().UTC()
		newRow := func(id, kind string) *ActionProposal {
			p := &ActionProposal{
				ID: id, UserID: "user-san", Channel: "web", SessionGeneration: 0,
				ObjectType: "strategy", ObjectID: "strat-1", ObjectVersion: 1, ActionKind: kind,
				Options: `[{"key":"confirm"}]`, Status: ProposalStatusPending,
				ExpiresAt: now.Add(5 * time.Minute).UnixMilli(), CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli(),
			}
			require.NoError(t, st.ActionProposal().Create(ctx, p))
			return p
		}

		// Config-style Confirm path with dirty payload and close_incomplete stage.
		p1 := newRow("prop_store_san_confirm", "strategy.update")
		confirmed, _, err := st.ActionProposal().Confirm(ctx, "user-san", p1.ID, "confirm", now,
			func(*gorm.DB, *ActionProposal) error { return nil },
			func(*gorm.DB, *ActionProposal, string) (ProposalResult, error) {
				return ProposalResult{
					Stage: "close_incomplete",
					Payload: map[string]any{
						"account_key": strings.Repeat("c", 64), "error": "raw close incomplete err",
						"remaining_quantity": 0.25, "symbol": "BTCUSDT",
					},
				}, nil
			})
		require.NoError(t, err)
		require.NotNil(t, confirmed)
		dec, err := confirmed.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, "close_incomplete", dec.Stage)
		assert.NotContains(t, dec.Payload, "account_key")
		assert.EqualValues(t, 0.25, dec.Payload["remaining_quantity"])
		encoded, _ := json.Marshal(dec)
		assert.NotContains(t, string(encoded), "raw close incomplete err")
		// expires_at never rewritten by Confirm
		assert.Equal(t, p1.ExpiresAt, confirmed.ExpiresAt)

		// Two-phase FinalizeExecuting with untyped raw error must never store err.Error().
		p2 := newRow("prop_store_san_fail", "trader.start")
		_, _, _, err = st.ActionProposal().ClaimExecuting(ctx, "user-san", p2.ID, "confirm", now, nil)
		require.NoError(t, err)
		rawMarker := "RAW_EXEC_ERR_MARKER_9f8e7d6c5b"
		failed, err := st.ActionProposal().FinalizeExecuting(ctx, "user-san", p2.ID, now, ProposalResult{
			Stage: "failed", Code: "ACCOUNT_BUSY",
			Payload: map[string]any{"account_key": strings.Repeat("d", 64)},
		}, errors.New(rawMarker))
		require.NoError(t, err)
		require.Equal(t, ProposalStatusFailed, failed.Status)
		df, err := failed.DecodeResult()
		require.NoError(t, err)
		assert.NotContains(t, fmt.Sprint(df.Payload["error"]), rawMarker)
		assert.NotContains(t, failed.Result, rawMarker)
		assert.NotContains(t, failed.Result, strings.Repeat("d", 64))

		// T07 FailPendingDelivery code survives store sanitizer unmodified.
		p3 := newRow("prop_store_san_deliv", "trader.start")
		require.NoError(t, st.GormDB().Model(&ActionProposal{}).Where("id = ?", p3.ID).Update("channel", "telegram").Error)
		ok, err := st.ActionProposal().FailPendingDelivery(ctx, "user-san", p3.ID, now)
		require.NoError(t, err)
		require.True(t, ok)
		dRow, err := st.ActionProposal().GetForUser(ctx, "user-san", p3.ID)
		require.NoError(t, err)
		dd, err := dRow.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, "delivery_unconfirmed", dd.Code)
		assert.Equal(t, "delivery_unconfirmed", dd.Payload["code"])
	})
}
