import type {
  ActionProposal,
  AgentToolState,
  ManualAccountChoice,
  ProposalAffectedTrader,
  ProposalDiffItem,
  ProposalExecutionResult,
  ProposalExecutionResultPayload,
  ProposalOption,
  ProposalStatus,
  ProposalWarning,
  TraderDesiredState,
  TraderRuntimeStatus,
  WorkspaceFocusContext,
} from '../../types'
import type {
  AgentSessionResponse,
  AgentTaskEvent,
  AgentTaskEventsResponse,
  AgentTaskSnapshot,
  AgentTaskSnapshotTool,
  AgentTaskState,
  AgentTaskStreamFrame,
  AgentTaskSummary,
  CancelAgentTaskResponse,
  ClearAgentSessionResponse,
  CreateAgentTaskPayload,
  CreateAgentTaskResponse,
} from '../../types/agent'
import { API_BASE, getAuthHeaders } from './helpers'

export interface ConfirmAgentProposalPayload {
  option?: string
  target_trader_id?: string
  lang?: 'zh' | 'en'
  session_version: number
}

export interface CancelAgentProposalPayload {
  lang?: 'zh' | 'en'
  session_version: number
}

export interface AgentRequestOptions {
  token?: string | null
  signal?: AbortSignal
}

export interface AgentPositionRef {
  position_side: 'long' | 'short'
  lifecycle_id: string
  revision: number
}

export type CreateAgentTaskRequest = Omit<
  CreateAgentTaskPayload,
  'workspace_context'
> & {
  workspace_context?: WorkspaceFocusContext & {
    position_ref?: AgentPositionRef
  }
}

export const POSITION_REF_STALE_CODE = 'POSITION_REF_STALE'
export const PROPOSAL_TARGET_REQUIRED_CODE = 'PROPOSAL_TARGET_REQUIRED'

export interface SubscribeAgentTaskEventsParams {
  taskId: string
  lastEventId?: number
  token?: string | null
  signal?: AbortSignal
  onFrame: (frame: AgentTaskStreamFrame) => void
  onHeartbeat?: () => void
}

export class AgentApiError extends Error {
  readonly status: number
  readonly code?: string
  readonly proposal?: ActionProposal
  readonly params?: Record<string, unknown>
  readonly operationId?: string

  constructor(
    message: string,
    status: number,
    code?: string,
    proposal?: ActionProposal,
    params?: Record<string, unknown>,
    operationId?: string
  ) {
    super(message)
    this.name = 'AgentApiError'
    this.status = status
    this.code = code
    this.proposal = proposal
    this.params = params
    this.operationId = operationId
  }
}

export function isAgentApiError(err: unknown): err is AgentApiError {
  return err instanceof AgentApiError
}

export function isModelGateError(err: unknown): boolean {
  return (
    isAgentApiError(err) &&
    (err.code === 'MODEL_NOT_CONFIGURED' || err.code === 'MODEL_UNAVAILABLE')
  )
}

export function isPositionRefStaleError(err: unknown): err is AgentApiError {
  return (
    isAgentApiError(err) &&
    err.status === 409 &&
    err.code === POSITION_REF_STALE_CODE
  )
}

export function isProposalTargetRequiredError(
  err: unknown
): err is AgentApiError {
  return (
    isAgentApiError(err) &&
    err.status === 400 &&
    err.code === PROPOSAL_TARGET_REQUIRED_CODE
  )
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function readString(value: unknown, fallback = ''): string {
  return typeof value === 'string' ? value : fallback
}

function readStringArray(value: unknown): string[] | undefined {
  if (!Array.isArray(value)) return undefined
  const out = value
    .filter((item): item is string => typeof item === 'string')
    .map((item) => item.trim())
    .filter(Boolean)
  return out.length > 0 ? out : undefined
}

export function parseProposalStatus(value: unknown): ProposalStatus | null {
  if (
    value === 'pending' ||
    value === 'executing' ||
    value === 'confirmed' ||
    value === 'cancelled' ||
    value === 'expired' ||
    value === 'superseded' ||
    value === 'failed'
  ) {
    return value
  }
  return null
}

export function parseToolState(value: unknown): AgentToolState {
  if (
    value === 'running' ||
    value === 'completed' ||
    value === 'failed' ||
    value === 'unknown' ||
    value === 'pending_confirmation'
  ) {
    return value
  }
  return 'unknown'
}

function capRunes(value: string, maxRunes: number): string {
  return Array.from(value).slice(0, maxRunes).join('')
}

function scalarValue(value: unknown): string | number | boolean | undefined {
  if (typeof value === 'string') return capRunes(value.trim(), 200)
  if (typeof value === 'boolean') return value
  if (typeof value === 'number' && Number.isFinite(value)) return value
  return undefined
}

const SAFE_PARAM_KEYS = new Set([
  'occupant_name', 'with_positions', 'reason_key', 'safe_reason',
  'other_trader_name', 'count', 'notional', 'unit', 'field',
  'before', 'after', 'basis', 'symbol', 'kind', 'trader_name',
  'lifecycle_id', 'revision', 'current_revision', 'tag', 'order_ids',
])

export function sanitizeProposalParams(value: unknown): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  if (!isRecord(value)) return out
  for (const [k, v] of Object.entries(value)) {
    if (!SAFE_PARAM_KEYS.has(k)) continue
    if (k === 'order_ids') {
      if (!Array.isArray(v)) continue
      const ids = v
        .filter((x): x is string => typeof x === 'string')
        .map((x) => capRunes(x.trim(), 64))
        .filter(Boolean)
        .slice(0, 50)
      if (ids.length > 0) out[k] = ids
      continue
    }
    const sv = scalarValue(v)
    if (sv !== undefined) out[k] = sv
  }
  return out
}

const SAFE_RESULT_SCALARS = new Set([
  'operation_id', 'object_type', 'object_id', 'trader_id', 'strategy_id',
  'exchange_id', 'forked', 'version', 'initial_balance_reset', 'start_blocked',
  'last_stop_reason', 'desired_state', 'runtime_status', 'name', 'action',
  'symbol', 'side', 'quantity', 'estimated_notional', 'large_order_confirmed',
  'order_id', 'filled_quantity', 'fill_price', 'contracts', 'remaining_quantity',
  'requested_quantity', 'lifecycle_id', 'lifecycle_revision', 'lifecycle_closed',
  'risk_source', 'protection_status', 'protection_known', 'stop_loss', 'take_profit',
  'status', 'run_id', 'intent_written', 'authority_revoked', 'mark_written',
  'already_stopped', 'in_flight_cancel_risk', 'in_flight_may_fill', 'reason',
  'expected_run_id',
])

const REMAINING_KEYS = new Set([
  'quantity_known', 'remaining_quantity', 'filled_quantity', 'quantity',
])
const VERIFICATION_KEYS = new Set([
  'checked', 'resent', 'position_attribution', 'orders_readable',
  'open_orders_count', 'positions_readable', 'matching_positions', 'matching_quantity',
])
const PROTECTION_KEYS = new Set([
  'status', 'known', 'coverage_valid', 'stop_loss', 'take_profit',
  'stop_loss_order_id', 'take_profit_order_id',
])
const EMERGENCY_KEYS = new Set([
  'resent', 'stage', 'operation_id', 'order_id', 'status',
])
const TRADER_KEYS = new Set([
  'id', 'name', 'ai_model_id', 'exchange_id', 'strategy_id', 'initial_balance',
  'scan_interval_minutes', 'desired_state', 'runtime_status', 'reason', 'run_id',
  'run_strategy_id', 'is_running', 'is_cross_margin',
])
const CANCEL_ITEM_KEYS = new Set(['order_id', 'symbol', 'status'])

function sanitizeSubRecord(
  value: unknown,
  allowed: Set<string>
): Record<string, unknown> {
  if (!isRecord(value)) return {}
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(value)) {
    if (!allowed.has(k)) continue
    const sv = scalarValue(v)
    if (sv !== undefined) out[k] = sv
  }
  return out
}

export function sanitizeProposalResult(
  value: unknown
): ProposalExecutionResultPayload | undefined {
  if (!isRecord(value)) return undefined
  const out: ProposalExecutionResultPayload = {}
  for (const [k, v] of Object.entries(value)) {
    if (SAFE_RESULT_SCALARS.has(k)) {
      const sv = scalarValue(v)
      if (sv !== undefined) out[k] = sv
      continue
    }
    if (k === 'stage' || k === 'code') {
      if (typeof v === 'string' && v.trim()) out[k] = capRunes(v.trim(), 80)
      continue
    }
    if (k === 'refresh_scopes' && Array.isArray(v)) {
      const scopes = v
        .filter((x): x is string => typeof x === 'string' && x.trim() !== '')
        .map((x) => x.trim())
      if (scopes.length > 0) out[k] = scopes
      continue
    }
    if (k === 'remaining' || k === 'verification' || k === 'protection' || k === 'trader' || k === 'emergency_close') {
      const keys =
        k === 'remaining'
          ? REMAINING_KEYS
          : k === 'verification'
            ? VERIFICATION_KEYS
            : k === 'protection'
              ? PROTECTION_KEYS
              : k === 'trader'
                ? TRADER_KEYS
                : EMERGENCY_KEYS
      const sub = sanitizeSubRecord(v, keys)
      if (Object.keys(sub).length > 0) out[k] = sub
      continue
    }
    if (k === 'cancel_items' && Array.isArray(v)) {
      const items = v
        .map((item) => sanitizeSubRecord(item, CANCEL_ITEM_KEYS))
        .filter((sub) => Object.keys(sub).length > 0)
      out[k] = items
    }
  }
  return out
}

export function parseProposalWarnings(
  value: unknown
): ProposalWarning[] | undefined {
  if (!Array.isArray(value)) return undefined
  const out: ProposalWarning[] = []
  for (const item of value) {
    if (!isRecord(item)) continue
    const code = readString(item.code).trim()
    if (!code) continue
    out.push({ code, params: sanitizeProposalParams(item.params) })
  }
  return out
}

export function parseAccountChoices(
  value: unknown
): ManualAccountChoice[] | undefined {
  if (!Array.isArray(value)) return undefined
  const out: ManualAccountChoice[] = []
  for (const item of value) {
    if (!isRecord(item)) continue
    const exchangeId = readString(item.exchange_id).trim()
    if (!exchangeId) continue
    out.push({
      exchange_id: exchangeId,
      exchange: readString(item.exchange),
      name: readString(item.name),
      account_name: readString(item.account_name),
      testnet: item.testnet === true,
    })
  }
  return out.length > 0 ? out : undefined
}

function parseOptionStyle(value: unknown): ProposalOption['style'] {
  if (value === 'primary' || value === 'danger' || value === 'secondary') {
    return value
  }
  return undefined
}

function parseTraderDesiredState(
  value: unknown
): TraderDesiredState | undefined {
  if (value === 'running' || value === 'stopped') {
    return value
  }
  return undefined
}

function parseTraderRuntimeStatus(
  value: unknown
): TraderRuntimeStatus | undefined {
  if (
    value === 'stopped' ||
    value === 'recovering' ||
    value === 'running' ||
    value === 'restricted' ||
    value === 'failed'
  ) {
    return value
  }
  return undefined
}

export function parseActionProposal(raw: unknown): ActionProposal | null {
  if (!isRecord(raw)) return null
  const proposalId = readString(raw.proposal_id).trim()
  const status = parseProposalStatus(raw.status)
  if (!proposalId || !status) return null

  const diff: ProposalDiffItem[] = Array.isArray(raw.diff)
    ? raw.diff.filter(isRecord).map((item) => {
        const d: ProposalDiffItem = {
          field: readString(item.field),
          before: readString(item.before),
          after: readString(item.after),
        }
        const unit = readString(item.unit)
        if (unit) d.unit = unit
        return d
      })
    : []

  const affectedTraders: ProposalAffectedTrader[] = Array.isArray(
    raw.affected_traders
  )
    ? raw.affected_traders.filter(isRecord).map((item) => {
        const trader: ProposalAffectedTrader = {
          trader_id: readString(item.trader_id),
          trader_name: readString(item.trader_name),
          is_running: Boolean(item.is_running),
        }
        const desiredState = parseTraderDesiredState(item.desired_state)
        if (desiredState) trader.desired_state = desiredState
        const runtimeStatus = parseTraderRuntimeStatus(item.runtime_status)
        if (runtimeStatus) trader.runtime_status = runtimeStatus
        return trader
      })
    : []

  const options: ProposalOption[] = Array.isArray(raw.options)
    ? raw.options
        .filter(isRecord)
        .map((item) => {
          const opt: ProposalOption = { key: readString(item.key) }
          const style = parseOptionStyle(item.style)
          if (style) opt.style = style
          const targetTraderId = readString(item.target_trader_id)
          if (targetTraderId) opt.target_trader_id = targetTraderId
          const targetTraderName = readString(item.target_trader_name)
          if (targetTraderName) opt.target_trader_name = targetTraderName
          return opt
        })
        .filter((opt) => opt.key.length > 0)
    : []

  const proposal: ActionProposal = {
    proposal_id: proposalId,
    action_kind: readString(raw.action_kind),
    target_name: readString(raw.target_name),
    diff,
    affected_traders: affectedTraders,
    warnings: parseProposalWarnings(raw.warnings) ?? [],
    options,
    expires_at: readString(raw.expires_at),
    status,
    params: sanitizeProposalParams(raw.params),
  }
  const createdAt = readString(raw.created_at)
  if (createdAt) proposal.created_at = createdAt
  const channel = readString(raw.channel)
  if (channel) proposal.channel = channel
  if (typeof raw.session_generation === 'number') {
    proposal.session_generation = raw.session_generation
  }
  const objectType = readString(raw.object_type)
  if (objectType) proposal.object_type = objectType
  const objectId = readString(raw.object_id)
  if (objectId) proposal.object_id = objectId
  if (typeof raw.object_version === 'number') {
    proposal.object_version = raw.object_version
  }
  const risk = readString(raw.risk)
  if (risk) proposal.risk = risk
  const taskId = readString(raw.task_id)
  if (taskId) proposal.task_id = taskId
  const code = readString(raw.code).trim()
  if (code) proposal.code = code
  const result = sanitizeProposalResult(raw.result)
  if (result && Object.keys(result).length > 0) proposal.result = result
  if (isRecord(raw.account_contexts)) {
    const out: Record<string, { account_label?: string; testnet?: boolean }> = {}
    for (const [k, v] of Object.entries(raw.account_contexts)) {
      if (!k || !isRecord(v)) continue
      const entry: { account_label?: string; testnet?: boolean } = {}
      const label = readString(v.account_label).trim()
      if (label) entry.account_label = capRunes(label, 120)
      if (typeof v.testnet === 'boolean') entry.testnet = v.testnet
      if (Object.keys(entry).length > 0) out[k] = entry
    }
    if (Object.keys(out).length > 0) proposal.account_contexts = out
  }
  return proposal
}

function parseExecutionResult(raw: unknown): ProposalExecutionResult {
  if (!isRecord(raw)) {
    throw new AgentApiError('Invalid proposal response', 502, 'INVALID_PROPOSAL_STATUS')
  }
  const status = parseProposalStatus(raw.status)
  if (!status) {
    throw new AgentApiError('Invalid proposal response', 502, 'INVALID_PROPOSAL_STATUS')
  }
  const result: ProposalExecutionResult = {
    proposal_id: readString(raw.proposal_id).trim(),
    status,
    action_kind: readString(raw.action_kind),
  }
  const option = readString(raw.option)
  if (option) result.option = option
  const code = readString(raw.code).trim()
  if (code) result.code = code
  if (isRecord(raw.params)) result.params = sanitizeProposalParams(raw.params)
  const warnings = parseProposalWarnings(raw.warnings)
  if (warnings && warnings.length > 0) result.warnings = warnings
  const resultMap = sanitizeProposalResult(raw.result)
  if (resultMap && Object.keys(resultMap).length > 0) result.result = resultMap
  const refreshScopes = readStringArray(raw.refresh_scopes)
  if (refreshScopes) result.refresh_scopes = refreshScopes
  const operationId = readString(raw.operation_id)
  if (operationId) result.operation_id = operationId
  const stage = readString(raw.stage)
  if (stage) result.stage = stage
  if (typeof raw.processed_at === 'number') {
    result.processed_at = raw.processed_at
  }
  if (raw.already_processed === true) result.already_processed = true
  return result
}

function getAgentRequestHeaders(
  token?: string | null,
  lang?: 'zh' | 'en'
): Record<string, string> {
  const headers = getAuthHeaders()
  if (token !== undefined) {
    const trimmed = token?.trim()
    if (trimmed) {
      headers.Authorization = `Bearer ${trimmed}`
    } else {
      delete headers.Authorization
    }
  }
  if (lang) {
    headers['Accept-Language'] = lang
  }
  return headers
}

function cleanWorkspaceContext(
  ctx?: WorkspaceFocusContext & { position_ref?: AgentPositionRef }
): (WorkspaceFocusContext & { position_ref?: AgentPositionRef }) | undefined {
  if (!ctx) return undefined
  const out: WorkspaceFocusContext & { position_ref?: AgentPositionRef } = {
    view_mode: ctx.view_mode,
  }
  if (ctx.trader_id) out.trader_id = ctx.trader_id
  if (ctx.trader_name) out.trader_name = ctx.trader_name
  if (ctx.strategy_id) out.strategy_id = ctx.strategy_id
  if (ctx.strategy_name) out.strategy_name = ctx.strategy_name
  if (ctx.active_symbol) out.active_symbol = ctx.active_symbol
  if (ctx.position_ref !== undefined) out.position_ref = ctx.position_ref
  return out
}

async function readAgentError(res: Response): Promise<AgentApiError> {
  let record: Record<string, unknown> | null = null
  try {
    const parsed: unknown = await res.json()
    record = isRecord(parsed) ? parsed : null
  } catch {
    record = null
  }
  const message = `Request failed (${res.status})`
  const code = record ? readString(record.code).trim() || undefined : undefined
  let proposal: ActionProposal | undefined
  if (
    record &&
    code !== 'PROPOSAL_ALREADY_RESOLVED' &&
    code !== 'PROPOSAL_EXPIRED'
  ) {
    proposal = parseActionProposal(record.proposal) ?? undefined
  }
  const params =
    record && isRecord(record.params)
      ? sanitizeProposalParams(record.params)
      : undefined
  const operationId = record ? readString(record.operation_id).trim() || undefined : undefined
  return new AgentApiError(message, res.status, code, proposal, params, operationId)
}

function parseAgentTaskState(value: unknown): AgentTaskState {
  switch (value) {
    case 'queued':
    case 'running':
    case 'completed':
    case 'failed':
    case 'interrupted':
    case 'cancelled':
      return value
    default:
      return 'queued'
  }
}

function parseAgentTaskSummary(raw: unknown): AgentTaskSummary | null {
  if (!isRecord(raw)) return null
  const taskId = readString(raw.task_id).trim()
  if (!taskId) return null
  const summary: AgentTaskSummary = {
    task_id: taskId,
    state: parseAgentTaskState(raw.state),
    session_version:
      typeof raw.session_version === 'number' ? raw.session_version : 0,
    cancel_requested: raw.cancel_requested === true,
    last_seq: typeof raw.last_seq === 'number' ? raw.last_seq : 0,
    model_id: readString(raw.model_id),
    created_at: readString(raw.created_at),
    updated_at: readString(raw.updated_at),
  }
  const terminalReason = readString(raw.terminal_reason)
  if (terminalReason) summary.terminal_reason = terminalReason
  const terminalCommittedAt = readString(raw.terminal_committed_at)
  if (terminalCommittedAt) summary.terminal_committed_at = terminalCommittedAt
  return summary
}

function parseAgentTaskEvent(raw: unknown): AgentTaskEvent | null {
  if (!isRecord(raw)) return null
  if (typeof raw.seq !== 'number') return null
  return {
    task_id: readString(raw.task_id),
    seq: raw.seq,
    attempt: typeof raw.attempt === 'number' ? raw.attempt : 0,
    source_seq: typeof raw.source_seq === 'number' ? raw.source_seq : 0,
    type: readString(raw.type),
    payload:
      typeof raw.payload === 'string'
        ? raw.payload
        : JSON.stringify(raw.payload ?? {}),
    size_bytes: typeof raw.size_bytes === 'number' ? raw.size_bytes : 0,
    created_at: readString(raw.created_at),
  }
}

function parseAgentTaskSnapshot(raw: unknown): AgentTaskSnapshot | undefined {
  if (!isRecord(raw)) return undefined
  const steps = Array.isArray(raw.steps)
    ? raw.steps.filter(isRecord).map((step) => ({
        seq: typeof step.seq === 'number' ? step.seq : 0,
        type: readString(step.type),
      }))
    : undefined
  const tools = Array.isArray(raw.tools)
    ? raw.tools
        .filter(isRecord)
        .map((tool) => {
          const callId = readString(tool.call_id).trim()
          if (!callId) return null
          const item: AgentTaskSnapshotTool = {
            seq: typeof tool.seq === 'number' ? tool.seq : 0,
            call_id: callId,
            kind: readString(tool.kind).trim() || 'other',
            state: parseToolState(tool.state),
          }
          const targetLabel = readString(tool.target_label).trim()
          if (targetLabel) item.target_label = targetLabel
          const choices = parseAccountChoices(tool.account_choices)
          if (choices) item.account_choices = choices
          return item
        })
        .filter((item): item is NonNullable<typeof item> => item !== null)
    : undefined
  let proposals: Array<{ proposal_id: string }> | undefined
  if (Array.isArray(raw.proposals)) {
    const seen = new Set<string>()
    proposals = []
    for (const item of raw.proposals) {
      if (!isRecord(item)) continue
      const pid = readString(item.proposal_id).trim()
      if (!pid || seen.has(pid)) continue
      seen.add(pid)
      proposals.push({ proposal_id: pid })
    }
  }
  return {
    task_id: readString(raw.task_id),
    state: parseAgentTaskState(raw.state),
    terminal_reason: readString(raw.terminal_reason) || undefined,
    text: readString(raw.text),
    steps,
    tools,
    proposals,
    prompt_tokens:
      typeof raw.prompt_tokens === 'number' ? raw.prompt_tokens : 0,
    completion_tokens:
      typeof raw.completion_tokens === 'number' ? raw.completion_tokens : 0,
    event_count: typeof raw.event_count === 'number' ? raw.event_count : 0,
    last_seq: typeof raw.last_seq === 'number' ? raw.last_seq : 0,
  }
}

function parseTaskStreamFrame(
  eventName: string,
  rawId: string,
  rawData: string
): AgentTaskStreamFrame | null {
  let parsed: unknown
  try {
    parsed = JSON.parse(rawData)
  } catch {
    return null
  }
  if (!isRecord(parsed)) return null

  const idNum =
    rawId && /^\d+$/.test(rawId) ? Number.parseInt(rawId, 10) : undefined
  const sessionVersion =
    typeof parsed.session_version === 'number' ? parsed.session_version : 0

  if (eventName === 'session_expired') {
    return {
      type: 'session_expired',
      task_id: readString(parsed.task_id),
      session_version:
        typeof parsed.session_version === 'number'
          ? parsed.session_version
          : undefined,
      code: readString(parsed.code) || 'SESSION_EXPIRED',
    }
  }

  if (eventName === 'snapshot') {
    const snapshot = parseAgentTaskSnapshot(parsed.snapshot)
    if (!snapshot) return null
    const seq = typeof parsed.seq === 'number' ? parsed.seq : (idNum ?? snapshot.last_seq)
    return {
      type: 'snapshot',
      task_id: readString(parsed.task_id) || snapshot.task_id,
      session_version: sessionVersion,
      seq,
      state: parseAgentTaskState(parsed.state ?? snapshot.state),
      terminal_reason:
        readString(parsed.terminal_reason) || snapshot.terminal_reason || undefined,
      terminal_committed_at:
        readString(parsed.terminal_committed_at) || undefined,
      snapshot,
    }
  }

  if (eventName === 'terminal') {
    const nested =
      typeof parsed.payload === 'string'
        ? (() => {
            try {
              const p: unknown = JSON.parse(parsed.payload)
              return isRecord(p) ? p : null
            } catch {
              return null
            }
          })()
        : null
    const seq = typeof parsed.seq === 'number' ? parsed.seq : (idNum ?? 0)
    const state = parseAgentTaskState(parsed.state ?? nested?.state)
    const reason =
      readString(parsed.terminal_reason) ||
      readString(nested?.reason) ||
      undefined
    return {
      type: 'terminal',
      task_id: readString(parsed.task_id),
      session_version: sessionVersion,
      seq,
      state,
      terminal_reason: reason,
      terminal_committed_at:
        readString(parsed.terminal_committed_at) || undefined,
    }
  }

  const event = parseAgentTaskEvent({
    ...parsed,
    seq: typeof parsed.seq === 'number' ? parsed.seq : idNum,
    type: readString(parsed.type) || eventName,
  })
  if (!event) return null
  return {
    type: 'event',
    session_version: sessionVersion,
    event,
  }
}

export async function subscribeAgentTaskEvents(
  params: SubscribeAgentTaskEventsParams
): Promise<void> {
  const { taskId, lastEventId, token, signal, onFrame, onHeartbeat } = params
  const headers = getAgentRequestHeaders(token)
  headers.Accept = 'text/event-stream'
  if (lastEventId !== undefined && lastEventId > 0) {
    headers['Last-Event-ID'] = String(lastEventId)
  }

  const res = await fetch(
    `${API_BASE}/agent/tasks/${encodeURIComponent(taskId)}/events`,
    {
      method: 'GET',
      headers,
      signal,
    }
  )
  if (!res.ok) {
    throw await readAgentError(res)
  }
  const reader = res.body?.getReader()
  if (!reader) {
    throw new Error('No response body')
  }

  const onAbort = () => {
    void reader.cancel().catch(() => {})
  }
  signal?.addEventListener('abort', onAbort, { once: true })

  const decoder = new TextDecoder()
  let buffer = ''
  let currentId = ''
  let currentEvent = ''
  let dataLines: string[] = []

  const flushFrame = () => {
    if (dataLines.length === 0) {
      currentId = ''
      currentEvent = ''
      return
    }
    const frame = parseTaskStreamFrame(
      currentEvent || 'message',
      currentId,
      dataLines.join('\n')
    )
    currentId = ''
    currentEvent = ''
    dataLines = []
    if (frame) {
      onFrame(frame)
    }
  }

  const processLine = (rawLine: string) => {
    const line = rawLine.replace(/\r$/, '')
    if (line === '') {
      flushFrame()
      return
    }
    // Heartbeat / comment frames must never advance the event cursor.
    if (line.startsWith(':')) {
      onHeartbeat?.()
      return
    }
    if (line.startsWith('id:')) {
      currentId = line.slice(3).trim()
      return
    }
    if (line.startsWith('event:')) {
      currentEvent = line.slice(6).trim()
      return
    }
    if (line.startsWith('data:')) {
      dataLines.push(line.slice(5).replace(/^ /, ''))
    }
  }

  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break

      buffer += decoder.decode(value, { stream: true })
      const lines = buffer.split('\n')
      buffer = lines.pop() ?? ''
      for (const line of lines) {
        processLine(line)
      }
    }

    buffer += decoder.decode()
    if (buffer.length > 0) {
      for (const line of buffer.split('\n')) {
        processLine(line)
      }
    }
    flushFrame()
  } finally {
    signal?.removeEventListener('abort', onAbort)
    try {
      reader.releaseLock()
    } catch {
      void 0
    }
  }
}

async function postProposalAction(
  proposalId: string,
  action: 'confirm' | 'cancel',
  payload: Record<string, unknown>,
  options?: AgentRequestOptions
): Promise<ProposalExecutionResult> {
  const lang =
    payload.lang === 'zh' || payload.lang === 'en' ? payload.lang : undefined
  const res = await fetch(
    `${API_BASE}/agent/proposals/${encodeURIComponent(proposalId)}/${action}`,
    {
      method: 'POST',
      headers: getAgentRequestHeaders(options?.token, lang),
      body: JSON.stringify(payload),
      signal: options?.signal,
    }
  )

  if (!res.ok) {
    throw await readAgentError(res)
  }

  return parseExecutionResult(await res.json().catch(() => null))
}

export async function confirmAgentProposal(
  proposalId: string,
  payload: ConfirmAgentProposalPayload,
  options?: AgentRequestOptions
): Promise<ProposalExecutionResult> {
  const body: Record<string, unknown> = {}
  body.session_version = payload.session_version
  if (payload.option) body.option = payload.option
  if (payload.target_trader_id) body.target_trader_id = payload.target_trader_id
  if (payload.lang) body.lang = payload.lang
  return postProposalAction(proposalId, 'confirm', body, options)
}

export async function cancelAgentProposal(
  proposalId: string,
  payload: CancelAgentProposalPayload,
  options?: AgentRequestOptions
): Promise<ProposalExecutionResult> {
  const body: Record<string, unknown> = {}
  body.session_version = payload.session_version
  if (payload.lang) body.lang = payload.lang
  return postProposalAction(proposalId, 'cancel', body, options)
}

export async function clearAgentSession(
  lang: 'zh' | 'en',
  sessionVersion: number,
  options?: AgentRequestOptions
): Promise<ClearAgentSessionResponse> {
  const res = await fetch(
    `${API_BASE}/agent/session?session_version=${encodeURIComponent(sessionVersion)}`,
    {
      method: 'DELETE',
      headers: getAgentRequestHeaders(options?.token, lang),
      signal: options?.signal,
    }
  )
  if (!res.ok) {
    throw await readAgentError(res)
  }
  const raw: unknown = await res.json().catch(() => null)
  if (!isRecord(raw)) {
    return {
      cleared: true,
      session_version: sessionVersion + 1,
      cancelled_tasks: 0,
    }
  }
  return {
    cleared: raw.cleared === true,
    session_version:
      typeof raw.session_version === 'number'
        ? raw.session_version
        : sessionVersion + 1,
    cancelled_tasks:
      typeof raw.cancelled_tasks === 'number' ? raw.cancelled_tasks : 0,
    deleted_events:
      typeof raw.deleted_events === 'number' ? raw.deleted_events : undefined,
  }
}

export async function createAgentTask(
  payload: CreateAgentTaskRequest,
  options?: AgentRequestOptions
): Promise<CreateAgentTaskResponse> {
  const body: CreateAgentTaskRequest = {
    request_id: payload.request_id,
    message: payload.message,
    lang: payload.lang,
    session_version: payload.session_version,
  }
  if (payload.model_id) body.model_id = payload.model_id
  const cleanedContext = cleanWorkspaceContext(payload.workspace_context)
  if (cleanedContext) body.workspace_context = cleanedContext

  const res = await fetch(`${API_BASE}/agent/tasks`, {
    method: 'POST',
    headers: getAgentRequestHeaders(options?.token, payload.lang),
    body: JSON.stringify(body),
    signal: options?.signal,
  })
  if (!res.ok) {
    throw await readAgentError(res)
  }
  const raw: unknown = await res.json().catch(() => null)
  if (!isRecord(raw)) {
    throw new Error('Invalid agent task response')
  }
  const taskId = readString(raw.task_id).trim()
  if (!taskId) {
    throw new Error('Invalid agent task response')
  }
  return {
    task_id: taskId,
    state: parseAgentTaskState(raw.state),
    session_version:
      typeof raw.session_version === 'number' ? raw.session_version : 0,
  }
}

export async function getAgentSession(
  options?: AgentRequestOptions
): Promise<AgentSessionResponse> {
  const res = await fetch(`${API_BASE}/agent/session`, {
    method: 'GET',
    headers: getAgentRequestHeaders(options?.token),
    signal: options?.signal,
  })
  if (!res.ok) {
    throw await readAgentError(res)
  }
  const raw: unknown = await res.json().catch(() => null)
  if (!isRecord(raw)) {
    throw new Error('Invalid agent session response')
  }
  const rawTasks = Array.isArray(raw.tasks) ? raw.tasks : []
  const tasks = rawTasks
    .map(parseAgentTaskSummary)
    .filter((task): task is AgentTaskSummary => task !== null)
  const out: AgentSessionResponse = {
    session_version:
      typeof raw.session_version === 'number' ? raw.session_version : 0,
    channel: readString(raw.channel),
    tasks,
  }
  if (Array.isArray(raw.pending_proposals)) {
    out.pending_proposals = raw.pending_proposals
      .map(parseActionProposal)
      .filter((proposal): proposal is ActionProposal => proposal !== null)
  }
  if (Array.isArray(raw.recent_proposals)) {
    out.recent_proposals = raw.recent_proposals
      .map(parseActionProposal)
      .filter((proposal): proposal is ActionProposal => proposal !== null)
  }
  return out
}

export async function getAgentTaskEvents(
  taskId: string,
  params?: { after?: number },
  options?: AgentRequestOptions
): Promise<AgentTaskEventsResponse> {
  const query =
    params?.after !== undefined
      ? `?after=${encodeURIComponent(params.after)}`
      : ''
  const res = await fetch(
    `${API_BASE}/agent/tasks/${encodeURIComponent(taskId)}/events${query}`,
    {
      method: 'GET',
      headers: getAgentRequestHeaders(options?.token),
      signal: options?.signal,
    }
  )
  if (!res.ok) {
    throw await readAgentError(res)
  }
  const raw: unknown = await res.json().catch(() => null)
  if (!isRecord(raw)) {
    throw new Error('Invalid agent task events response')
  }
  const rawEvents = Array.isArray(raw.events) ? raw.events : []
  const events = rawEvents
    .map(parseAgentTaskEvent)
    .filter((event): event is AgentTaskEvent => event !== null)
  const snapshot = parseAgentTaskSnapshot(raw.snapshot)
  const out: AgentTaskEventsResponse = {
    task_id: readString(raw.task_id),
    session_version:
      typeof raw.session_version === 'number' ? raw.session_version : 0,
    state: parseAgentTaskState(raw.state),
    cancel_requested: raw.cancel_requested === true,
    last_seq: typeof raw.last_seq === 'number' ? raw.last_seq : 0,
    snapshot_seq: typeof raw.snapshot_seq === 'number' ? raw.snapshot_seq : 0,
    resume_from: typeof raw.resume_from === 'number' ? raw.resume_from : 0,
    snapshot,
    events,
  }
  const terminalReason = readString(raw.terminal_reason)
  if (terminalReason) out.terminal_reason = terminalReason
  const terminalCommittedAt = readString(raw.terminal_committed_at)
  if (terminalCommittedAt) out.terminal_committed_at = terminalCommittedAt
  return out
}

export async function cancelAgentTask(
  taskId: string,
  options?: AgentRequestOptions
): Promise<CancelAgentTaskResponse> {
  const res = await fetch(
    `${API_BASE}/agent/tasks/${encodeURIComponent(taskId)}/cancel`,
    {
      method: 'POST',
      headers: getAgentRequestHeaders(options?.token),
      signal: options?.signal,
    }
  )
  if (!res.ok) {
    throw await readAgentError(res)
  }
  const raw: unknown = await res.json().catch(() => null)
  if (!isRecord(raw)) {
    throw new Error('Invalid agent cancel response')
  }
  return {
    task_id: readString(raw.task_id),
    state: parseAgentTaskState(raw.state),
    cancel_requested: raw.cancel_requested === true,
    pending: raw.pending === true,
    already_terminal: raw.already_terminal === true,
  }
}

export const agentApi = {
  subscribeAgentTaskEvents,
  confirmAgentProposal,
  cancelAgentProposal,
  clearAgentSession,
  createAgentTask,
  getAgentSession,
  getAgentTaskEvents,
  cancelAgentTask,
}
