package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/auth"
	"nofx/provider/gate"
	"nofx/provider/gatemcp"
)

func TestMarketReferenceRouteRegisteredReadOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := &Server{router: gin.New()}
	s.setupRoutes()

	var get, write bool
	for _, route := range s.router.Routes() {
		if route.Path != "/api/market/references/:key" {
			continue
		}
		if route.Method == http.MethodGet {
			get = true
		} else {
			write = true
		}
	}
	require.True(t, get, "GET /api/market/references/:key must be registered")
	require.False(t, write, "market reference detail must be read-only")
}

func TestMarketReferenceRouteRequiresAuth(t *testing.T) {
	s := newMarketTestServer(t, "http://127.0.0.1:9")
	req := httptest.NewRequest(http.MethodGet, "/api/market/references/gainers", nil)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestMarketReferenceRouteRejectsUnknownKey(t *testing.T) {
	s := newMarketTestServer(t, "http://127.0.0.1:9")
	token, err := auth.GenerateJWT(apiTestUser, "test@example.com")
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/market/references/moon", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestMarketReferenceRouteReturnsAssemblerContract(t *testing.T) {
	s := newMarketTestServer(t, "http://127.0.0.1:9")
	orig := buildMarketReference
	buildMarketReference = func(_ context.Context, key string, _ *gatemcp.Client) (gate.MarketReference, error) {
		at := testReferenceTime
		return gate.MarketReference{
			Key:    key,
			Source: "test.source",
			AsOf:   &at,
			Status: gate.ReferenceStatusOK,
			Items:  []any{gate.RankingItem{Contract: "BTC_USDT"}},
			Extras: map[string]gate.ReferenceExtra{
				"excluded": {Source: "test.source", Status: gate.ReferenceStatusOK, Items: []any{}},
			},
		}, nil
	}
	t.Cleanup(func() { buildMarketReference = orig })

	token, err := auth.GenerateJWT(apiTestUser, "test@example.com")
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/market/references/gainers", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body gate.MarketReference
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "gainers", body.Key)
	require.Equal(t, "test.source", body.Source)
	require.Equal(t, gate.ReferenceStatusOK, body.Status)
	require.Len(t, body.Items, 1)
	require.Contains(t, body.Extras, "excluded")
}

func TestMarketReferenceRouteHasNoWriteMethod(t *testing.T) {
	s := newMarketTestServer(t, "http://127.0.0.1:9")
	token, err := auth.GenerateJWT(apiTestUser, "test@example.com")
	require.NoError(t, err)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/market/references/gainers", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusOK, w.Code, "%s must not modify a strategy", method)
	}
}

func TestPreviewAndTestRunRoutesAreGone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := &Server{router: gin.New()}
	s.setupRoutes()
	for _, route := range s.router.Routes() {
		require.NotContains(t, route.Path, "preview-prompt")
		require.NotContains(t, route.Path, "test-run")
	}
}

var testReferenceTime = time.Now().UTC()
