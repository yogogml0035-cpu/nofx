package agent

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"nofx/store"
)

// legacyDirectAnswerDecision lets the legacy router answer straight from the
// model, so exactly one model call produces the user-facing reply.
const legacyDirectAnswerDecision = `{"topic_intent":"start_new","business_action":"direct_answer","reply_to_user":"answer from this turn's model","confidence":0.9}`

func newLegacyStackAgent(t *testing.T) (*Agent, int64) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "legacy-turn-client.db"))
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())
	// Stop() closes stopCh so the post-response maintenance goroutine exits
	// before it can call the model again and disturb the call counts.
	a.Stop()
	return a, 77
}

func TestLegacyStackUsesOnlyTheTurnClient(t *testing.T) {
	t.Setenv("NOFX_AGENT_V2", "0")

	cases := []struct {
		name string
		seed func(a *Agent, userID int64)
	}{
		{"active skill session", func(a *Agent, userID int64) {
			a.saveSkillSession(userID, skillSession{Name: "model_management", Action: "create", Phase: "collecting", Fields: map[string]string{}})
		}},
		{"active workflow session", func(a *Agent, userID int64) {
			a.saveWorkflowSession(userID, WorkflowSession{Tasks: []WorkflowTask{{
				ID: "task_1", Skill: "model_management", Action: "create", Request: "配置模型", Status: workflowTaskPending,
			}}})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, userID := newLegacyStackAgent(t)
			tc.seed(a, userID)
			turnClient := &scriptedAIClient{plainResponse: legacyDirectAnswerDecision}
			pinned := &scriptedAIClient{plainResponse: legacyDirectAnswerDecision}
			a.SetAIClient(pinned)

			answer, err := a.thinkAndAct(WithTurnAIClient(context.Background(), turnClient), "default", userID, "zh", "BTC 现在怎么样")

			if err != nil {
				t.Fatalf("legacy turn failed: %v", err)
			}
			if answer != "answer from this turn's model" {
				t.Fatalf("answer must come from the turn client, got %q", answer)
			}
			if turnClient.plainCalls != 1 {
				t.Fatalf("turn client calls = %d, want 1", turnClient.plainCalls)
			}
			if pinned.plainCalls != 0 || pinned.fullCalls != 0 {
				t.Fatalf("the pinned client must not be used when the turn carries its own client, got plain=%d full=%d", pinned.plainCalls, pinned.fullCalls)
			}
		})
	}
}

func TestLegacyStackWithoutTurnClientReturnsError(t *testing.T) {
	t.Setenv("NOFX_AGENT_V2", "0")
	a, userID := newLegacyStackAgent(t)

	answer, err := a.thinkAndAct(context.Background(), "default", userID, "zh", "你好")

	if !errors.Is(err, errNoTurnAIClient) {
		t.Fatalf("err = %v, want errNoTurnAIClient (answer %q)", err, answer)
	}
	for _, canned := range []string{"配置 AI 模型", "Configure an AI model"} {
		if strings.Contains(answer, canned) {
			t.Fatalf("a turn without a model returned the keyword fallback %q: %q", canned, answer)
		}
	}
}
