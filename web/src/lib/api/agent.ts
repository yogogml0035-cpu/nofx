import type {
  ActionProposal,
  ProposalAffectedTrader,
  ProposalDiffItem,
  ProposalExecutionResult,
  ProposalOption,
  ProposalStatus,
  TraderDesiredState,
  TraderRuntimeStatus,
  WorkspaceFocusContext,
} from '../../types'
import type {
  AgentSessionResponse,
  AgentTaskEvent,
  AgentTaskEventsResponse,
  AgentTaskSnapshot,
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

  constructor(
    message: string,
    status: number,
    code?: string,
    proposal?: ActionProposal,
    params?: Record<string, unknown>
  ) {
    super(message)
    this.name = 'AgentApiError'
    this.status = status
    this.code = code
    this.proposal = proposal
    this.params = params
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

function parseProposalStatus(value: unknown): ProposalStatus {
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
  return 'pending'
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
  if (!proposalId) return null

  const diff: ProposalDiffItem[] = Array.isArray(raw.diff)
    ? raw.diff.filter(isRecord).map((item) => ({
        field: readString(item.field),
        label: readString(item.label) || readString(item.field),
        before: readString(item.before),
        after: readString(item.after),
      }))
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
          const opt: ProposalOption = {
            key: readString(item.key),
            label: readString(item.label),
          }
          const description = readString(item.description)
          if (description) opt.description = description
          const style = parseOptionStyle(item.style)
          if (style) opt.style = style
          const targetTraderId = readString(item.target_trader_id)
          if (targetTraderId) opt.target_trader_id = targetTraderId
          return opt
        })
        .filter((opt) => opt.key.length > 0)
    : []

  const warnings = readStringArray(raw.warnings)
  const proposal: ActionProposal = {
    proposal_id: proposalId,
    action_kind: readString(raw.action_kind),
    title: readString(raw.title),
    summary: readString(raw.summary),
    diff,
    affected_traders: affectedTraders,
    options,
    expires_at: readString(raw.expires_at),
    status: parseProposalStatus(raw.status),
    channel: readString(raw.channel),
    session_generation:
      typeof raw.session_generation === 'number' ? raw.session_generation : 0,
    object_type: readString(raw.object_type),
    object_id: readString(raw.object_id),
    object_version:
      typeof raw.object_version === 'number' ? raw.object_version : 0,
    risk: readString(raw.risk),
  }
  if (warnings) {
    proposal.warnings = warnings
  }
  const taskId = readString(raw.task_id)
  if (taskId) proposal.task_id = taskId
  const dataReliability = readString(raw.data_reliability)
  if (dataReliability) proposal.data_reliability = dataReliability
  const parameterDigest = readString(raw.parameter_digest)
  if (parameterDigest) proposal.parameter_digest = parameterDigest
  const errorMessage = readString(raw.error_message).trim()
  if (errorMessage) proposal.error_message = errorMessage
  return proposal
}

function parseExecutionResult(raw: unknown): ProposalExecutionResult {
  if (!isRecord(raw)) {
    throw new AgentApiError('Invalid proposal response', 500)
  }
  const result: ProposalExecutionResult = {
    proposal_id: readString(raw.proposal_id).trim(),
    status: parseProposalStatus(raw.status),
    action_kind: readString(raw.action_kind),
    message: readString(raw.message),
  }
  const option = readString(raw.option)
  if (option) result.option = option
  const warnings = readStringArray(raw.warnings)
  if (warnings) result.warnings = warnings
  if (isRecord(raw.result)) result.result = raw.result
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
  const message =
    (record && (readString(record.error) || readString(record.message))) ||
    `Request failed (${res.status})`
  const code = record ? readString(record.code) || undefined : undefined
  let proposal: ActionProposal | undefined
  if (
    record &&
    code !== 'PROPOSAL_ALREADY_RESOLVED' &&
    code !== 'PROPOSAL_EXPIRED'
  ) {
    proposal = parseActionProposal(record.proposal) ?? undefined
  }
  const params = record && isRecord(record.params) ? record.params : undefined
  return new AgentApiError(message, res.status, code, proposal, params)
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
    ? raw.tools.filter(isRecord).map((tool) => ({
        seq: typeof tool.seq === 'number' ? tool.seq : 0,
        call_id: readString(tool.call_id),
        name: readString(tool.name) || undefined,
        ok: typeof tool.ok === 'boolean' ? tool.ok : undefined,
      }))
    : undefined
  return {
    task_id: readString(raw.task_id),
    state: parseAgentTaskState(raw.state),
    terminal_reason: readString(raw.terminal_reason) || undefined,
    text: readString(raw.text),
    steps,
    tools,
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
