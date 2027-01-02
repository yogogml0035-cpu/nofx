package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestT08WireProposalStructuredShapeAndAllStatusAllowlist(t *testing.T) {
	t08AgentDualStores(t, "wire", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		typ := reflect.TypeOf(ActionProposal{})
		for _, f := range []string{"Title", "Summary", "DataReliability", "ParameterDigest", "ErrorMessage"} {
			_, ok := typ.FieldByName(f)
			assert.Falsef(t, ok, "wire ActionProposal field %s must be removed", f)
		}
		dtyp := reflect.TypeOf(ProposalDiffItem{})
		_, hasLabel := dtyp.FieldByName("Label")
		assert.False(t, hasLabel, "ProposalDiffItem.Label must be removed")
		otyp := reflect.TypeOf(ProposalOption{})
		_, hasOptLabel := otyp.FieldByName("Label")
		assert.False(t, hasOptLabel, "ProposalOption.Label must be removed")
		rtyp := reflect.TypeOf(ProposalExecutionResult{})
		_, hasMsg := rtyp.FieldByName("Message")
		assert.False(t, hasMsg, "ProposalExecutionResult.Message must be removed")

		now := time.Now().UTC().UnixMilli()
		const hexKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		stagesByStatus := map[string]string{
			"pending": "prepared", "executing": "dispatching", "confirmed": "close_incomplete",
			"failed": "failed", "cancelled": "cancelled", "expired": "expired", "superseded": "superseded",
		}
		statuses := []string{
			store.ProposalStatusPending, store.ProposalStatusExecuting, store.ProposalStatusConfirmed,
			store.ProposalStatusFailed, store.ProposalStatusCancelled, store.ProposalStatusExpired,
			store.ProposalStatusSuperseded,
		}
		for i, status := range statuses {
			code := ""
			if status == store.ProposalStatusFailed {
				code = "PROPOSAL_EXECUTION_FAILED"
			}
			resultJSON, err := json.Marshal(store.ProposalResult{
				OperationID: "op_v2_1", Stage: stagesByStatus[status], Code: code,
				RefreshScopes: []string{"positions"}, ProcessedAt: 123,
				Payload: map[string]any{
					"account_key": hexKey, "error": "RAW_ERR_LEAK dispatchErr secret", "protection_error": "RAW_PROT_LEAK",
					"intent_error": "RAW_INTENT_LEAK", "occupant_owner_user_id": "owner-secret-uuid-88",
					"occupant_name_at_failure": "隐藏占用者", "symbol": "BTCUSDT", "remaining_quantity": 0.25,
				},
			})
			require.NoError(t, err)
			row := &store.ActionProposal{
				ID: "prop_v2_shape_" + status, UserID: "user-a", Channel: "web", SessionGeneration: 0,
				ObjectType: "trade", ObjectID: "obj-internal-uuid-9", ObjectVersion: 7, ActionKind: ProposalActionTradeExecute,
				ArgsJSON: `{"symbol":"BTCUSDT"}`, TargetName: "BTCUSDT",
				Diff:        `[{"field":"quantity","label":"数量","before":"1","after":"0.5","unit":"BTC"},{"field":"mode","label":"模式","before":"cross","after":"isolated"}]`,
				Warnings:    `[{"code":"large_order_review","params":{"notional":250}}]`,
				Options:     `[{"key":"confirm","label":"确认执行","description":"desc","style":"primary"}]`,
				AffectedSet: `[]`, Risk: "high", ExpiresAt: now + 300000, CreatedAt: now - int64(i*10), UpdatedAt: now - int64(i*10),
				Status: status,
				Result: string(resultJSON),
			}
			require.NoError(t, st.GormDB().Create(row).Error)
			card, err := wireProposalFromStore(row)
			require.NoError(t, err)
			raw, err := json.Marshal(card)
			require.NoError(t, err)
			rawStr := string(raw)
			var m map[string]any
			require.NoError(t, json.Unmarshal(raw, &m))

			for _, k := range []string{"title", "summary", "data_reliability", "parameter_digest", "error_message", "error", "message", "account_key", "occupant_owner_user_id", "occupant_name_at_failure"} {
				assert.NotContainsf(t, m, k, "wire card for status %s must not have key %s", status, k)
			}
			for _, marker := range []string{hexKey, "RAW_ERR_LEAK", "RAW_PROT_LEAK", "RAW_INTENT_LEAK", "owner-secret-uuid-88", "隐藏占用者", "occupant_owner_user_id"} {
				assert.NotContainsf(t, rawStr, marker, "status %s wire JSON leaked marker", status)
			}
			assert.Equal(t, "BTCUSDT", m["target_name"])
			assert.Equal(t, status, m["status"])
			assert.NotEmpty(t, m["created_at"])

			diffArr, ok := m["diff"].([]any)
			require.True(t, ok, "diff must be JSON array: %s", rawStr)
			require.Len(t, diffArr, 2)
			d0 := diffArr[0].(map[string]any)
			assert.Equal(t, "quantity", d0["field"])
			assert.NotContains(t, d0, "label")
			assert.Equal(t, "BTC", d0["unit"])

			wArr, ok := m["warnings"].([]any)
			require.True(t, ok)
			require.Len(t, wArr, 1)
			w0, isObj := wArr[0].(map[string]any)
			require.Truef(t, isObj, "warnings item must be {code,params} object, got %T", wArr[0])
			assert.Equal(t, "large_order_review", w0["code"])
			assert.IsType(t, map[string]any{}, w0["params"])

			optArr, ok := m["options"].([]any)
			require.True(t, ok)
			o0 := optArr[0].(map[string]any)
			assert.Equal(t, "confirm", o0["key"])
			assert.NotContains(t, o0, "label")
			assert.NotContains(t, o0, "description")

			resMap, ok := m["result"].(map[string]any)
			require.Truef(t, ok, "v2 card result must be allowlisted JSON object on status %s, got %T", status, m["result"])
			assert.NotContains(t, resMap, "account_key")
			assert.NotContains(t, resMap, "error")
			assert.NotContains(t, resMap, "protection_error")
			assert.NotContains(t, resMap, "occupant_owner_user_id")
			assert.Equal(t, "BTCUSDT", resMap["symbol"])
			assert.EqualValues(t, 0.25, resMap["remaining_quantity"])
			assert.Equal(t, "op_v2_1", resMap["operation_id"])
		}
	})
}

func TestT08HTTPErrorsStructuredEnvelopeAndStrictBodyDecode(t *testing.T) {
	t08AgentDualStores(t, "http", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		_, wh := t08AgentNewWebHandler(st)
		now := time.Now().UTC().UnixMilli()

		mkCard := func(id, owner, channel string) *store.ActionProposal {
			p := &store.ActionProposal{
				ID: id, UserID: owner, Channel: channel, SessionGeneration: 0,
				ObjectType: "trader", ObjectID: "tr-1", ObjectVersion: 1, ActionKind: ProposalActionTraderStart,
				TargetName: "同名交易员", Options: `[{"key":"confirm"}]`, Status: store.ProposalStatusPending,
				ExpiresAt: now + 300000, CreatedAt: now, UpdatedAt: now,
			}
			require.NoError(t, st.GormDB().Create(p).Error)
			return p
		}
		assertEnvelope := func(label string, rw *httptest.ResponseRecorder, wantStatus int, wantCode string) map[string]any {
			t.Helper()
			assert.Equalf(t, wantStatus, rw.Code, "%s body=%s", label, rw.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(rw.Body.Bytes(), &body), "%s", label)
			assert.NotContainsf(t, body, "error", "%s must not carry error alias: %s", label, rw.Body.String())
			assert.NotContainsf(t, body, "error_message", "%s must not carry error_message: %s", label, rw.Body.String())
			assert.NotContainsf(t, body, "message", "%s must not carry message alias: %s", label, rw.Body.String())
			code, _ := body["code"].(string)
			assert.NotEmptyf(t, code, "%s must carry non-empty code: %s", label, rw.Body.String())
			if wantCode != "" {
				assert.Equalf(t, wantCode, code, "%s code", label)
			}
			assert.IsTypef(t, map[string]any{}, body["params"], "%s params must be non-null object: %s", label, rw.Body.String())
			return body
		}

		rw, req := t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/prop_missing_404/confirm", `{"option":"confirm","session_version":0}`)
		wh.HandleConfirmProposal(rw, req)
		assertEnvelope("404 not found", rw, 404, "PROPOSAL_NOT_FOUND")

		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/prop_missing_404/confirm", `{"option":`)
		wh.HandleConfirmProposal(rw, req)
		assertEnvelope("400 bad json", rw, 400, "")

		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/prop_missing_404/confirm", `{"option":"confirm","session_version":"0"}`)
		wh.HandleConfirmProposal(rw, req)
		assertEnvelope("400 string session_version", rw, 400, "")

		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/prop_missing_404/confirm", `{"option":"confirm"}`)
		wh.HandleConfirmProposal(rw, req)
		assertEnvelope("400 missing session_version", rw, 400, "SESSION_VERSION_REQUIRED")

		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/prop_missing_404/confirm", `{"session_version":0}`)
		wh.HandleConfirmProposal(rw, req)
		assertEnvelope("400 missing option", rw, 400, "PROPOSAL_INVALID_OPTION")

		for i, body := range []string{
			`{"session_version":0,"option":""}`,
			`{"session_version":0,"option":null}`,
			`{"session_version":0,"target_trader_id":""}`,
			`{"session_version":0,"target_trader_id":null}`,
			`{"session_version":0,"target_trader_id":"tr-x"}`,
		} {
			id := fmt.Sprintf("prop_cancel_strict_%d", i)
			mkCard(id, "user-a", "web")
			rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/"+id+"/cancel", body)
			wh.HandleCancelProposal(rw, req)
			assertEnvelope("cancel strict "+body, rw, 400, "PROPOSAL_VALIDATION_FAILED")
			var cnt int64
			require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ? AND status = ?", id, "pending").Count(&cnt).Error)
			assert.Equal(t, int64(1), cnt)
		}
		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/prop_missing_404/cancel", `{"session_version":0}`)
		wh.HandleCancelProposal(rw, req)
		assertEnvelope("clean cancel body 404", rw, 404, "PROPOSAL_NOT_FOUND")

		tgCard := mkCard("prop_tg_cross_chan", "user-a", "telegram")
		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/"+tgCard.ID+"/confirm", `{"option":"confirm","session_version":0}`)
		wh.HandleConfirmProposal(rw, req)
		assertEnvelope("cross-channel 404", rw, 404, "PROPOSAL_NOT_FOUND")
		assert.NotContains(t, rw.Body.String(), "同名交易员")

		bCard := mkCard("prop_other_user_card", "user-b", "web")
		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/proposals/"+bCard.ID+"/confirm", `{"option":"confirm","session_version":0}`)
		wh.HandleConfirmProposal(rw, req)
		assertEnvelope("cross-user 404", rw, 404, "PROPOSAL_NOT_FOUND")

		rw, req = t08AgentHTTPReq("user-a", "web", http.MethodPost, "/api/agent/tasks", `{"request_id":"req-t08-target","message":"确认","session_version":0}`)
		wh.HandleCreateTask(rw, req)
		assertEnvelope("standalone confirm 400", rw, 400, "PROPOSAL_TARGET_REQUIRED")

		rw2 := httptest.NewRecorder()
		wh.writeTaskError(rw2, &PositionRefError{
			HTTPStatus: http.StatusConflict, Code: "POSITION_REF_STALE", Message: "raw internal position detail leak",
			Params: map[string]any{"lifecycle_id": "lc-1", "revision": 3, "current_revision": 4},
		}, 0)
		assertEnvelope("POSITION_REF_STALE", rw2, 409, "POSITION_REF_STALE")
		var prBody map[string]any
		require.NoError(t, json.Unmarshal(rw2.Body.Bytes(), &prBody))
		params := prBody["params"].(map[string]any)
		assert.EqualValues(t, 3, params["revision"])
		assert.EqualValues(t, 4, params["current_revision"])
		assert.NotContains(t, rw2.Body.String(), "raw internal position detail leak")

		rw3 := httptest.NewRecorder()
		wh.writeTaskError(rw3, fmt.Errorf("%w: SECRET_RAW_REASON_MARKER", ErrInvalidTaskRequest), 0)
		assertEnvelope("wrapped invalid task", rw3, 400, "INVALID_TASK_REQUEST")
		assert.NotContains(t, rw3.Body.String(), "SECRET_RAW_REASON_MARKER")

		for _, e := range []struct {
			err  error
			want int
			code string
		}{
			{fmt.Errorf("%w: raw invalid option marker X9", ErrProposalInvalidOption), 400, "PROPOSAL_INVALID_OPTION"},
			{fmt.Errorf("%w: raw validation marker Y8", ErrProposalValidation), 400, "PROPOSAL_VALIDATION_FAILED"},
			{fmt.Errorf("%w: raw exec marker Z7", ErrProposalExecution), 500, "PROPOSAL_EXECUTION_FAILED"},
			{fmt.Errorf("%w: raw invalid marker W6", store.ErrProposalInvalid), 400, "PROPOSAL_INVALID"},
		} {
			rw4 := httptest.NewRecorder()
			writeProposalError(rw4, e.err)
			body := assertEnvelope("proposal err "+e.code, rw4, e.want, e.code)
			rawStr, _ := json.Marshal(body)
			assert.NotContains(t, string(rawStr), "marker ")
		}
	})
}

func TestT08SessionQueryFailureReturnsNon2xxAndV2Shape(t *testing.T) {
	t08AgentDualStores(t, "sess", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		_, wh := t08AgentNewWebHandler(st)
		now := time.Now().UTC().UnixMilli()
		p := &store.ActionProposal{
			ID: "prop_bad_warn_json", UserID: "user-a", Channel: "web", SessionGeneration: 0,
			ObjectType: "trader", ObjectID: "tr-1", ActionKind: ProposalActionTraderStart,
			TargetName: "测试目标", Diff: `[]`, Warnings: `"{broken-json"`, Options: `[{"key":"confirm"}]`,
			Status: store.ProposalStatusPending, ExpiresAt: now + 300000, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.GormDB().Create(p).Error)
		rw, req := t08AgentHTTPReq("user-a", "web", http.MethodGet, "/api/agent/session", "")
		wh.HandleGetSession(rw, req)
		assert.NotEqual(t, http.StatusOK, rw.Code, "corrupt warnings JSON must return non-2xx: %s", rw.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rw.Body.Bytes(), &body))
		assert.NotEmpty(t, body["code"])
		assert.IsType(t, map[string]any{}, body["params"])
		assert.NotContains(t, body, "error")
	})
}
