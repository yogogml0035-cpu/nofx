package agent

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

const reworkT07BotID int64 = 100001

func reworkT07AgentDialects() []string {
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		return []string{"sqlite", "postgres"}
	}
	return []string{"sqlite"}
}

func reworkT07AgentPGBase(t *testing.T) store.DBConfig {
	t.Helper()
	port, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	require.NoError(t, err)
	return store.DBConfig{
		Type: store.DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
}

func reworkT07AgentNewIsolatedPG(t *testing.T) store.DBConfig {
	t.Helper()
	baseCfg := reworkT07AgentPGBase(t)
	isoDB := baseCfg.DBName + "_t07rwa_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	adminGDB, err := store.InitGormWithConfig(baseCfg)
	require.NoError(t, err)
	admin, err := store.NewFromGorm(adminGDB)
	require.NoError(t, err)
	require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE "`+isoDB+`"`).Error)
	t.Cleanup(func() {
		_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
		_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS "` + isoDB + `"`).Error
		_ = admin.Close()
	})
	cfg := baseCfg
	cfg.DBName = isoDB
	return cfg
}

func reworkT07AgentOpen(dialect string, sqlitePath string, pgCfg store.DBConfig) (*store.Store, error) {
	if dialect == "postgres" {
		return store.NewWithConfig(pgCfg)
	}
	return store.New(sqlitePath)
}

func reworkT07AgentSeedStrategy(t *testing.T, st *store.Store, userID, sid string, lev int) {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.RiskControl.BTCETHMaxLeverage = lev
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: sid, UserID: userID, Name: "ReworkNonceStrat_" + sid, Config: string(raw), Version: 1,
	}))
}

func reworkT07AgentLevVer(t *testing.T, st *store.Store, userID, sid string) (int, int64) {
	t.Helper()
	s, err := st.Strategy().Get(userID, sid)
	require.NoError(t, err)
	cfg, err := s.ParseConfig()
	require.NoError(t, err)
	return cfg.RiskControl.BTCETHMaxLeverage, s.Version
}

func reworkT07AgentDraftUpdate(t *testing.T, a *Agent, sid string, targetLev int) string {
	t.Helper()
	binding, err := a.captureBinding()
	require.NoError(t, err)
	_, card := a.draftStrategyUpdate(context.Background(), "", binding, "zh", StrategyDraftArgs{
		Action: "update", StrategyID: sid,
		Config: map[string]any{"ai_config": map[string]any{"risk_control": map[string]any{"btc_eth_max_leverage": targetLev}}},
	})
	require.NotNil(t, card, "draftStrategyUpdate must return card")
	return card.ProposalID
}

func reworkT07AgentDeliver(t *testing.T, st *store.Store, userID, pid string, msgID int64) {
	t.Helper()
	ok, err := st.ActionProposal().SetTelegramMessageID(context.Background(), userID, pid, msgID, time.Now().UTC())
	require.NoError(t, err)
	require.True(t, ok)
}

func reworkT07AgentBtnAuth(msgID int64) TelegramCardAuth {
	return TelegramCardAuth{
		ChatID: 1000, ChatType: "private", SenderID: 1000, MsgSenderID: reworkT07BotID,
		BotSelfID: reworkT07BotID, MsgID: msgID, IsCallback: true,
	}
}

func reworkT07AgentReplyAuth(msgID int64) TelegramCardAuth {
	a := reworkT07AgentBtnAuth(msgID)
	a.IsCallback = false
	a.OrdinaryReply = true
	return a
}

func TestT07ReworkL1CrossStoreFrozenClockRebindReplay(t *testing.T) {
	for _, dialect := range reworkT07AgentDialects() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			const userID = "user-rework-l1"
			sqlitePath := t.TempDir() + "/l1-rework.db"
			var pgCfg store.DBConfig
			if dialect == "postgres" {
				pgCfg = reworkT07AgentNewIsolatedPG(t)
			}

			st1, err := reworkT07AgentOpen(dialect, sqlitePath, pgCfg)
			require.NoError(t, err)
			closed1 := false
			t.Cleanup(func() {
				if !closed1 {
					_ = st1.Close()
				}
			})

			T := time.Date(2026, 12, 31, 0, 0, 0, 123000000, time.UTC)
			require.NoError(t, st1.GormDB().Create(&store.User{ID: userID, Email: "rwl1@example.com", PasswordHash: "x", CreatedAt: T}).Error)
			require.NoError(t, st1.TelegramConfig().Save("123456:rework-l1-bot", ""))
			st1.TelegramConfig().SetBindTokenNowFunc(func() time.Time { return T })
			raw1, _, err := st1.TelegramConfig().IssueBindToken(userID)
			require.NoError(t, err)
			require.NoError(t, st1.TelegramConfig().ConsumeBindToken(raw1, userID, 1000, 1000, "alice"))
			require.NoError(t, st1.TelegramConfig().SetLanguage("zh"))
			cfg1, err := st1.TelegramConfig().Get()
			require.NoError(t, err)
			assert.NotEmpty(t, cfg1.BoundNonce, "initial bind must persist non-empty bound_nonce")

			var llmCalls atomic.Int64
			getLLM := func() mcp.AIClient {
				llmCalls.Add(1)
				return nil
			}
			mgrOpts := []ManagerOption{
				WithBotSelfID(reworkT07BotID),
				WithLangFunc(func() string { return "zh" }),
				WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
					return 1000, 1000, 100000, nil
				}),
			}
			m1 := NewManager(0, "tok", "rwl1@example.com", userID, getLLM, append([]ManagerOption{WithStore(st1)}, mgrOpts...)...)
			a1, _ := m1.getOrCreate(1000)

			sid1, sid2 := "rw_l1_sid1", "rw_l1_sid2"
			reworkT07AgentSeedStrategy(t, st1, userID, sid1, 5)
			reworkT07AgentSeedStrategy(t, st1, userID, sid2, 5)
			c1ID := reworkT07AgentDraftUpdate(t, a1, sid1, 12)
			c2ID := reworkT07AgentDraftUpdate(t, a1, sid2, 12)
			const m1ID, m2ID int64 = 920001, 920002
			reworkT07AgentDeliver(t, st1, userID, c1ID, m1ID)
			reworkT07AgentDeliver(t, st1, userID, c2ID, m2ID)
			rowB0, err := st1.ActionProposal().GetForUser(ctx, userID, c1ID)
			require.NoError(t, err)
			rowR0, err := st1.ActionProposal().GetForUser(ctx, userID, c2ID)
			require.NoError(t, err)

			require.NoError(t, st1.TelegramConfig().Unbind())
			cfgUnbound, err := st1.TelegramConfig().Get()
			require.NoError(t, err)
			assert.Equal(t, "", cfgUnbound.BoundNonce, "Unbind must clear bound_nonce immediately")
			st1.TelegramConfig().SetBindTokenNowFunc(nil)
			require.NoError(t, st1.Close())
			closed1 = true

			// Fresh Store instance on the same DB with the exact same frozen clock T.
			st2, err := reworkT07AgentOpen(dialect, sqlitePath, pgCfg)
			require.NoError(t, err)
			t.Cleanup(func() {
				st2.TelegramConfig().SetBindTokenNowFunc(nil)
				_ = st2.Close()
			})
			st2.TelegramConfig().SetBindTokenNowFunc(func() time.Time { return T })
			raw2, _, err := st2.TelegramConfig().IssueBindToken(userID)
			require.NoError(t, err)
			require.NoError(t, st2.TelegramConfig().ConsumeBindToken(raw2, userID, 1000, 1000, "alice"))
			cfg2, err := st2.TelegramConfig().Get()
			require.NoError(t, err)
			assert.Equal(t, cfg1.BoundAt.UTC().UnixNano(), cfg2.BoundAt.UTC().UnixNano(), "precondition: bound_at collides under frozen clock across store reopen")
			assert.NotEmpty(t, cfg2.BoundNonce)
			assert.NotEqual(t, cfg1.BoundNonce, cfg2.BoundNonce, "rebind must rotate persistent bound_nonce across store instances")

			peer, err := reworkT07AgentOpen(dialect, sqlitePath, pgCfg)
			require.NoError(t, err)
			t.Cleanup(func() { _ = peer.Close() })

			m2 := NewManager(0, "tok", "rwl1@example.com", userID, getLLM, append([]ManagerOption{WithStore(st2)}, mgrOpts...)...)
			a2, _ := m2.getOrCreate(1000)

			outBtn, errBtn := a2.ConfirmProposal(ctx, userID, 1000, c1ID, "confirm", "", "zh", reworkT07AgentBtnAuth(m1ID))
			msgRep, outRep, errRep := m2.HandleCardReply(ctx, 1000, userID, c2ID, "confirm", "zh", reworkT07AgentReplyAuth(m2ID))
			_, outCb, errCb := m2.HandleCallback(ctx, 1000, userID, c1ID, "confirm", "zh", reworkT07AgentBtnAuth(m1ID))

			rowBAfter, err := peer.ActionProposal().GetForUser(ctx, userID, c1ID)
			require.NoError(t, err)
			rowRAfter, err := peer.ActionProposal().GetForUser(ctx, userID, c2ID)
			require.NoError(t, err)
			lv1, ver1 := reworkT07AgentLevVer(t, peer, userID, sid1)
			lv2, ver2 := reworkT07AgentLevVer(t, peer, userID, sid2)

			assert.ErrorIs(t, errBtn, ErrBindingChanged, "old card C1 button after Unbind+rebind must be rejected with ErrBindingChanged")
			assert.Nil(t, outBtn)
			assert.ErrorIs(t, errRep, ErrBindingChanged, "old card C2 reply after Unbind+rebind must be rejected with ErrBindingChanged")
			assert.Nil(t, outRep)
			assert.ErrorIs(t, errCb, ErrBindingChanged, "old card C1 HandleCallback after Unbind+rebind must be rejected with ErrBindingChanged")
			assert.Nil(t, outCb)
			if cfg1.BoundNonce != "" {
				assert.NotContains(t, msgRep, cfg1.BoundNonce)
			}
			assert.Equal(t, store.ProposalStatusPending, rowBAfter.Status, "old C1 row status must remain pending after Unbind+rebind replay")
			assert.Equal(t, store.ProposalStatusPending, rowRAfter.Status, "old C2 row status must remain pending after Unbind+rebind replay")
			assert.Equal(t, rowB0.Result, rowBAfter.Result, "old C1 result must be unchanged")
			assert.Equal(t, rowR0.Result, rowRAfter.Result, "old C2 result must be unchanged")
			assert.Equal(t, 5, lv1, "old C1 must not change strategy leverage")
			assert.Equal(t, int64(1), ver1, "old C1 must not bump strategy version")
			assert.Equal(t, 5, lv2, "old C2 must not change strategy leverage")
			assert.Equal(t, int64(1), ver2, "old C2 must not bump strategy version")
			assert.Equal(t, int64(0), llmCalls.Load(), "deterministic envelope rejection must make zero LLM calls")

			// Positive control: a NEW card drafted under the rebind binding IS confirmable once.
			sid3 := "rw_l1_sid3"
			reworkT07AgentSeedStrategy(t, st2, userID, sid3, 5)
			c3ID := reworkT07AgentDraftUpdate(t, a2, sid3, 12)
			const m3ID int64 = 920003
			reworkT07AgentDeliver(t, st2, userID, c3ID, m3ID)
			outNew, errNew := a2.ConfirmProposal(ctx, userID, 1000, c3ID, "confirm", "", "zh", reworkT07AgentBtnAuth(m3ID))
			require.NoError(t, errNew, "fresh card under new binding must confirm")
			require.NotNil(t, outNew)
			lv3, ver3 := reworkT07AgentLevVer(t, peer, userID, sid3)
			assert.Equal(t, 12, lv3)
			assert.Equal(t, int64(2), ver3)

			// Fail-closed on envelope missing bind_nonce (empty after JSON decode).
			sidE := "rw_l1_sid_empty_env"
			reworkT07AgentSeedStrategy(t, st2, userID, sidE, 5)
			eID := reworkT07AgentDraftUpdate(t, a2, sidE, 12)
			const mEID int64 = 920004
			reworkT07AgentDeliver(t, st2, userID, eID, mEID)
			rowE, err := st2.ActionProposal().GetForUser(ctx, userID, eID)
			require.NoError(t, err)
			var rawMap map[string]any
			require.NoError(t, json.Unmarshal([]byte(rowE.ArgsJSON), &rawMap))
			bMap, ok := rawMap["binding"].(map[string]any)
			require.True(t, ok)
			delete(bMap, "bind_nonce")
			mutatedEnv, err := json.Marshal(rawMap)
			require.NoError(t, err)
			require.NoError(t, st2.GormDB().Model(&store.ActionProposal{}).Where("id = ?", eID).Update("args_json", string(mutatedEnv)).Error)
			_, errEConf := a2.ConfirmProposal(ctx, userID, 1000, eID, "confirm", "", "zh", reworkT07AgentBtnAuth(mEID))
			_, errECanc := a2.CancelProposal(ctx, userID, 1000, eID, "zh", reworkT07AgentBtnAuth(mEID))
			assert.ErrorIs(t, errEConf, ErrBindingChanged, "envelope with missing/empty bind_nonce must fail closed")
			assert.ErrorIs(t, errECanc, ErrBindingChanged, "cancel with missing/empty envelope bind_nonce must fail closed")
			rowEAfter, err := peer.ActionProposal().GetForUser(ctx, userID, eID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusPending, rowEAfter.Status)
			lvE, verE := reworkT07AgentLevVer(t, peer, userID, sidE)
			assert.Equal(t, 5, lvE)
			assert.Equal(t, int64(1), verE)

			// Fail-closed when DB bound_nonce is cleared to empty even while cfg.BoundSenderID is set.
			sidDBE := "rw_l1_sid_empty_db"
			reworkT07AgentSeedStrategy(t, st2, userID, sidDBE, 5)
			dbEID := reworkT07AgentDraftUpdate(t, a2, sidDBE, 12)
			const mDBEID int64 = 920005
			reworkT07AgentDeliver(t, st2, userID, dbEID, mDBEID)
			require.NoError(t, st2.GormDB().Exec("UPDATE telegram_configs SET bound_nonce = '' WHERE id = 1").Error)
			_, errDBE := a2.ConfirmProposal(ctx, userID, 1000, dbEID, "confirm", "", "zh", reworkT07AgentBtnAuth(mDBEID))
			assert.ErrorIs(t, errDBE, ErrBindingChanged, "empty cfg.bound_nonce must fail closed even when envelope nonce is non-empty")
			rowDBE, err := peer.ActionProposal().GetForUser(ctx, userID, dbEID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusPending, rowDBE.Status)
			// Restore DB nonce -> same card now succeeds (non-vacuous fixture proof).
			require.NoError(t, st2.GormDB().Exec("UPDATE telegram_configs SET bound_nonce = ? WHERE id = 1", cfg2.BoundNonce).Error)
			_, errRestore := a2.ConfirmProposal(ctx, userID, 1000, dbEID, "confirm", "", "zh", reworkT07AgentBtnAuth(mDBEID))
			require.NoError(t, errRestore, "restoring matching bound_nonce must make same card confirmable")

			// Unbind WITHOUT rebind also rejects new pending cards via nonce/binding checks.
			sidU := "rw_l1_sid_unbound_only"
			reworkT07AgentSeedStrategy(t, st2, userID, sidU, 5)
			uID := reworkT07AgentDraftUpdate(t, a2, sidU, 12)
			const mUID int64 = 920006
			reworkT07AgentDeliver(t, st2, userID, uID, mUID)
			require.NoError(t, st2.TelegramConfig().Unbind())
			_, errUBtn := a2.ConfirmProposal(ctx, userID, 1000, uID, "confirm", "", "zh", reworkT07AgentBtnAuth(mUID))
			_, _, errURep := m2.HandleCardReply(ctx, 1000, userID, uID, "confirm", "zh", reworkT07AgentReplyAuth(mUID))
			assert.ErrorIs(t, errUBtn, ErrBindingChanged)
			assert.ErrorIs(t, errURep, ErrBindingChanged)
			rowU, err := peer.ActionProposal().GetForUser(ctx, userID, uID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusPending, rowU.Status)
			assert.Equal(t, int64(0), llmCalls.Load())
		})
	}
}

func TestT07ReworkH1ServerBotSelfIDRequired(t *testing.T) {
	for _, dialect := range reworkT07AgentDialects() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			const userID = "user-rework-h1"
			var st *store.Store
			var err error
			if dialect == "postgres" {
				st, err = store.NewWithConfig(reworkT07AgentNewIsolatedPG(t))
			} else {
				st, err = store.New(t.TempDir() + "/h1.db")
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })

			require.NoError(t, st.GormDB().Create(&store.User{ID: userID, Email: "rwh1@example.com", PasswordHash: "x"}).Error)
			require.NoError(t, st.TelegramConfig().Save("123456:rework-h1-bot", ""))
			raw, _, err := st.TelegramConfig().IssueBindToken(userID)
			require.NoError(t, err)
			require.NoError(t, st.TelegramConfig().ConsumeBindToken(raw, userID, 1000, 1000, "alice"))
			require.NoError(t, st.TelegramConfig().SetLanguage("zh"))

			sid := "rw_h1_sid"
			reworkT07AgentSeedStrategy(t, st, userID, sid, 5)

			// Agent constructed directly via New without WithBotSelfID -> server a.botSelfID == 0.
			a0 := New(0, "tok", userID, func() mcp.AIClient { return nil }, "")
			a0.st = st
			a0.chatID = 1000
			a0.permCheck = func(string, int64, string) (bool, string) { return true, "" }
			a0.equityFn = func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
				return 1000, 1000, 100000, nil
			}
			cID := reworkT07AgentDraftUpdate(t, a0, sid, 12)
			const mID int64 = 930001
			reworkT07AgentDeliver(t, st, userID, cID, mID)

			const forgedSelf int64 = 555777
			forgedAuth := TelegramCardAuth{
				ChatID: 1000, ChatType: "private", SenderID: 1000,
				MsgSenderID: forgedSelf, BotSelfID: forgedSelf, MsgID: mID, IsCallback: true,
			}
			out, errConf := a0.ConfirmProposal(ctx, userID, 1000, cID, "confirm", "", "zh", forgedAuth)
			assert.ErrorIs(t, errConf, ErrBindingChanged, "H1: a.botSelfID == 0 must fail closed even when auth.BotSelfID == auth.MsgSenderID")
			assert.Nil(t, out)
			cres, errCanc := a0.CancelProposal(ctx, userID, 1000, cID, "zh", forgedAuth)
			assert.ErrorIs(t, errCanc, ErrBindingChanged, "H1: CancelProposal must also fail closed when a.botSelfID == 0")
			assert.Nil(t, cres)

			mgrNoBot := NewManager(0, "tok", "rwh1@example.com", userID, func() mcp.AIClient { return nil }, WithStore(st))
			_, _, errMgrCb := mgrNoBot.HandleCallback(ctx, 1000, userID, cID, "confirm", "zh", forgedAuth)
			assert.Error(t, errMgrCb, "H1: Manager built without WithBotSelfID must fail closed on callback")

			rowAfter, err := st.ActionProposal().GetForUser(ctx, userID, cID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusPending, rowAfter.Status)
			lv, ver := reworkT07AgentLevVer(t, st, userID, sid)
			assert.Equal(t, 5, lv)
			assert.Equal(t, int64(1), ver)

			// Positive control: server-owned botSelfID set and matching card/envelope succeeds once.
			a0.SetBotSelfID(reworkT07BotID)
			sidPos := "rw_h1_sid_pos"
			reworkT07AgentSeedStrategy(t, st, userID, sidPos, 5)
			cPosID := reworkT07AgentDraftUpdate(t, a0, sidPos, 12)
			const mPosID int64 = 930002
			reworkT07AgentDeliver(t, st, userID, cPosID, mPosID)
			badCallerBotAuth := reworkT07AgentBtnAuth(mPosID)
			badCallerBotAuth.BotSelfID = reworkT07BotID + 999
			_, errBadAuthBot := a0.ConfirmProposal(ctx, userID, 1000, cPosID, "confirm", "", "zh", badCallerBotAuth)
			assert.ErrorIs(t, errBadAuthBot, ErrBindingChanged, "non-zero auth.BotSelfID differing from server a.botSelfID must be rejected")

			outPos, errPos := a0.ConfirmProposal(ctx, userID, 1000, cPosID, "confirm", "", "zh", reworkT07AgentBtnAuth(mPosID))
			require.NoError(t, errPos)
			require.NotNil(t, outPos)
			assert.Equal(t, nofxiagent.ProposalStatusConfirmed, outPos.Result.Status)
			lvPos, _ := reworkT07AgentLevVer(t, st, userID, sidPos)
			assert.Equal(t, 12, lvPos)
		})
	}
}
