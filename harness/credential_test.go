package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type fakeCredentialProvider struct {
	calls int
	cred  Credential
}

func (p *fakeCredentialProvider) IssueCredential(context.Context, TaskRole, CredentialRequest) (Credential, error) {
	p.calls++
	return p.cred, nil
}

func testCredential() Credential {
	return Credential{
		Provider:  mcp.ProviderDeepSeek,
		Model:     "deepseek-chat",
		BaseURL:   "https://model.invalid/v1",
		APIKey:    "sk-secret-123",
		Protocol:  mcp.APIProtocolOpenAIChatCompletions,
		ExpiresAt: time.Now().Add(time.Hour),
	}
}

func assertNoCredentialOnDisk(t *testing.T, path, secret string) {
	t.Helper()
	matches, err := filepath.Glob(path + "*")
	require.NoError(t, err)
	for _, file := range matches {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.NotContains(t, string(data), secret, "credential leaked into %s", file)
	}
}

func TestCredentialsMemoryOnlyRefetchedAfterRestartAndNeverLeak(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	provider := &fakeCredentialProvider{cred: testCredential()}
	svc, err := NewService(ServiceConfig{Store: st, Credentials: provider})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	cred, err := svc.Credential(ctx, "task-1", 1)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret-123", cred.APIKey)
	assert.Equal(t, 1, provider.calls)

	again, err := svc.Credential(ctx, "task-1", 1)
	require.NoError(t, err)
	assert.Equal(t, cred.APIKey, again.APIKey)
	assert.Equal(t, 1, provider.calls, "a cached credential must not re-fetch")

	for _, rendered := range []string{
		fmt.Sprintf("%v", cred), fmt.Sprintf("%+v", cred), fmt.Sprintf("%#v", cred),
	} {
		assert.NotContains(t, rendered, "sk-secret-123", "formatting a credential must redact the key")
	}
	assertNoCredentialOnDisk(t, path, "sk-secret-123")

	// Restart: the in-memory cache is gone and the backend is asked again.
	require.NoError(t, st.Close())
	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	svc2, err := NewService(ServiceConfig{Store: st2, Credentials: provider})
	require.NoError(t, err)
	_, err = svc2.Credential(ctx, "task-1", 1)
	require.NoError(t, err)
	assert.Equal(t, 2, provider.calls, "restart must re-fetch from the backend")
	assertNoCredentialOnDisk(t, path, "sk-secret-123")
}

func TestCredentialValidationRejectsNonModelSecretsAndExecutableURLs(t *testing.T) {
	base := testCredential()
	for _, url := range []string{"file:///etc/passwd", "exec:///bin/sh", "javascript:alert(1)", "data:text/plain,hello"} {
		bad := base
		bad.BaseURL = url
		assert.Error(t, ValidateCredential(bad), "endpoint %q must be rejected", url)
	}
	for _, unknown := range []string{"exchange_key", "db_password", "user_token"} {
		payload := fmt.Sprintf(`{"provider":"deepseek","model":"m","base_url":"https://model.invalid/v1","api_key":"k","protocol":"openai_chat_completions",%q:"x"}`, unknown)
		var c Credential
		err := json.Unmarshal([]byte(payload), &c)
		assert.Error(t, err, "field %q must not be accepted as a model credential", unknown)
	}
	expired := base
	expired.ExpiresAt = time.Now().Add(-time.Hour)
	assert.Error(t, ValidateCredential(expired))
	assert.NoError(t, ValidateCredential(base))
	assert.False(t, strings.Contains(fmt.Sprintf("%v", base), base.APIKey))
}

func TestToolResultCredentialIsRejectedAndNeverPersisted(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	defer st.Close()
	const secret = "sk-abcdefghijklmnopqrstuvwx"
	backend := &fakeBackend{result: ToolResult{
		CallID: "call-1", OK: true,
		Payload: json.RawMessage(`{"api_key":"` + secret + `"}`),
	}}
	svc, err := NewService(ServiceConfig{Store: st, Backend: backend})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	_, _, err = svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{}`),
	})
	var detected *CredentialDetectedError
	require.ErrorAs(t, err, &detected)
	assert.Contains(t, detected.Kinds, CredentialKindAPIKey)
	assertNoCredentialOnDisk(t, path, secret)

	call, err := st.GetToolCall(ctx, "task-1", 1, "call-1")
	require.NoError(t, err)
	assert.Nil(t, call.Result)
	assert.NotContains(t, call.Error, secret)
	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.Status)
}

func TestStepResultCredentialIsRejectedAndNeverPersisted(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	defer st.Close()
	caller := &countingCaller{resp: &mcp.LLMResponse{
		Content: "api_key=abcd efgh", FinishReason: "stop",
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	var detected *CredentialDetectedError
	require.ErrorAs(t, err, &detected)
	assertNoCredentialOnDisk(t, path, "abcd efgh")

	step, err := st.GetStep(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Nil(t, step.Result)
	assert.Equal(t, StepFailed, step.State)
	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskFailed, task.Status)
}

func TestEventPayloadCredentialIsRedactedBeforePersisting(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	defer st.Close()
	svc, err := NewService(ServiceConfig{Store: st})
	require.NoError(t, err)
	ctx := context.Background()

	_, err = svc.AppendEvent(ctx, Event{
		TaskID: "task-1", Attempt: 1, Type: "progress",
		Payload: json.RawMessage(`{"api_key":"abcd efgh"}`),
	})
	require.NoError(t, err)
	assertNoCredentialOnDisk(t, path, "abcd efgh")

	events, err := svc.PendingEvents(ctx, "task-1", 1, 0)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Contains(t, string(events[0].Payload), "credential_detected")
	assert.NotContains(t, string(events[0].Payload), "abcd efgh")
}
