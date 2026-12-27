import type {
  ActionProposal,
  ProposalAffectedTrader,
  ProposalDiffItem,
  ProposalExecutionResult,
  ProposalOption,
  ProposalStatus,
  WorkspaceFocusContext,
} from '../../types'
import type {
  AgentSessionResponse,
  AgentTaskEvent,
  AgentTaskEventsResponse,
  AgentTaskSnapshot,
  AgentTaskState,
  AgentTaskSummary,
  CancelAgentTaskResponse,
  CreateAgentTaskPayload,
  CreateAgentTaskResponse,
} from '../../types/agent'
import { API_BASE, getAuthHeaders } from './helpers'

export interface ConfirmAgentProposalPayload {
  option?: string
  target_trader_id?: string
  lang?: 'zh' | 'en'
}

export interface CancelAgentProposalPayload {
  lang?: 'zh' | 'en'
}

export interface AgentRequestOptions {
  token?: string | null
  signal?: AbortSignal
}

export type AgentStreamEvent =
  | { type: 'tool'; name: string }
  | { type: 'delta'; text: string }
  | { type: 'action_proposal'; proposal: ActionProposal }
  | { type: 'action_proposal_resolved'; result: ProposalExecutionResult }
  | { type: 'plan'; text: string }
  | { type: 'step_start'; text: string }
  | { type: 'step_complete'; text: string }
  | { type: 'replan'; text: string }
  | { type: 'done'; text: string }
  | { type: 'error'; message: string }

export interface StreamAgentChatParams {
  message: string
  lang: 'zh' | 'en'
  // Required for every conversational turn; /clear may omit it.
  modelId?: string
  token?: string | null
  workspaceContext?: WorkspaceFocusContext
  signal?: AbortSignal
  onEvent: (event: AgentStreamEvent) => void
  onProposalResolved?: (res: ProposalExecutionResult) => void
}

export class AgentApiError extends Error {
  readonly status: number
  readonly code?: string

  constructor(message: string, status: number, code?: string) {
    super(message)
    this.name = 'AgentApiError'
    this.status = status
    this.code = code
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
    value === 'confirmed' ||
    value === 'cancelled' ||
    value === 'expired'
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
    ? raw.affected_traders.filter(isRecord).map((item) => ({
        trader_id: readString(item.trader_id),
        trader_name: readString(item.trader_name),
        is_running: Boolean(item.is_running),
      }))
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
  }
  if (warnings) {
    proposal.warnings = warnings
  }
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
  ctx?: WorkspaceFocusContext
): WorkspaceFocusContext | undefined {
  if (!ctx) return undefined
  const out: WorkspaceFocusContext = { view_mode: ctx.view_mode }
  if (ctx.trader_id) out.trader_id = ctx.trader_id
  if (ctx.trader_name) out.trader_name = ctx.trader_name
  if (ctx.strategy_id) out.strategy_id = ctx.strategy_id
  if (ctx.strategy_name) out.strategy_name = ctx.strategy_name
  if (ctx.active_symbol) out.active_symbol = ctx.active_symbol
  return out
}

function parseStringPayload(rawData: string): string | null {
  try {
    const parsed: unknown = JSON.parse(rawData)
    if (typeof parsed === 'string') return parsed
    return null
  } catch {
    return null
  }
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
  return new AgentApiError(
    message,
    res.status,
    record ? readString(record.code) || undefined : undefined
  )
}

function dispatchSSEEvent(
  eventType: string,
  rawData: string,
  onEvent: (event: AgentStreamEvent) => void,
  onProposalResolved?: (res: ProposalExecutionResult) => void
) {
  if (eventType === 'action_proposal') {
    try {
      const parsed: unknown = JSON.parse(rawData)
      const proposal = parseActionProposal(parsed)
      if (proposal) {
        onEvent({ type: 'action_proposal', proposal })
      }
    } catch {
      return
    }
    return
  }

  if (eventType === 'action_proposal_resolved') {
    try {
      const parsed: unknown = JSON.parse(rawData)
      const result = parseExecutionResult(parsed)
      if (result.proposal_id) {
        onEvent({ type: 'action_proposal_resolved', result })
        onProposalResolved?.(result)
      }
    } catch {
      return
    }
    return
  }

  const text = parseStringPayload(rawData)
  if (text === null) return

  switch (eventType) {
    case 'tool':
      onEvent({ type: 'tool', name: text })
      break
    case 'delta':
      onEvent({ type: 'delta', text })
      break
    case 'plan':
      onEvent({ type: 'plan', text })
      break
    case 'step_start':
      onEvent({ type: 'step_start', text })
      break
    case 'step_complete':
      onEvent({ type: 'step_complete', text })
      break
    case 'replan':
      onEvent({ type: 'replan', text })
      break
    case 'done':
      onEvent({ type: 'done', text })
      break
    case 'error':
      onEvent({ type: 'error', message: text })
      break
    default:
      break
  }
}

export async function streamAgentChat(
  params: StreamAgentChatParams
): Promise<void> {
  const {
    message,
    lang,
    modelId,
    token,
    workspaceContext,
    signal,
    onEvent,
    onProposalResolved,
  } = params
  const body: {
    message: string
    lang: 'zh' | 'en'
    model_id?: string
    workspace_context?: WorkspaceFocusContext
  } = { message, lang }
  if (modelId) {
    body.model_id = modelId
  }

  const cleanedContext = cleanWorkspaceContext(workspaceContext)
  if (cleanedContext) {
    body.workspace_context = cleanedContext
  }

  const res = await fetch(`${API_BASE}/agent/chat/stream`, {
    method: 'POST',
    headers: getAgentRequestHeaders(token, lang),
    body: JSON.stringify(body),
    signal,
  })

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
  let currentEvent = ''

  const processLine = (rawLine: string) => {
    const line = rawLine.replace(/\r$/, '')
    if (line === '') {
      currentEvent = ''
      return
    }
    if (line.startsWith('event:')) {
      currentEvent = line.slice(6).trim()
      return
    }
    if (line.startsWith('data:') && currentEvent) {
      const rawData = line.slice(5).trimStart()
      dispatchSSEEvent(currentEvent, rawData, onEvent, onProposalResolved)
      currentEvent = ''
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
  payload: ConfirmAgentProposalPayload = {},
  options?: AgentRequestOptions
): Promise<ProposalExecutionResult> {
  const body: Record<string, unknown> = {}
  if (payload.option) body.option = payload.option
  if (payload.target_trader_id) body.target_trader_id = payload.target_trader_id
  if (payload.lang) body.lang = payload.lang
  return postProposalAction(proposalId, 'confirm', body, options)
}

export async function cancelAgentProposal(
  proposalId: string,
  payload: CancelAgentProposalPayload = {},
  options?: AgentRequestOptions
): Promise<ProposalExecutionResult> {
  const body: Record<string, unknown> = {}
  if (payload.lang) body.lang = payload.lang
  return postProposalAction(proposalId, 'cancel', body, options)
}

export async function clearAgentSession(
  lang: 'zh' | 'en',
  options?: AgentRequestOptions
): Promise<void> {
  const session = await getAgentSession(options)
  const res = await fetch(
    `${API_BASE}/agent/session?session_version=${session.session_version}`,
    {
      method: 'DELETE',
      headers: getAgentRequestHeaders(options?.token, lang),
      signal: options?.signal,
    }
  )
  if (!res.ok) {
    throw await readAgentError(res)
  }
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
  return {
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
}

function parseAgentTaskEvent(raw: unknown): AgentTaskEvent | null {
  if (!isRecord(raw)) return null
  if (typeof raw.seq !== 'number') return null
  return {
    task_id: readString(raw.task_id),
    seq: raw.seq,
    attempt: typeof raw.attempt === 'number' ? raw.attempt : 0,
    source_seq:
      typeof raw.source_seq === 'number' ? raw.source_seq : 0,
    type: readString(raw.type),
    payload: readString(raw.payload),
    size_bytes: typeof raw.size_bytes === 'number' ? raw.size_bytes : 0,
    created_at: readString(raw.created_at),
  }
}

function parseAgentTaskSnapshot(raw: unknown): AgentTaskSnapshot | undefined {
  if (!isRecord(raw)) return undefined
  const steps = Array.isArray(raw.steps)
    ? raw.steps
        .filter(isRecord)
        .map((step) => ({
          seq: typeof step.seq === 'number' ? step.seq : 0,
          type: readString(step.type),
        }))
    : undefined
  const tools = Array.isArray(raw.tools)
    ? raw.tools
        .filter(isRecord)
        .map((tool) => ({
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

export async function createAgentTask(
  payload: CreateAgentTaskPayload,
  options?: AgentRequestOptions
): Promise<CreateAgentTaskResponse> {
  const res = await fetch(`${API_BASE}/agent/tasks`, {
    method: 'POST',
    headers: getAgentRequestHeaders(options?.token, payload.lang),
    body: JSON.stringify(payload),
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
  return {
    session_version:
      typeof raw.session_version === 'number' ? raw.session_version : 0,
    channel: readString(raw.channel),
    tasks,
  }
}

export async function getAgentTaskEvents(
  taskId: string,
  params?: { after?: number },
  options?: AgentRequestOptions
): Promise<AgentTaskEventsResponse> {
  const query =
    params?.after !== undefined ? `?after=${encodeURIComponent(params.after)}` : ''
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
  return {
    task_id: readString(raw.task_id),
    session_version:
      typeof raw.session_version === 'number' ? raw.session_version : 0,
    state: parseAgentTaskState(raw.state),
    cancel_requested: raw.cancel_requested === true,
    last_seq: typeof raw.last_seq === 'number' ? raw.last_seq : 0,
    snapshot_seq:
      typeof raw.snapshot_seq === 'number' ? raw.snapshot_seq : 0,
    resume_from:
      typeof raw.resume_from === 'number' ? raw.resume_from : 0,
    snapshot,
    events,
  }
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
  streamAgentChat,
  confirmAgentProposal,
  cancelAgentProposal,
  clearAgentSession,
  createAgentTask,
  getAgentSession,
  getAgentTaskEvents,
  cancelAgentTask,
}
