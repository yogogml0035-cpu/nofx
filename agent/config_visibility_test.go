package agent

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"nofx/store"
)

func TestToolManageModelConfigCreateRequiresCredential(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "visibility.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	resp := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek"}`)
	if !strings.Contains(resp, `"error":"api_key is required for create"`) {
		t.Fatalf("expected missing api_key error, got: %s", resp)
	}
}

func TestToolManageModelConfigCreateDefaultsToEnabledLikeManualPage(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "model-create-enabled.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	resp := a.toolManageModelConfig("default", `{"action":"create","provider":"qwen","name":"qwen","api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max"}`)
	if strings.Contains(resp, `"error"`) {
		t.Fatalf("expected create to succeed, got: %s", resp)
	}

	model, err := st.AIModel().Get("default", "default_qwen")
	if err != nil {
		t.Fatalf("load created model: %v", err)
	}
	if !model.Enabled {
		t.Fatalf("expected agent-created model to default to enabled so it matches manual creation")
	}
}

func TestToolManageModelConfigCreateReusesExistingProviderRecord(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "model-create-upsert.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	if err := st.AIModel().UpdateWithName("default", "default_qwen", "qwen1", false, "sk-old-qwen-123456", "", "qwen3-max", ""); err != nil {
		t.Fatalf("seed existing qwen model: %v", err)
	}

	resp := a.toolManageModelConfig("default", `{"action":"create","provider":"qwen","name":"Qwen","api_key":"sk-new-qwen-123456","custom_model_name":"qwen3-max"}`)
	if strings.Contains(resp, `"error"`) {
		t.Fatalf("expected create to reuse existing qwen config instead of failing, got: %s", resp)
	}

	models, err := st.AIModel().List("default")
	if err != nil {
		t.Fatalf("list models: %v", err)
	}
	qwenCount := 0
	for _, model := range models {
		if model != nil && model.Provider == "qwen" {
			qwenCount++
			if model.ID != "default_qwen" {
				t.Fatalf("expected existing qwen record to be reused, got model id %q", model.ID)
			}
			if model.Name != "Qwen" {
				t.Fatalf("expected reused qwen record to be renamed, got %q", model.Name)
			}
			if !model.Enabled {
				t.Fatalf("expected reused qwen record to be enabled after agent create")
			}
		}
	}
	if qwenCount != 1 {
		t.Fatalf("expected exactly one qwen record after reuse, got %d", qwenCount)
	}
}

func TestToolManageExchangeConfigCreateDefaultsToEnabledLikeManualPage(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "exchange-create-enabled.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	resp := a.toolManageExchangeConfig("default", `{"action":"create","exchange_type":"binance","account_name":"Binance Main","api_key":"api-test-123456","secret_key":"secret-test-123456"}`)
	if strings.Contains(resp, `"error"`) {
		t.Fatalf("expected create to succeed, got: %s", resp)
	}

	exchanges, err := st.Exchange().List("default")
	if err != nil {
		t.Fatalf("list exchanges: %v", err)
	}
	if len(exchanges) != 1 || exchanges[0] == nil {
		t.Fatalf("expected one created exchange, got %#v", exchanges)
	}
	if !exchanges[0].Enabled {
		t.Fatalf("expected agent-created exchange to default to enabled so it matches manual creation")
	}
}

func TestToolManageExchangeConfigCreateRejectsIncompleteDraft(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "exchange-create-incomplete.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	resp := a.toolManageExchangeConfig("default", `{"action":"create","exchange_type":"okx","account_name":"OKX Main","api_key":"api-test-123456","secret_key":"secret-test-123456"}`)
	if !strings.Contains(resp, `"error"`) || !strings.Contains(resp, "passphrase") {
		t.Fatalf("expected incomplete create to be rejected with missing passphrase, got: %s", resp)
	}

	exchanges, err := st.Exchange().List("default")
	if err != nil {
		t.Fatalf("list exchanges: %v", err)
	}
	if len(exchanges) != 0 {
		t.Fatalf("expected incomplete exchange not to be persisted, got %#v", exchanges)
	}
}

func TestToolGetModelConfigsHidesIncompleteRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "visibility-list.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	if err := st.AIModel().UpdateWithName("default", "default_openai", "OpenAI", false, "", "", "", ""); err != nil {
		t.Fatalf("seed incomplete model: %v", err)
	}
	if err := st.AIModel().UpdateWithName("default", "default_deepseek", "DeepSeek", false, "sk-test-12345", "", "deepseek-chat", ""); err != nil {
		t.Fatalf("seed configured model: %v", err)
	}

	resp := a.toolGetModelConfigs("default")
	if strings.Contains(resp, `"id":"default_openai"`) {
		t.Fatalf("incomplete model should be hidden from tool query: %s", resp)
	}
	if !strings.Contains(resp, `"id":"default_deepseek"`) {
		t.Fatalf("configured model should remain visible: %s", resp)
	}
}

func TestToolManageStrategyUpdateRejectsOutOfRangeLeverageBeforeSave(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "strategy-risk-guard.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	cfg := store.GetDefaultStrategyConfig("zh")
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	strategy := &store.Strategy{
		ID:          "strategy-risk-guard",
		UserID:      "default",
		Name:        "稳重策略",
		Description: "test",
		Config:      string(rawCfg),
	}
	if err := st.Strategy().Create(strategy); err != nil {
		t.Fatalf("create strategy: %v", err)
	}

	resp := a.toolManageStrategy("default", `{"action":"update","strategy_id":"strategy-risk-guard","config":{"risk_control":{"btc_eth_max_leverage":100,"altcoin_max_leverage":100}}}`)
	if !strings.Contains(resp, `不会按你给的原值直接保存`) {
		t.Fatalf("expected out-of-range leverage update to be rejected before save, got: %s", resp)
	}

	updated, err := st.Strategy().Get("default", strategy.ID)
	if err != nil {
		t.Fatalf("reload strategy: %v", err)
	}
	parsed, err := updated.ParseConfig()
	if err != nil {
		t.Fatalf("parse updated strategy config: %v", err)
	}
	if parsed.RiskControl.BTCETHMaxLeverage != 5 || parsed.RiskControl.AltcoinMaxLeverage != 5 {
		t.Fatalf("expected stored leverage to remain unchanged at safe defaults, got btc_eth=%d alt=%d", parsed.RiskControl.BTCETHMaxLeverage, parsed.RiskControl.AltcoinMaxLeverage)
	}
}

// 助手整段更新策略时，模型给出的字段必须真实存在：MergeStrategyConfig 对不认识的键静默丢弃，
// 不拦就会回复「已更新」而实际什么都没改（min_position_size 是已删除的字段）
func TestToolManageStrategyRejectsUnknownConfigField(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "strategy-unknown-field.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	cfg := store.GetDefaultStrategyConfig("zh")
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	strategy := &store.Strategy{
		ID:          "strategy-unknown-field",
		UserID:      "default",
		Name:        "未知字段策略",
		Description: "test",
		Config:      string(rawCfg),
	}
	if err := st.Strategy().Create(strategy); err != nil {
		t.Fatalf("create strategy: %v", err)
	}

	resp := a.toolManageStrategy("default", `{"action":"update","strategy_id":"strategy-unknown-field","config":{"risk_control":{"position_percent":15,"min_position_size":20}}}`)
	if !strings.Contains(resp, `"error"`) || !strings.Contains(resp, "unsupported strategy config field: min_position_size") {
		t.Fatalf("expected the unknown field to be rejected, got: %s", resp)
	}

	updated, err := st.Strategy().Get("default", strategy.ID)
	if err != nil {
		t.Fatalf("reload strategy: %v", err)
	}
	parsed, err := updated.ParseConfig()
	if err != nil {
		t.Fatalf("parse updated strategy config: %v", err)
	}
	if parsed.RiskControl.PositionPercent != 10 {
		t.Fatalf("a rejected update must not be applied, position_percent = %v", parsed.RiskControl.PositionPercent)
	}
}

// 助手更新一个真实存在的字段：被接受、落库、重读一致
func TestToolManageStrategyUpdatesPositionPercent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "strategy-update-percent.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	cfg := store.GetDefaultStrategyConfig("zh")
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	strategy := &store.Strategy{
		ID:          "strategy-update-percent",
		UserID:      "default",
		Name:        "百分比更新策略",
		Description: "test",
		Config:      string(rawCfg),
	}
	if err := st.Strategy().Create(strategy); err != nil {
		t.Fatalf("create strategy: %v", err)
	}

	resp := a.toolManageStrategy("default", `{"action":"update","strategy_id":"strategy-update-percent","config":{"risk_control":{"position_percent":15}}}`)
	if strings.Contains(resp, `"error"`) || !strings.Contains(resp, `"position_percent":15`) {
		t.Fatalf("expected position_percent update to be accepted and echoed, got: %s", resp)
	}

	updated, err := st.Strategy().Get("default", strategy.ID)
	if err != nil {
		t.Fatalf("reload strategy: %v", err)
	}
	parsed, err := updated.ParseConfig()
	if err != nil {
		t.Fatalf("parse updated strategy config: %v", err)
	}
	if parsed.RiskControl.PositionPercent != 15 {
		t.Fatalf("expected stored position_percent 15, got %v", parsed.RiskControl.PositionPercent)
	}
}

// 库里存量的 config 可能带着已删除的字段；助手看到的配置必须与 API 同口径（经结构体序列化），
// 不认识的键不进入模型证据
func TestToolGetStrategiesDropsUnknownConfigKeys(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "strategy-stale-key.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.RiskControl.PositionPercent = 12
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	// 模拟存量数据：已删除的字段还留在 risk_control 里
	var withStale map[string]any
	if err := json.Unmarshal(rawCfg, &withStale); err != nil {
		t.Fatalf("unmarshal strategy config: %v", err)
	}
	risk := withStale["ai_config"].(map[string]any)["risk_control"].(map[string]any)
	risk["min_position_size"] = 12
	rawWithStale, err := json.Marshal(withStale)
	if err != nil {
		t.Fatalf("marshal stale strategy config: %v", err)
	}
	strategy := &store.Strategy{
		ID:          "strategy-stale-key",
		UserID:      "default",
		Name:        "存量键策略",
		Description: "test",
		Config:      string(rawWithStale),
	}
	if err := st.Strategy().Create(strategy); err != nil {
		t.Fatalf("create strategy: %v", err)
	}

	resp := a.toolGetStrategies("default")
	if strings.Contains(resp, "min_position_size") {
		t.Fatalf("stale config keys must not reach the model, got: %s", resp)
	}
	if !strings.Contains(resp, `"position_percent":12`) {
		t.Fatalf("known config keys must still be returned, got: %s", resp)
	}
}

func TestExchangeSkillOptionSummaryMatchesManualPage(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "exchange-options.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	summary := a.exchangeSkillOptionSummary("zh")
	for _, expected := range []string{"Binance", "Bybit", "OKX", "Bitget", "Gate", "KuCoin", "Aster", "Lighter", "Indodax"} {
		if !strings.Contains(summary, expected) {
			t.Fatalf("expected option %q in summary, got: %s", expected, summary)
		}
	}
	for _, hidden := range []string{"Alpaca", "Forex", "Metals"} {
		if strings.Contains(summary, hidden) {
			t.Fatalf("did not expect hidden manual-page option %q in summary: %s", hidden, summary)
		}
	}
}

func TestLoadExchangeOptionsHidesInvisibleExchangeRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "exchange-options-visible.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	if err := store.DB().Create(&store.Exchange{
		ID:           "hidden-exchange",
		UserID:       "default",
		ExchangeType: "okx",
		AccountName:  "123413",
		Name:         "OKX Futures",
		Type:         "cex",
		Enabled:      false,
	}).Error; err != nil {
		t.Fatalf("seed legacy hidden exchange: %v", err)
	}
	if _, err := st.Exchange().Create("default", "okx", "我的主力OKX账户", true, "api-test", "secret-test", "pass-test", false, "", "", "", "", "", "", 0); err != nil {
		t.Fatalf("create visible exchange: %v", err)
	}

	options := a.loadExchangeOptions("default")
	if len(options) != 1 {
		t.Fatalf("expected only the visible exchange option, got %+v", options)
	}
	if options[0].Name != "我的主力OKX账户" {
		t.Fatalf("expected visible exchange name, got %+v", options)
	}
}

func TestDescribeExchangeIncludesTypeSpecificVisibleFields(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "exchange-detail.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	gateID, err := st.Exchange().Create("default", "gate", "Gate Pro", true, "gate-api-key", "gate-secret", "", false, "", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("seed gate exchange: %v", err)
	}
	detail, ok := a.describeExchange("default", "zh", &EntityReference{ID: gateID})
	if !ok {
		t.Fatal("expected describeExchange to resolve gate config")
	}
	for _, expected := range []string{"交易所配置“Gate Pro”详情", "交易所：gate", "账户名：Gate Pro", "API Key：true", "Secret：true"} {
		if !strings.Contains(detail, expected) {
			t.Fatalf("expected gate detail to contain %q, got: %s", expected, detail)
		}
	}

	lighterID, err := st.Exchange().Create("default", "lighter", "Lighter Main", false, "", "", "", false, "", "", "", "wallet-1", "", "lighter-secret", 7)
	if err != nil {
		t.Fatalf("seed lighter exchange: %v", err)
	}
	detail, ok = a.describeExchange("default", "zh", &EntityReference{ID: lighterID})
	if !ok {
		t.Fatal("expected describeExchange to resolve lighter config")
	}
	for _, expected := range []string{"交易所：lighter", "Lighter 钱包地址：wallet-1", "Lighter API Key 私钥：true", "Lighter API Key Index：7"} {
		if !strings.Contains(detail, expected) {
			t.Fatalf("expected lighter detail to contain %q, got: %s", expected, detail)
		}
	}
}

func TestSkillVisibleFieldSummaryForExchangeUsesReadableNames(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "exchange-field-summary.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	summary := a.skillVisibleFieldSummary("default", "zh", "exchange_management", "update")
	for _, expected := range []string{"交易所类型", "账户名", "API Key", "Secret", "Passphrase", "Aster User", "Lighter API Key 私钥", "Lighter API Key Index"} {
		if !strings.Contains(summary, expected) {
			t.Fatalf("expected field label %q in summary, got: %s", expected, summary)
		}
	}
	if strings.Contains(summary, "lighter_api_key_private_key") {
		t.Fatalf("field summary should use readable labels instead of raw keys: %s", summary)
	}
}

func TestSkillVisibleFieldSummaryForStrategyCoversManualPageFields(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "strategy-field-summary.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	summary := a.skillVisibleFieldSummary("default", "zh", "strategy_management", "update_config")
	for _, expected := range []string{"交易对", "杠杆", "主周期", "多周期时间框架", "角色定义", "自定义 Prompt", "开仓金额百分比"} {
		if !strings.Contains(summary, expected) {
			t.Fatalf("expected field label %q in summary, got: %s", expected, summary)
		}
	}
}

func TestStrategyVisibleFieldSummaryUsesTargetStrategyType(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "strategy-type-field-summary.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.StrategyType = "grid_trading"
	cfg.GridConfig = &store.GridStrategyConfig{
		Symbol:          "ETHUSDT",
		GridCount:       12,
		TotalInvestment: 1000,
		Leverage:        3,
		UseATRBounds:    true,
		ATRMultiplier:   2,
		Distribution:    "gaussian",
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	strategy := &store.Strategy{
		ID:          "strategy-grid-fields",
		UserID:      "default",
		Name:        "我的第一个网格策略",
		Description: "",
		Config:      string(raw),
	}
	if err := st.Strategy().Create(strategy); err != nil {
		t.Fatalf("create strategy: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	session := skillSession{
		Name:   "strategy_management",
		Action: "update_config",
		TargetRef: &EntityReference{
			ID:   strategy.ID,
			Name: strategy.Name,
		},
	}
	resources := a.buildActiveSessionResources("default", session)
	if got := resources["target_strategy_type"]; got != "grid_trading" {
		t.Fatalf("expected grid strategy type in resources, got: %#v", got)
	}
	fields, ok := resources["target_editable_fields"].([]string)
	if !ok {
		t.Fatalf("expected editable field list in resources, got: %#v", resources["target_editable_fields"])
	}
	joined := strings.Join(fields, ",")
	if !strings.Contains(joined, "symbol") {
		t.Fatalf("expected grid-only editable fields in resources, got: %s", joined)
	}
}

func TestSkillVisibleFieldSummaryForTraderMatchesManualPanelFields(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "trader-field-summary.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	summary := a.skillVisibleFieldSummary("default", "zh", "trader_management", "update")
	for _, expected := range []string{"交易所", "模型", "策略", "扫描间隔", "全仓模式"} {
		if !strings.Contains(summary, expected) {
			t.Fatalf("expected trader field label %q in summary, got: %s", expected, summary)
		}
	}
	for _, unexpected := range []string{"名称", "初始资金", "初始余额", "杠杆", "交易对", "Prompt", "竞技场显示", "show_in_competition"} {
		if strings.Contains(summary, unexpected) {
			t.Fatalf("trader field summary should stay within manual panel fields, got: %s", summary)
		}
	}
}

func TestManageTraderSchemaAndCatalogHideShowInCompetition(t *testing.T) {
	for _, field := range traderFieldCatalog {
		if field.Key == "show_in_competition" {
			t.Fatalf("traderFieldCatalog must not expose show_in_competition")
		}
	}
	if _, ok := traderConfigFieldsSchema()["show_in_competition"]; ok {
		t.Fatalf("traderConfigFieldsSchema must not expose show_in_competition")
	}
	for _, tool := range buildAgentTools() {
		if tool.Function.Name != "manage_trader" {
			continue
		}
		props, _ := tool.Function.Parameters["properties"].(map[string]any)
		if _, ok := props["show_in_competition"]; ok {
			t.Fatalf("manage_trader tool schema must not expose show_in_competition")
		}
		if strings.Contains(strings.ToLower(tool.Function.Description), "competition") {
			t.Fatalf("manage_trader description must not mention competition: %s", tool.Function.Description)
		}
	}
}

func TestToolUpdateTraderRejectsRenameOutsideManualPanel(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "trader-update-reject-rename.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	if err := st.AIModel().UpdateWithName("default", "default_deepseek", "DeepSeek", true, "sk-test-12345", "", "deepseek-chat", ""); err != nil {
		t.Fatalf("seed model: %v", err)
	}
	exchangeID, err := st.Exchange().Create("default", "binance", "Main", true, "api-test", "secret-test", "", false, "", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("seed exchange: %v", err)
	}
	cfg := store.GetDefaultStrategyConfig("zh")
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	if err := st.Strategy().Create(&store.Strategy{
		ID:            "strategy-trader-rename",
		UserID:        "default",
		Name:          "Rename Strategy",
		Description: "test",
		Config:      string(rawCfg),
	}); err != nil {
		t.Fatalf("seed strategy: %v", err)
	}
	if err := st.Trader().Create(&store.Trader{
		ID:                  "trader-rename",
		UserID:              "default",
		Name:                "原交易员",
		AIModelID:           "default_deepseek",
		ExchangeID:          exchangeID,
		StrategyID:          "strategy-trader-rename",
		InitialBalance:      1000,
		ScanIntervalMinutes: 5,
		IsCrossMargin:       true,
		ShowInCompetition:   true,
	}); err != nil {
		t.Fatalf("seed trader: %v", err)
	}

	resp := a.toolManageTrader("default", `{"action":"update","trader_id":"trader-rename","name":"新名字"}`)
	if !strings.Contains(resp, "trader rename is not supported here") {
		t.Fatalf("expected rename rejection, got: %s", resp)
	}
}

func TestToolCreateTraderResponseHidesLegacyTraderTuningFields(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "trader-create-response-shape.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	if err := st.AIModel().UpdateWithName("default", "default_deepseek", "DeepSeek", true, "sk-test-12345", "", "deepseek-chat", ""); err != nil {
		t.Fatalf("seed model: %v", err)
	}
	exchangeID, err := st.Exchange().Create("default", "binance", "Main", true, "api-test", "secret-test", "", false, "", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("seed exchange: %v", err)
	}
	cfg := store.GetDefaultStrategyConfig("zh")
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	if err := st.Strategy().Create(&store.Strategy{
		ID:            "strategy-trader-shape",
		UserID:        "default",
		Name:          "Shape Strategy",
		Description: "test",
		Config:      string(rawCfg),
	}); err != nil {
		t.Fatalf("seed strategy: %v", err)
	}

	originalFetcher := traderInitialBalanceFetcher
	traderInitialBalanceFetcher = func(exchangeCfg *store.Exchange, userID string) (float64, error) {
		return 88.5, nil
	}
	defer func() {
		traderInitialBalanceFetcher = originalFetcher
	}()

	resp := a.toolManageTrader("default", `{"action":"create","name":"形状测试","ai_model_id":"default_deepseek","exchange_id":"`+exchangeID+`","strategy_id":"strategy-trader-shape"}`)
	if strings.Contains(resp, `"error"`) {
		t.Fatalf("expected trader create to succeed, got: %s", resp)
	}
	for _, blocked := range []string{"btc_eth_leverage", "altcoin_leverage", "trading_symbols", "custom_prompt", "system_prompt_template", "show_in_competition"} {
		if strings.Contains(resp, blocked) {
			t.Fatalf("expected trader create response to hide legacy tuning field %q, got: %s", blocked, resp)
		}
	}
}

func TestToolCreateTraderAutoReadsInitialBalanceFromExchange(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "trader-auto-balance.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	if err := st.AIModel().UpdateWithName("default", "default_deepseek", "DeepSeek", true, "sk-test-12345", "", "deepseek-chat", ""); err != nil {
		t.Fatalf("seed model: %v", err)
	}
	exchangeID, err := st.Exchange().Create("default", "binance", "Main", true, "api-test", "secret-test", "", false, "", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("seed exchange: %v", err)
	}
	cfg := store.GetDefaultStrategyConfig("zh")
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	if err := st.Strategy().Create(&store.Strategy{
		ID:            "strategy-auto-balance",
		UserID:        "default",
		Name:          "Auto Balance Strategy",
		Description: "test",
		Config:      string(rawCfg),
	}); err != nil {
		t.Fatalf("seed strategy: %v", err)
	}

	originalFetcher := traderInitialBalanceFetcher
	traderInitialBalanceFetcher = func(exchangeCfg *store.Exchange, userID string) (float64, error) {
		if exchangeCfg == nil || exchangeCfg.ID != exchangeID {
			t.Fatalf("unexpected exchange config passed to balance fetcher: %#v", exchangeCfg)
		}
		if userID != "default" {
			t.Fatalf("unexpected user id %q", userID)
		}
		return 4321.25, nil
	}
	defer func() {
		traderInitialBalanceFetcher = originalFetcher
	}()

	resp := a.toolManageTrader("default", `{"action":"create","name":"奶茶","ai_model_id":"default_deepseek","exchange_id":"`+exchangeID+`","strategy_id":"strategy-auto-balance","initial_balance":999}`)
	if strings.Contains(resp, `"error"`) {
		t.Fatalf("expected trader create to succeed, got: %s", resp)
	}

	traders, err := st.Trader().List("default")
	if err != nil {
		t.Fatalf("list traders: %v", err)
	}
	if len(traders) != 1 {
		t.Fatalf("expected one trader, got %d", len(traders))
	}
	if traders[0].InitialBalance != 4321.25 {
		t.Fatalf("expected initial balance to be auto-read from exchange, got %.2f", traders[0].InitialBalance)
	}
}

func TestDescribeStrategyIncludesManualPageSections(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "strategy-detail.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	a := New(nil, st, DefaultConfig(), slog.Default())

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.StrategyType = "grid_trading"
	cfg.GridConfig = &store.GridStrategyConfig{
		Symbol:                "BTCUSDT",
		GridCount:             12,
		TotalInvestment:       1500,
		Leverage:              4,
		UpperPrice:            120000,
		LowerPrice:            90000,
		UseATRBounds:          false,
		ATRMultiplier:         2,
		Distribution:          "gaussian",
		MaxDrawdownPct:        15,
		StopLossPct:           5,
		DailyLossLimitPct:     10,
		UseMakerOnly:          true,
		EnableDirectionAdjust: true,
		DirectionBiasRatio:    0.7,
	}
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}

	strategy := &store.Strategy{
		ID:          "strategy-detail-1",
		UserID:      "default",
		Name:        "Grid Alpha",
		Description: "grid strategy for regression",
		Config:      string(rawCfg),
	}
	if err := st.Strategy().Create(strategy); err != nil {
		t.Fatalf("create strategy: %v", err)
	}

	detail, ok := a.describeStrategy("default", "zh", &EntityReference{ID: strategy.ID})
	if !ok {
		t.Fatal("expected describeStrategy to resolve seeded strategy")
	}
	for _, expected := range []string{
		"策略“Grid Alpha”概览",
		"网格参数：交易对 BTCUSDT；网格 12；总投资 1500.00；杠杆 4；分布 gaussian",
		"网格边界：上沿 120000.0000，下沿 90000.0000",
	} {
		if !strings.Contains(detail, expected) {
			t.Fatalf("expected strategy detail to contain %q, got: %s", expected, detail)
		}
	}
	for _, unexpected := range []string{
		"标的来源：",
	} {
		if strings.Contains(detail, unexpected) {
			t.Fatalf("expected grid strategy detail not to contain AI field %q, got: %s", unexpected, detail)
		}
	}
}
