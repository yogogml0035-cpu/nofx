package main

// H1/H10 证据渲染：在真实冻结记录上，用候选代码重放「下一轮 prompt」。
//
// 方法（也写入 tokenizer-measurements-c2.json 的 method 字段）：
//   - system prompt 由候选 kernel.BuildSystemPrompt 重新渲染（策略配置来自冻结库 strategies 表，
//     本金从真实 system prompt 中解析），并与冻结记录里的 system prompt 逐行比对；
//   - user prompt 保留真实冻结请求的行情数据、历史统计与候选币列表原文（不重建、不伪造），
//     只把「Current Positions」持仓行替换为候选 kernel.RenderPositionInfo 的渲染结果，
//     并补上候选代码新增的静态「Market Data Availability」段；
//   - 空输入（模型调用超时未保存 prompt 的 1 份记录）按原样保留为 empty，不造数据。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"nofx/canonical"
	"nofx/kernel"
	"nofx/store"
)

const tokenizerExpectedSHA = "89085f12ef79460ac5f66d1119325ddfc694b4ab209d80bbd81d35f081dc9614"

var (
	reSampleName   = regexp.MustCompile(`^decision-(\d+)-cycle-(\d+)\.json$`)
	rePromptClock  = regexp.MustCompile(`Time:\s*([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}) UTC`)
	rePositionLine = regexp.MustCompile(`^(\d+)\.\s+(\S+)\s+(LONG|SHORT)\s+\|\s+Entry\s+([-0-9.]+)\s+Current\s+([-0-9.]+)\s+\|\s+Qty\s+([-0-9.]+)`)
	rePrincipal    = regexp.MustCompile(`本金\s*([0-9.]+)`)
)

type promptSample struct {
	DecisionID             int64  `json:"decision_id"`
	Cycle                  int    `json:"cycle_number"`
	SnapshotUTC            string `json:"snapshot_utc,omitempty"`
	Positions              int    `json:"positions"`
	EmptyInput             bool   `json:"empty_input"`
	SystemPromptPath       string `json:"system_prompt_path,omitempty"`
	UserPromptPath         string `json:"user_prompt_path,omitempty"`
	StoredSystemPromptPath string `json:"stored_system_prompt_path,omitempty"`
	OldPromptPath          string `json:"stored_user_prompt_path,omitempty"`
	ResponsePath           string `json:"response_path,omitempty"`
	SystemMatches          bool   `json:"system_prompt_matches_stored_exact"`
	SystemContentMatches   bool   `json:"system_prompt_content_matches_ignoring_order"`
	SystemDiff             string `json:"system_prompt_diff,omitempty"`
	UserChars              int    `json:"user_prompt_characters"`
	OldUserChars           int    `json:"stored_user_prompt_characters"`
	Note                   string `json:"note,omitempty"`
}

// storedPrompt 是从冻结 decision_records 读出的原文。
type storedPrompt struct {
	SystemPrompt string
	InputPrompt  string
	RawResponse  string
}

// renderCandidatePrompts 读取调查样本与冻结记录，输出候选新 prompt 文件与元数据。
func renderCandidatePrompts(st *store.Store, traderID, samplesDir, outDir string) (promptsReport, []promptSample, error) {
	var rep promptsReport
	if samplesDir == "" || outDir == "" {
		return rep, nil, nil
	}
	cfg, err := loadStrategyConfig(st, traderID)
	if err != nil {
		return rep, nil, err
	}
	engine := kernel.NewStrategyEngine(cfg)

	entries, err := os.ReadDir(samplesDir)
	if err != nil {
		return rep, nil, fmt.Errorf("read samples dir: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if reSampleName.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return rep, nil, err
	}

	required := map[int64]bool{97: true, 176: true, 321: true}
	samples := make([]promptSample, 0, len(names))
	for _, name := range names {
		match := reSampleName.FindStringSubmatch(name)
		decisionID, _ := strconv.ParseInt(match[1], 10, 64)
		cycle, _ := strconv.Atoi(match[2])

		stored, err := loadStoredPrompt(st, decisionID)
		if err != nil {
			return rep, samples, err
		}
		sample := promptSample{DecisionID: decisionID, Cycle: cycle,
			OldUserChars: len(stored.InputPrompt)}

		base := fmt.Sprintf("decision-%d-cycle-%d", decisionID, cycle)
		storedSystemPath := filepath.Join(outDir, base+".stored-system.txt")
		storedUserPath := filepath.Join(outDir, base+".stored-user.txt")
		if err := os.WriteFile(storedSystemPath, []byte(stored.SystemPrompt), 0o644); err != nil {
			return rep, samples, err
		}
		if err := os.WriteFile(storedUserPath, []byte(stored.InputPrompt), 0o644); err != nil {
			return rep, samples, err
		}
		sample.StoredSystemPromptPath = storedSystemPath
		sample.OldPromptPath = storedUserPath
		if stored.SystemPrompt == "" || stored.InputPrompt == "" {
			sample.EmptyInput = true
			sample.Note = "recorded model input is empty (call timed out before the prompt was persisted); kept as recorded, no synthetic prompt"
			rep.EmptyInputs++
			systemPath := filepath.Join(outDir, base+".system.txt")
			userPath := filepath.Join(outDir, base+".user.txt")
			_ = os.WriteFile(systemPath, nil, 0o644)
			_ = os.WriteFile(userPath, nil, 0o644)
			sample.SystemPromptPath = systemPath
			sample.UserPromptPath = userPath
			samples = append(samples, sample)
			continue
		}

		principal := 0.0
		if m := rePrincipal.FindStringSubmatch(stored.SystemPrompt); m != nil {
			principal, _ = strconv.ParseFloat(m[1], 64)
		}
		newSystem := engine.BuildSystemPrompt(principal, "")
		sample.SystemMatches = newSystem == stored.SystemPrompt
		sample.SystemContentMatches = sample.SystemMatches || sameLinesIgnoringOrder(newSystem, stored.SystemPrompt)
		if !sample.SystemContentMatches {
			sample.SystemDiff = firstDifference(stored.SystemPrompt, newSystem)
		}

		renderedPrompt, positions, err := renderUserPrompt(st, traderID, decisionID, engine, stored.InputPrompt)
		if err != nil {
			return rep, samples, err
		}
		sample.SnapshotUTC = snapshotUTCOf(renderedPrompt)
		sample.Positions = positions

		systemPath := filepath.Join(outDir, base+".system.txt")
		userPath := filepath.Join(outDir, base+".user.txt")
		if err := os.WriteFile(systemPath, []byte(newSystem), 0o644); err != nil {
			return rep, samples, err
		}
		if err := os.WriteFile(userPath, []byte(renderedPrompt), 0o644); err != nil {
			return rep, samples, err
		}
		sample.SystemPromptPath = systemPath
		sample.UserPromptPath = userPath
		sample.UserChars = len(renderedPrompt)

		if required[decisionID] {
			respPath := filepath.Join(outDir, base+".response.txt")
			if err := os.WriteFile(respPath, []byte(stored.RawResponse), 0o644); err != nil {
				return rep, samples, err
			}
			sample.ResponsePath = respPath
		}
		samples = append(samples, sample)
	}

	rep.SamplesRendered = len(samples) - rep.EmptyInputs
	rep.RenderedDir = outDir
	// #170→#171：真实 #175 开仓、#176 下一轮（cycle 171、position 10）。
	for _, sample := range samples {
		if sample.DecisionID == 176 {
			rep.Prompt171 = sample
		}
		if required[sample.DecisionID] {
			rep.AtLeast = append(rep.AtLeast, sample)
		}
	}
	return rep, samples, nil
}

// loadStrategyConfig 读取该 trader 使用的策略配置（含 prompt_sections 与 custom_prompt）。
func loadStrategyConfig(st *store.Store, traderID string) (*store.StrategyConfig, error) {
	var raw string
	err := st.GormDB().Raw(`
		SELECT config FROM strategies
		WHERE id = (SELECT strategy_id FROM traders WHERE id = ?)
		LIMIT 1
	`, traderID).Scan(&raw).Error
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("load strategy config for %s: %w (empty=%v)", traderID, err, strings.TrimSpace(raw) == "")
	}
	var cfg store.StrategyConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, fmt.Errorf("parse strategy config: %w", err)
	}
	return &cfg, nil
}

func loadStoredPrompt(st *store.Store, decisionID int64) (storedPrompt, error) {
	var row struct {
		SystemPrompt string `gorm:"column:system_prompt"`
		InputPrompt  string `gorm:"column:input_prompt"`
		RawResponse  string `gorm:"column:raw_response"`
	}
	if err := st.GormDB().Table("decision_records").
		Select("system_prompt, input_prompt, raw_response").
		Where("id = ?", decisionID).Scan(&row).Error; err != nil {
		return storedPrompt{}, fmt.Errorf("load decision %d prompt: %w", decisionID, err)
	}
	return storedPrompt{SystemPrompt: row.SystemPrompt, InputPrompt: row.InputPrompt, RawResponse: row.RawResponse}, nil
}

// promptPositionView 是旧 prompt 持仓行里可直接解析的展示字段（真实快照值）。
type promptPositionView struct {
	Index      int
	Symbol     string
	Side       string
	EntryPrice float64
	MarkPrice  float64
	Quantity   float64
	Value      float64
	PnLPct     float64
	PnLAmount  float64
	PeakPnLPct float64
	Leverage   int
	Margin     float64
	LiqPrice   float64
	Partial    bool
	PartialWhy string
	StopLoss   float64
	TakeProfit float64
	Contracts  string
	SizeStep   string
}

func parseFloatField(re *regexp.Regexp, text string) (float64, bool) {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

var (
	reValue       = regexp.MustCompile(`Position Value ([-0-9.]+) USDT`)
	rePnLPct      = regexp.MustCompile(`PnL\s*([+-]?[0-9.]+)%`)
	rePnLAmount   = regexp.MustCompile(`PnL Amount\s*([+-]?[0-9.]+) USDT`)
	rePeak        = regexp.MustCompile(`Peak PnL\s*([+-]?[0-9.]+)%`)
	reLeverage    = regexp.MustCompile(`Leverage (\d+)x`)
	reMargin      = regexp.MustCompile(`Margin ([-0-9.]+)`)
	reLiq         = regexp.MustCompile(`Liq Price ([-0-9.]+)`)
	rePartial     = regexp.MustCompile(`Partial Close: (available|unavailable)(?: \((.*)\))?`)
	reSL          = regexp.MustCompile(`SL ([-0-9.]+)`)
	reTP          = regexp.MustCompile(`TP ([-0-9.]+)`)
	reContracts   = regexp.MustCompile(`\(([0-9.]+) contracts`)
	reSizeStep    = regexp.MustCompile(`size step ([0-9.]+)`)
	reMarketBlock = regexp.MustCompile(`^=== .* Market Data ===`)
)

func parsePromptPositionLine(line string) (promptPositionView, bool) {
	m := rePositionLine.FindStringSubmatch(line)
	if m == nil {
		return promptPositionView{}, false
	}
	index, _ := strconv.Atoi(m[1])
	view := promptPositionView{Index: index, Symbol: m[2], Side: strings.ToLower(m[3])}
	view.EntryPrice, _ = strconv.ParseFloat(m[4], 64)
	view.MarkPrice, _ = strconv.ParseFloat(m[5], 64)
	view.Quantity, _ = strconv.ParseFloat(m[6], 64)
	if value, ok := parseFloatField(reValue, line); ok {
		view.Value = value
	}
	if value, ok := parseFloatField(rePnLPct, line); ok {
		view.PnLPct = value
	}
	if value, ok := parseFloatField(rePnLAmount, line); ok {
		view.PnLAmount = value
	}
	if value, ok := parseFloatField(rePeak, line); ok {
		view.PeakPnLPct = value
	}
	if lev := reLeverage.FindStringSubmatch(line); lev != nil {
		view.Leverage, _ = strconv.Atoi(lev[1])
	}
	if value, ok := parseFloatField(reMargin, line); ok {
		view.Margin = value
	}
	if value, ok := parseFloatField(reLiq, line); ok {
		view.LiqPrice = value
	}
	if partial := rePartial.FindStringSubmatch(line); partial != nil {
		view.Partial = partial[1] == "available"
		view.PartialWhy = strings.TrimSpace(partial[2])
	}
	if value, ok := parseFloatField(reSL, line); ok {
		view.StopLoss = value
	}
	if value, ok := parseFloatField(reTP, line); ok {
		view.TakeProfit = value
	}
	if contracts := reContracts.FindStringSubmatch(line); contracts != nil {
		view.Contracts = contracts[1]
	}
	if step := reSizeStep.FindStringSubmatch(line); step != nil {
		view.SizeStep = step[1]
	}
	return view, true
}

// findLifecycle 找到快照时刻仍在持有的 DB 仓位（按 entry/exit 窗口，不按序号猜）。
func findLifecycle(st *store.Store, traderID string, view promptPositionView, snapshotMs int64) (*store.TraderPosition, error) {
	var positions []store.TraderPosition
	if err := st.GormDB().Where("trader_id = ? AND UPPER(side) = ?", traderID, strings.ToUpper(view.Side)).
		Find(&positions).Error; err != nil {
		return nil, fmt.Errorf("query lifecycle for %s: %w", view.Symbol, err)
	}
	want := canonical.Symbol(view.Symbol)
	var best *store.TraderPosition
	for i := range positions {
		pos := &positions[i]
		if canonical.Symbol(pos.Symbol) != want {
			continue
		}
		if pos.EntryTime > snapshotMs {
			continue
		}
		if pos.ExitTime > 0 && pos.ExitTime < snapshotMs {
			continue
		}
		if best == nil || pos.EntryTime > best.EntryTime {
			best = pos
		}
	}
	return best, nil
}

func snapshotUTCOf(prompt string) string {
	if m := rePromptClock.FindStringSubmatch(prompt); m != nil {
		return m[1]
	}
	return ""
}

// renderUserPrompt 用候选代码替换持仓段并补静态段；其余原文保持不变。
func renderUserPrompt(st *store.Store, traderID string, decisionID int64, engine *kernel.StrategyEngine, storedPrompt string) (string, int, error) {
	var snapshotMs int64
	if m := rePromptClock.FindStringSubmatch(storedPrompt); m != nil {
		parsed, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], time.UTC)
		if err != nil {
			return "", 0, fmt.Errorf("parse snapshot %q: %w", m[1], err)
		}
		snapshotMs = parsed.UnixMilli()
	}

	lines := strings.Split(storedPrompt, "\n")
	rendered := 0
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		view, ok := parsePromptPositionLine(line)
		if !ok {
			out = append(out, line)
			continue
		}
		pos, err := findLifecycle(st, traderID, view, snapshotMs)
		if err != nil {
			return "", 0, err
		}
		if pos == nil {
			// 找不到对应生命周期时保留真实的旧行，不伪造新持仓。
			out = append(out, line)
			continue
		}
		info := positionInfoFromRecord(pos, view, snapshotMs)
		block := engine.RenderPositionInfo(rendered+1, info, &kernel.Context{})
		out = append(out, strings.TrimRight(block, "\n"))
		rendered++
	}
	userPrompt := strings.Join(out, "\n")

	if !strings.Contains(userPrompt, "## Market Data Availability") {
		marker := "## Candidate Coins ("
		if idx := strings.Index(userPrompt, marker); idx >= 0 {
			userPrompt = userPrompt[:idx] + kernel.MarketDataAvailabilitySection() + userPrompt[idx:]
		}
	}
	_ = decisionID
	return userPrompt, rendered, nil
}

// positionInfoFromRecord 把真实 DB 仓位与旧行展示值组装成候选渲染输入；
// 只使用真实记录（迁移字段来自 store 回填），不可得字段保持空/0。
func positionInfoFromRecord(pos *store.TraderPosition, view promptPositionView, snapshotMs int64) kernel.PositionInfo {
	holding := int64(0)
	if pos.EntryTime > 0 && snapshotMs > pos.EntryTime {
		holding = (snapshotMs - pos.EntryTime) / 1000
	}
	value := view.Value
	if value == 0 {
		value = view.Quantity * view.MarkPrice
	}
	estimated := 0.0
	estimatedSource := ""
	if view.MarkPrice > 0 && view.Quantity > 0 {
		estimated = 0.0005 * view.Quantity * view.MarkPrice
		estimatedSource = fmt.Sprintf("taker 0.05%% × snapshot notional at %s UTC",
			time.UnixMilli(snapshotMs).UTC().Format(time.RFC3339))
	}
	// 快照时刻尚未发生的平仓费/资金费不计入「Fees paid」：DB 行是生命周期结束后的汇总值，
	// 下一轮 prompt 只能显示当时已经发生的事实（真实数据里这两项均为 0，不影响结果）。
	exitFee := pos.ExitFee
	fundingFee := pos.FundingFee
	if pos.ExitTime > snapshotMs {
		exitFee = 0
		fundingFee = 0
	}
	return kernel.PositionInfo{
		Symbol: view.Symbol, Side: strings.ToLower(pos.Side),
		EntryPrice: view.EntryPrice, MarkPrice: view.MarkPrice, Quantity: view.Quantity,
		Leverage: view.Leverage, UnrealizedPnL: view.PnLAmount, UnrealizedPnLPct: view.PnLPct,
		PeakPnLPct: view.PeakPnLPct, LiquidationPrice: view.LiqPrice, MarginUsed: view.Margin,
		EntryTimeMs: pos.EntryTime, EntryTimeSource: pos.EntryTimeSource,
		SnapshotTimeMs: snapshotMs, HoldingSeconds: holding,
		Contracts: view.Contracts, SizeStep: view.SizeStep, EntryOrderID: pos.EntryOrderID,
		EntryFee: pos.EntryFee, ExitFee: exitFee, FundingFee: fundingFee, FeesKnown: true,
		EstimatedCloseFee: estimated, EstimatedFeeSource: estimatedSource,
		PositionValue: value, CanPartialClose: view.Partial,
		PartialCloseUnavailableReason: strings.TrimSpace(view.PartialWhy),
		StopLoss:                      view.StopLoss, TakeProfit: view.TakeProfit,
		OriginalReason: pos.EntryReason, Invalidation: pos.Invalidation,
		EntryStructure: pos.EntryStructure, OpenDecisionID: pos.OpenDecisionID,
		LastProtectionResult: pos.LastProtectionResult, ProtectionUpdatedAt: pos.ProtectionUpdatedAt,
	}
}

// sameLinesIgnoringOrder 判定两段文本的行内容集合相同（GetSchemaPrompt 用 map 迭代，
// 字段顺序在不同进程间本来就不稳定；这里核对内容集合而不是顺序）。
func sameLinesIgnoringOrder(a, b string) bool {
	aLines := strings.Split(a, "\n")
	bLines := strings.Split(b, "\n")
	if len(aLines) != len(bLines) {
		return false
	}
	aSorted := append([]string(nil), aLines...)
	bSorted := append([]string(nil), bLines...)
	sort.Strings(aSorted)
	sort.Strings(bSorted)
	for i := range aSorted {
		if aSorted[i] != bSorted[i] {
			return false
		}
	}
	return true
}

// firstDifference 返回两段文本第一处不同的行号与内容，用于记录 system prompt 差异。
func firstDifference(want, got string) string {
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	limit := len(wantLines)
	if len(gotLines) < limit {
		limit = len(gotLines)
	}
	for i := 0; i < limit; i++ {
		if wantLines[i] != gotLines[i] {
			return fmt.Sprintf("line %d: stored=%q rendered=%q", i+1, truncate(wantLines[i], 160), truncate(gotLines[i], 160))
		}
	}
	if len(wantLines) != len(gotLines) {
		return fmt.Sprintf("line count differs: stored=%d rendered=%d", len(wantLines), len(gotLines))
	}
	return ""
}

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// verifyBackfillFields 汇总 H1/H2/H4/H5 的持久字段覆盖（逐行明细在 report.positions）。
func verifyBackfillFields(rows []positionRow, st *store.Store, traderID string) backfillCheck {
	check := backfillCheck{
		Positions:              len(rows),
		EntryTimeSourceByValue: map[string]int{},
		StopOrderIDs:           map[string]string{},
	}
	for _, row := range rows {
		if row.EntryTimeSource != "" {
			check.EntryTimeSourceNonEmpty++
			check.EntryTimeSourceByValue[row.EntryTimeSource]++
		}
		if row.StopOrderID != "" {
			check.StopOrderIDs[strconv.FormatInt(row.ID, 10)] = row.StopOrderID
		}
		if row.ExitSource == "exchange_stop" && row.StopOrderID == "" {
			check.StopOrderMissingExchangeStop = append(check.StopOrderMissingExchangeStop, row.ID)
		}
		if row.FundingSource != "" {
			check.FundingSourceNonEmpty++
		}
		if row.ID >= 7 && row.ID <= 14 {
			if row.EntryReason != "" {
				check.EntryReasonNonEmpty14++
			}
			if row.Invalidation != "" {
				check.InvalidationNonEmpty14++
			}
			if row.EntryStructure != "" {
				check.EntryStructureNonEmpty14++
			}
			if row.LastProtectionResult != "" {
				check.LastProtectionNonEmpty14++
			}
		}
		if strings.Contains(row.LastProtectionResult, "status=rejected") {
			check.PositionsWithLastFailure++
		}
	}
	check.ProtectionFailureEvents = countProtectionFailures(st, traderID)
	return check
}

// countProtectionFailures 按真实 decision_records 统计保护动作失败事件（不经迁移字段）。
func countProtectionFailures(st *store.Store, traderID string) int {
	var rows []struct {
		Decisions string `gorm:"column:decisions"`
	}
	if err := st.GormDB().Table("decision_records").Select("decisions").
		Where("trader_id = ?", traderID).Scan(&rows).Error; err != nil {
		return 0
	}
	total := 0
	for _, row := range rows {
		var actions []struct {
			Action  string `json:"action"`
			Success bool   `json:"success"`
		}
		if err := json.Unmarshal([]byte(row.Decisions), &actions); err != nil {
			continue
		}
		for _, action := range actions {
			if action.Success {
				continue
			}
			if action.Action == "update_stop_loss" || action.Action == "update_take_profit" {
				total++
			}
		}
	}
	return total
}

// checkOpenDecisionContext 用真实 #170 开仓时刻调用运行时回退查询（H1）：
// 必须返回 decision #175、非空 CoT 摘要与失效条件，且不依赖迁移字段。
func checkOpenDecisionContext(st *store.Store, traderID string) openContextCheck {
	check := openContextCheck{}
	var pos store.TraderPosition
	if err := st.GormDB().Where("trader_id = ? AND id = ?", traderID, 10).First(&pos).Error; err != nil {
		return check
	}
	check.PositionID = pos.ID
	check.EntryUTC = time.UnixMilli(pos.EntryTime).UTC().Format(time.RFC3339)
	id, reason, invalidation, ok := st.Decision().FindOpenDecisionContext(traderID, pos.Symbol, pos.EntryTime)
	check.DecisionID = id
	check.OK = ok
	check.ReasoningChars = len([]rune(reason))
	check.Invalidation = invalidation
	return check
}

// writePrompt171 保存 #170→#171 下一轮 prompt 证据：候选渲染 + 真实存储原文对照。
func writePrompt171(path string, samples []promptSample) error {
	var target *promptSample
	for i := range samples {
		if samples[i].DecisionID == 176 {
			target = &samples[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("decision #176 sample not found")
	}
	rendered, err := os.ReadFile(target.UserPromptPath)
	if err != nil {
		return err
	}
	stored := ""
	if target.OldPromptPath != "" {
		if raw, err := os.ReadFile(target.OldPromptPath); err == nil {
			stored = string(raw)
		}
	}
	var sb strings.Builder
	sb.WriteString("# Item #31 C2 — candidate next-round user prompt, cycle 171 (decision #176)\n")
	sb.WriteString("# Real lifecycle: decision #175 opened position 10 at 2026-11-28T16:51:44Z; snapshot 2026-11-28T16:55:08Z; real holding 204s (old prompt said 0 min).\n")
	sb.WriteString("# Method: the stored real user prompt is kept verbatim except (a) the Current Positions block is re-rendered by\n")
	sb.WriteString("#         candidate kernel.RenderPositionInfo using the migrated DB fields, and (b) the candidate static\n")
	sb.WriteString("#         '## Market Data Availability' section is inserted before the candidate coins. Market data, history and\n")
	sb.WriteString("#         candidate coin sections are untouched real input. No value is invented.\n")
	sb.WriteString("# Candidate path: ")
	sb.WriteString(target.UserPromptPath)
	sb.WriteString("\n\n===== CANDIDATE USER PROMPT =====\n")
	sb.Write(rendered)
	sb.WriteString("\n\n===== STORED REAL USER PROMPT (#176 input, unchanged) =====\n")
	sb.WriteString(stored)
	return os.WriteFile(path, []byte(sb.String()), 0o644)
}

// checkPositionLifecycleBound 在给定数据库副本上验证 R1：position 8 缺失 DB entry_time 时，
// 生命周期下界锚定当前仓位自己的 exit_time，回退查询返回自身成交；以 now 为锚点的旧语义
// 会取到其后 position 14 的退出并返回 0。调用方应先用副本把 position 8 的 entry_time 置 0。
func checkPositionLifecycleBound(st *store.Store, traderID string, positionID int64) lifecycleBoundCheck {
	check := lifecycleBoundCheck{PositionID: positionID}
	var pos store.TraderPosition
	if err := st.GormDB().Where("trader_id = ? AND id = ?", traderID, positionID).First(&pos).Error; err != nil {
		return check
	}
	check.DBEntryTimeMs = pos.EntryTime
	check.ExitTimeMs = pos.ExitTime
	check.CreatedAtMs = pos.CreatedAt

	anchor := pos.ExitTime
	if anchor <= 0 {
		anchor = pos.CreatedAt
	}
	if anchor <= 0 {
		anchor = time.Now().UTC().UnixMilli()
	}
	check.AnchorMs = anchor
	check.LowerBoundMs = st.Position().PositionLifecycleLowerBound(traderID, pos.Symbol, pos.ID, anchor)

	upper := pos.ExitTime
	if upper <= 0 {
		upper = time.Now().UTC().UnixMilli()
	}
	earliest, err := st.Position().GetEarliestEntryFillTime(
		traderID, pos.Symbol, pos.Side, pos.EntryOrderID, check.LowerBoundMs, upper)
	if err == nil {
		check.EarliestFillMs = earliest
	}
	check.ExpectedOwnFillMs = ownEntryFillTime(st, traderID, pos.Symbol, pos.EntryOrderID)

	var prior struct {
		EntryTime int64 `gorm:"column:entry_time"`
	}
	st.GormDB().Raw(`
		SELECT entry_time FROM trader_positions
		WHERE trader_id = ? AND symbol = ? AND id <> ? AND exit_time > 0 AND exit_time <= ?
		ORDER BY exit_time DESC LIMIT 1`,
		traderID, pos.Symbol, pos.ID, anchor).Scan(&prior)
	check.PriorLifecycleEntryMs = prior.EntryTime

	nowMs := time.Now().UTC().UnixMilli()
	check.StaleNowLowerBoundMs = st.Position().PositionLifecycleLowerBound(traderID, pos.Symbol, pos.ID, nowMs)
	staleEarliest, staleErr := st.Position().GetEarliestEntryFillTime(
		traderID, pos.Symbol, pos.Side, pos.EntryOrderID, check.StaleNowLowerBoundMs, upper)
	if staleErr == nil {
		check.StaleNowEarliestMs = staleEarliest
	}

	check.Verified = check.ExpectedOwnFillMs > 0 &&
		check.EarliestFillMs == check.ExpectedOwnFillMs &&
		check.LowerBoundMs != check.StaleNowLowerBoundMs &&
		check.StaleNowEarliestMs == 0
	return check
}

// ownEntryFillTime 按 entry_order_id（存的是 exchange_trade_id）查询该仓位自己的开仓成交。
func ownEntryFillTime(st *store.Store, traderID, symbol, entryOrderID string) int64 {
	if entryOrderID == "" {
		return 0
	}
	var earliest int64
	st.GormDB().Raw(`
		SELECT COALESCE(MIN(f.created_at), 0)
		FROM trader_fills f
		JOIN trader_orders o ON o.id = f.order_id
		WHERE f.trader_id = ? AND f.symbol = ? AND o.order_action LIKE 'open_%'
		  AND (f.exchange_trade_id = ? OR o.exchange_order_id = ?)`,
		traderID, canonical.Symbol(symbol), entryOrderID, entryOrderID).Scan(&earliest)
	return earliest
}
