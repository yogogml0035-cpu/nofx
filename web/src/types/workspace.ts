import type {
  KeeperState,
  ProtectionCoverageFields,
  ProtectionIssue,
  ProtectionMonitorHealth,
  ProtectionStatus,
  TraderDesiredState,
  TraderRuntimeStatus,
} from './trading'

export interface WorkspaceContributionGap {
  code: string
  evidence_id: string
  message?: string
}

export interface WorkspaceContributionAmount {
  present: boolean
  complete: boolean
  amount_known: boolean
  state: string
  net: string | null
  known_subtotal: string
  pending_review?: boolean
  gaps: WorkspaceContributionGap[]
}

export interface WorkspaceAccountCoverage {
  covered: number
  total: number
  account_count: number
  coverage: string
  cold_start_fallback: boolean
  unverified: number
}

export interface WorkspaceCompleteness {
  complete: boolean
  known_subtotal: string
  pending_review: boolean
  gaps: WorkspaceContributionGap[]
}

export interface WorkspaceConservation {
  account_key: string
  complete: boolean
  expected_net?: string
  classified_net?: string
  difference?: string
  gaps?: WorkspaceContributionGap[]
}

export type WorkspaceProtectionMonitorState =
  | ProtectionMonitorHealth['state']
  | 'unmonitored'
  | 'unknown'

export interface WorkspaceTraderSummary {
  trader_id: string
  trader_name: string
  is_running: boolean
  desired_state?: TraderDesiredState
  runtime_status?: TraderRuntimeStatus
  reason?: string
  restricted_impact?: string
  ai_model: string
  exchange_id: string
  exchange_name: string
  shared_account: boolean
  strategy_id: string
  strategy_name: string
  present: boolean
  amount_known: boolean
  state: string
  net: string | null
  known_subtotal: string
  complete: boolean
  pending_review: boolean
  gaps: WorkspaceContributionGap[]
  return?: number
  position_count: number
  safe_mode: boolean
  safe_mode_reason?: string
  protection_monitor_state?: WorkspaceProtectionMonitorState
  protection_alert_level?: string
  protection_alert_message?: string
  open_blocked: boolean
  open_block_reason?: string
  instance_generation?: number
  keeper_state?: KeeperState
  keeper_checked_at_ms?: number
  check_interval?: number
  keeper_reason?: string
  position_snapshot_known: boolean
  pending_intents: number
  pending_stop_ops: number
  active_protection_replacements: number
  quiet_stopped: boolean
  alert_reasons: ProtectionIssue[]
}

export interface WorkspacePositionSummary extends ProtectionCoverageFields {
  lifecycle_id?: string
  account_key?: string
  trader_id: string
  trader_name: string
  exchange_id?: string
  exchange_name?: string
  shared_account?: boolean
  management_status?: 'trader' | 'manual' | 'pending'
  manual?: boolean
  pending?: boolean
  origin?: string
  symbol: string
  side: string
  quantity: number
  entry_price: number
  leverage: number
  entry_time: number
  protection_status: ProtectionStatus
  protection_coverage_valid?: boolean
  protection_captured_at_ms?: number
  protection_stale_after_ms?: number
  protection_reason?: string
  stop_loss: number
  take_profit: number
  entry_reason?: string
  invalidation?: string
}

export interface WorkspaceSummary {
  from: string
  to: string
  hours: number
  revision: number
  account_coverage: WorkspaceAccountCoverage
  trader_contribution: WorkspaceContributionAmount
  known_unattributed: WorkspaceContributionAmount
  manual_only: WorkspaceContributionAmount
  manual_independent: WorkspaceContributionAmount
  completeness: WorkspaceCompleteness
  conservation: WorkspaceConservation[]
  traders: WorkspaceTraderSummary[]
  total_equity: number
  total_pnl: number
  equity_available: boolean
  account_count: number
  running_count: number
  total_positions: number
  managed_position_count: number
  manual_position_count: number
  pending_position_count: number
  alert_count: number
  recovery_attention_needed?: boolean
  positions: WorkspacePositionSummary[]
}

export interface WorkspaceContributionPoint {
  timestamp: string
  net: string
}

export interface WorkspaceContributionSegment {
  start: string
  end: string
  account_key?: string
  exchange_id?: string
  exchange_name?: string
  shared_account: boolean
  complete: boolean
  amount_known: boolean
  state: string
  net: string
  known_subtotal: string
  gaps: WorkspaceContributionGap[]
  points: WorkspaceContributionPoint[]
}

export interface WorkspaceTraderContributionSeries {
  trader_id: string
  trader_name: string
  exchange_id?: string
  exchange_name?: string
  shared_account: boolean
  complete: boolean
  amount_known: boolean
  state: string
  net: string | null
  known_subtotal: string
  return?: number
  start: string | null
  end: string | null
  gaps: WorkspaceContributionGap[]
  segments: WorkspaceContributionSegment[]
}

export interface WorkspaceEquityHistoryBatchResponse {
  from: string
  to: string
  hours: number
  revision: number
  count: number
  complete: boolean
  known_subtotal: string
  pending_review: boolean
  gaps: WorkspaceContributionGap[]
  traders: Record<string, WorkspaceTraderContributionSeries>
}

// Recovery & multi-flag conflict contract (ticket 31 wires GET /api/workspace/recovery
// and the explicit conflict-resolution stop endpoint; OpenSpec D9/A2c/C3d/C3e).
export interface WorkspaceRecoveryCandidate {
  trader_id: string
  trader_name: string
  desired_state: TraderDesiredState
  runtime_status: TraderRuntimeStatus
  run_strategy_version?: number
  reason?: string
}

export interface WorkspaceRecoveryConflict {
  account_key: string
  exchange_name?: string
  conflict_kind:
    | 'multiple_desired_running'
    | 'legacy_flag_conflict'
    | 'version_unverified'
    | (string & {})
  reason: string
  impact?: string
  autonomous_writes_paused: boolean
  candidates: WorkspaceRecoveryCandidate[]
}

export interface WorkspaceRecoveryItem {
  trader_id: string
  trader_name?: string
  account_key?: string
  phase: string
  runtime_status: TraderRuntimeStatus
  reason: string
  impact?: string
  restricted_actions?: string[]
}

export interface WorkspaceRecoveryResponse {
  status: 'ready' | 'recovering' | 'restricted' | 'failed' | (string & {})
  restricted_count: number
  failed_count: number
  conflict_count: number
  pending_count: number
  items: WorkspaceRecoveryItem[]
  conflicts: WorkspaceRecoveryConflict[]
}

export interface WorkspaceRecoveryResolveRequest {
  account_key: string
  keep_trader_id?: string | null
  stop_trader_ids: string[]
  request_id: string
}

export interface WorkspaceRecoveryResolveResponse {
  account_key: string
  kept_trader_id?: string | null
  stopped_trader_ids: string[]
  status: string
  message?: string
}

export interface WorkspaceFocusContext {
  view_mode: 'overview' | 'trader'
  trader_id?: string
  trader_name?: string
  strategy_id?: string
  strategy_name?: string
  active_symbol?: string
}

import type { AgentPositionRef } from '../lib/api/agent'

export interface PositionDraftTarget {
  traderId: string
  traderName?: string
  symbol: string
  side: 'long' | 'short'
  positionRef: AgentPositionRef
  quantity?: string | number
}

export interface PositionRefIssue {
  kind: 'stale' | 'not_found' | 'invalid'
  params?: Record<string, unknown>
}

export interface AskNofxiPayload {
  prompt: string
  focus?: Partial<WorkspaceFocusContext>
  target?: PositionDraftTarget
}

export interface WorkspaceCopilotSlotProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  focusContext: WorkspaceFocusContext
  hasTraders?: boolean
  pendingAsk: AskNofxiPayload | null
  onConsumePendingAsk: () => void
  onRefreshScopes: (scopes: string[]) => Promise<void> | void
}

export type ProposalStatus =
  | 'pending'
  | 'executing'
  | 'confirmed'
  | 'cancelled'
  | 'expired'
  | 'superseded'
  | 'failed'

export type ProposalOptionStyle = 'primary' | 'danger' | 'secondary'

export interface ProposalDiffItem {
  field: string
  before: string
  after: string
  unit?: string
}

export interface ProposalWarning {
  code: string
  params: Record<string, unknown>
}

export interface ProposalAffectedTrader {
  trader_id: string
  trader_name: string
  is_running: boolean
  desired_state?: TraderDesiredState
  runtime_status?: TraderRuntimeStatus
}

export interface ProposalOption {
  key:
    | 'confirm'
    | 'confirm_large'
    | 'apply_shared'
    | 'fork_for_trader'
    | 'cancel'
    | string
  style?: ProposalOptionStyle
  target_trader_id?: string
  target_trader_name?: string
}

export interface ManualAccountChoice {
  exchange_id: string
  exchange: string
  name: string
  account_name: string
  testnet: boolean
}

export interface ManualAccountClarification {
  status: 'account_clarification_required'
  requires_account_selection: boolean
  message: string
  accounts: ManualAccountChoice[]
}

export type AgentToolState =
  | 'running'
  | 'completed'
  | 'failed'
  | 'unknown'
  | 'pending_confirmation'

export interface AgentToolCallTrace {
  call_id: string
  kind: string
  state: AgentToolState
  target_label?: string
  account_choices?: ManualAccountChoice[]
}

export interface ProposalAccountContext {
  account_label?: string
  testnet?: boolean
}

export interface ActionProposal {
  proposal_id: string
  action_kind:
    | 'strategy.create'
    | 'strategy.update'
    | 'strategy.delete'
    | 'trader.create'
    | 'trader.update'
    | 'trader.start'
    | 'trader.stop'
    | 'trader.delete'
    | 'trade.execute'
    | string
  target_name: string
  diff: ProposalDiffItem[]
  affected_traders: ProposalAffectedTrader[]
  warnings: ProposalWarning[]
  options: ProposalOption[]
  expires_at: string
  created_at?: string
  status: ProposalStatus
  channel?: string
  session_generation?: number
  task_id?: string
  object_type?: string
  object_id?: string
  object_version?: number
  risk?: string
  code?: string
  params?: Record<string, unknown>
  result?: ProposalExecutionResultPayload
  account_contexts?: Record<string, ProposalAccountContext>
}

export interface ProposalExecutionResult {
  proposal_id: string
  status: ProposalStatus
  action_kind: string
  option?: string
  code?: string
  params?: Record<string, unknown>
  warnings?: ProposalWarning[]
  result?: ProposalExecutionResultPayload
  refresh_scopes?: string[]
  operation_id?: string
  stage?: string
  processed_at?: number
  already_processed?: boolean
}

export interface ProposalExecutionResultPayload {
  initial_balance_reset?: boolean
  start_blocked?: boolean
  last_stop_reason?: string
  [key: string]: unknown
}

export interface MessageActionProposal extends ActionProposal {
  resolutionWarnings?: ProposalWarning[]
  resolvedOption?: string
  operationId?: string
  stage?: string
  resultPayload?: ProposalExecutionResultPayload
  stopOutcomeKind?: 'success' | 'warning' | 'error'
  stopPolling?: boolean
  stopTargetTraderId?: string
  stopPollAttempts?: number
  errorCode?: string
  reasonParams?: Record<string, unknown>
  reconcileRequired?: boolean
  alreadyResolved?: boolean
  alreadyProcessed?: boolean
  stale?: boolean
  invalidated?: boolean
  clearEpoch?: number
  boundTargetTraderId?: string
  rechecking?: boolean
  recheckNotice?: 'failed' | 'not_found'
  hasLocalError?: boolean
}
