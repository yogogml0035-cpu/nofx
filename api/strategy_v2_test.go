package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func newStrategyV2APITestEnv(t *testing.T) *Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	st, err := store.New(filepath.Join(t.TempDir(), "strategy-v2-api.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return &Server{store: st}
}

func seedAPIStrategy(t *testing.T, s *Server, id, config string) {
	t.Helper()
	require.NoError(t, s.store.GormDB().Create(&store.Strategy{
		ID: id, UserID: apiTestUser, Name: id, Config: config,
	}).Error)
}

func apiStrategyCount(t *testing.T, s *Server) int64 {
	t.Helper()
	var count int64
	require.NoError(t, s.store.GormDB().Table("strategies").Count(&count).Error)
	return count
}

func apiStrategyConfig(t *testing.T, s *Server, id string) string {
	t.Helper()
	var row store.Strategy
	require.NoError(t, s.store.GormDB().Where("id = ?", id).First(&row).Error)
	return row.Config
}

func requireStrategyConfigError(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	require.Equal(t, status, w.Code, w.Body.String())
	var body struct {
		Error    string `json:"error"`
		Code     string `json:"code"`
		ErrorKey string `json:"error_key"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "STRATEGY_CONFIG_INVALID", body.Code)
	require.Equal(t, "STRATEGY_CONFIG_INVALID", body.ErrorKey)
}

func TestStrategyV2CreateRejectsVersionlessOldGrid(t *testing.T) {
	s := newStrategyV2APITestEnv(t)
	body := `{"name":"old grid","description":"","config":{"strategy_type":"grid_trading","grid_config":{"symbol":"BTCUSDT","grid_count":10}}}`
	w := callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", body, nil)
	requireStrategyConfigError(t, w, http.StatusBadRequest)
	require.Equal(t, int64(0), apiStrategyCount(t, s))
}

func TestStrategyV2DefaultCreateUsesAllOff(t *testing.T) {
	s := newStrategyV2APITestEnv(t)
	w := callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", `{"name":"default","description":""}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int64(1), apiStrategyCount(t, s))

	var row store.Strategy
	require.NoError(t, s.store.GormDB().First(&row).Error)
	cfg, err := store.ParseStrategyConfigV2([]byte(row.Config))
	require.NoError(t, err)
	require.Equal(t, store.StrategySchemaVersion, cfg.SchemaVersion)
	require.Empty(t, cfg.MarketReference)
}

func TestStrategyV2UpdateRejectsLegacyAndInvalidShapes(t *testing.T) {
	s := newStrategyV2APITestEnv(t)
	seedAPIStrategy(t, s, "update-1", `{"schema_version":2,"strategy_type":"ai_trading","market_reference":["overview"],"ai_config":{"coin_source":{"static_coins":["BTCUSDT"]}}}`)
	before := apiStrategyConfig(t, s, "update-1")

	cases := map[string]string{
		"old field":      `{"schema_version":2,"market_reference":[],"ai_config":{"market_context":{"overview":true}}}`,
		"unknown enum":    `{"schema_version":2,"market_reference":["moon"],"ai_config":{}}`,
		"duplicate enum":  `{"schema_version":2,"market_reference":["overview","overview"],"ai_config":{}}`,
		"null reference":  `{"schema_version":2,"market_reference":null}`,
		"empty object":    `{}`,
		"null config":     `null`,
		"version 1":       `{"schema_version":1,"market_reference":[]}`,
	}
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"config": json.RawMessage(config), "expected_version": 1})
			require.NoError(t, err)
			w := callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/update-1", string(body),
				gin.Params{{Key: "id", Value: "update-1"}})
			requireStrategyConfigError(t, w, http.StatusBadRequest)
			require.Equal(t, before, apiStrategyConfig(t, s, "update-1"))
		})
	}
}

func TestStrategyV2EntryMatrixRejectsInvalidShapes(t *testing.T) {
	shapes := map[string]string{
		"explicit empty object": `{}`,
		"null":                  `null`,
		"unknown enum":          `{"schema_version":2,"market_reference":["moon"],"ai_config":{}}`,
		"schema version 1":      `{"schema_version":1,"market_reference":[],"ai_config":{}}`,
	}
	entries := []struct {
		name string
		run  func(t *testing.T, s *Server, shape string) *httptest.ResponseRecorder
	}{
		{"create", func(t *testing.T, s *Server, shape string) *httptest.ResponseRecorder {
			body, err := json.Marshal(map[string]any{"name": "matrix-create", "config": json.RawMessage(shape)})
			require.NoError(t, err)
			return callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", string(body), nil)
		}},
		{"update", func(t *testing.T, s *Server, shape string) *httptest.ResponseRecorder {
			const seededConfig = `{"schema_version":2,"strategy_type":"ai_trading","market_reference":[],"ai_config":{}}`
			seedAPIStrategy(t, s, "matrix-update", seededConfig)
			var seeded store.Strategy
			require.NoError(t, s.store.GormDB().Where("id = ?", "matrix-update").First(&seeded).Error)
			body, err := json.Marshal(map[string]any{"config": json.RawMessage(shape), "expected_version": 1})
			require.NoError(t, err)
			w := callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/matrix-update", string(body),
				gin.Params{{Key: "id", Value: "matrix-update"}})
			require.Equal(t, int64(1), apiStrategyCount(t, s), "rejected update must not add a row")
			var after store.Strategy
			require.NoError(t, s.store.GormDB().Where("id = ?", "matrix-update").First(&after).Error)
			require.Equal(t, seededConfig, after.Config, "rejected update must not change the config")
			require.Equal(t, seeded.UpdatedAt, after.UpdatedAt, "rejected update must not touch updated_at")
			return w
		}},
		{"copy", func(t *testing.T, s *Server, shape string) *httptest.ResponseRecorder {
			seedAPIStrategy(t, s, "matrix-copy", shape)
			return callHandler(t, s.handleDuplicateStrategy, http.MethodPost, "/api/strategies/matrix-copy/duplicate",
				`{"name":"matrix-copy-new"}`, gin.Params{{Key: "id", Value: "matrix-copy"}})
		}},
		{"import/export", func(t *testing.T, s *Server, shape string) *httptest.ResponseRecorder {
			// Import posts the file config to create; export reads the stored
			// config back. Both must refuse the invalid shape.
			body, err := json.Marshal(map[string]any{
				"name":        "matrix-import",
				"description": "imported",
				"config":      json.RawMessage(shape),
			})
			require.NoError(t, err)
			imported := callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", string(body), nil)
			requireStrategyConfigError(t, imported, http.StatusBadRequest)
			seedAPIStrategy(t, s, "matrix-export", shape)
			return callHandler(t, s.handleGetStrategy, http.MethodGet, "/api/strategies/matrix-export", "",
				gin.Params{{Key: "id", Value: "matrix-export"}})
		}},
		{"estimate", func(t *testing.T, s *Server, shape string) *httptest.ResponseRecorder {
			body, err := json.Marshal(map[string]any{"config": json.RawMessage(shape), "expected_version": 1})
			require.NoError(t, err)
			return callHandler(t, s.handleEstimateTokens, http.MethodPost, "/api/strategies/estimate-tokens", string(body), nil)
		}},
	}

	for _, entry := range entries {
		for shapeName, shape := range shapes {
			t.Run(entry.name+"/"+shapeName, func(t *testing.T) {
				s := newStrategyV2APITestEnv(t)
				before := apiStrategyCount(t, s)
				w := entry.run(t, s, shape)
				status := http.StatusBadRequest
				if entry.name == "import/export" {
					// The export half is a stored bad row, reported as 500.
					status = http.StatusInternalServerError
				}
				requireStrategyConfigError(t, w, status)
				if entry.name == "create" || entry.name == "estimate" {
					require.Equal(t, before, apiStrategyCount(t, s))
				}
				if entry.name == "import/export" {
					// Import rejected: no extra row beyond the seeded export row.
					require.Equal(t, before+1, apiStrategyCount(t, s))
				}
				if entry.name == "copy" {
					// The source row is seeded; the rejected copy adds no row.
					require.Equal(t, before+1, apiStrategyCount(t, s))
				}
			})
		}
	}
}

func TestStrategyV2UpdateOmitKeepsAndArrayReplaces(t *testing.T) {
	s := newStrategyV2APITestEnv(t)
	seedAPIStrategy(t, s, "keep-1", `{"schema_version":2,"strategy_type":"ai_trading","market_reference":["overview","fear_greed"],"ai_config":{"coin_source":{"static_coins":["BTCUSDT"]}}}`)

	// Omitted market_reference keeps the current selection.
	body := `{"expected_version":1,"config":{"schema_version":2,"ai_config":{"coin_source":{"static_coins":["ETHUSDT"]}}}}`
	w := callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/keep-1", body,
		gin.Params{{Key: "id", Value: "keep-1"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	cfg, err := store.ParseStrategyConfigV2([]byte(apiStrategyConfig(t, s, "keep-1")))
	require.NoError(t, err)
	require.Equal(t, []string{"overview", "fear_greed"}, cfg.MarketReference)

	// A submitted array replaces the whole selection.
	body = `{"expected_version":2,"config":{"schema_version":2,"market_reference":["btc_news"]}}`
	w = callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/keep-1", body,
		gin.Params{{Key: "id", Value: "keep-1"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	cfg, err = store.ParseStrategyConfigV2([]byte(apiStrategyConfig(t, s, "keep-1")))
	require.NoError(t, err)
	require.Equal(t, []string{"btc_news"}, cfg.MarketReference)
}

func TestStrategyV2DuplicateCopiesMarketReference(t *testing.T) {
	s := newStrategyV2APITestEnv(t)
	seedAPIStrategy(t, s, "copy-1", `{"schema_version":2,"strategy_type":"ai_trading","market_reference":["overview","btc_social"],"ai_config":{"coin_source":{"static_coins":["BTCUSDT"]}}}`)
	w := callHandler(t, s.handleDuplicateStrategy, http.MethodPost, "/api/strategies/copy-1/duplicate",
		`{"name":"copy-2"}`, gin.Params{{Key: "id", Value: "copy-1"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var copy store.Strategy
	require.NoError(t, s.store.GormDB().Where("name = ?", "copy-2").First(&copy).Error)
	cfg, err := store.ParseStrategyConfigV2([]byte(copy.Config))
	require.NoError(t, err)
	require.Equal(t, []string{"overview", "btc_social"}, cfg.MarketReference)
}
