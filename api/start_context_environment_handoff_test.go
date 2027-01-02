package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/accountlock"
)

func dirFileSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		require.NoError(t, err)
		out[e.Name()] = string(raw)
	}
	return out
}

func TestStartContextEnvironmentHandoffPrecheck(t *testing.T) {
	t.Run("S1 non-owner purpose=start refused with owner name and zero volume writes, default read stays 200", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ho-s1")
		accountKey := env.key("58000910")
		volDir := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(volDir, "vol-test", "owner-a"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		require.NoError(t, accountlock.RecordOwner(volDir, accountlock.Owner{
			AccountKey: accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))

		beforeDeployments := dirFileSnapshot(t, filepath.Join(volDir, accountlock.DeploymentsDir))
		beforeOwners := dirFileSnapshot(t, filepath.Join(volDir, accountlock.OwnersDir))

		w := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ho-s1/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ho-s1"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", body["code"])
		msg, _ := body["error"].(string)
		assert.Contains(t, msg, "owner-a")
		assert.Contains(t, msg, "未启动")
		_, hasContextID := body["context_id"]
		assert.False(t, hasContextID, "refused start precheck must not return a usable context_id: %s", w.Body.String())

		assert.Equal(t, beforeDeployments, dirFileSnapshot(t, filepath.Join(volDir, accountlock.DeploymentsDir)),
			"peer-b must not be auto-registered by a read-only precheck")
		assert.Equal(t, beforeOwners, dirFileSnapshot(t, filepath.Join(volDir, accountlock.OwnersDir)))

		// Kernel flock must not be held by the refused precheck (probe via a separate file description).
		lockFile, err := os.OpenFile(filepath.Join(volDir, accountKey+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if assert.NoError(t, err) {
			assert.NoError(t, syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), "precheck leaked flock")
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			_ = lockFile.Close()
		}

		// Default read-only start-context (SWR polling, positions tab) must still return 200.
		wDefault := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ho-s1/start-context", "", gin.Params{{Key: "id", Value: "trader-ho-s1"}})
		assert.Equal(t, http.StatusOK, wDefault.Code, wDefault.Body.String())

		row, err := env.s.store.Trader().GetByID("trader-ho-s1")
		require.NoError(t, err)
		assert.False(t, row.IsRunning)
	})

	t.Run("S3 released handoff to third party names receiver not old owner", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ho-s3")
		accountKey := env.key("58000910")
		volDir := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(volDir, "vol-test", "owner-a"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		require.NoError(t, accountlock.RecordOwner(volDir, accountlock.Owner{
			AccountKey: accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		require.NoError(t, accountlock.Handoff(volDir, accountKey, "owner-a", "owner-c", "ho-s3", "test"))

		w := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ho-s3/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ho-s3"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		msg, _ := body["error"].(string)
		assert.Contains(t, msg, "owner-c", "message must point to the actual handoff receiver: %s", msg)
		assert.NotContains(t, msg, "owner-a", "message must not mislead user to the old releasing environment: %s", msg)
	})

	t.Run("S4 unavailable lock volume returns lock unavailable 503 not handoff code", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ho-s4")
		validVol := filepath.Join(t.TempDir(), "valid-exec")
		require.NoError(t, accountlock.InitVolume(validVol, "vol-test"))

		t.Setenv("NOFX_EXECUTION_VOLUME", t.TempDir())
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		w := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ho-s4/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ho-s4"}})
		assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, "ACCOUNT_LOCK_UNAVAILABLE", body["code"])

		t.Setenv("NOFX_EXECUTION_VOLUME", validVol)
		t.Setenv("NOFX_DEPLOYMENT_ID", "")
		w2 := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ho-s4/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ho-s4"}})
		assert.Equal(t, http.StatusServiceUnavailable, w2.Code, w2.Body.String())
		var body2 map[string]any
		require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &body2))
		assert.Equal(t, "ACCOUNT_LOCK_UNAVAILABLE", body2["code"])

		// Existing self deployment registration copied from another volume: must fail closed as lock unavailable.
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		require.NoError(t, os.WriteFile(filepath.Join(validVol, accountlock.DeploymentsDir, "peer-b.json"),
			[]byte(`{"deployment_id":"peer-b","volume_id":"foreign-vol","registered_at":"2027-01-01T00:00:00Z"}`), 0o600))
		w3 := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ho-s4/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ho-s4"}})
		assert.Equal(t, http.StatusServiceUnavailable, w3.Code, w3.Body.String())
		var body3 map[string]any
		require.NoError(t, json.Unmarshal(w3.Body.Bytes(), &body3))
		assert.Equal(t, "ACCOUNT_LOCK_UNAVAILABLE", body3["code"])
	})

	t.Run("S6 long owner deployment label keeps not-started note within 240 runes", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ho-s6long")
		accountKey := env.key("58000910")
		volDir := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(volDir, "vol-test", "owner-a"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		require.NoError(t, accountlock.RecordOwner(volDir, accountlock.Owner{
			AccountKey: accountKey, DeploymentID: strings.Repeat("a", 260), State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))

		w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-ho-s6long/start", "", gin.Params{{Key: "id", Value: "trader-ho-s6long"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		msg, _ := body["error"].(string)
		idx := strings.Index(msg, "未启动")
		require.GreaterOrEqual(t, idx, 0, "message must contain 未启动: %s", msg)
		assert.Less(t, len([]rune(msg[:idx])), 240, "未启动 must appear before rune 240: len(prefix)=%d", len([]rune(msg[:idx])))
	})

	t.Run("S6 final POST start refusal names owner deployment", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ho-s6")
		accountKey := env.key("58000910")
		volDir := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(volDir, "vol-test", "owner-a"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		require.NoError(t, accountlock.RecordOwner(volDir, accountlock.Owner{
			AccountKey: accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))

		w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-ho-s6/start", "", gin.Params{{Key: "id", Value: "trader-ho-s6"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", body["code"])
		msg, _ := body["error"].(string)
		assert.Contains(t, msg, "owner-a", "POST /start handoff refusal must name owner deployment: %s", msg)
		assert.Contains(t, msg, "未启动")
		row, err := env.s.store.Trader().GetByID("trader-ho-s6")
		require.NoError(t, err)
		assert.False(t, row.IsRunning)
	})

	t.Run("S5 assigned to self or handed off to self allows purpose=start", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-ho-s5")
		accountKey := env.key("58000910")
		volDir := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(volDir, "vol-test", "owner-a", "peer-b"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		require.NoError(t, accountlock.RecordOwner(volDir, accountlock.Owner{
			AccountKey: accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		require.NoError(t, accountlock.Handoff(volDir, accountKey, "owner-a", "peer-b", "ho-s5", "test"))

		w := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
			"/api/traders/trader-ho-s5/start-context?purpose=start", "", gin.Params{{Key: "id", Value: "trader-ho-s5"}})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		cid, _ := body["context_id"].(string)
		assert.NotEmpty(t, cid)
	})
}
