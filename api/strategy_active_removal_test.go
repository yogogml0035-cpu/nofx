package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestStrategyActiveRoutesNotRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevRegistry := routeRegistry
	routeRegistry = nil
	t.Cleanup(func() { routeRegistry = prevRegistry })

	s := &Server{router: gin.New()}
	s.setupRoutes()

	for _, r := range s.router.Routes() {
		if r.Method == http.MethodPost && r.Path == "/api/strategies/:id/activate" {
			t.Fatalf("POST /api/strategies/:id/activate must not be registered")
		}
		if r.Method == http.MethodGet && r.Path == "/api/strategies/active" {
			t.Fatalf("GET /api/strategies/active must not be registered")
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/strategies/s1/activate", nil)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)

	docs := GetAPIDocs()
	require.NotContains(t, docs, "/api/strategies/active")
	require.NotContains(t, docs, "/api/strategies/:id/activate")
	require.NotContains(t, docs, `"is_active"`)
}

func TestStrategyEndpointsOmitIsActive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.New(filepath.Join(t.TempDir(), "api-strategies.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cfg, err := json.Marshal(store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID:        "strat-1",
		UserID:    apiTestUser,
		Name:      "User Strategy",
		IsDefault: false,
		Config:    string(cfg),
	}))
	require.NoError(t, st.GormDB().Exec("UPDATE strategies SET is_active = 1 WHERE id = ?", "strat-1").Error)

	s := &Server{store: st}

	listResp := callHandler(t, s.handleGetStrategies, http.MethodGet, "/api/strategies", "", nil)
	require.Equal(t, http.StatusOK, listResp.Code, listResp.Body.String())
	var listBody struct {
		Strategies []map[string]any `json:"strategies"`
	}
	require.NoError(t, json.Unmarshal(listResp.Body.Bytes(), &listBody))
	require.Len(t, listBody.Strategies, 1)
	_, hasActive := listBody.Strategies[0]["is_active"]
	require.False(t, hasActive, "GET /api/strategies must not expose is_active: %s", listResp.Body.String())
	_, hasDefault := listBody.Strategies[0]["is_default"]
	require.True(t, hasDefault, "GET /api/strategies must keep is_default")

	detailResp := callHandler(t, s.handleGetStrategy, http.MethodGet, "/api/strategies/strat-1", "",
		gin.Params{{Key: "id", Value: "strat-1"}})
	require.Equal(t, http.StatusOK, detailResp.Code, detailResp.Body.String())
	var detailBody map[string]any
	require.NoError(t, json.Unmarshal(detailResp.Body.Bytes(), &detailBody))
	_, hasActive = detailBody["is_active"]
	require.False(t, hasActive, "GET /api/strategies/:id must not expose is_active: %s", detailResp.Body.String())
	_, hasDefault = detailBody["is_default"]
	require.True(t, hasDefault, "GET /api/strategies/:id must keep is_default")
}

func TestDeleteStrategyAllowsLegacyActiveRejectsDefaultAndReferenced(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.New(filepath.Join(t.TempDir(), "api-delete-strategy.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cfg, err := json.Marshal(store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)

	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-active-free", UserID: apiTestUser, Name: "Legacy Active Free", Config: string(cfg),
	}))
	require.NoError(t, st.GormDB().Exec("UPDATE strategies SET is_active = 1 WHERE id = ?", "strat-active-free").Error)

	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-default", UserID: "system", Name: "System Built-in", IsDefault: true, Config: string(cfg),
	}))

	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-bound", UserID: apiTestUser, Name: "Bound", Config: string(cfg),
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-1", UserID: apiTestUser, Name: "T1",
		AIModelID: "m1", ExchangeID: "e1", StrategyID: "strat-bound",
	}))

	s := &Server{store: st}

	delFree := callHandler(t, s.handleDeleteStrategy, http.MethodDelete, "/api/strategies/strat-active-free", "",
		gin.Params{{Key: "id", Value: "strat-active-free"}})
	require.Equal(t, http.StatusOK, delFree.Code, delFree.Body.String())

	delDefault := callHandler(t, s.handleDeleteStrategy, http.MethodDelete, "/api/strategies/strat-default", "",
		gin.Params{{Key: "id", Value: "strat-default"}})
	require.Equal(t, http.StatusBadRequest, delDefault.Code, delDefault.Body.String())

	delBound := callHandler(t, s.handleDeleteStrategy, http.MethodDelete, "/api/strategies/strat-bound", "",
		gin.Params{{Key: "id", Value: "strat-bound"}})
	require.Equal(t, http.StatusBadRequest, delBound.Code, delBound.Body.String())
	require.True(t, strings.Contains(strings.ToLower(delBound.Body.String()), "trader") ||
		strings.Contains(strings.ToLower(delBound.Body.String()), "delete"), delBound.Body.String())
}
