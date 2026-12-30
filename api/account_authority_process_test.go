package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"nofx/accountlock"
	"nofx/crypto"
	"nofx/manager"
	"nofx/store"
	"nofx/trader/gate/gatefake"
)

// The helper is the test binary re-executed: it owns one SQLite database and
// starts one trader through the real HTTP handler, then reports what happened.
type helperResult struct {
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Body    string `json:"body"`
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

const (
	helperModeEnv    = "NOFX_UHTA02_HELPER"
	helperDirEnv     = "NOFX_UHTA02_DIR"
	helperKeyEnv     = "NOFX_UHTA02_KEY"
	helperUIDEnv     = "NOFX_UHTA02_UID"
	helperTraderEnv  = "NOFX_UHTA02_TRADER"
	helperFinish     = "finish"
	helperReady      = "ready"
	helperResultFile = "result.json"
)

// TestAccountAuthorityHelperProcess is the re-exec entry point, not a test.
func TestAccountAuthorityHelperProcess(t *testing.T) {
	mode := os.Getenv(helperModeEnv)
	if mode == "" {
		return
	}
	runAccountAuthorityHelper(t, mode)
}

func runAccountAuthorityHelper(t *testing.T, mode string) {
	dir := os.Getenv(helperDirEnv)
	result := helperResult{Error: "helper did not reach the start handler"}
	writeResult := func() {
		raw, _ := json.Marshal(result)
		_ = writeFileAtomic(filepath.Join(dir, helperResultFile), raw)
	}
	defer func() {
		if r := recover(); r != nil {
			result.Error = fmt.Sprintf("helper panic: %v", r)
			writeResult()
			os.Exit(3)
		}
	}()

	key := os.Getenv(helperKeyEnv)
	var uid int64
	_, _ = fmt.Sscan(os.Getenv(helperUIDEnv), &uid)
	traderID := os.Getenv(helperTraderEnv)
	st, err := store.New(filepath.Join(dir, "helper.db"))
	if err != nil {
		result.Error = "open store: " + err.Error()
		writeResult()
		os.Exit(2)
	}
	seedHelperStore(t, st, key, uid, traderID)
	s := &Server{
		traderManager:             manager.NewTraderManager(),
		store:                     st,
		exchangeAccountStateCache: NewExchangeAccountStateCache(),
	}

	w := startTraderAs(t, s, helperUser, traderID)
	result.Status = w.Code
	result.Body = w.Body.String()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	result.Code = body.Code
	result.Error = ""
	// Publish the handler's outcome first: the result file is the parent's
	// signal that the start call returned, before the running wait below.
	writeResult()
	if instance, err := s.traderManager.GetTrader(traderID); err == nil {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if running, _ := instance.GetStatus()["is_running"].(bool); running {
				result.Running = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	writeResult()
	if mode == "hold" {
		_ = writeFileAtomic(filepath.Join(dir, helperReady), []byte("ready"))
	}
	// Stay alive (holding the account lock) until the parent lets the helper go.
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, helperFinish)); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = st.Close()
	os.Exit(0)
}

// writeFileAtomic publishes a file whole, so a polling parent never reads a
// half-written result.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

const (
	helperUser     = "helper-user"
	helperModel    = "helper-model"
	helperStrategy = "helper-strategy"
)

func seedHelperStore(t *testing.T, st *store.Store, apiKey string, uid int64, traderID string) {
	t.Helper()
	// Each process owns a differently named configuration of the same funding
	// account, which is the shape AC-01 and AC-04 care about.
	exchangeID := "helper-exchange-" + traderID
	require.NoError(t, st.AIModel().Create(helperUser, helperModel, "Model", "openai", true, "sk-test", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", helperModel).
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.PrimaryCount = 20
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: helperStrategy, UserID: helperUser, Name: "helper", Config: string(raw),
	}))
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: exchangeID, UserID: helperUser, Name: "Gate helper", Type: "cex", ExchangeType: "gate",
		Enabled: true, APIKey: crypto.EncryptedString(apiKey), SecretKey: crypto.EncryptedString("secret"),
	}).Error)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: traderID, UserID: helperUser, Name: traderID, AIModelID: helperModel, ExchangeID: exchangeID,
		StrategyID: helperStrategy, InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
}

type helperProcess struct {
	t      *testing.T
	cmd    *exec.Cmd
	dir    string
	done   chan error
	exited atomic.Bool
	output *strings.Builder
}

func newProcessEnv(t *testing.T) (*gatefake.Server, string, string) {
	t.Helper()
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	// NOFX_UHTA02_SCRATCH keeps helper databases and logs for inspection.
	shared := os.Getenv("NOFX_UHTA02_SCRATCH")
	if shared == "" {
		shared = t.TempDir()
	} else {
		require.NoError(t, os.MkdirAll(shared, 0o755))
	}
	lockDir := filepath.Join(shared, "locks")
	require.NoError(t, os.Mkdir(lockDir, 0o755))
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", lockDir)
	return fake, shared, lockDir
}

func startHelper(t *testing.T, mode, sharedDir, name, apiKey string, uid int64) *helperProcess {
	t.Helper()
	dir := filepath.Join(sharedDir, name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	cmd := exec.Command(os.Args[0], "-test.run=^TestAccountAuthorityHelperProcess$")
	cmd.Env = append(os.Environ(),
		helperModeEnv+"="+mode,
		helperDirEnv+"="+dir,
		helperKeyEnv+"="+apiKey,
		fmt.Sprintf("%s=%d", helperUIDEnv, uid),
		helperTraderEnv+"=trader-"+name,
	)
	output := &strings.Builder{}
	logFile, err := os.Create(filepath.Join(dir, "helper.log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = logFile.Close() })
	cmd.Stdout = io.MultiWriter(output, logFile)
	cmd.Stderr = io.MultiWriter(output, logFile)
	require.NoError(t, cmd.Start())
	hp := &helperProcess{t: t, cmd: cmd, dir: dir, done: make(chan error, 1), output: output}
	go func() { hp.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if hp.exited.Load() {
			return
		}
		_ = os.WriteFile(filepath.Join(dir, helperFinish), []byte("go"), 0o600)
		select {
		case <-hp.done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-hp.done
		}
		t.Logf("helper %s log: %s", name, logFile.Name())
	})
	return hp
}

func (h *helperProcess) waitResult(timeout time.Duration) helperResult {
	h.t.Helper()
	path := filepath.Join(h.dir, helperResultFile)
	require.Eventually(h.t, func() bool {
		raw, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		var result helperResult
		if json.Unmarshal(raw, &result) != nil {
			return false
		}
		if result.Error != "" || result.Status != 200 {
			return true
		}
		return result.Running
	}, timeout, 20*time.Millisecond, "helper must report its start result")
	raw, err := os.ReadFile(path)
	require.NoError(h.t, err)
	var result helperResult
	require.NoError(h.t, json.Unmarshal(raw, &result), "helper result: %s", raw)
	require.Empty(h.t, result.Error, "helper failed: %s", raw)
	return result
}

func (h *helperProcess) waitReady(timeout time.Duration) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		_, err := os.Stat(filepath.Join(h.dir, helperReady))
		return err == nil
	}, timeout, 20*time.Millisecond, "holder must report ready")
}

func (h *helperProcess) finish() {
	h.t.Helper()
	require.NoError(h.t, os.WriteFile(filepath.Join(h.dir, helperFinish), []byte("go"), 0o600))
	h.exited.Store(true)
	select {
	case err := <-h.done:
		require.NoError(h.t, err)
	case <-time.After(15 * time.Second):
		h.t.Fatal("helper did not exit after finish")
	}
}

func (h *helperProcess) kill() {
	h.t.Helper()
	require.NoError(h.t, h.cmd.Process.Kill())
	h.exited.Store(true)
	select {
	case <-h.done:
	case <-time.After(15 * time.Second):
		h.t.Fatal("helper did not die")
	}
}

func executionRowsIn(t *testing.T, dbPath string) []store.AccountExecution {
	t.Helper()
	st, err := store.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	var rows []store.AccountExecution
	require.NoError(t, st.GormDB().Find(&rows).Error)
	return rows
}

// AC-04: two real processes, two databases and two keys for one account start
// together; exactly one ends with an account_execution row and a running
// trader, the other is told the account is busy and writes nothing.
func TestConcurrentStartAcrossProcessesLeavesOneRunner(t *testing.T) {
	fake, shared, lockDir := newProcessEnv(t)
	u, err := url.Parse(fake.URL)
	require.NoError(t, err)
	accountKey := store.DeriveAccountKey("gate", u.Host, "58000903")
	fake.SetAccount("key-a", 58000903)
	fake.SetAccount("key-b", 58000903)
	// Both processes are parked inside the identity proof, before either may race for the lock.
	releaseA, reachedA := fake.HoldPositionsRead("key-a", 1)
	releaseB, reachedB := fake.HoldPositionsRead("key-b", 1)
	defer releaseA()
	defer releaseB()

	first := startHelper(t, "start", shared, "first", "key-a", 58000903)
	second := startHelper(t, "start", shared, "second", "key-b", 58000903)
	for _, reached := range []<-chan struct{}{reachedA, reachedB} {
		select {
		case <-reached:
		case <-time.After(20 * time.Second):
			t.Fatal("both processes must reach the identity barrier")
		}
	}
	assert.Empty(t, executionRowsIn(t, filepath.Join(first.dir, "helper.db")), "nobody is granted before the barrier")
	assert.Empty(t, executionRowsIn(t, filepath.Join(second.dir, "helper.db")))
	releaseA()
	releaseB()

	resultA := first.waitResult(30 * time.Second)
	resultB := second.waitResult(30 * time.Second)
	results := []helperResult{resultA, resultB}
	var winners, losers int
	var loserKey string
	for i, result := range results {
		key := []string{"key-a", "key-b"}[i]
		switch {
		case result.Status == 200 && result.Running:
			winners++
			assert.Empty(t, result.Code)
		case result.Status == 409 && result.Code == "ACCOUNT_BUSY":
			losers++
			assert.False(t, result.Running)
			loserKey = key
		default:
			t.Fatalf("unexpected helper result for %s: %+v", key, result)
		}
	}
	require.Equal(t, 1, winners, "exactly one process runs the account")
	require.Equal(t, 1, losers)
	require.NotEmpty(t, loserKey)

	total := 0
	for _, dir := range []string{first.dir, second.dir} {
		rows := executionRowsIn(t, filepath.Join(dir, "helper.db"))
		for _, row := range rows {
			require.Equal(t, accountKey, row.AccountKey)
			assert.Equal(t, store.AccountExecutionGranted, row.Status)
			assert.Equal(t, int64(1), row.Epoch)
		}
		total += len(rows)
	}
	assert.Equal(t, 1, total, "one account_execution row across both databases")
	assert.Zero(t, fake.WriteCount(loserKey), "the refused process wrote nothing to the exchange")
	entries, err := os.ReadDir(lockDir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "one lock file for the one real account")

	first.finish()
	second.finish()
}

// AC-09: while the holder lives another process is refused; after the holder
// dies abruptly the next process takes over only once the account state check
// under the lock has completed.
func TestCrashReleaseTakesOverOnlyAfterStateCheck(t *testing.T) {
	fake, shared, lockDir := newProcessEnv(t)
	fake.SetAccount("key-a", 58000903)
	fake.SetAccount("key-b", 58000903)

	holder := startHelper(t, "hold", shared, "holder", "key-a", 58000903)
	holder.waitReady(30 * time.Second)
	holderResult := holder.waitResult(5 * time.Second)
	require.Equal(t, 200, holderResult.Status)
	require.True(t, holderResult.Running)
	holderRows := executionRowsIn(t, filepath.Join(holder.dir, "helper.db"))
	require.Len(t, holderRows, 1)

	// The holder is alive: the account is busy for everyone else.
	refused := startHelper(t, "start", shared, "challenger", "key-b", 58000903)
	refusedResult := refused.waitResult(30 * time.Second)
	require.Equal(t, 409, refusedResult.Status)
	require.Equal(t, "ACCOUNT_BUSY", refusedResult.Code)
	assert.False(t, refusedResult.Running)
	assert.Empty(t, executionRowsIn(t, filepath.Join(refused.dir, "helper.db")))

	// The holder dies without any cleanup: the kernel releases its lock.
	holder.kill()

	// The challenger starts again. Its identity read passes; the account state
	// check under the lock is parked so we can see that nothing is granted yet.
	release, reached := fake.HoldPositionsRead("key-b", 2)
	defer release()
	taker := startHelper(t, "start", shared, "taker", "key-b", 58000903)
	select {
	case <-reached:
	case <-time.After(30 * time.Second):
		t.Fatal("the taker must reach the account state check")
	}
	// The state check runs under the account lock: while it is pending, the
	// taker's hold must still refuse another acquirer.
	_, lockErr := accountlock.Acquire(lockDir, holderRows[0].AccountKey)
	require.ErrorIs(t, lockErr, accountlock.ErrBusy, "the taker must hold the account lock during its state check")
	// Poll the helper's result file and row count through a bare connection:
	// store.New would run migrations and take a write lock, holding up the
	// very grant under test.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var granted int64
		if db, err := gorm.Open(sqlite.Open(filepath.Join(taker.dir, "helper.db")), &gorm.Config{}); err == nil {
			_ = db.Model(&store.AccountExecution{}).Count(&granted).Error
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		}
		if granted > 0 {
			t.Fatal("the taker was granted while the account state check was still pending")
		}
		if _, err := os.Stat(filepath.Join(taker.dir, helperResultFile)); err == nil {
			t.Fatal("the taker was granted while the account state check was still pending")
		}
		time.Sleep(50 * time.Millisecond)
	}
	assert.Zero(t, fake.WriteCount("key-b"))

	release()
	takerResult := taker.waitResult(30 * time.Second)
	require.Equal(t, 200, takerResult.Status, takerResult.Body)
	require.True(t, takerResult.Running)
	rows := executionRowsIn(t, filepath.Join(taker.dir, "helper.db"))
	require.Len(t, rows, 1)
	assert.Equal(t, store.AccountExecutionGranted, rows[0].Status)
	require.NotNil(t, rows[0].StateCheckedAt)
	assert.Equal(t, int64(1), rows[0].Epoch, "the new database starts its own epoch sequence")

	taker.finish()
}
