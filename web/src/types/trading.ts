export interface ProtectionMonitorHealth {
  state: 'running' | 'degraded' | 'stopped' | 'unsupported'
  ws_state: 'connected' | 'reconnecting' | 'disconnected' | 'disabled'
  reconcile_interval_ms: number
  last_reconcile_at_ms: number
  last_reconcile_error?: string
  last_event_at_ms?: number
  consecutive_read_errors: number
  open_blocked: boolean
  open_block_reason?: string
  alert_level?: '' | 'warning' | 'critical'
  alert_message?: string
  position_snapshot_at_ms?: number
  alert_reasons?: ProtectionIssue[]
}

export interface ProtectionIssue {
  code: string
  params: Record<string, string>
}

export type KeeperState = 'active' | 'interrupted' | 'unknown'

export interface ProtectionCoverageFields {
  position_quantity: number
  stop_loss_covered_quantity: number
  take_profit_covered_quantity: number
  observed_stop_loss_price: number
  observed_take_profit_price: number
  observed_stop_loss_quantity: number
  observed_take_profit_quantity: number
  issues: ProtectionIssue[]
}

export type KeeperMonitorState =
  | 'running'
  | 'degraded'
  | 'stopped'
  | 'unsupported'
  | 'unmonitored'
  | 'unknown'

export interface SystemStatus {
  trader_id: string
  trader_name: string
  ai_model: string
  is_running: boolean
  start_time: string
  runtime_minutes: number
  call_count: number
  initial_balance: number
  scan_interval: string
  stop_until: string
  last_reset_time: string
  ai_provider: string
  strategy_type?: 'ai_trading' | 'grid_trading'
  grid_symbol?: string
  safe_mode?: boolean
  safe_mode_reason?: string
  protection_monitor?: ProtectionMonitorHealth
  instance_generation?: number
  keeper_state?: KeeperState
  keeper_checked_at_ms?: number
  check_interval?: number
  keeper_reason?: string
  position_snapshot_known: boolean
  position_count: number
  pending_intents: number
  pending_stop_ops: number
  active_protection_replacements: number
  quiet_stopped: boolean
  protection_monitor_state?: KeeperMonitorState
  protection_alert_level?: '' | 'warning' | 'critical'
  protection_alert_message?: string
  alert_reasons: ProtectionIssue[]
}

export interface AccountInfo {
  total_equity: number
  wallet_balance: number
  unrealized_profit: number // 未实现盈亏（交易所API官方值）
  available_balance: number
  total_pnl: number
  total_pnl_pct: number
  initial_balance: number
  daily_pnl: number
  position_count: number
  margin_used: number
  margin_used_pct: number
}

export type ProtectionStatus =
  | 'both_active'
  | 'sl_only'
  | 'tp_only'
  | 'missing'
  | 'unreadable'
  | 'not_captured'

export interface Position extends ProtectionCoverageFields {
  symbol: string
  side: string
  entry_price: number
  mark_price: number
  quantity: number
  leverage: number
  unrealized_pnl: number
  unrealized_pnl_pct: number
  unrealized_pnl_pct_basis?: string // margin = 保证金收益率
  liquidation_price: number
  margin_used: number
  // Item #31 / A1：真实入场时刻、状态快照时刻、持仓秒数与来源
  entry_time_ms?: number
  snapshot_time_ms?: number
  holding_seconds?: number
  entry_time_source?: string // db_position / entry_fill / first_observed / ...
  entry_fee?: number
  exit_fee?: number
  funding_fee?: number
  funding_source?: string // ledger / unavailable
  funding_checked_at_ms?: number
  funding_note?: string
  estimated_close_fee?: number
  estimated_fee_source?: string
  last_protection_result?: string
  open_decision_id?: number
  stop_loss?: number
  take_profit?: number
  stop_order_id?: string
  take_order_id?: string
  stop_loss_order_status?: string
  take_profit_order_status?: string
  protection_status?: ProtectionStatus
  protection_coverage_valid?: boolean
  protection_reason?: string
  protection_captured_at_ms?: number
  protection_stale_after_ms?: number
  // 保证金口径：estimated = (数量 × 标记价) / 杠杆；交易所未返回真实保证金
  margin_basis?: string
  margin_basis_desc?: string
  // 首见时间：runtime（本进程首次观察）/ db_position（仓位记录创建时刻）
  first_seen_ms?: number
  first_seen_source?: string
}

export interface DecisionAction {
  action: string
  symbol: string
  quantity: number
  leverage: number
  price: number
  close_percent?: number // Partial-close ratio (close_*_partial actions)
  stop_loss?: number // Stop loss price
  take_profit?: number // Take profit price
  confidence?: number // AI confidence (0-100)
  reasoning?: string // Brief reasoning
  order_id: number
  // 大整数订单 ID 的十进制字符串（JS number 超过 2^53 会丢精度，Item #31 / A3）
  order_id_string?: string
  invalidation?: string // 开仓证伪条件原文（A5）
  // 保护动作结果（A4）
  protection_result?: string
  protection_status?: string // applied / unchanged / rejected / pending
  protection_order_id?: string
  protection_old_price?: number
  protection_new_price?: number
  protection_confirm_source?: string
  timestamp: string
  success: boolean
  error?: string
}

export interface AccountSnapshot {
  total_balance: number
  available_balance: number
  total_unrealized_profit: number
  position_count: number
  margin_used_pct: number
}

export interface ToolTraceEntry {
  tool_call_id: string
  round: number
  tool_name: string
  arguments: string
  result_summary: string
  truncated?: boolean
  duration_ms: number
  error?: string
  timestamp: string
}

export interface HarnessRunSummary {
  rounds: number
  tool_calls: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cached_tokens: number
  reasoning_tokens: number
  compact_input_chars: number
  budget_stop_reason?: string
  duration_ms: number
  decision_kind?: 'wait' | 'acted' | 'partial_failed' | 'failed'
}

// 某一轮市场参考输入的冻结审计：记录实际渲染进模型请求的摘要、采集时间、
// 删减和请求状态。它只证明"发出了什么"，不表示模型采纳；读取旧决策时
// 后端按原样返回，不用当前行情改写（AC-11/AC-12）。
export interface MarketReferenceItemState {
  status: 'ok' | 'stale' | 'unknown' | 'failed' | 'not_collected'
  as_of?: string
  source?: string
  // 相关合约在该榜的名次（1 起）
  ranks?: Record<string, number>
  reason?: string
  trim?: string
}

export interface MarketReferenceAudit {
  selection: string[]
  strategy_version: number
  collected_at: string
  summary_hash: string
  summary_text: string
  items: Record<string, MarketReferenceItemState>
  trimmed?: string[]
  trim_notes?: string[]
  tokens: number
  // 发送前失败为 not_sent；已发送但回执不明单列 receipt_unknown；都不算成功调用
  request_status: 'not_sent' | 'sent' | 'receipt_unknown'
  receipt?: string
}

export interface DecisionRecord {
  timestamp: string
  cycle_number: number
  system_prompt: string
  input_prompt: string
  cot_trace: string
  decision_json: string
  raw_response?: string
  account_state: AccountSnapshot
  positions: any[]
  candidate_coins: string[]
  decisions: DecisionAction[]
  execution_log: string[]
  tool_trace?: ToolTraceEntry[]
  harness_summary?: HarnessRunSummary
  run_id?: number
  strategy_id?: string
  strategy_version?: number
  model_revision?: string
  market_reference?: MarketReferenceAudit
  success: boolean
  error_message?: string
}

export interface Statistics {
  total_cycles: number
  successful_cycles: number
  failed_cycles: number
  total_open_positions: number
  total_close_positions: number
}

// 运行意愿与实际运行状态分离：desired_state 是用户想要的，runtime_status
// 是运行时正在发生的，reason 是当前状态的原因码，run_id 是本批次编号。
export type TraderDesiredState = 'running' | 'stopped'
export type TraderRuntimeStatus =
  | 'stopped'
  | 'recovering'
  | 'running'
  | 'restricted'
  | 'failed'

export interface TraderRuntimeState {
  desired_state: TraderDesiredState
  runtime_status: TraderRuntimeStatus
  reason: string
  run_id: number
  run_strategy_id?: string
  // 兼容字段：由 desired_state/runtime_status 派生，仅在当前批次真正运行时为 true。
  is_running: boolean
}

// AI Trading相关类型
export interface TraderInfo {
  trader_id: string
  trader_name: string
  ai_model: string
  exchange_id?: string
  is_running?: boolean
  desired_state?: TraderDesiredState
  runtime_status?: TraderRuntimeStatus
  reason?: string
  run_id?: number
  run_strategy_id?: string
  // The strategy version the current run batch adopted (0 = never adopted).
  run_strategy_version?: number
  startup_warning?: string
  // A3-02/B4 P3-1: the update succeeded but the load-time start gate stopped
  // the trader; the UI must surface the reason instead of only "saved".
  start_blocked?: boolean
  last_stop_reason?: string
  warning?: string
  strategy_id?: string
  strategy_name?: string
  custom_prompt?: string
  system_prompt_template?: string
}

// Trader Configuration Data for View Modal
export interface TraderConfigData {
  trader_id?: string
  trader_name: string
  ai_model: string
  exchange_id: string
  strategy_id?: string // 策略ID
  strategy_name?: string // 策略名称
  is_cross_margin: boolean
  scan_interval_minutes: number
  initial_balance: number
  is_running: boolean
  desired_state?: TraderDesiredState
  runtime_status?: TraderRuntimeStatus
  reason?: string
  run_id?: number
  run_strategy_id?: string
  run_strategy_version?: number
  // 以下为旧版字段（向后兼容）
  btc_eth_leverage?: number
  altcoin_leverage?: number
  trading_symbols?: string
  custom_prompt?: string
  override_base_prompt?: boolean
  system_prompt_template?: string
}

// Position History Types
export interface HistoricalPosition {
  id: number
  trader_id: string
  exchange_id: string
  exchange_type: string
  symbol: string
  side: string
  quantity: number
  entry_quantity: number
  entry_price: number
  entry_order_id: string
  entry_time: string
  exit_price: number
  exit_order_id: string
  exit_time: string
  // realized_pnl 承载净额（Profit = 净额，Item #31 / A2）；以下字段给出毛额、费用与来源
  realized_pnl: number
  gross_pnl?: number
  net_pnl?: number
  entry_fee?: number
  exit_fee?: number
  funding_fee?: number
  funding_source?: string
  funding_checked_at?: number
  funding_note?: string
  pnl_source?: string
  fee_source?: string
  exit_source?: string
  open_decision_id?: number
  close_decision_id?: number
  stop_order_id?: string
  stop_order_source?: string
  entry_time_source?: string
  run_id?: string
  source?: string
  source_note?: string
  leverage_source?: string
  fee: number
  leverage: number
  status: string
  close_reason: string
  created_at: string
  updated_at: string
}

// Matches Go TraderStats struct exactly
export interface TraderStats {
  total_trades: number
  win_trades: number
  loss_trades: number
  win_rate: number
  profit_factor: number
  sharpe_ratio: number
  total_pnl: number
  total_gross: number
  total_fee: number
  zero_trades: number
  avg_win: number
  avg_loss: number
  max_drawdown_pct: number
  pnl_basis?: string
  run_id?: string
  // Item #31 / C2.1 R5：统计范围元数据
  trader_id?: string
  scope?: string // all_closed / run
  window_start_ms?: number
  window_end_ms?: number
  initial_balance?: number
  funding_recorded?: number
  funding_unavailable?: number
  funding_basis?: string
}

// Matches Go SymbolStats struct exactly
export interface SymbolStats {
  symbol: string
  total_trades: number
  win_trades: number
  win_rate: number
  total_pnl: number
  avg_pnl: number
  avg_hold_mins: number
}

// Matches Go DirectionStats struct exactly
export interface DirectionStats {
  side: string
  trade_count: number
  win_rate: number
  total_pnl: number
  avg_pnl: number
}

export interface PositionHistoryResponse {
  positions: HistoricalPosition[]
  stats: TraderStats | null
  symbol_stats: SymbolStats[]
  direction_stats: DirectionStats[]
}

// Grid Risk Information for frontend display
export interface GridRiskInfo {
  // Leverage info
  current_leverage: number
  effective_leverage: number
  recommended_leverage: number

  // Position info
  current_position: number
  max_position: number
  position_percent: number

  // Liquidation info
  liquidation_price: number
  liquidation_distance: number

  // Market state
  regime_level: string

  // Box state
  short_box_upper: number
  short_box_lower: number
  mid_box_upper: number
  mid_box_lower: number
  long_box_upper: number
  long_box_lower: number
  current_price: number

  // Breakout state
  breakout_level: string
  breakout_direction: string
}

// Start context & per-position handover contract (matches api/handler_trader.go
// and api/handler_trader_status.go verbatim).
export type HandoverChoice =
  | 'take_over'
  | 'manual_only'
  | 'add_protection'
  | 'close'

export type LifecycleRestrictionType = '' | 'manual_only' | 'no_touch'

export type PositionManagementRestriction = 'manual_only' | 'no_touch' | 'none'

export interface StartContextProtection extends ProtectionCoverageFields {
  status: ProtectionStatus | string
  stop_loss: number
  take_profit: number
  coverage_valid: boolean
  stop_loss_order_id?: string
  take_profit_order_id?: string
  readable: boolean
  reason?: string
}

export interface StartContextOrder {
  order_id: string
  side: string
  type: string
  price: number
  stop_price: number
  quantity: number
  reduce_only: boolean
  worst_case_exposure: number
}

export interface StartContextPermissions {
  visible: boolean
  manage: boolean
  add_risk: boolean
}

export interface StartContextRestriction {
  type: LifecycleRestrictionType
  until: number
  active: boolean
}

export interface StartContextHandover {
  candidate: boolean
  default: '' | HandoverChoice
  choices: HandoverChoice[]
}

export interface StartContextPosition {
  lifecycle_id: string
  revision: number
  symbol: string
  contract: string
  side: string
  quantity: number
  entry_price: number
  mark_price: number
  mark_time: number
  origin: string
  predecessor_trader_id?: string
  protection: StartContextProtection
  pending_orders: StartContextOrder[]
  permissions: StartContextPermissions
  restriction: StartContextRestriction
  handover: StartContextHandover
  exposure_known: boolean
  conflict_pending: boolean
  worst_case_exposure: number
}

export interface StartContextRisk {
  exposure_known: boolean
  add_risk_allowed: boolean
  blocked_reason?: string
  position_notional: number
  pending_worst_case_notional: number
  total_notional: number
  by_symbol: Record<string, number>
}

export interface StartContextStrategy {
  id: string
  version: number
}

export interface StartContextAccount {
  account_key: string
  exposure_known: boolean
  position_notional: number
  pending_worst_case_notional: number
  total_notional: number
  by_symbol: Record<string, number>
}

export interface StartContextResponse {
  trader_id: string
  context_id: string
  request_id: string
  created_at: number
  expires_at: number
  valid_for_seconds: number
  strategy: StartContextStrategy
  positions: StartContextPosition[]
  risk: StartContextRisk
  decisions_required: boolean
  account: StartContextAccount
  instance_generation?: number
  keeper_state?: KeeperState
  keeper_checked_at_ms?: number
  check_interval?: number
  keeper_reason?: string
  position_snapshot_known: boolean
  position_count: number
  pending_intents: number
  pending_stop_ops: number
  active_protection_replacements: number
  quiet_stopped: boolean
  protection_monitor_state?: KeeperMonitorState
  protection_alert_level?: '' | 'warning' | 'critical'
  protection_alert_message?: string
  alert_reasons: ProtectionIssue[]
}

export interface StartConfirmDecision {
  lifecycle_id: string
  choice: HandoverChoice
  stop_loss?: number
  take_profit?: number
}

export interface StartConfirmRequest {
  request_id: string
  context_id: string
  decisions: StartConfirmDecision[]
}

export interface StartConfirmOutcome {
  taken_over?: string[] | null
  manual_only?: string[] | null
  add_protection?: string[] | null
  close?: string[] | null
  unattributed?: string[] | null
  protection_results?: string[] | null
  close_results?: string[] | null
}

export type StartTraderResponse = TraderRuntimeState & {
  message?: string
  trader_id?: string
  context_id?: string
  request_id?: string
  run_id?: number
  strategy?: StartContextStrategy
  warnings?: string[]
  handover?: StartConfirmOutcome
}

export interface PositionManagementRequest {
  request_id: string
  restriction: PositionManagementRestriction
  until?: number
  expected_revision?: number
}

export interface PositionManagementResponse {
  lifecycle_id: string
  trader_id: string
  restriction: LifecycleRestrictionType
  restriction_until: number
  revision: number
  active: boolean
}

export interface ClosePositionRequest {
  account_key: string
  lifecycle_id: string
  lifecycle_revision: number
  quantity: number
  request_id: string
  symbol?: string
  side?: string
}

export interface ClosePositionResponse {
  message: string
  operation_id?: string
  stage?: string
  symbol?: string
  side?: string
  result?: Record<string, unknown>
}

export interface StateChangedInfo {
  reason: string
  contextId?: string
  message: string
}

// Stop, stop-operation query, and responsibility contracts (matches
// api/handler_trader.go, api/handler_exchange.go, store/stop_operation.go,
// and store/trader_stop.go verbatim).
export type StopOperationStatus = 'succeeded' | 'failed' | 'pending' | 'severe'

export interface StopCancelItem {
  action_id?: string
  operation_id?: string
  order_id: string
  symbol?: string
  side?: string
  price?: number
  quantity?: number
  status: string
  reason?: string
  [key: string]: unknown
}

export interface GridStopScope {
  operation_id?: string
  trader_id: string
  account_key?: string
  run_id: number
  grid_id?: string
  symbol?: string
  cancel_own_unfilled_risk_increasing_order_ids: string[]
  cancel_items: StopCancelItem[]
  keeps_positions: boolean
  keeps_protection: boolean
  in_flight_may_still_fill: boolean
  analysis_only?: boolean
  reasons?: string[]
  capability_reasons?: string[]
}

export interface StopEmergencyAction {
  kind: 'emergency_close_on_lost_stop' | (string & {})
  authorized: boolean
  description: string
}

export interface StopContextResponse extends TraderRuntimeState {
  trader_id: string
  operation_id: string
  in_flight_may_fill: boolean
  in_flight_warning: string
  emergency_actions: StopEmergencyAction[]
  positions_retained: boolean
  protection_retained: boolean
  grid_cancel_scope: GridStopScope | null
  cancel_changes_nothing: boolean
  run_strategy_version: number
}

export interface StopTraderRequest {
  request_id?: string
  run_id?: number
  cancel?: boolean
}

export interface StopOperationResult {
  operation_id: string
  trader_id: string
  status: StopOperationStatus
  reason: string
  run_id: number
  intent_written: boolean
  authority_revoked: boolean
  mark_written: boolean
  cancel_items: StopCancelItem[]
  created_at: number
  updated_at: number
}

export interface StopTraderCancelResponse {
  cancelled: true
  changed: false
  trader_id: string
  message: string
}

// Note: handleStopTrader merges addTraderRuntimeState after stopOperationResponse,
// so reason/run_id reflect the persisted trader row while already_stopped signals
// op.Reason === 'already_stopped'.
export interface StopTraderResponse
  extends StopOperationResult, TraderRuntimeState {
  message: string
  warning: string
  already_stopped?: boolean
  run_strategy_version: number
}

export interface ResponsibilityReport {
  open_position_lifecycles: number
  open_management_periods: number
  open_orders: number
  open_position_records: number
  pending_stop_operations: number
  stop_pending_marks: number
  active_run?: boolean
}

export const STOP_CONTRACT_ERROR_CODES = [
  'STOP_BATCH_CHANGED',
  'STOP_OPERATION_CONFLICT',
  'STOP_UNCONFIRMED',
  'STOP_SEVERE',
  'RESPONSIBILITY_PENDING',
  'REBIND_REQUIRES_STOP',
] as const

export type StopContractErrorCode = (typeof STOP_CONTRACT_ERROR_CODES)[number]

export type StopContractErrorInfo =
  | {
      code: 'STOP_BATCH_CHANGED'
      statusCode: 409
      message: string
      operation?: Partial<StopOperationResult>
    }
  | {
      code: 'STOP_OPERATION_CONFLICT'
      statusCode: 409
      message: string
    }
  | {
      code: 'STOP_UNCONFIRMED' | 'STOP_SEVERE'
      statusCode: 503
      message: string
      status?: 'pending' | 'severe'
      operation_id?: string
      intent_written: false
      authority_revoked: false
      mark_written?: boolean
      warning?: string
      operation?: Partial<StopOperationResult>
    }
  | {
      code: 'RESPONSIBILITY_PENDING'
      statusCode: 409
      message: string
      blocking: string[]
      responsibilities?: ResponsibilityReport
      trader_id?: string
    }
  | {
      code: 'REBIND_REQUIRES_STOP'
      statusCode: 409
      message: string
    }
