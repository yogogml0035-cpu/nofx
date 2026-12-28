package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	recentConversationRounds   = 6
	recentConversationMessages = recentConversationRounds * 2
	chatHistoryMaxTurns        = recentConversationMessages * 2
)

type DecisionMemory struct {
	Action     string `json:"action,omitempty"`
	Reason     string `json:"reason,omitempty"`
	StillValid bool   `json:"still_valid,omitempty"`
	Timestamp  string `json:"timestamp,omitempty"`
}

type TaskState struct {
	CurrentGoal string `json:"current_goal,omitempty"`
	ActiveFlow  string `json:"active_flow,omitempty"`
	// OpenLoops stores only high-level unresolved issues that still matter across turns.
	// Step-level pending work belongs in ExecutionState, not here.
	OpenLoops      []string        `json:"open_loops,omitempty"`
	ImportantFacts []string        `json:"important_facts,omitempty"`
	LastDecision   *DecisionMemory `json:"last_decision,omitempty"`
	UpdatedAt      string          `json:"updated_at,omitempty"`
}

func TaskStateConfigKey(userID int64) string {
	return fmt.Sprintf("agent_task_state_%d", userID)
}

func (a *Agent) getTaskState(userID int64) TaskState {
	if a.store == nil {
		return TaskState{}
	}
	raw, err := a.store.GetSystemConfig(TaskStateConfigKey(userID))
	if err != nil {
		a.logger.Warn("failed to load task state", "error", err, "user_id", userID)
		return TaskState{}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return TaskState{}
	}

	var state TaskState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		a.logger.Warn("failed to parse task state", "error", err, "user_id", userID)
		return TaskState{}
	}
	return normalizeTaskState(state)
}

func (a *Agent) saveTaskState(userID int64, state TaskState) error {
	if a.store == nil {
		return fmt.Errorf("store unavailable")
	}
	state = normalizeTaskState(state)
	if isZeroTaskState(state) {
		return a.store.SetSystemConfig(TaskStateConfigKey(userID), "")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return a.store.SetSystemConfig(TaskStateConfigKey(userID), string(data))
}

func (a *Agent) clearTaskState(userID int64) {
	if a.store == nil {
		return
	}
	if err := a.store.SetSystemConfig(TaskStateConfigKey(userID), ""); err != nil {
		a.logger.Warn("failed to clear task state", "error", err, "user_id", userID)
	}
}

func normalizeTaskState(state TaskState) TaskState {
	state.CurrentGoal = strings.TrimSpace(state.CurrentGoal)
	state.ActiveFlow = strings.TrimSpace(state.ActiveFlow)
	state.OpenLoops = filterTaskStateOpenLoops(cleanStringList(state.OpenLoops))
	state.ImportantFacts = cleanStringList(state.ImportantFacts)
	if state.LastDecision != nil {
		state.LastDecision.Action = strings.TrimSpace(state.LastDecision.Action)
		state.LastDecision.Reason = strings.TrimSpace(state.LastDecision.Reason)
		state.LastDecision.Timestamp = strings.TrimSpace(state.LastDecision.Timestamp)
		if state.LastDecision.Timestamp == "" && (state.LastDecision.Action != "" || state.LastDecision.Reason != "") {
			state.LastDecision.Timestamp = time.Now().UTC().Format(time.RFC3339)
		}
		if state.LastDecision.Action == "" && state.LastDecision.Reason == "" {
			state.LastDecision = nil
		}
	}
	if state.UpdatedAt == "" && !isZeroTaskState(state) {
		state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return state
}

func isZeroTaskState(state TaskState) bool {
	return state.CurrentGoal == "" &&
		state.ActiveFlow == "" &&
		len(state.OpenLoops) == 0 &&
		len(state.ImportantFacts) == 0 &&
		state.LastDecision == nil
}

func cleanStringList(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func filterTaskStateOpenLoops(values []string) []string {
	if len(values) == 0 {
		return nil
	}

	rejectedPrefixes := []string{
		"wait for ",
		"waiting for ",
		"ask for ",
		"call ",
		"run ",
		"execute ",
		"invoke ",
		"use tool",
		"step ",
	}
	rejectedContains := []string{
		"current step",
		"tool call",
		"api key",
		"api secret",
		"secret key",
		"passphrase",
		"model id",
		"exchange id",
	}

	filtered := make([]string, 0, len(values))
	for _, value := range values {
		lower := strings.ToLower(strings.TrimSpace(value))
		if lower == "" {
			continue
		}
		if matchesAnyPrefix(lower, rejectedPrefixes) || matchesAnyContains(lower, rejectedContains) {
			continue
		}
		filtered = append(filtered, value)
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

func matchesAnyPrefix(value string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func matchesAnyContains(value string, patterns []string) bool {
	for _, pattern := range patterns {
		if strings.Contains(value, pattern) {
			return true
		}
	}
	return false
}

func buildTaskStateContext(state TaskState) string {
	state = normalizeTaskState(state)
	if isZeroTaskState(state) {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("[Structured Task State - durable, non-derivable context]\n")
	if state.CurrentGoal != "" {
		sb.WriteString("- Current goal: ")
		sb.WriteString(state.CurrentGoal)
		sb.WriteString("\n")
	}
	if state.ActiveFlow != "" {
		sb.WriteString("- Active flow: ")
		sb.WriteString(state.ActiveFlow)
		sb.WriteString("\n")
	}
	for _, loop := range state.OpenLoops {
		sb.WriteString("- High-level open loop: ")
		sb.WriteString(loop)
		sb.WriteString("\n")
	}
	for _, fact := range state.ImportantFacts {
		sb.WriteString("- Important fact: ")
		sb.WriteString(fact)
		sb.WriteString("\n")
	}
	if state.LastDecision != nil {
		sb.WriteString("- Last decision: ")
		sb.WriteString(state.LastDecision.Action)
		if state.LastDecision.Reason != "" {
			sb.WriteString(" | reason: ")
			sb.WriteString(state.LastDecision.Reason)
		}
		if state.LastDecision.StillValid {
			sb.WriteString(" | still valid")
		}
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}
