// Command item31-verify 用 Item #31 新代码在真实数据库副本上重算金额、来源、时间与持仓时长，
// 输出与调查证据逐项对照的 JSON/表格。只读使用副本（除 store 初始化的增量迁移外不改写）。
//
// 用法： ./scripts/go run ./scripts/item31-verify -db .nofx-local/item-31-implementation/db/data.db
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"nofx/kernel"
	"nofx/store"
)

type positionRow struct {
	ID              int64   `json:"id"`
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"`
	Status          string  `json:"status"`
	EntryTimeMs     int64   `json:"entry_time_ms"`
	ExitTimeMs      int64   `json:"exit_time_ms"`
	HoldSeconds     int64   `json:"hold_seconds"`
	GrossPnL        float64 `json:"gross_pnl"`
	EntryFee        float64 `json:"entry_fee"`
	ExitFee         float64 `json:"exit_fee"`
	FundingFee      float64 `json:"funding_fee"`
	NetPnL          float64 `json:"net_pnl"`
	LegacyRealized  float64 `json:"legacy_realized_pnl"`
	LegacyFee       float64 `json:"legacy_fee"`
	PnLSource       string  `json:"pnl_source"`
	FeeSource       string  `json:"fee_source"`
	Source          string  `json:"source"`
	SourceNote      string  `json:"source_note"`
	RunID           string  `json:"run_id"`
	ExitSource      string  `json:"exit_source"`
	OpenDecisionID  int64   `json:"open_decision_id"`
	CloseDecisionID int64   `json:"close_decision_id"`
	Leverage        int     `json:"leverage"`
	LeverageSource  string  `json:"leverage_source"`
	// Item #31 复核修复（H1/H2/H4/H5）：本轮必须持久化并可核对的字段。
	EntryTimeSource      string `json:"entry_time_source"`
	StopOrderID          string `json:"stop_order_id"`
	StopOrderSource      string `json:"stop_order_source"`
	EntryReason          string `json:"entry_reason"`
	Invalidation         string `json:"invalidation"`
	EntryStructure       string `json:"entry_structure"`
	LastProtectionResult string `json:"last_protection_result"`
	FundingSource        string `json:"funding_source"`
}

type holdingCheck struct {
	SourceRows       int     `json:"source_rows"`
	MatchedRows      int     `json:"matched_rows"`
	RecomputedOK     int     `json:"recomputed_ok"`
	UnderstatedRows  int     `json:"understated_rows"`
	MaxUnderstateMin int     `json:"max_understated_minutes"`
	Sample171Seconds int64   `json:"sample_171_seconds"`
	Sample268Seconds int64   `json:"sample_268_seconds"`
	MismatchIDs      []int64 `json:"mismatch_decision_ids,omitempty"`
}

type report struct {
	DBPath         string              `json:"db_path"`
	GeneratedAt    string              `json:"generated_at_utc"`
	TraderID       string              `json:"trader_id"`
	Positions      []positionRow       `json:"positions"`
	WindowTotals   totals              `json:"window_totals"`
	AllTotals      totals              `json:"all_totals"`
	EquityFirst    equityPoint         `json:"equity_first"`
	DecisionCount  int                 `json:"decision_count"`
	HoldingSample  holdingSample       `json:"holding_sample_171"`
	HoldingCheck   holdingCheck        `json:"holding_check_83"`
	Backfill       backfillCheck       `json:"backfill_check"`
	OpenContext    openContextCheck    `json:"open_decision_context_170"`
	LifecycleBound lifecycleBoundCheck `json:"r1_lifecycle_bound"`
	Prompts        promptsReport       `json:"prompts"`
}

// openContextCheck 验证 H1：运行时 FindOpenDecisionContext 在真实 #170 开仓时刻返回 #175 及其
// CoT 摘要/失效条件（不依赖迁移后的仓位字段）。
type openContextCheck struct {
	PositionID     int64  `json:"position_id"`
	EntryUTC       string `json:"entry_utc"`
	DecisionID     int64  `json:"decision_id"`
	OK             bool   `json:"ok"`
	ReasoningChars int    `json:"reasoning_characters"`
	Invalidation   string `json:"invalidation"`
}

// lifecycleBoundCheck 验证 R1：position 8 缺失 DB entry_time 时，生命周期下界锚定在
// 当前仓位自己的 exit_time，回退查询返回自身成交；同时给出“以 now 为锚点”的旧语义对照。
type lifecycleBoundCheck struct {
	PositionID            int64 `json:"position_id"`
	DBEntryTimeMs         int64 `json:"db_entry_time_ms"`
	ExitTimeMs            int64 `json:"exit_time_ms"`
	CreatedAtMs           int64 `json:"created_at_ms"`
	AnchorMs              int64 `json:"anchor_ms"`
	LowerBoundMs          int64 `json:"lower_bound_ms"`
	EarliestFillMs        int64 `json:"earliest_fill_ms"`
	ExpectedOwnFillMs     int64 `json:"expected_own_fill_ms"`
	PriorLifecycleEntryMs int64 `json:"prior_lifecycle_entry_ms"`
	StaleNowLowerBoundMs  int64 `json:"stale_now_lower_bound_ms"`
	StaleNowEarliestMs    int64 `json:"stale_now_earliest_ms"`
	Verified              bool  `json:"verified"`
}

// backfillCheck 汇总 H1/H2/H4/H5 的持久字段覆盖情况（逐仓位明细见 positions）。
type backfillCheck struct {
	Positions                    int               `json:"positions"`
	EntryTimeSourceNonEmpty      int               `json:"entry_time_source_non_empty"`
	EntryTimeSourceByValue       map[string]int    `json:"entry_time_source_by_value"`
	StopOrderIDs                 map[string]string `json:"stop_order_ids"` // id -> stop_order_id（仅非空）
	StopOrderMissingExchangeStop []int64           `json:"stop_order_missing_for_exchange_stop,omitempty"`
	EntryReasonNonEmpty14        int               `json:"entry_reason_non_empty_positions_7_14"`
	InvalidationNonEmpty14       int               `json:"invalidation_non_empty_positions_7_14"`
	EntryStructureNonEmpty14     int               `json:"entry_structure_non_empty_positions_7_14"`
	LastProtectionNonEmpty14     int               `json:"last_protection_non_empty_positions_7_14"`
	ProtectionFailureEvents      int               `json:"protection_failure_events_in_decisions"`
	PositionsWithLastFailure     int               `json:"positions_with_last_result_rejected"`
	FundingSourceNonEmpty        int               `json:"funding_source_non_empty"`
}

// promptsReport 是候选代码渲染的下一轮 prompt 证据（H1/H10）。
type promptsReport struct {
	SamplesRendered int            `json:"samples_rendered"`
	EmptyInputs     int            `json:"empty_inputs"`
	Prompt171       promptSample   `json:"prompt_171"`
	RenderedDir     string         `json:"rendered_dir"`
	AtLeast         []promptSample `json:"at_least_97_176_321"`
}

type totals struct {
	Count   int     `json:"count"`
	Gross   float64 `json:"gross_usdt"`
	Fees    float64 `json:"fees_usdt"`
	Funding float64 `json:"funding_usdt"`
	Net     float64 `json:"net_usdt"`
	NetWins int     `json:"net_wins"`
	ZeroPnL int     `json:"zero_pnl"`
}

type equityPoint struct {
	Timestamp   string  `json:"timestamp"`
	TotalEquity float64 `json:"total_equity"`
}

type holdingSample struct {
	DecisionID     int64  `json:"decision_id"`
	DecisionCycle  int    `json:"cycle"`
	PositionID     int64  `json:"position_id"`
	SnapshotUTC    string `json:"snapshot_utc"`
	EntryUTC       string `json:"entry_utc"`
	RealSeconds    int64  `json:"real_seconds"`
	PromptHolding  string `json:"prompt_holding_duration"`
	RenderedPrompt string `json:"rendered_position_line"`
	FormatDuration string `json:"format_holding_duration"`
}

func main() {
	dbPath := flag.String("db", ".nofx-local/item-31-implementation/db/data.db", "database copy path")
	outPath := flag.String("out", "", "write JSON report to this path (optional)")
	holdingPath := flag.String("holding", ".nofx-local/item-31-implementation/holding-duration-check.json", "frozen holding-duration fixture")
	samplesDir := flag.String("samples", "", "investigation raw/samples directory (render candidate prompts, optional)")
	renderOut := flag.String("render-out", "", "write candidate-rendered prompts to this directory (optional)")
	prompt171 := flag.String("prompt-171", "", "write the #170→#171 next-round prompt evidence file (optional)")
	flag.Parse()

	st, err := store.New(*dbPath)
	if err != nil {
		fatal("open store: %v", err)
	}
	defer st.Close()

	var traderID string
	// 选有真实持仓的 trader（冻结库里有 14 个仓位的 DeepSeek trader），不按创建时间猜测。
	if err := st.GormDB().Raw(`SELECT trader_id FROM trader_positions GROUP BY trader_id ORDER BY COUNT(*) DESC LIMIT 1`).Scan(&traderID).Error; err != nil || traderID == "" {
		fatal("read trader: %v (id=%q)", err, traderID)
	}

	rep := report{DBPath: *dbPath, GeneratedAt: time.Now().UTC().Format(time.RFC3339), TraderID: traderID}

	var positions []store.TraderPosition
	if err := st.GormDB().Where("trader_id = ?", traderID).Order("id ASC").Find(&positions).Error; err != nil {
		fatal("read positions: %v", err)
	}
	for _, pos := range positions {
		row := positionRow{
			ID: pos.ID, Symbol: pos.Symbol, Side: pos.Side, Status: pos.Status,
			EntryTimeMs: pos.EntryTime, ExitTimeMs: pos.ExitTime,
			GrossPnL: pos.GrossPnL, EntryFee: pos.EntryFee, ExitFee: pos.ExitFee,
			FundingFee: pos.FundingFee, NetPnL: pos.NetPnL,
			LegacyRealized: pos.RealizedPnL, LegacyFee: pos.Fee,
			PnLSource: pos.PnLSource, FeeSource: pos.FeeSource,
			Source: pos.Source, SourceNote: pos.SourceNote, RunID: pos.RunID,
			ExitSource: pos.ExitSource, OpenDecisionID: pos.OpenDecisionID,
			CloseDecisionID: pos.CloseDecisionID, Leverage: pos.Leverage, LeverageSource: pos.LeverageSource,
			EntryTimeSource: pos.EntryTimeSource, StopOrderID: pos.StopOrderID,
			StopOrderSource: pos.StopOrderSource, EntryReason: pos.EntryReason,
			Invalidation: pos.Invalidation, EntryStructure: pos.EntryStructure,
			LastProtectionResult: pos.LastProtectionResult, FundingSource: pos.FundingSource,
		}
		if pos.ExitTime > pos.EntryTime && pos.EntryTime > 0 {
			row.HoldSeconds = (pos.ExitTime - pos.EntryTime) / 1000
		}
		rep.Positions = append(rep.Positions, row)
		if pos.Status == store.PositionStatusClosed {
			acc := func(t *totals) {
				t.Count++
				t.Gross += pos.GrossPnL
				t.Fees += pos.EntryFee + pos.ExitFee
				t.Funding += pos.FundingFee
				t.Net += pos.NetPnL
				if pos.NetPnL > 0 {
					t.NetWins++
				} else if pos.NetPnL == 0 {
					t.ZeroPnL++
				}
			}
			acc(&rep.AllTotals)
			if pos.ID >= 7 && pos.ID <= 14 {
				acc(&rep.WindowTotals)
			}
		}
	}

	// 权益首点：与 DB 原点对照（UTC），确认接口修复后是同一实际时刻。
	var snap store.EquitySnapshot
	if err := st.GormDB().Where("trader_id = ?", traderID).Order("timestamp ASC").First(&snap).Error; err == nil {
		rep.EquityFirst = equityPoint{Timestamp: snap.Timestamp.UTC().Format(time.RFC3339), TotalEquity: snap.TotalEquity}
	}

	// 决策数量与 #171 持仓时长样本
	var decisionCount int64
	if err := st.GormDB().Model(&store.DecisionRecordDB{}).Where("trader_id = ?", traderID).Count(&decisionCount).Error; err != nil {
		fatal("count decisions: %v", err)
	}
	rep.DecisionCount = int(decisionCount)

	var samplePos store.TraderPosition
	if err := st.GormDB().Where("trader_id = ? AND id = ?", traderID, 10).First(&samplePos).Error; err == nil && samplePos.EntryTime > 0 {
		var rec store.DecisionRecordDB
		if err := st.GormDB().Where("trader_id = ? AND cycle_number = ?", traderID, 171).First(&rec).Error; err == nil {
			// 调查证据的 #171 快照时刻为 16:55:08Z（请求构造时刻）；决策记录在成交后才写入，
			// 不能把记录时间当快照。这里用冻结 fixture 的快照时刻重算，并同时报告记录时间差。
			snapshotUTC := time.Date(2026, 11, 28, 16, 55, 8, 0, time.UTC)
			realSeconds := snapshotUTC.Unix() - samplePos.EntryTime/1000
			rep.HoldingSample = holdingSample{
				DecisionID: rec.ID, DecisionCycle: rec.CycleNumber, PositionID: samplePos.ID,
				SnapshotUTC:   snapshotUTC.Format(time.RFC3339),
				EntryUTC:      time.UnixMilli(samplePos.EntryTime).UTC().Format(time.RFC3339),
				RealSeconds:   realSeconds,
				PromptHolding: extractHolding(rec.InputPrompt),
			}
			if realSeconds > 0 {
				rep.HoldingSample.FormatDuration = kernel.FormatHoldingDuration(realSeconds)
			}
		}
	}

	rep.HoldingCheck = verifyHoldingFixture(st, *holdingPath)
	rep.Backfill = verifyBackfillFields(rep.Positions, st, traderID)
	rep.OpenContext = checkOpenDecisionContext(st, traderID)
	rep.LifecycleBound = checkPositionLifecycleBound(st, traderID, 8)

	if *samplesDir != "" {
		prompts, samples, err := renderCandidatePrompts(st, traderID, *samplesDir, *renderOut)
		if err != nil {
			fatal("render candidate prompts: %v", err)
		}
		rep.Prompts = prompts
		if *prompt171 != "" {
			if err := writePrompt171(*prompt171, samples); err != nil {
				fatal("write #171 prompt evidence: %v", err)
			}
		}
	}

	payload, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(payload))
	if *outPath != "" {
		if err := os.WriteFile(*outPath, payload, 0o644); err != nil {
			fatal("write report: %v", err)
		}
	}

	// 对照断言（调查证据）：主窗口/全历史净额、毛额、费用与仓位 10。
	checks := []struct {
		name string
		got  float64
		want float64
	}{
		{"window gross", rep.WindowTotals.Gross, -0.02127},
		{"window fees", rep.WindowTotals.Fees, 0.047508415},
		{"window net", rep.WindowTotals.Net, -0.068778415},
		{"all gross", rep.AllTotals.Gross, -0.01384},
		{"all fees", rep.AllTotals.Fees, 0.112589010},
		{"all net", rep.AllTotals.Net, -0.126429010},
	}
	fmt.Fprintln(os.Stderr, "\n=== evidence comparison ===")
	failed := false
	for _, c := range checks {
		delta := c.got - c.want
		status := "OK"
		if delta > 5e-9 || delta < -5e-9 {
			status = "MISMATCH"
			failed = true
		}
		fmt.Fprintf(os.Stderr, "%-14s got=%+.9f want=%+.9f delta=%+.12f %s\n", c.name, c.got, c.want, delta, status)
	}
	for _, row := range rep.Positions {
		if row.ID == 10 {
			fmt.Fprintf(os.Stderr, "position 10 gross=%.9f entry_fee=%.9f exit_fee=%.9f net=%.9f\n",
				row.GrossPnL, row.EntryFee, row.ExitFee, row.NetPnL)
			if abs(row.GrossPnL-0.00271) > 1e-9 || abs(row.NetPnL+0.003241465) > 1e-9 {
				fmt.Fprintln(os.Stderr, "position 10 amounts MISMATCH")
				failed = true
			}
		}
	}
	if rep.HoldingSample.RealSeconds != 204 {
		fmt.Fprintf(os.Stderr, "#171 real seconds = %d (want 204)\n", rep.HoldingSample.RealSeconds)
		failed = true
	}

	// Item #31 C2 回填字段：真实副本逐项核对（不符即失败，不隐藏）。
	fmt.Fprintln(os.Stderr, "\n=== item31 backfill fields ===")
	fmt.Fprintf(os.Stderr, "entry_time_source non-empty: %d/%d %v\n",
		rep.Backfill.EntryTimeSourceNonEmpty, rep.Backfill.Positions, rep.Backfill.EntryTimeSourceByValue)
	if rep.Backfill.EntryTimeSourceNonEmpty != rep.Backfill.Positions || rep.Backfill.Positions == 0 {
		fmt.Fprintln(os.Stderr, "entry_time_source coverage MISMATCH")
		failed = true
	}
	expectedStops := map[string]string{
		"8": "2126700339347329024", "9": "2126710637382864896", "12": "2126758347351789568",
	}
	for id, want := range expectedStops {
		if got := rep.Backfill.StopOrderIDs[id]; got != want {
			fmt.Fprintf(os.Stderr, "position %s stop_order_id=%q want %q\n", id, got, want)
			failed = true
		}
	}
	if len(rep.Backfill.StopOrderMissingExchangeStop) > 0 {
		fmt.Fprintf(os.Stderr, "exchange_stop positions missing stop_order_id: %v\n", rep.Backfill.StopOrderMissingExchangeStop)
		failed = true
	}
	fmt.Fprintf(os.Stderr, "positions 7-14: reason=%d invalidation=%d structure=%d last_protection=%d (want 8 each)\n",
		rep.Backfill.EntryReasonNonEmpty14, rep.Backfill.InvalidationNonEmpty14,
		rep.Backfill.EntryStructureNonEmpty14, rep.Backfill.LastProtectionNonEmpty14)
	if rep.Backfill.EntryReasonNonEmpty14 != 8 || rep.Backfill.InvalidationNonEmpty14 != 8 ||
		rep.Backfill.EntryStructureNonEmpty14 != 8 || rep.Backfill.LastProtectionNonEmpty14 != 8 {
		fmt.Fprintln(os.Stderr, "positions 7-14 backfill coverage MISMATCH")
		failed = true
	}
	fmt.Fprintf(os.Stderr, "protection failure events in decisions = %d (want 51); positions with last result rejected = %d\n",
		rep.Backfill.ProtectionFailureEvents, rep.Backfill.PositionsWithLastFailure)
	if rep.Backfill.ProtectionFailureEvents != 51 {
		fmt.Fprintln(os.Stderr, "protection failure event count MISMATCH")
		failed = true
	}
	if rep.Backfill.FundingSourceNonEmpty != rep.Backfill.Positions {
		fmt.Fprintf(os.Stderr, "funding_source non-empty %d/%d MISMATCH\n",
			rep.Backfill.FundingSourceNonEmpty, rep.Backfill.Positions)
		failed = true
	}

	fmt.Fprintf(os.Stderr, "open decision context (position %d, entry %s): decision=%d ok=%v reason_chars=%d invalidation=%q\n",
		rep.OpenContext.PositionID, rep.OpenContext.EntryUTC, rep.OpenContext.DecisionID,
		rep.OpenContext.OK, rep.OpenContext.ReasoningChars, rep.OpenContext.Invalidation)
	if !rep.OpenContext.OK || rep.OpenContext.DecisionID != 175 || rep.OpenContext.ReasoningChars == 0 || rep.OpenContext.Invalidation == "" {
		fmt.Fprintln(os.Stderr, "runtime open decision context fallback MISMATCH")
		failed = true
	}

	if *samplesDir != "" {
		fmt.Fprintf(os.Stderr, "\n=== candidate prompt render ===\n")
		fmt.Fprintf(os.Stderr, "rendered=%d empty=%d atLeast=%d renderedDir=%s\n",
			rep.Prompts.SamplesRendered, rep.Prompts.EmptyInputs, len(rep.Prompts.AtLeast), rep.Prompts.RenderedDir)
		if rep.Prompts.SamplesRendered != 36 || rep.Prompts.EmptyInputs != 1 {
			fmt.Fprintln(os.Stderr, "prompt sample coverage MISMATCH (want 36 valid + 1 empty)")
			failed = true
		}
		if rep.Prompts.Prompt171.DecisionID != 176 {
			fmt.Fprintln(os.Stderr, "#171 prompt sample missing")
			failed = true
		} else {
			userPrompt, err := os.ReadFile(rep.Prompts.Prompt171.UserPromptPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "read #171 rendered prompt: %v\n", err)
				failed = true
			} else {
				required := []string{"Original entry basis (decision #175)", "Invalidation:", "Holding Duration 3m24s (204s)", "Opened 2026-11-28 16:51:44", "Last protection update"}
				for _, want := range required {
					if !strings.Contains(string(userPrompt), want) {
						fmt.Fprintf(os.Stderr, "#171 rendered prompt missing %q\n", want)
						failed = true
					}
				}
				fmt.Fprintf(os.Stderr, "#171 rendered user chars=%d stored=%d positions=%d\n",
					rep.Prompts.Prompt171.UserChars, rep.Prompts.Prompt171.OldUserChars, rep.Prompts.Prompt171.Positions)
			}
		}
	}
	fmt.Fprintf(os.Stderr, "window net wins=%d/%d, all net wins=%d/%d, positions=%d, decisions=%d\n",
		rep.WindowTotals.NetWins, rep.WindowTotals.Count, rep.AllTotals.NetWins, rep.AllTotals.Count,
		len(rep.Positions), rep.DecisionCount)
	sort.SliceStable(rep.Positions, func(i, j int) bool { return rep.Positions[i].ID < rep.Positions[j].ID })
	if failed {
		os.Exit(1)
	}
}

func extractHolding(prompt string) string {
	for _, line := range strings.Split(prompt, "\n") {
		if strings.Contains(line, "Holding Duration") {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

// verifyHoldingFixture 用冻结的 83 行快照与真实 DB 入场时间重算持仓秒数：
// 检查每一行的 actual_elapsed_seconds，并统计原 prompt 的少报分钟数。
func verifyHoldingFixture(st *store.Store, path string) holdingCheck {
	result := holdingCheck{}
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "holding fixture unavailable: %v\n", err)
		return result
	}
	var rows []struct {
		DecisionID           int64   `json:"decision_id"`
		PositionID           int64   `json:"position_id"`
		SnapshotUTC          string  `json:"snapshot_utc"`
		ActualElapsedSeconds float64 `json:"actual_elapsed_seconds"`
		PromptHoldingMinutes int     `json:"prompt_holding_minutes"`
		UnderstatedMinutes   int     `json:"understated_minutes"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		fmt.Fprintf(os.Stderr, "holding fixture parse: %v\n", err)
		return result
	}
	result.SourceRows = len(rows)
	entryCache := make(map[int64]int64)
	for _, row := range rows {
		entryMs, ok := entryCache[row.PositionID]
		if !ok {
			var pos store.TraderPosition
			if err := st.GormDB().First(&pos, row.PositionID).Error; err != nil {
				continue
			}
			entryMs = pos.EntryTime
			entryCache[row.PositionID] = entryMs
		}
		snapshot, err := time.Parse(time.RFC3339, row.SnapshotUTC)
		if err != nil || entryMs == 0 {
			continue
		}
		result.MatchedRows++
		recomputed := float64(snapshot.UnixMilli()-entryMs) / 1000
		if abs(recomputed-row.ActualElapsedSeconds) <= 1 {
			result.RecomputedOK++
		} else {
			result.MismatchIDs = append(result.MismatchIDs, row.DecisionID)
		}
		if row.UnderstatedMinutes > result.MaxUnderstateMin {
			result.MaxUnderstateMin = row.UnderstatedMinutes
		}
		if row.UnderstatedMinutes > 0 {
			result.UnderstatedRows++
		}
		if row.DecisionID == 176 {
			result.Sample171Seconds = int64(recomputed)
		}
		if row.DecisionID == 273 {
			result.Sample268Seconds = int64(recomputed)
		}
	}
	return result
}
