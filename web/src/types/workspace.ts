import type {
  ProtectionStatus,
  TraderDesiredState,
  TraderRuntimeStatus,
} from './trading'

export interface WorkspaceTraderSummary {
  trader_id: string
  trader_name: string
  is_running: boolean
  desired_state?: TraderDesiredState
  runtime_status?: TraderRuntimeStatus
  reason?: string
  run_id?: number
  run_strategy_id?: string
  ai_model: string
  exchange_id: string
  exchange_name: string
  shared_account: boolean
  strategy_id: string
  strategy_name: string
  total_equity: number | null
  total_pnl: number | null
  total_pnl_pct: number | null
  position_count: number
  margin_used_pct: number | null
  safe_mode: boolean
  safe_mode_reason?: string
  protection_alert_level?: string
  protection_alert_message?: string
  open_blocked: boolean
  open_block_reason?: string
  snapshot_available: boolean
  last_updated_at: string | null
}

export interface WorkspacePositionSummary {
  trader_id: string
  trader_name: string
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
  traders: WorkspaceTraderSummary[]
  total_equity: number
  total_pnl: number
  equity_available: boolean
  account_count: number
  running_count: number
  total_positions: number
  alert_count: number
  positions: WorkspacePositionSummary[]
}

export interface WorkspaceEquityPoint {
  timestamp: string
  total_equity: number
  total_pnl: number
  total_pnl_pct: number
  balance: number
}

export interface WorkspaceEquityHistoryBatchResponse {
  histories: Record<string, WorkspaceEquityPoint[]>
  count: number
  hours: number
  errors?: Record<string, string>
}

export interface WorkspaceFocusContext {
  view_mode: 'overview' | 'trader'
  trader_id?: string
  trader_name?: string
  strategy_id?: string
  strategy_name?: string
  active_symbol?: string
}

export interface AskNofxiPayload {
  prompt: string
  focus?: Partial<WorkspaceFocusContext>
  autoSend?: boolean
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
  | 'confirmed'
  | 'cancelled'
  | 'expired'
  | 'superseded'
  | 'failed'

export type ProposalOptionStyle = 'primary' | 'danger' | 'secondary'

export interface ProposalDiffItem {
  field: string
  label: string
  before: string
  after: string
}

export interface ProposalAffectedTrader {
  trader_id: string
  trader_name: string
  is_running: boolean
}

export interface ProposalOption {
  key: 'confirm' | 'apply_shared' | 'fork_for_trader' | 'cancel' | string
  label: string
  description?: string
  style?: ProposalOptionStyle
  target_trader_id?: string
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
  title: string
  summary: string
  diff: ProposalDiffItem[]
  affected_traders: ProposalAffectedTrader[]
  warnings?: string[]
  options: ProposalOption[]
  expires_at: string
  status: ProposalStatus
  // Present on every server card; absent on cards cached before this contract.
  channel?: string
  session_generation?: number
  task_id?: string
  object_type?: string
  object_id?: string
  object_version?: number
  risk?: string
  data_reliability?: string
  parameter_digest?: string
}

export interface ProposalExecutionResult {
  proposal_id: string
  status: ProposalStatus
  action_kind: string
  option?: string
  message: string
  warnings?: string[]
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

export interface AgentToolCallTrace {
  name: string
  status: 'running' | 'completed'
  count?: number
}

export interface MessageActionProposal extends ActionProposal {
  resolutionMessage?: string
  resolutionWarnings?: string[]
  resolvedOption?: string
  errorMessage?: string
  alreadyResolved?: boolean
  alreadyProcessed?: boolean
  stale?: boolean
}
