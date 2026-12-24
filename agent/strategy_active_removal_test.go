package agent

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"nofx/mcp"
	"nofx/store"
)

func assertManageStrategyHasNoActivate(t *testing.T, label string, tool *mcp.Tool) {
	t.Helper()
	if tool == nil {
		t.Fatalf("%s: expected manage_strategy tool", label)
	}
	if strings.Contains(strings.ToLower(tool.Function.Description), "activate") {
		t.Fatalf("%s: manage_strategy description must not mention activate: %s", label, tool.Function.Description)
	}
	props, _ := tool.Function.Parameters["properties"].(map[string]any)
	actionProp, _ := props["action"].(map[string]any)
	rawEnum, err := json.Marshal(actionProp["enum"])
	if err != nil {
		t.Fatalf("%s: marshal action enum: %v", label, err)
	}
	var actions []string
	if err := json.Unmarshal(rawEnum, &actions); err != nil {
		t.Fatalf("%s: unmarshal action enum: %v", label, err)
	}
	for _, act := range actions {
		if act == "activate" {
			t.Fatalf("%s: manage_strategy action enum must not expose activate: %v", label, actions)
		}
	}
}

func TestManageStrategySchemaOmitsActivate(t *testing.T) {
	assertManageStrategyHasNoActivate(t, "full buildAgentTools", findToolForTest(buildAgentTools(), "manage_strategy"))
	assertManageStrategyHasNoActivate(t, "compact plannerToolsForText", findToolForTest(plannerToolsForText("列出我的策略"), "manage_strategy"))
	assertManageStrategyHasNoActivate(t, "mutation plannerToolsForText", findToolForTest(plannerToolsForText("创建一个策略"), "manage_strategy"))
}

func TestManageStrategyRejectsActivateAction(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "agent-activate.db"))
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg, _ := json.Marshal(store.GetDefaultStrategyConfig("zh"))
	if err := st.Strategy().Create(&store.Strategy{
		ID:     "strat-1",
		UserID: "default",
		Name:   "Alpha",
		Config: string(cfg),
	}); err != nil {
		t.Fatalf("create strategy: %v", err)
	}

	a := New(nil, st, DefaultConfig(), slog.Default())
	resp := a.toolManageStrategy("default", `{"action":"activate","strategy_id":"strat-1"}`)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(resp), &parsed); err != nil {
		t.Fatalf("unmarshal response %q: %v", resp, err)
	}
	if _, hasErr := parsed["error"]; !hasErr {
		t.Fatalf("expected manage_strategy activate action to return error, got: %s", resp)
	}
}

func TestStrategyToolOutputOmitsIsActiveAndDeletesLegacyActive(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "agent-strategy-clean.db"))
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg, _ := json.Marshal(store.GetDefaultStrategyConfig("zh"))
	if err := st.Strategy().Create(&store.Strategy{
		ID:     "strat-legacy",
		UserID: "default",
		Name:   "Legacy Active",
		Config: string(cfg),
	}); err != nil {
		t.Fatalf("create strategy: %v", err)
	}
	if err := st.GormDB().Exec("UPDATE strategies SET is_active = 1 WHERE id = ?", "strat-legacy").Error; err != nil {
		t.Fatalf("set legacy is_active: %v", err)
	}

	a := New(nil, st, DefaultConfig(), slog.Default())

	listResp := a.toolGetStrategies("default")
	if strings.Contains(listResp, `"is_active"`) {
		t.Fatalf("get_strategies must not expose is_active, got: %s", listResp)
	}
	if !strings.Contains(listResp, `"is_default"`) {
		t.Fatalf("get_strategies must keep is_default, got: %s", listResp)
	}

	fastPath := formatReadFastPathResponse("en", "get_strategies", listResp)
	if strings.Contains(fastPath, "(active") {
		t.Fatalf("formatReadFastPathResponse must not display active tag, got: %s", fastPath)
	}

	delResp := a.toolManageStrategy("default", `{"action":"delete","strategy_id":"strat-legacy"}`)
	var delParsed map[string]any
	if err := json.Unmarshal([]byte(delResp), &delParsed); err != nil {
		t.Fatalf("unmarshal delete resp %q: %v", delResp, err)
	}
	if delParsed["status"] != "ok" {
		t.Fatalf("expected delete of legacy active strategy to succeed, got: %s", delResp)
	}

	remaining, err := st.Strategy().List("default")
	if err != nil {
		t.Fatalf("list remaining strategies: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("deleting legacy active strategy must not create any fallback strategy, got %d", len(remaining))
	}
}

func TestStrategySkillAndDAGAndPromptsHaveNoActivate(t *testing.T) {
	mgmt, ok := getSkillDefinition("strategy_management")
	if !ok {
		t.Fatal("expected strategy_management skill definition")
	}
	if _, exists := mgmt.Actions["activate"]; exists {
		t.Fatal("strategy_management.json must not define activate action")
	}
	if _, exists := mgmt.ToolMapping["activate"]; exists {
		t.Fatal("strategy_management.json must not map activate tool")
	}
	if strings.Contains(mgmt.Description, "激活") {
		t.Fatalf("strategy_management description must not mention 激活: %s", mgmt.Description)
	}

	diag, ok := getSkillDefinition("strategy_diagnosis")
	if !ok {
		t.Fatal("expected strategy_diagnosis skill definition")
	}
	if strings.Contains(diag.Description, "激活") {
		t.Fatalf("strategy_diagnosis description must not mention 激活: %s", diag.Description)
	}

	if _, exists := getSkillDAG("strategy_management", "activate"); exists {
		t.Fatal("skillDAGRegistry must not register strategy_management:activate")
	}

	if task, ok := classifyWorkflowTask("激活我的策略"); ok && task.Action == "activate" {
		t.Fatalf("classifyWorkflowTask must not classify strategy activate action: %+v", task)
	}

	a := New(nil, nil, DefaultConfig(), slog.Default())
	zhPrompt := a.buildSystemPrompt("zh")
	if strings.Contains(zhPrompt, "激活策略") || strings.Contains(zhPrompt, "删除、激活") {
		t.Fatalf("zh system prompt must not advertise strategy activation")
	}
	enPrompt := a.buildSystemPrompt("en")
	if strings.Contains(strings.ToLower(enPrompt), "activate strategy") || strings.Contains(strings.ToLower(enPrompt), "delete, activate") {
		t.Fatalf("en system prompt must not advertise strategy activation")
	}
}
