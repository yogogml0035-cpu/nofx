package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type t06DualDB struct {
	primary *Store
	peer    *Store
}

// openT06DualDB runs fn twice inside subtests: once on a file-backed SQLite
// store pair and once on an isolated fresh PostgreSQL database pair when PG env
// is configured.
func openT06DualDB(t *testing.T, tag string, fn func(*testing.T, t06DualDB)) {
	t.Helper()
	t.Run(tag+"/sqlite", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "t06.db")
		st1, err := New(dbPath)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		gdb2, err := InitGorm(dbPath)
		require.NoError(t, err)
		st2, err := NewFromGorm(gdb2)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		fn(t, t06DualDB{primary: st1, peer: st2})
	})
	t.Run(tag+"/postgres", func(t *testing.T) {
		host := os.Getenv("NOFX_TEST_PG_HOST")
		if host == "" {
			t.Skip("NOFX_TEST_PG_HOST not set")
		}
		port := 5432
		if p, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && p > 0 {
			port = p
		}
		baseCfg := DBConfig{
			Type: DBTypePostgres, Host: host, Port: port,
			User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
			DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
		}
		suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
		isoDB := baseCfg.DBName + "_t06_" + tag + "_" + suffix
		adminGDB, err := InitGormWithConfig(baseCfg)
		require.NoError(t, err)
		admin, err := NewFromGorm(adminGDB)
		require.NoError(t, err)
		require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
		t.Cleanup(func() {
			_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
			_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
			_ = admin.Close()
		})
		cfg := baseCfg
		cfg.DBName = isoDB
		st1, err := NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		st2, err := NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		fn(t, t06DualDB{primary: st1, peer: st2})
	})
}

func seedT06ActiveTask(t *testing.T, st *Store, id, userID, channel string, gen int64) {
	t.Helper()
	_, created, err := st.AgentTask().CreateTask(context.Background(), CreateAgentTaskRequest{
		ID: id, UserID: userID, Channel: channel, SessionGeneration: gen,
		RequestID: "req-" + id, RequestDigest: "digest-" + id, Role: AgentTaskRoleAssistant,
		InputJSON: `{"message":"hi"}`, Deadline: time.Now().Add(AgentTaskTimeout).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)
}

func newT06StoreProposal(t *testing.T, st *Store, uid, channel string, gen int64, taskID, kind string) *ActionProposal {
	t.Helper()
	now := time.Now().UTC()
	p := &ActionProposal{
		UserID: uid, Channel: channel, SessionGeneration: gen, TaskID: taskID,
		ActionKind: kind, ObjectType: "strategy", ObjectID: "strat-t06", ObjectVersion: 1,
		ArgsJSON: `{"action":"update"}`, Lang: "zh", Title: "t06", Summary: "t06",
		Diff: `[]`, Warnings: `[]`, AffectedSet: `[]`,
		Options:   `[{"key":"confirm","label":"ok"},{"key":"cancel","label":"no"}]`,
		Risk:      "medium",
		ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
	}
	require.NoError(t, st.ActionProposal().Create(context.Background(), p))
	return p
}

func TestT06StoreCreateSessionAndTaskFenceDualDB(t *testing.T) {
	openT06DualDB(t, "createfence", func(t *testing.T, db t06DualDB) {
		t.Run("rejects_generation_mismatch_and_late_gen0_callback_after_clear", func(t *testing.T) {
			st, peer := db.primary, db.peer
			ctx := context.Background()
			uid := "user-create-fence"
			seedT06ActiveTask(t, st, "task-gen0-1", uid, AgentTaskChannelWeb, 0)

			future := &ActionProposal{
				ID: "prop_future_gen", UserID: uid, Channel: AgentTaskChannelWeb, SessionGeneration: 1,
				TaskID: "task-gen0-1", ActionKind: "strategy.update", ObjectType: "strategy",
				Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
			}
			err := st.ActionProposal().Create(ctx, future)
			require.ErrorIs(t, err, ErrProposalStale, "future generation proposal must be rejected by Create")

			ok0 := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "task-gen0-1", "strategy.update")
			require.NotEmpty(t, ok0.ID)

			res, err := st.AgentTask().ClearSession(ctx, uid, AgentTaskChannelWeb, 0)
			require.NoError(t, err)
			require.Equal(t, int64(1), res.Generation)

			late := &ActionProposal{
				ID: "prop_late_gen0", UserID: uid, Channel: AgentTaskChannelWeb, SessionGeneration: 0,
				TaskID: "task-gen0-1", ActionKind: "strategy.update", ObjectType: "strategy",
				Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
			}
			err = st.ActionProposal().Create(ctx, late)
			require.Error(t, err, "late gen-0 callback after ClearSession to gen 1 must be rejected")

			late2 := &ActionProposal{
				ID: "prop_late_gen0_notask", UserID: uid, Channel: AgentTaskChannelWeb, SessionGeneration: 0,
				ActionKind: "strategy.update", ObjectType: "strategy",
				Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
			}
			err = peer.ActionProposal().Create(ctx, late2)
			require.Error(t, err)

			pendGen1, err := peer.ActionProposal().ListPending(ctx, uid, AgentTaskChannelWeb, 1, 10)
			require.NoError(t, err)
			assert.Empty(t, pendGen1, "no pending card may leak into generation 1")
			pendGen0, err := peer.ActionProposal().ListPending(ctx, uid, AgentTaskChannelWeb, 0, 10)
			require.NoError(t, err)
			assert.Empty(t, pendGen0, "old generation has no pending cards after clear")
			var ghostCount int64
			require.NoError(t, peer.GormDB().Model(&ActionProposal{}).
				Where("id IN ?", []string{"prop_late_gen0", "prop_late_gen0_notask", "prop_future_gen"}).
				Count(&ghostCount).Error)
			assert.Equal(t, int64(0), ghostCount, "rejected creates must roll back with zero rows written")

			seedT06ActiveTask(t, st, "task-gen1-1", uid, AgentTaskChannelWeb, 1)
			ok1 := newT06StoreProposal(t, peer, uid, AgentTaskChannelWeb, 1, "task-gen1-1", "strategy.update")
			require.NotEmpty(t, ok1.ID)
			assert.Equal(t, int64(1), ok1.SessionGeneration)
		})

		t.Run("rejects_missing_or_terminal_or_cancelled_task_row", func(t *testing.T) {
			st, peer := db.primary, db.peer
			ctx := context.Background()
			uid := "user-task-state-fence"

			missingTask := &ActionProposal{
				ID: "prop_missing_task", UserID: uid, Channel: AgentTaskChannelWeb, SessionGeneration: 0,
				TaskID: "task-does-not-exist", ActionKind: "strategy.update", ObjectType: "strategy",
				Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
			}
			require.Error(t, st.ActionProposal().Create(ctx, missingTask), "proposal referencing a nonexistent task must be refused")

			seedT06ActiveTask(t, st, "task-cancel-marked", uid, AgentTaskChannelWeb, 0)
			_, err := st.AgentTask().RequestCancel(ctx, uid, AgentTaskChannelWeb, "task-cancel-marked")
			require.NoError(t, err)
			cancelledTaskProp := &ActionProposal{
				ID: "prop_cancelled_task", UserID: uid, Channel: AgentTaskChannelWeb, SessionGeneration: 0,
				TaskID: "task-cancel-marked", ActionKind: "strategy.update", ObjectType: "strategy",
				Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
			}
			require.Error(t, st.ActionProposal().Create(ctx, cancelledTaskProp), "cancel-marked task must not create proposals")

			seedT06ActiveTask(t, st, "task-terminal", uid, AgentTaskChannelWeb, 0)
			_, err = st.AgentTask().MarkRunning(ctx, "task-terminal")
			require.NoError(t, err)
			_, err = st.AgentTask().CommitTerminal(ctx, "task-terminal", 1, AgentTaskCompleted, "done")
			require.NoError(t, err)
			terminalTaskProp := &ActionProposal{
				ID: "prop_terminal_task", UserID: uid, Channel: AgentTaskChannelWeb, SessionGeneration: 0,
				TaskID: "task-terminal", ActionKind: "strategy.update", ObjectType: "strategy",
				Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
			}
			require.Error(t, peer.ActionProposal().Create(ctx, terminalTaskProp), "terminal task must not create proposals")

			seedT06ActiveTask(t, st, "task-other-user", "other-user", AgentTaskChannelWeb, 0)
			crossUserProp := &ActionProposal{
				ID: "prop_cross_user_task", UserID: uid, Channel: AgentTaskChannelWeb, SessionGeneration: 0,
				TaskID: "task-other-user", ActionKind: "strategy.update", ObjectType: "strategy",
				Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
			}
			require.Error(t, st.ActionProposal().Create(ctx, crossUserProp))

			var count int64
			require.NoError(t, st.GormDB().Model(&ActionProposal{}).
				Where("id IN ?", []string{"prop_missing_task", "prop_cancelled_task", "prop_terminal_task", "prop_cross_user_task"}).
				Count(&count).Error)
			assert.Equal(t, int64(0), count)
		})
	})
}

func TestT06StoreClearSessionAtomicSupersedeDualDB(t *testing.T) {
	openT06DualDB(t, "clearatomic", func(t *testing.T, db t06DualDB) {
		st, peer := db.primary, db.peer
		ctx := context.Background()
		uid := "user-clear-atomic"
		seedT06ActiveTask(t, st, "task-clear-1", uid, AgentTaskChannelWeb, 0)
		p1 := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "task-clear-1", "strategy.update")
		p2 := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "task-clear-1", "strategy.delete")
		tg := newT06StoreProposal(t, st, uid, "telegram", 0, "", "strategy.update")

		res, err := st.AgentTask().ClearSession(ctx, uid, AgentTaskChannelWeb, 0)
		require.NoError(t, err)
		assert.Equal(t, int64(1), res.Generation)

		for _, id := range []string{p1.ID, p2.ID} {
			got, getErr := peer.ActionProposal().GetForUser(ctx, uid, id)
			require.NoError(t, getErr)
			assert.Equal(t, ProposalStatusSuperseded, got.Status, "ClearSession must commit proposal invalidation atomically in its own TX")
		}
		tgGot, getErr := peer.ActionProposal().GetForUser(ctx, uid, tg.ID)
		require.NoError(t, getErr)
		assert.Equal(t, ProposalStatusPending, tgGot.Status, "clearing web must not touch telegram proposals")

		taskRow, err := peer.AgentTask().GetTask(ctx, "task-clear-1")
		require.NoError(t, err)
		assert.Equal(t, AgentTaskCancelled, taskRow.Status)
		assert.True(t, taskRow.Cleared)
		assert.Equal(t, AgentTaskReasonCleared, taskRow.TerminalReason)

		seedT06ActiveTask(t, st, "task-gen1", uid, AgentTaskChannelWeb, 1)
		pGen1 := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 1, "task-gen1", "strategy.update")
		_, err = st.AgentTask().ClearSession(ctx, uid, AgentTaskChannelWeb, 0)
		require.ErrorIs(t, err, ErrAgentTaskStaleGeneration)
		still, err := peer.ActionProposal().GetForUser(ctx, uid, pGen1.ID)
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusPending, still.Status)
		gen, err := peer.AgentTask().CurrentGeneration(ctx, uid, AgentTaskChannelWeb)
		require.NoError(t, err)
		assert.Equal(t, int64(1), gen)
	})
}

func TestT06StoreCancelAndExpectedSessionGenerationDualDB(t *testing.T) {
	openT06DualDB(t, "cancelgen", func(t *testing.T, db t06DualDB) {
		st, peer := db.primary, db.peer
		ctx := context.Background()
		uid := "user-cancel-gen"
		now := time.Now().UTC()

		p := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "", "strategy.update")
		_, err := st.ActionProposal().Cancel(ctx, uid, p.ID, now, WithExpectedSessionGeneration(5))
		require.ErrorIs(t, err, ErrProposalStale)
		got, err := peer.ActionProposal().GetForUser(ctx, uid, p.ID)
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusPending, got.Status, "stale session_version cancel must not change card state")

		got, err = st.ActionProposal().Cancel(ctx, uid, p.ID, now, WithExpectedSessionGeneration(0))
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusCancelled, got.Status)
	})
}

func TestT06StoreFailedIdempotencyAndFinalizeWithoutCancelDualDB(t *testing.T) {
	openT06DualDB(t, "failfin", func(t *testing.T, db t06DualDB) {
		st, peer := db.primary, db.peer
		ctx := context.Background()
		uid := "user-failed-idem"
		now := time.Now().UTC()

		p := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "", "strategy.update")
		var execCalls atomic.Int32
		row, _, err := st.ActionProposal().Confirm(ctx, uid, p.ID, "confirm", now, nil,
			func(_ *gorm.DB, _ *ActionProposal, _ string) (ProposalResult, error) {
				execCalls.Add(1)
				return ProposalResult{OperationID: "op-fail-1", RefreshScopes: []string{"strategies"}}, errors.New("boom-1")
			})
		require.ErrorIs(t, err, ErrProposalExecution)
		require.NotNil(t, row)
		require.Equal(t, ProposalStatusFailed, row.Status)

		again, already2, err := peer.ActionProposal().Confirm(ctx, uid, p.ID, "confirm", now,
			nil, func(_ *gorm.DB, _ *ActionProposal, _ string) (ProposalResult, error) {
				execCalls.Add(1)
				return ProposalResult{}, errors.New("should not run")
			})
		require.NoError(t, err, "repeat store Confirm on failed must be idempotent, got %v", err)
		assert.True(t, already2)
		assert.Equal(t, ProposalStatusFailed, again.Status)
		assert.Equal(t, int32(1), execCalls.Load())

		claimed, _, claimAlready, claimErr := peer.ActionProposal().ClaimExecuting(ctx, uid, p.ID, "confirm", now, nil)
		require.NoError(t, claimErr, "ClaimExecuting on failed must return idempotent already=true, got %v", claimErr)
		assert.True(t, claimAlready)
		assert.Equal(t, ProposalStatusFailed, claimed.Status)

		pExec := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "", "trade.execute")
		_, _, _, err = st.ActionProposal().ClaimExecuting(ctx, uid, pExec.ID, "confirm", now, nil)
		require.NoError(t, err)

		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		fin, err := st.ActionProposal().FinalizeExecuting(cancelledCtx, uid, pExec.ID, now,
			ProposalResult{OperationID: "op-fin-1", Stage: "sent"}, nil)
		require.NoError(t, err, "FinalizeExecuting must persist terminal outcome even when caller ctx is cancelled")
		assert.Equal(t, ProposalStatusConfirmed, fin.Status)

		pFailExec := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "", "trade.execute")
		_, _, _, err = st.ActionProposal().ClaimExecuting(ctx, uid, pFailExec.ID, "confirm", now, nil)
		require.NoError(t, err)
		failedFin, err := st.ActionProposal().FinalizeExecuting(cancelledCtx, uid, pFailExec.ID, now,
			ProposalResult{OperationID: "op-fin-fail", Stage: "not_sent"}, errors.New("pre-send refused"))
		require.NoError(t, err, "FinalizeExecuting with failed outcome must succeed on cancelled ctx")
		require.Equal(t, ProposalStatusFailed, failedFin.Status)
		failedFinDec, _ := failedFin.DecodeResult()
		assert.Equal(t, "not_sent", failedFinDec.Stage, "real intent stage must be preserved on failed result")

		repeatFin, err := peer.ActionProposal().FinalizeExecuting(ctx, uid, pFailExec.ID, now.Add(time.Second),
			ProposalResult{OperationID: "op-other", Stage: "sent"}, nil)
		require.NoError(t, err, "repeat FinalizeExecuting on already failed row must be idempotent")
		assert.Equal(t, ProposalStatusFailed, repeatFin.Status)
		repeatDec, _ := repeatFin.DecodeResult()
		assert.Equal(t, failedFinDec.OperationID, repeatDec.OperationID, "repeat finalize must not overwrite original failure")
	})
}

func TestT06StoreClaimTxHookAtomicityDualDB(t *testing.T) {
	openT06DualDB(t, "claimtx", func(t *testing.T, db t06DualDB) {
		st, peer := db.primary, db.peer
		ctx := context.Background()
		uid := "user-claim-tx"
		now := time.Now().UTC()

		p := newT06StoreProposal(t, st, uid, AgentTaskChannelWeb, 0, "", "trade.execute")
		hookErr := errors.New("injected TX1 prepare failure")
		_, _, _, err := st.ActionProposal().ClaimExecuting(ctx, uid, p.ID, "confirm", now, nil,
			WithClaimInTxHook(func(tx *gorm.DB, prop *ActionProposal) error {
				_, _, perr := NewExecutionIntentStore(tx).PrepareTx(tx, &ExecutionIntent{
					ID: "op-" + prop.ID, ActionID: "op-" + prop.ID, AccountKey: "acct-tx1",
					Action: "open_long", Symbol: "BTCUSDT", Side: "LONG",
				})
				require.NoError(t, perr)
				return hookErr
			}))
		require.ErrorIs(t, err, hookErr)
		got, getErr := peer.ActionProposal().GetForUser(ctx, uid, p.ID)
		require.NoError(t, getErr)
		assert.Equal(t, ProposalStatusPending, got.Status, "failed TX1 hook must roll back pending->executing")
		var intentCount int64
		require.NoError(t, peer.GormDB().Model(&ExecutionIntent{}).Where("account_key = ?", "acct-tx1").Count(&intentCount).Error)
		assert.Equal(t, int64(0), intentCount, "failed TX1 hook must roll back PrepareTx intent insert")

		_, _, _, err = st.ActionProposal().ClaimExecuting(ctx, uid, p.ID, "confirm", now, nil,
			WithClaimInTxHook(func(tx *gorm.DB, prop *ActionProposal) error {
				_, _, perr := NewExecutionIntentStore(tx).PrepareTx(tx, &ExecutionIntent{
					ID: "op-" + prop.ID, ActionID: "op-" + prop.ID, AccountKey: "acct-tx1",
					Action: "open_long", Symbol: "BTCUSDT", Side: "LONG",
				})
				return perr
			}))
		require.NoError(t, err)
		var committedIntents int64
		require.NoError(t, peer.GormDB().Model(&ExecutionIntent{}).Where("account_key = ?", "acct-tx1").Count(&committedIntents).Error)
		assert.Equal(t, int64(1), committedIntents)
	})
}

func TestT06StoreConcurrencyBarrierRacesDualDB(t *testing.T) {
	openT06DualDB(t, "racebar", func(t *testing.T, db t06DualDB) {
		t.Run("confirm_vs_confirm_has_one_winner", func(t *testing.T) {
			uid := "user-race-cc"
			for round := 0; round < 3; round++ {
				p := newT06StoreProposal(t, db.primary, uid, AgentTaskChannelWeb, 0, "", "strategy.update")
				start := make(chan struct{})
				type res struct {
					already bool
					err     error
				}
				out := make(chan res, 2)
				go func() {
					<-start
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_, already, err := db.primary.ActionProposal().Confirm(ctx, uid, p.ID, "confirm", time.Now().UTC(), nil,
						func(_ *gorm.DB, _ *ActionProposal, _ string) (ProposalResult, error) { return ProposalResult{}, nil })
					out <- res{already: already, err: err}
				}()
				go func() {
					<-start
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_, already, err := db.peer.ActionProposal().Confirm(ctx, uid, p.ID, "confirm", time.Now().UTC(), nil,
						func(_ *gorm.DB, _ *ActionProposal, _ string) (ProposalResult, error) { return ProposalResult{}, nil })
					out <- res{already: already, err: err}
				}()
				close(start)
				var fresh int
				for i := 0; i < 2; i++ {
					select {
					case r := <-out:
						require.NoError(t, r.err, "concurrent confirm must never hit deadlock/lock timeout: %v", r.err)
						if !r.already {
							fresh++
						}
					case <-time.After(15 * time.Second):
						t.Fatal("Confirm vs Confirm deadlocked")
					}
				}
				assert.Equal(t, 1, fresh, "exactly one fresh confirm decision")
			}
		})

		t.Run("confirm_cancel_and_clear_races_have_bounded_single_outcome", func(t *testing.T) {
			for _, mode := range []string{"confirm_cancel", "cancel_clear", "confirm_clear", "claim_clear"} {
				for round := 0; round < 3; round++ {
					uid := fmt.Sprintf("user-race-%s-%d", mode, round)
					p := newT06StoreProposal(t, db.primary, uid, AgentTaskChannelWeb, 0, "", "strategy.update")
					start := make(chan struct{})
					var calls atomic.Int32
					errs := make(chan error, 2)
					go func() {
						<-start
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						var err error
						if strings.HasPrefix(mode, "cancel") {
							_, err = db.primary.ActionProposal().Cancel(ctx, uid, p.ID, time.Now().UTC())
						} else if strings.HasPrefix(mode, "claim") {
							_, _, _, err = db.primary.ActionProposal().ClaimExecuting(ctx, uid, p.ID, "confirm", time.Now().UTC(), nil,
								WithClaimInTxHook(func(_ *gorm.DB, _ *ActionProposal) error { calls.Add(1); return nil }))
						} else {
							_, _, err = db.primary.ActionProposal().Confirm(ctx, uid, p.ID, "confirm", time.Now().UTC(), nil,
								func(_ *gorm.DB, _ *ActionProposal, _ string) (ProposalResult, error) {
									calls.Add(1)
									return ProposalResult{}, nil
								})
						}
						errs <- err
					}()
					go func() {
						<-start
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						var err error
						if strings.HasSuffix(mode, "clear") {
							_, err = db.peer.AgentTask().ClearSession(ctx, uid, AgentTaskChannelWeb, 0)
						} else {
							_, err = db.peer.ActionProposal().Cancel(ctx, uid, p.ID, time.Now().UTC())
						}
						errs <- err
					}()
					close(start)
					for i := 0; i < 2; i++ {
						select {
						case err := <-errs:
							if err == nil {
								continue
							}
							assert.True(t,
								errors.Is(err, ErrProposalAlreadyResolved) || errors.Is(err, ErrProposalStale) ||
									errors.Is(err, ErrProposalExpired) || errors.Is(err, ErrAgentTaskStaleGeneration),
								"unexpected race error (deadlock/lock-timeout?): mode=%s err=%v", mode, err)
						case <-time.After(15 * time.Second):
							t.Fatalf("race deadlocked in mode %s", mode)
						}
					}
					stored, getErr := db.peer.ActionProposal().GetForUser(context.Background(), uid, p.ID)
					require.NoError(t, getErr)
					assert.LessOrEqual(t, calls.Load(), int32(1), "side effect applied at most once")
					switch mode {
					case "confirm_cancel":
						if stored.Status == ProposalStatusConfirmed {
							assert.Equal(t, int32(1), calls.Load())
						} else {
							assert.Equal(t, ProposalStatusCancelled, stored.Status)
							assert.Equal(t, int32(0), calls.Load())
						}
					case "cancel_clear":
						assert.Contains(t, []string{ProposalStatusCancelled, ProposalStatusSuperseded}, stored.Status)
					case "confirm_clear":
						if stored.Status == ProposalStatusConfirmed {
							assert.Equal(t, int32(1), calls.Load())
						} else {
							assert.Equal(t, ProposalStatusSuperseded, stored.Status)
							assert.Equal(t, int32(0), calls.Load())
						}
					case "claim_clear":
						if stored.Status == ProposalStatusExecuting {
							assert.Equal(t, int32(1), calls.Load())
						} else {
							assert.Equal(t, ProposalStatusSuperseded, stored.Status)
							assert.Equal(t, int32(0), calls.Load())
						}
					}
				}
			}
		})
	})
}

func TestT06PostgresWritePathsLockSessionBeforeProposal(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL lock order probe skipped")
	}
	port := 5432
	if p, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && p > 0 {
		port = p
	}
	baseCfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	isoDB := baseCfg.DBName + "_t06_lockord_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	adminGDB, err := InitGormWithConfig(baseCfg)
	require.NoError(t, err)
	admin, err := NewFromGorm(adminGDB)
	require.NoError(t, err)
	require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
	t.Cleanup(func() {
		_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
		_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
		_ = admin.Close()
	})
	cfg := baseCfg
	cfg.DBName = isoDB
	st1, err := NewWithConfig(cfg)
	require.NoError(t, err)
	defer func() { _ = st1.Close() }()
	st2, err := NewWithConfig(cfg)
	require.NoError(t, err)
	defer func() { _ = st2.Close() }()

	uid := "user-pg-lock-order"
	for _, opKind := range []string{"Cancel", "Confirm", "ClaimExecuting"} {
		t.Run(opKind, func(t *testing.T) {
			p := newT06StoreProposal(t, st1, uid, AgentTaskChannelWeb, 0, "", "strategy.update")
			now := time.Now().UTC()

			txHold := st1.GormDB().Begin()
			require.NoError(t, txHold.Error)
			defer txHold.Rollback()
			require.NoError(t, txHold.Clauses(clause.OnConflict{DoNothing: true}).Create(&AgentSession{
				UserID: uid, Channel: AgentTaskChannelWeb, Generation: 0, UpdatedAt: now,
			}).Error)
			var sess AgentSession
			require.NoError(t, txHold.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("user_id = ? AND channel = ?", uid, AgentTaskChannelWeb).First(&sess).Error)

			opDone := make(chan error, 1)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				defer cancel()
				var err error
				switch opKind {
				case "Cancel":
					_, err = st2.ActionProposal().Cancel(ctx, uid, p.ID, now)
				case "Confirm":
					_, _, err = st2.ActionProposal().Confirm(ctx, uid, p.ID, "confirm", now, nil, nil)
				case "ClaimExecuting":
					_, _, _, err = st2.ActionProposal().ClaimExecuting(ctx, uid, p.ID, "confirm", now, nil)
				}
				opDone <- err
			}()

			deadline := time.Now().Add(5 * time.Second)
			waitingOnSession := false
			for time.Now().Before(deadline) {
				var n int64
				require.NoError(t, st1.GormDB().Raw(
					`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND wait_event_type = 'Lock' AND query ILIKE '%agent_sessions%'`).
					Scan(&n).Error)
				if n >= 1 {
					waitingOnSession = true
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			require.True(t, waitingOnSession, "%s must block acquiring agent_sessions FOR UPDATE lock first", opKind)

			txProbe := st2.GormDB().Begin()
			require.NoError(t, txProbe.Error)
			require.NoError(t, txProbe.Exec(`SET LOCAL lock_timeout = '500ms'`).Error)
			var probeRow ActionProposal
			probeErr := txProbe.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", p.ID).First(&probeRow).Error
			txProbe.Rollback()
			require.NoError(t, probeErr, "%s must not hold action_proposals row lock while waiting on agent_sessions", opKind)

			require.NoError(t, txHold.Rollback().Error)
			select {
			case err := <-opDone:
				require.NoError(t, err, "%s must complete cleanly after session lock released", opKind)
			case <-time.After(8 * time.Second):
				t.Fatalf("%s did not complete after releasing session lock", opKind)
			}
		})
	}
}
