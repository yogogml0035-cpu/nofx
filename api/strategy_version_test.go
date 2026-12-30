package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

type affectedTrader struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	RunningVersion int64    `json:"running_version"`
	Pending        bool     `json:"pending"`
	CanStart       bool     `json:"can_start"`
	Reasons        []string `json:"reasons"`
	RuntimeStatus  string   `json:"runtime_status"`
}

type strategyVersionResponse struct {
	Message        string           `json:"message"`
	Version        int64            `json:"version"`
	CurrentVersion int64            `json:"current_version"`
	Code           string           `json:"code"`
	Warnings       []string         `json:"warnings"`
	Affected       []affectedTrader `json:"affected_traders"`
	Invalid        []map[string]any `json:"invalid_strategies"`
	Strategies     []map[string]any `json:"strategies"`
}

func decodeStrategyVersion(t *testing.T, w *httptest.ResponseRecorder) strategyVersionResponse {
	t.Helper()
	var body strategyVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body
}

func versionedConfig(t *testing.T, coin string) store.StrategyConfig {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{coin}
	cfg.Indicators.Klines.PrimaryCount = 20
	return cfg
}

func mustConfigJSON(t *testing.T, cfg store.StrategyConfig) string {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	return string(raw)
}

func putStrategy(t *testing.T, s *Server, id string, cfg store.StrategyConfig, expectedVersion int64) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"name": "renamed", "description": "d", "config": cfg, "expected_version": expectedVersion,
	})
	require.NoError(t, err)
	return callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/"+id, string(body),
		gin.Params{{Key: "id", Value: id}})
}

func seedVersionedTrader(t *testing.T, s *Server, id, modelID, strategyID string) {
	t.Helper()
	require.NoError(t, s.store.Trader().Create(&store.Trader{
		ID: id, UserID: apiTestUser, Name: id, AIModelID: modelID, ExchangeID: "exchange-hot",
		StrategyID: strategyID, InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
}

// adoptForTest pins the current revision and opens a batch on it, the way an
// explicit start does.
func adoptForTest(t *testing.T, s *Server, strategyID string, traderIDs ...string) {
	t.Helper()
	snapshot, err := s.store.Strategy().Adopt(apiTestUser, strategyID)
	require.NoError(t, err)
	for _, id := range traderIDs {
		require.NoError(t, s.store.Trader().MarkStartedAdopted(apiTestUser, id,
			store.RunStrategyRef{ID: strategyID, Version: snapshot.Version}))
	}
}

func affectedByID(t *testing.T, body strategyVersionResponse, id string) affectedTrader {
	t.Helper()
	for _, item := range body.Affected {
		if item.ID == id {
			return item
		}
	}
	require.FailNow(t, "affected_traders has no "+id, "%+v", body.Affected)
	return affectedTrader{}
}

// AC-08: an old page cannot overwrite a newer save, and nothing is written.
func TestUpdateStrategyRejectsStaleExpectedVersion(t *testing.T) {
	s := newHotReloadEnv(t)
	first := putStrategy(t, s, "strategy-hot", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.Equal(t, int64(2), decodeStrategyVersion(t, first).Version)

	stale := putStrategy(t, s, "strategy-hot", versionedConfig(t, "SOLUSDT"), 1)
	require.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())
	body := decodeStrategyVersion(t, stale)
	require.Equal(t, "STRATEGY_VERSION_CONFLICT", body.Code)
	require.Equal(t, int64(2), body.CurrentVersion)

	stored, err := s.store.Strategy().Get(apiTestUser, "strategy-hot")
	require.NoError(t, err)
	require.Equal(t, int64(2), stored.Version)
	require.True(t, store.EqualStrategyConfigs(stored.Config, mustConfigJSON(t, versionedConfig(t, "ETHUSDT"))),
		"the rejected save must leave the newer value in place")
}

// AC-05/AC-06/AC-07: two accounts share a strategy. Both saves keep the
// adopted version pending, the response and the re-read list the same
// affected traders, and saving the running content back clears the diff.
func TestUpdateStrategyReportsAffectedTradersOnSaveAndReread(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_shared", "Shared", "openai", 1_000_000, 65_536)
	seedVersionedTrader(t, s, "trader-a", "m_shared", "strategy-hot")
	seedVersionedTrader(t, s, "trader-b", "m_shared", "strategy-hot")
	adoptForTest(t, s, "strategy-hot", "trader-a", "trader-b")
	require.NoError(t, s.store.Trader().MarkStopped(apiTestUser, "trader-b", store.TraderStopReasonManual))

	eth := putStrategy(t, s, "strategy-hot", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusOK, eth.Code, eth.Body.String())
	saved := decodeStrategyVersion(t, eth)
	require.Equal(t, int64(2), saved.Version)
	require.Len(t, saved.Affected, 2)
	for _, id := range []string{"trader-a", "trader-b"} {
		item := affectedByID(t, saved, id)
		require.Equal(t, int64(1), item.RunningVersion, id)
		require.True(t, item.Pending, id)
		require.True(t, item.CanStart, id)
		require.Empty(t, item.Reasons, id)
	}
	require.Equal(t, store.TraderRuntimeRunning, affectedByID(t, saved, "trader-a").RuntimeStatus)
	require.Equal(t, store.TraderRuntimeStopped, affectedByID(t, saved, "trader-b").RuntimeStatus)

	// The re-read list carries the same content.
	list := callHandler(t, s.handleGetStrategies, http.MethodGet, "/api/strategies", "", nil)
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var listBody struct {
		Strategies []struct {
			ID       string           `json:"id"`
			Version  int64            `json:"version"`
			Affected []affectedTrader `json:"affected_traders"`
		} `json:"strategies"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &listBody))
	var listed = listBody.Strategies[0]
	for _, item := range listBody.Strategies {
		if item.ID == "strategy-hot" {
			listed = item
		}
	}
	require.Equal(t, int64(2), listed.Version)
	require.ElementsMatch(t, saved.Affected, listed.Affected, "the list shows the same impact as the save")

	single := callHandler(t, s.handleGetStrategy, http.MethodGet, "/api/strategies/strategy-hot", "",
		gin.Params{{Key: "id", Value: "strategy-hot"}})
	require.Equal(t, http.StatusOK, single.Code, single.Body.String())
	var singleBody struct {
		Version  int64            `json:"version"`
		Affected []affectedTrader `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal(single.Body.Bytes(), &singleBody))
	require.Equal(t, int64(2), singleBody.Version)
	require.ElementsMatch(t, saved.Affected, singleBody.Affected)

	// A second save keeps the runner on the old version (AC-05).
	sol := putStrategy(t, s, "strategy-hot", versionedConfig(t, "SOLUSDT"), 2)
	require.Equal(t, http.StatusOK, sol.Code, sol.Body.String())
	require.Equal(t, int64(3), decodeStrategyVersion(t, sol).Version)
	require.True(t, affectedByID(t, decodeStrategyVersion(t, sol), "trader-a").Pending)

	// Saving the running content back clears the fake diff (AC-07).
	back := putStrategy(t, s, "strategy-hot", versionedConfig(t, "BTCUSDT"), 3)
	require.Equal(t, http.StatusOK, back.Code, back.Body.String())
	backBody := decodeStrategyVersion(t, back)
	require.Equal(t, int64(4), backBody.Version, "the version still advances so an old proposal cannot win")
	require.False(t, affectedByID(t, backBody, "trader-a").Pending)
	require.False(t, affectedByID(t, backBody, "trader-b").Pending)
}

// AC-09: a copy switches only the chosen trader's pending binding.
func TestDuplicateStrategySwitchesOnlyTheChosenTrader(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_copy", "Copy", "openai", 1_000_000, 65_536)
	seedVersionedTrader(t, s, "trader-a", "m_copy", "strategy-hot")
	seedVersionedTrader(t, s, "trader-b", "m_copy", "strategy-hot")
	adoptForTest(t, s, "strategy-hot", "trader-a", "trader-b")

	w := callHandler(t, s.handleDuplicateStrategy, http.MethodPost, "/api/strategies/strategy-hot/duplicate",
		`{"name":"short-term copy","trader_id":"trader-a"}`,
		gin.Params{{Key: "id", Value: "strategy-hot"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.NotEmpty(t, body.ID)
	require.NotEqual(t, "strategy-hot", body.ID)

	a, err := s.store.Trader().GetByID("trader-a")
	require.NoError(t, err)
	require.Equal(t, body.ID, a.StrategyID, "the chosen trader's pending binding follows the copy")
	b, err := s.store.Trader().GetByID("trader-b")
	require.NoError(t, err)
	require.Equal(t, "strategy-hot", b.StrategyID, "the other binding is untouched")
	require.Equal(t, "strategy-hot", a.RunStrategyID, "the running batch keeps its strategy")
	require.Equal(t, int64(1), a.RunStrategyVersion)
	require.Equal(t, int64(1), b.RunStrategyVersion)
	copy, err := s.store.Strategy().Get(apiTestUser, body.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), copy.Version, "a copy starts its own version history")
}

// AC-07/AC-09: a trader switched to an independent copy whose content equals
// its adopted snapshot has no fake pending diff, because the snapshot lives
// under the trader's run reference, not under the copy's id.
func TestCopyWithIdenticalContentShowsNoFakePending(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_copy", "Copy", "openai", 1_000_000, 65_536)
	seedVersionedTrader(t, s, "trader-a", "m_copy", "strategy-hot")
	seedVersionedTrader(t, s, "trader-b", "m_copy", "strategy-hot")
	adoptForTest(t, s, "strategy-hot", "trader-a", "trader-b")

	// Duplicate before any save, so the copy's content is the adopted snapshot.
	w := callHandler(t, s.handleDuplicateStrategy, http.MethodPost, "/api/strategies/strategy-hot/duplicate",
		`{"name":"identical copy","trader_id":"trader-a"}`,
		gin.Params{{Key: "id", Value: "strategy-hot"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var dup struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dup))
	require.NotEmpty(t, dup.ID)

	// Save the original so the copy is independent and keeps the adopted content.
	save := putStrategy(t, s, "strategy-hot", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusOK, save.Code, save.Body.String())

	read := callHandler(t, s.handleGetStrategy, http.MethodGet, "/api/strategies/"+dup.ID, "",
		gin.Params{{Key: "id", Value: dup.ID}})
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	var readBody struct {
		Affected []affectedTrader `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal(read.Body.Bytes(), &readBody))
	require.Len(t, readBody.Affected, 1)
	require.Equal(t, "trader-a", readBody.Affected[0].ID)
	require.False(t, readBody.Affected[0].Pending, "identical content is not a pending diff")

	// A real content change is pending.
	changed := putStrategy(t, s, dup.ID, versionedConfig(t, "SOLUSDT"), 1)
	require.Equal(t, http.StatusOK, changed.Code, changed.Body.String())
	require.True(t, affectedByID(t, decodeStrategyVersion(t, changed), "trader-a").Pending)

	// The other trader keeps its binding and adopted snapshot.
	b, err := s.store.Trader().GetByID("trader-b")
	require.NoError(t, err)
	require.Equal(t, "strategy-hot", b.StrategyID)
	require.Equal(t, "strategy-hot", b.RunStrategyID)
	require.Equal(t, int64(1), b.RunStrategyVersion)
}

// AC-10: every usable bound model over the limit rejects the save; the version
// and the running instance are untouched.
func TestUpdateStrategyRejectsWhenEveryBoundModelIsOverLimit(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_small", "Small 14K", "openai", 14_000, 12_000)
	createHotTrader(t, s, "trader-small", "m_small")
	loadHotTraders(t, s)
	before, err := s.traderManager.GetTrader("trader-small")
	require.NoError(t, err)
	adoptForTest(t, s, "strategy-hot", "trader-small")

	w := putStrategy(t, s, "strategy-hot", oversizedAIConfig(), 1)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "STRATEGY_TOKEN_OVER_LIMIT")
	stored, err := s.store.Strategy().Get(apiTestUser, "strategy-hot")
	require.NoError(t, err)
	require.Equal(t, int64(1), stored.Version, "a rejected save opens no new version")
	row, err := s.store.Trader().GetByID("trader-small")
	require.NoError(t, err)
	require.Equal(t, store.TraderDesiredRunning, row.DesiredState, "the running trader is not stopped")
	after, err := s.traderManager.GetTrader("trader-small")
	require.NoError(t, err)
	require.Same(t, before, after, "the running instance is not rebuilt")
}

// AC-10: all-disabled bindings keep the existing reminder and are not a block.
func TestUpdateStrategyAllDisabledKeepsTheReminder(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_off", "Off", "openai", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-off", "m_off")
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "m_off").Update("enabled", false).Error)

	w := putStrategy(t, s, "strategy-hot", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := decodeStrategyVersion(t, w)
	require.Equal(t, int64(2), body.Version)
	require.Contains(t, w.Body.String(), store.AllBoundModelsDisabledNotice("zh"))
	require.False(t, affectedByID(t, body, "trader-off").CanStart)
	require.NotEmpty(t, affectedByID(t, body, "trader-off").Reasons)
}

// AC-11: a save that only some bound traders can adopt is allowed, and each
// trader gets its own next-start blocker.
func TestUpdateStrategyPartialIncompatibilitySavesWithPerTraderReasons(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_big", "Big 1M", "openai", 1_000_000, 65_536)
	createHotModel(t, s, "m_tiny", "Tiny 14K", "openai", 14_000, 12_000)
	createHotTrader(t, s, "trader-big", "m_big")
	createHotTrader(t, s, "trader-tiny", "m_tiny")
	loadHotTraders(t, s)
	adoptForTest(t, s, "strategy-hot", "trader-big", "trader-tiny")

	// Two coins and 300 bars fit a 1M window but not a 14K one.
	cfg := oversizedAIConfig()
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.PrimaryCount = 300
	w := putStrategy(t, s, "strategy-hot", cfg, 1)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := decodeStrategyVersion(t, w)
	require.Equal(t, int64(2), body.Version)
	require.True(t, affectedByID(t, body, "trader-big").CanStart)
	require.Empty(t, affectedByID(t, body, "trader-big").Reasons)
	tiny := affectedByID(t, body, "trader-tiny")
	require.False(t, tiny.CanStart)
	require.NotEmpty(t, tiny.Reasons)
	require.True(t, tiny.Pending)
}

// 03's verifier: one bad row must not turn the whole list into a 500, and an
// update of a bad row must refuse instead of merging onto an empty config.
func TestStrategyListSkipsBadRowsAndUpdateRefusesThem(t *testing.T) {
	s := newHotReloadEnv(t)
	require.NoError(t, s.store.GormDB().Create(&store.Strategy{
		ID: "strategy-bad", UserID: apiTestUser, Name: "bad", Config: `{"schema_version":1}`,
	}).Error)

	list := callHandler(t, s.handleGetStrategies, http.MethodGet, "/api/strategies", "", nil)
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	body := decodeStrategyVersion(t, list)
	require.Len(t, body.Invalid, 1)
	require.Equal(t, "strategy-bad", body.Invalid[0]["id"])
	for _, item := range body.Strategies {
		require.NotEqual(t, "strategy-bad", item["id"], "the bad row is reported, not served")
	}

	update := putStrategy(t, s, "strategy-bad", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusInternalServerError, update.Code, update.Body.String())
	require.Contains(t, update.Body.String(), "STRATEGY_CONFIG_INVALID")
	var raw string
	require.NoError(t, s.store.GormDB().Raw(`SELECT config FROM strategies WHERE id = 'strategy-bad'`).Scan(&raw).Error)
	require.Equal(t, `{"schema_version":1}`, raw, "a bad row is never overwritten from an empty base")
}

// Mutation guard: saving never triggers a decision or rebuilds the instance.
func TestSaveDoesNotTriggerADecision(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_quiet", "Quiet", "openai", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-quiet", "m_quiet")
	loadHotTraders(t, s)
	before, err := s.traderManager.GetTrader("trader-quiet")
	require.NoError(t, err)
	var decisionsBefore int64
	require.NoError(t, s.store.GormDB().Model(&store.DecisionRecordDB{}).Count(&decisionsBefore).Error)

	w := putStrategy(t, s, "strategy-hot", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	after, err := s.traderManager.GetTrader("trader-quiet")
	require.NoError(t, err)
	require.Same(t, before, after)
	require.Equal(t, before.GetStatus()["call_count"], after.GetStatus()["call_count"])
	var decisionsAfter int64
	require.NoError(t, s.store.GormDB().Model(&store.DecisionRecordDB{}).Count(&decisionsAfter).Error)
	require.Equal(t, decisionsBefore, decisionsAfter, "a save must not trigger a decision")
}

func TestUpdateStrategyRequiresExpectedVersionAndEmitsNonNullReasons(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_nonnull", "Big", "openai", 1_000_000, 65_536)
	seedVersionedTrader(t, s, "trader-ok", "m_nonnull", "strategy-hot")

	for name, payload := range map[string]string{
		"omitted": `{"name":"x","config":` + mustConfigJSON(t, versionedConfig(t, "ETHUSDT")) + `}`,
		"zero":    `{"name":"x","expected_version":0,"config":` + mustConfigJSON(t, versionedConfig(t, "ETHUSDT")) + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/strategy-hot", payload,
				gin.Params{{Key: "id", Value: "strategy-hot"}})
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "STRATEGY_EXPECTED_VERSION_REQUIRED")
			stored, err := s.store.Strategy().Get(apiTestUser, "strategy-hot")
			require.NoError(t, err)
			require.Equal(t, int64(1), stored.Version)
		})
	}

	ok := putStrategy(t, s, "strategy-hot", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	var raw struct {
		Affected []map[string]json.RawMessage `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal(ok.Body.Bytes(), &raw))
	require.Len(t, raw.Affected, 1)
	require.Equal(t, "[]", string(raw.Affected[0]["reasons"]), "can_start=true must serialize reasons as [], not null")
}
