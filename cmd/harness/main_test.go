package main

import (
	"bytes"
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
)

func TestHarnessProcessHasNoBusinessOrTradingImports(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, parser.ImportsOnly)
	require.NoError(t, err)
	forbidden := []string{"nofx/store", "nofx/manager", "nofx/trader", "nofx/telegram", "nofx/api"}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		for _, bad := range forbidden {
			assert.NotEqual(t, bad, path, "the Harness process must not import %s", bad)
		}
	}
}

func TestHarnessConfigHasNoBusinessDBOrLockVolumeOrScheduler(t *testing.T) {
	keys := harness.ConfigEnvKeys()
	assert.Contains(t, keys, "HARNESS_DB_PATH")
	for _, key := range keys {
		assert.NotEqual(t, "DB_PATH", key)
		assert.NotContains(t, key, "EXECUTION_VOLUME")
		assert.NotContains(t, key, "BUSINESS_DB")
	}
	typ := reflect.TypeOf(harness.Config{})
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		assert.NotContains(t, name, "Business")
		assert.NotContains(t, name, "ExecutionVolume")
		assert.NotContains(t, name, "LockVolume")
	}
	source, err := os.ReadFile("main.go")
	require.NoError(t, err)
	assert.NotContains(t, string(source), "time.NewTicker")
	assert.NotContains(t, string(source), "time.Tick(")
}

func TestBuildServerAcceptsTask(t *testing.T) {
	st, err := harness.OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()
	srv, _, err := buildServer(harness.Config{
		ProtocolVersion: harness.ProtocolVersion, MaxStepAttempts: 2,
	}, st, nil, func(*http.Request) (harness.Identity, error) {
		return harness.Identity{Service: harness.ServiceBackend}, nil
	})
	require.NoError(t, err)

	accept := harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion, TaskID: "task-1", Attempt: 1,
		Digest: "digest-a", Role: harness.RoleTrader,
		Input:    json.RawMessage(`{"prompt":"analyze BTCUSDT"}`),
		Budget:   harness.RoleTraderBudget(),
		Deadline: time.Now().Add(time.Hour),
	}
	payload, err := json.Marshal(accept)
	require.NoError(t, err)
	body, err := json.Marshal(harness.Envelope{
		Version: harness.ProtocolVersion, Type: harness.MsgTaskAccept,
		TaskID: "task-1", Attempt: 1,
		From: harness.ServiceBackend, To: harness.ServiceHarness, Role: harness.RoleTrader,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/harness/v1/tasks/accept", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var env harness.Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, harness.MsgTaskAccepted, env.Type)
	var acceptance harness.Acceptance
	require.NoError(t, json.Unmarshal(env.Payload, &acceptance))
	assert.Equal(t, "task-1", acceptance.Task.ID)
}

// AC-07/R1: the Harness process owns the normal-trader role caps. A backend
// asking for a wider round budget must be rejected before the task is stored.
func TestBuildServerRejectsWidenedTraderBudget(t *testing.T) {
	st, err := harness.OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()
	srv, _, err := buildServer(harness.Config{
		ProtocolVersion: harness.ProtocolVersion, MaxStepAttempts: 2,
	}, st, nil, func(*http.Request) (harness.Identity, error) {
		return harness.Identity{Service: harness.ServiceBackend}, nil
	})
	require.NoError(t, err)

	accept := harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion, TaskID: "task-wide", Attempt: 1,
		Digest: "digest-wide", Role: harness.RoleTrader,
		Input:    json.RawMessage(`{"trader_id":"trader-1","cycle_key":"cycle-1","messages":[{"role":"user","content":"analyze"}]}`),
		Budget:   harness.Budget{MaxRounds: 5, MaxToolCalls: 8, MaxTotalTokens: 96000, WallTimeout: 180 * time.Second},
		Deadline: time.Now().Add(time.Hour),
	}
	payload, err := json.Marshal(accept)
	require.NoError(t, err)
	body, err := json.Marshal(harness.Envelope{
		Version: harness.ProtocolVersion, Type: harness.MsgTaskAccept,
		TaskID: accept.TaskID, Attempt: accept.Attempt,
		From: harness.ServiceBackend, To: harness.ServiceHarness, Role: harness.RoleTrader,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/harness/v1/tasks/accept", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "budget mismatch")
	_, err = st.GetTask(context.Background(), accept.TaskID)
	assert.ErrorIs(t, err, harness.ErrTaskNotFound)
}
