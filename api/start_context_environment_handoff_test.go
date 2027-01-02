package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeLegacyEnvOwnerFixture(t *testing.T, volDir, accountKey, ownerDeployment string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(volDir, "owners"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(volDir, "deployments"), 0o755))
	marker := `{"schema":1,"volume_id":"vol-legacy","created_at":"2026-12-30T00:00:00Z"}`
	require.NoError(t, os.WriteFile(filepath.Join(volDir, ".nofx-execution-volume"), []byte(marker), 0o644))
	dep := `{"deployment_id":"` + ownerDeployment + `","volume_id":"vol-legacy","registered_at":"2026-12-30T00:00:00Z"}`
	require.NoError(t, os.WriteFile(filepath.Join(volDir, "deployments", ownerDeployment+".json"), []byte(dep), 0o644))
	owner := `{"account_key":"` + accountKey + `","deployment_id":"` + ownerDeployment + `","state":"assigned","granted_at":"2026-12-30T10:51:32Z"}`
	require.NoError(t, os.WriteFile(filepath.Join(volDir, "owners", accountKey+".json"), []byte(owner), 0o644))
}

func TestCrossEnvironmentOwnershipIgnored(t *testing.T) {
	t.Run("start-context ignores legacy cross-env owner and purpose=start", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ignore-ctx")
		accountKey := env.key("58000910")
		volDir := filepath.Join(t.TempDir(), "exec")
		writeLegacyEnvOwnerFixture(t, volDir, accountKey, "nofx-main")
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "nofx-dev-offline")

		w := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ignore-ctx/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ignore-ctx"}})
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.NotEmpty(t, body["context_id"])
	})

	t.Run("POST start ignores legacy cross-env owner", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ignore-start")
		accountKey := env.key("58000910")
		volDir := filepath.Join(t.TempDir(), "exec")
		writeLegacyEnvOwnerFixture(t, volDir, accountKey, "nofx-main")
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "nofx-dev-offline")

		w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-ignore-start/start", "", gin.Params{{Key: "id", Value: "trader-ignore-start"}})
		assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		assert.NotContains(t, w.Body.String(), "ACCOUNT_HANDOFF_REQUIRED")
	})

	t.Run("missing marker and empty deployment id in legacy env vars do not block start", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ignore-nomarker")
		t.Setenv("NOFX_EXECUTION_VOLUME", t.TempDir())
		t.Setenv("NOFX_DEPLOYMENT_ID", "")

		wCtx := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ignore-nomarker/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ignore-nomarker"}})
		assert.Equal(t, http.StatusOK, wCtx.Code, "start-context body: %s", wCtx.Body.String())

		wStart := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-ignore-nomarker/start", "", gin.Params{{Key: "id", Value: "trader-ignore-nomarker"}})
		assert.Equal(t, http.StatusOK, wStart.Code, "start body: %s", wStart.Body.String())
	})
}
