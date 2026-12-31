package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"nofx/harness"
	"nofx/store"
)

func t08rcPGConfig(dbName string) store.DBConfig {
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	if port <= 0 {
		port = 5448
	}
	return store.DBConfig{
		Type: store.DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: dbName, SSLMode: "disable",
	}
}

func t08rcOpenPGStore(t *testing.T, label string) *store.Store {
	t.Helper()
	adminCfg := t08rcPGConfig(os.Getenv("NOFX_TEST_PG_DB"))
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "t08rc_" + label + "_" + hex.EncodeToString(b)
	require.NoError(t, admin.Exec(`CREATE DATABASE "`+name+`"`).Error)
	st, err := store.NewWithConfig(t08rcPGConfig(name))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = st.Close()
		_ = admin.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`).Error
		if sqlDB, derr := admin.DB(); derr == nil {
			_ = sqlDB.Close()
		}
	})
	return st
}

func t08rcDualRun(t *testing.T, label string, fn func(t *testing.T, dialect string, st *store.Store, ag *Agent)) {
	t.Helper()
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			var st *store.Store
			if d == "postgres" {
				st = t08rcOpenPGStore(t, label)
			} else {
				var err error
				st, err = store.New(filepath.Join(t.TempDir(), "rc.db"))
				require.NoError(t, err)
				t.Cleanup(func() { _ = st.Close() })
			}
			ag := New(nil, st, nil, slog.Default())
			fn(t, d, st, ag)
		})
	}
}

func t08rcSetTarget(t *testing.T, st *store.Store, id, target string) {
	t.Helper()
	if st.GormDB().Migrator().HasColumn("action_proposals", "target_name") {
		require.NoError(t, st.GormDB().Exec("UPDATE action_proposals SET target_name = ? WHERE id = ?", target, id).Error)
	} else {
		require.NoError(t, st.GormDB().Exec("UPDATE action_proposals SET title = ? WHERE id = ?", target, id).Error)
	}
}

func t08rcSeed(t *testing.T, st *store.Store, id, uid, channel string, gen int64, kind, status, target, resultJSON string, ts int64) string {
	t.Helper()
	objType := "trader"
	if kind == ProposalActionTradeExecute {
		objType = "trade"
	}
	row := &store.ActionProposal{
		ID: id, UserID: uid, Channel: channel, SessionGeneration: gen,
		ObjectType: objType, ObjectID: "obj-" + id, ActionKind: kind,
		Diff: `[]`, Warnings: `[]`, Options: `[{"key":"confirm"}]`, AffectedSet: `[]`,
		Status: status, Result: resultJSON, Risk: "medium",
		ExpiresAt: time.Now().Add(10 * time.Minute).UnixMilli(),
		CreatedAt: ts, UpdatedAt: ts,
	}
	require.NoError(t, st.ActionProposal().Create(context.Background(), row))
	t08rcSetTarget(t, st, id, target)
	return id
}

func t08rcLineFor(ctxText, target string) string {
	for _, line := range strings.Split(ctxText, "\n") {
		if strings.Contains(line, target) {
			return line
		}
	}
	return ""
}

func TestT08RecentContextLimit8StatusesAndLanguage(t *testing.T) {
	t08rcDualRun(t, "lim8", func(t *testing.T, dialect string, st *store.Store, ag *Agent) {
		ctx := context.Background()
		channel := store.AgentTaskChannelWeb
		gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", channel)
		require.NoError(t, err)

		now := time.Now().UTC().UnixMilli()
		for i := 0; i < 10; i++ {
			target := "目标卡编号0" + string(rune('0'+i))
			status := store.ProposalStatusConfirmed
			res := `{"operation_id":"op_ok_` + string(rune('a'+i)) + `","stage":"running","payload":{}}`
			switch i {
			case 0:
				target = "最旧排除标记00"
			case 1:
				target = "次旧排除标记01"
			case 8:
				target = "短线"
				status = store.ProposalStatusFailed
				raw, mErr := json.Marshal(map[string]any{
					"operation_id": "op_busy_ctx", "stage": "failed", "processed_at": now, "code": "ACCOUNT_BUSY",
					"payload": map[string]any{"code": "ACCOUNT_BUSY", "occupant_owner_user_id": "user-a", "occupant_name_at_failure": "长线"},
				})
				require.NoError(t, mErr)
				res = string(raw)
			case 9:
				target = "长线"
			}
			t08rcSeed(t, st, "prop_ctx_lim_"+string(rune('a'+i)), "user-a", channel, gen, ProposalActionTraderStart, status, target, res, now-int64((10-i)*1000))
		}

		task := store.AgentTask{ID: "task-rc-lim", UserID: "user-a", Channel: channel, SessionGeneration: gen}
		zhCtx := ag.buildRecentProposalsContext(task, "zh")
		enCtx := ag.buildRecentProposalsContext(task, "en")

		assert.NotContains(t, zhCtx, "最旧排除标记00", "10th oldest card must not enter recent-8 context (%s)", dialect)
		assert.NotContains(t, zhCtx, "次旧排除标记01", "9th oldest card must not enter recent-8 context (%s)", dialect)
		assert.NotContains(t, enCtx, "最旧排除标记00")
		for i := 2; i < 8; i++ {
			assert.Contains(t, zhCtx, "目标卡编号0"+string(rune('0'+i)), "newest 8 cards must be present")
		}

		assert.Contains(t, zhCtx, "- [confirmed]")
		assert.Contains(t, zhCtx, "- [failed]")
		assert.Contains(t, zhCtx, "确认启动交易员「短线」")
		assert.Contains(t, zhCtx, "确认启动交易员「长线」")
		assert.Contains(t, zhCtx, "同一账户")
		assert.NotContains(t, zhCtx, "请先停止")
		assert.NotContains(t, strings.ToLower(zhCtx), "suggest stopping")
		assert.False(t, harness.ScanCredentials(zhCtx).Detected)

		assert.Contains(t, enCtx, "Confirm starting trader: 短线")
		assert.Contains(t, strings.ToLower(enCtx), "occupied")
		assert.NotContains(t, enCtx, "该交易所账户当前由")
		assert.NotContains(t, strings.ToLower(enCtx), "suggest stopping")
		assert.False(t, harness.ScanCredentials(enCtx).Detected)

		longTarget := strings.Repeat("长", 400)
		t08rcSeed(t, st, "prop_ctx_long_t", "user-a", channel, gen, ProposalActionTraderStart, store.ProposalStatusConfirmed, longTarget, `{"operation_id":"op_l","stage":"running","payload":{}}`, now+5000)
		longCtx := ag.buildRecentProposalsContext(task, "zh")
		line := t08rcLineFor(longCtx, strings.Repeat("长", 100))
		require.NotEmpty(t, line, "long target card line must appear")
		rest := strings.SplitN(line, "] ", 2)
		require.Len(t, rest, 2)
		titlePart := strings.SplitN(rest[1], " — ", 2)[0]
		assert.LessOrEqual(t, len([]rune(titlePart)), 320, "title segment must be <= 320 runes")
	})
}

func TestT08RecentContextGenerationAndScopeIsolation(t *testing.T) {
	t08rcDualRun(t, "iso", func(t *testing.T, dialect string, st *store.Store, ag *Agent) {
		ctx := context.Background()
		channel := store.AgentTaskChannelWeb
		gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", channel)
		require.NoError(t, err)
		otherGen, err := st.AgentTask().CurrentGeneration(ctx, "user-b", channel)
		require.NoError(t, err)
		tgGen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", "telegram")
		require.NoError(t, err)

		now := time.Now().UTC().UnixMilli()
		t08rcSeed(t, st, "prop_iso_self_old", "user-a", channel, gen, ProposalActionTraderStart, store.ProposalStatusFailed, "本代将被清理标记", `{"stage":"failed","payload":{}}`, now-1000)
		t08rcSeed(t, st, "prop_iso_other_u", "user-b", channel, otherGen, ProposalActionTraderStart, store.ProposalStatusFailed, "他人私密标记Alpha", `{"stage":"failed","payload":{}}`, now-2000)
		t08rcSeed(t, st, "prop_iso_tg", "user-a", "telegram", tgGen, ProposalActionTraderStart, store.ProposalStatusFailed, "电报私密标记Beta", `{"stage":"failed","payload":{}}`, now-1500)

		_, err = st.AgentTask().ClearSession(ctx, "user-a", channel, gen)
		require.NoError(t, err)
		newGen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", channel)
		require.NoError(t, err)
		require.Greater(t, newGen, gen)
		t08rcSeed(t, st, "prop_iso_new", "user-a", channel, newGen, ProposalActionTraderStart, store.ProposalStatusConfirmed, "新会话代标记Gamma", `{"operation_id":"op_new","stage":"running","payload":{}}`, now+1000)

		task := store.AgentTask{ID: "task-iso", UserID: "user-a", Channel: channel, SessionGeneration: newGen}
		for _, lang := range []string{"zh", "en"} {
			got := ag.buildRecentProposalsContext(task, lang)
			assert.Contains(t, got, "新会话代标记Gamma")
			assert.NotContains(t, got, "本代将被清理标记", "cleared old-generation card must not appear")
			assert.NotContains(t, got, "他人私密标记Alpha", "other user's card must not appear")
			assert.NotContains(t, got, "电报私密标记Beta", "telegram channel card must not appear in web context")
		}
	})
}

func TestT08RecentContextLiveIntentStages(t *testing.T) {
	ctx := context.Background()
	t08rcDualRun(t, "stages", func(t *testing.T, dialect string, st *store.Store, ag *Agent) {
		t.Run("prepared_orphan_not_confirmed", func(t *testing.T) {
			gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", store.AgentTaskChannelWeb)
			require.NoError(t, err)
			now := time.Now().UTC().UnixMilli()
			t08rcSeed(t, st, "prop_rc_prep", "user-a", store.AgentTaskChannelWeb, gen, ProposalActionTradeExecute, store.ProposalStatusConfirmed, "BTCUSDT孤儿准备卡",
				`{"operation_id":"`+manualOperationID("prop_rc_prep")+`","stage":"prepared","payload":{"symbol":"BTCUSDT"}}`, now)
			spec := manualTradeSpec{Version: manualTradeSpecVersion, ExchangeID: "ex-1", AccountKey: "acct-rc-1-" + dialect, Action: "open_long", Symbol: "BTCUSDT", PositionSide: "long", Quantity: 1, EstimatedNotional: 100}
			intent := manualExecutionIntent(&store.ActionProposal{ID: "prop_rc_prep", UserID: "user-a"}, spec)
			_, _, err = st.ExecutionIntent().Prepare(intent)
			require.NoError(t, err)

			task := store.AgentTask{UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: gen}
			zhLine := t08rcLineFor(ag.buildRecentProposalsContext(task, "zh"), "BTCUSDT孤儿准备卡")
			require.NotEmpty(t, zhLine)
			assert.Contains(t, zhLine, "未发送")
			assert.NotContains(t, zhLine, "已确认执行")
			enLine := t08rcLineFor(ag.buildRecentProposalsContext(task, "en"), "BTCUSDT孤儿准备卡")
			require.NotEmpty(t, enLine)
			assert.Contains(t, strings.ToLower(enLine), "not sent")
			assert.NotContains(t, enLine, " — confirmed")
		})
	})
}

func TestT08RecentContextPendingVerificationAndCloseIncomplete(t *testing.T) {
	ctx := context.Background()
	t08rcDualRun(t, "pvci", func(t *testing.T, dialect string, st *store.Store, ag *Agent) {
		gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", store.AgentTaskChannelWeb)
		require.NoError(t, err)
		now := time.Now().UTC().UnixMilli()
		t08rcSeed(t, st, "prop_rc_unk", "user-a", store.AgentTaskChannelWeb, gen, ProposalActionTradeExecute, store.ProposalStatusConfirmed, "ETHUSDT结果待核卡",
			`{"operation_id":"`+manualOperationID("prop_rc_unk")+`","stage":"pending_verification","payload":{"symbol":"ETHUSDT"}}`, now)
		spec := manualTradeSpec{Version: manualTradeSpecVersion, ExchangeID: "ex-1", AccountKey: "acct-rc-2-" + dialect, Action: "close_long", Symbol: "ETHUSDT", PositionSide: "long", Quantity: 1, EstimatedNotional: 100}
		intent := manualExecutionIntent(&store.ActionProposal{ID: "prop_rc_unk", UserID: "user-a"}, spec)
		_, _, err = st.ExecutionIntent().Prepare(intent)
		require.NoError(t, err)
		require.NoError(t, st.GormDB().Model(&store.ExecutionIntent{}).Where("id = ?", intent.ID).Update("stage", store.IntentStageUnknown).Error)
		t08rcSeed(t, st, "prop_rc_ci", "user-a", store.AgentTaskChannelWeb, gen, ProposalActionTradeExecute, store.ProposalStatusConfirmed, "SOLUSDT未平完卡",
			`{"operation_id":"op_ci_rc","stage":"close_incomplete","payload":{"symbol":"SOLUSDT","remaining_quantity":0.25}}`, now+100)

		task := store.AgentTask{UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: gen}
		zhPV := t08rcLineFor(ag.buildRecentProposalsContext(task, "zh"), "ETHUSDT结果待核卡")
		require.NotEmpty(t, zhPV)
		assert.Contains(t, zhPV, "待核")
		assert.NotContains(t, zhPV, "已确认执行")
		enPV := t08rcLineFor(ag.buildRecentProposalsContext(task, "en"), "ETHUSDT结果待核卡")
		require.NotEmpty(t, enPV)
		assert.Contains(t, strings.ToLower(enPV), "pending verification")

		zhCI := t08rcLineFor(ag.buildRecentProposalsContext(task, "zh"), "SOLUSDT未平完卡")
		require.NotEmpty(t, zhCI)
		assert.Contains(t, zhCI, "0.25")
		assert.NotContains(t, zhCI, "已确认执行")
		enCI := t08rcLineFor(ag.buildRecentProposalsContext(task, "en"), "SOLUSDT未平完卡")
		require.NotEmpty(t, enCI)
		assert.Contains(t, enCI, "0.25")
		assert.Contains(t, strings.ToLower(enCI), "incomplete")
		assert.NotContains(t, enCI, " — confirmed")
	})
}

type t08rcAcceptSubmitter struct {
	svc *harness.Service
}

func (s *t08rcAcceptSubmitter) SubmitTask(ctx context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	return s.svc.Accept(ctx, req)
}

func (s *t08rcAcceptSubmitter) CancelTask(ctx context.Context, req harness.CancelRequest) (harness.CancelResult, error) {
	return s.svc.Cancel(ctx, req)
}

func (s *t08rcAcceptSubmitter) TaskStatus(ctx context.Context, taskID string) (harness.Task, error) {
	return s.svc.Status(ctx, taskID)
}

func TestT08RecentContextDoubleScrubBoundary65HexAndAccept(t *testing.T) {
	t08rcDualRun(t, "hex65", func(t *testing.T, dialect string, st *store.Store, ag *Agent) {
		ctx := context.Background()
		hex65 := strings.Repeat("ab", 32) + "c"
		require.Len(t, hex65, 65)
		assert.False(t, harness.ScanCredentials(hex65).Detected, "65-hex run alone has no 64-hex boundary token")

		longBoundary := strings.Repeat("仓", 256) + hex65
		naive := truncateRunes(harness.ScanCredentials(longBoundary).Redacted, 320)
		assert.True(t, harness.ScanCredentials(naive).Detected, "negative detector control: naive scrub-then-truncate must create a detected 64-hex token")
		hex64Re := regexp.MustCompile(`(^|[^A-Za-z0-9_])[0-9a-fA-F]{64}($|[^A-Za-z0-9_])`)
		assert.True(t, hex64Re.MatchString(naive), "naive string must contain standalone 64-hex token")

		hsNaive, err := harness.OpenStore(filepath.Join(t.TempDir(), "h-naive.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = hsNaive.Close() })
		svcNaive, err := harness.NewService(harness.ServiceConfig{Store: hsNaive})
		require.NoError(t, err)
		naiveInput, err := json.Marshal(map[string]any{
			"messages": []map[string]string{{"role": "system", "content": "recent proposals:\n- [failed] " + naive}},
		})
		require.NoError(t, err)
		_, err = svcNaive.Accept(ctx, harness.AcceptRequest{
			ProtocolVersion: harness.ProtocolVersion, TaskID: "task-t08-naive-" + dialect, Attempt: 1,
			Digest: "digest-naive", Role: harness.RoleAssistant, Input: naiveInput,
			Budget: harness.RoleAssistantBudget(), Deadline: time.Now().Add(time.Hour),
		})
		require.Error(t, err, "real Harness Accept must reject naive context containing 64-hex token")
		var cdErr *harness.CredentialDetectedError
		require.ErrorAs(t, err, &cdErr, "Accept rejection must be CredentialDetectedError, got %T %v", err, err)

		safeOut := safeProposalContextText(longBoundary, 320)
		assert.LessOrEqual(t, len([]rune(safeOut)), 320)
		assert.False(t, harness.ScanCredentials(safeOut).Detected, "double-scrubbed output must pass ScanCredentials")
		assert.False(t, hex64Re.MatchString(safeOut))

		gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", store.AgentTaskChannelWeb)
		require.NoError(t, err)
		now := time.Now().UTC().UnixMilli()
		longReason := strings.Repeat("仓", 256) + hex65
		resRaw, err := json.Marshal(map[string]any{
			"operation_id": "op_rc_hex", "stage": "failed", "processed_at": now, "code": "PROPOSAL_EXECUTION_FAILED",
			"payload": map[string]any{"safe_reason": longReason},
		})
		require.NoError(t, err)
		t08rcSeed(t, st, "prop_rc_hex", "user-a", store.AgentTaskChannelWeb, gen, ProposalActionTraderStart, store.ProposalStatusFailed, longBoundary, string(resRaw), now)

		taskID := "task-t08-rc-real-" + dialect
		taskRow, created, err := st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
			ID: taskID, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: gen,
			RequestID: "req-t08-rc-real-" + dialect, RequestDigest: "digest-t08-rc-real-" + dialect, Role: store.AgentTaskRoleAssistant,
			ModelID: "model-user-a", InputJSON: `{"message":"为什么启动失败","lang":"zh"}`,
			Deadline: time.Now().Add(5 * time.Minute).UTC(),
		})
		require.NoError(t, err)
		require.True(t, created)

		req, err := ag.BuildAssistantAcceptRequest(taskRow)
		require.NoError(t, err)
		assert.False(t, harness.ScanCredentials(string(req.Input)).Detected, "full AcceptRequest.Input must pass ScanCredentials")
		var envelope harness.AssistantTaskInput
		require.NoError(t, json.Unmarshal(req.Input, &envelope))
		require.NotEmpty(t, envelope.Messages)
		assert.Equal(t, "system", envelope.Messages[0].Role, "main system prompt stays first message")
		proposalBlockIdx := -1
		for i, m := range envelope.Messages {
			if m.Role == "system" && i > 0 && strings.Contains(m.Content, "[failed]") {
				proposalBlockIdx = i
			}
		}
		require.Greater(t, proposalBlockIdx, 0, "proposal context must be a separate system message after main prompt")
		for _, line := range strings.Split(envelope.Messages[proposalBlockIdx].Content, "\n") {
			if !strings.HasPrefix(line, "- [") {
				continue
			}
			parts := strings.SplitN(line, "] ", 2)
			require.Len(t, parts, 2)
			segments := strings.SplitN(parts[1], " — ", 2)
			assert.LessOrEqual(t, len([]rune(segments[0])), 320, "context title segment <= 320 runes")
			if len(segments) == 2 {
				assert.LessOrEqual(t, len([]rune(segments[1])), 320, "context reason segment <= 320 runes")
			}
		}

		hs, err := harness.OpenStore(filepath.Join(t.TempDir(), "h-real.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = hs.Close() })
		svc, err := harness.NewService(harness.ServiceConfig{Store: hs})
		require.NoError(t, err)

		runner := NewTaskRunner(st, st.AgentTask(), nil)
		runner.agent = ag
		runner.SetSubmitter(&t08rcAcceptSubmitter{svc: svc})
		runner.RunOnce(ctx)
		runner.Stop()

		gotTask, err := st.AgentTask().GetTask(ctx, taskID)
		require.NoError(t, err)
		assert.Equal(t, store.AgentTaskRunning, gotTask.Status, "task must be submitted to real Harness, not interrupted: terminal_reason=%s", gotTask.TerminalReason)
		assert.NotEqual(t, store.AgentTaskReasonSubmitUnknown, gotTask.TerminalReason)
		assert.NotEqual(t, store.AgentTaskReasonSubmitFailed, gotTask.TerminalReason)
		hTask, hErr := svc.Status(ctx, taskID)
		require.NoError(t, hErr, "task must be accepted in Harness store")
		assert.Equal(t, harness.TaskAccepted, hTask.Status)
	})
}
