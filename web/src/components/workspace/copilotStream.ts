import {
  parseAccountChoices,
  parseActionProposal,
  parseProposalWarnings,
  parseToolState,
  sanitizeProposalParams,
  sanitizeProposalResult,
} from '../../lib/api/agent'
import type {
  AgentMessage,
  AgentTaskConnectionState,
  AgentTaskEvent,
  AgentTaskState,
  AgentTaskStreamFrame,
} from '../../types/agent'
import type {
  AgentToolCallTrace,
  AgentToolState,
  ManualAccountChoice,
  ManualAccountClarification,
  MessageActionProposal,
  ProposalStatus,
} from '../../types'

export const MUTATING_TOOL_KINDS = new Set<string>([
  'trader_write',
  'strategy_write',
  'exchange_write',
  'model_write',
  'trade_execute',
  'watchpoints_write',
])

export function isMutatingToolKind(kind: string): boolean {
  return MUTATING_TOOL_KINDS.has((kind || '').trim())
}

export const WRITE_TOOL_REFRESH_SCOPES: string[] = [
  'workspace_summary',
  'traders',
  'strategies',
  'exchanges',
  'models',
  'status',
  'account',
  'positions',
  'decisions',
]

export function isTerminalTaskState(state?: AgentTaskState): boolean {
  return (
    state === 'completed' ||
    state === 'failed' ||
    state === 'interrupted' ||
    state === 'cancelled'
  )
}

let msgIdCounter = 0

export function nextMsgId(): string {
  return `msg-${Date.now()}-${++msgIdCounter}`
}

export function nowTimeLabel(): string {
  return new Date().toLocaleTimeString([], {
    hour: '2-digit',
    minute: '2-digit',
  })
}

export function formatCompletedTimeLabel(iso?: string): string {
  if (!iso) return ''
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleTimeString([], {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}

export interface TaskStreamState {
  taskId: string
  sessionVersion: number
  lastContiguousSeq: number
  snapshotAppliedSeq: number
  highestSeenSeq: number
  buffered: Map<number, AgentTaskEvent>
  text: string
  toolOrder: string[]
  toolsByCallId: Record<string, AgentToolCallTrace>
  proposals: MessageActionProposal[]
  proposalIds: Set<string>
  accountClarifications: ManualAccountClarification[]
  clarificationKeys: Set<string>
  terminalState?: AgentTaskState
  terminalReason?: string
  completedAt?: string
  pendingTerminal?: Extract<AgentTaskStreamFrame, { type: 'terminal' }>
  needsBackfill: boolean
  connectionState: AgentTaskConnectionState
  cancelPending: boolean
  ranMutatingTool: boolean
}

function clarificationKey(accounts: ManualAccountChoice[]): string {
  return JSON.stringify(accounts.map((a) => a.exchange_id))
}

interface IncomingTool {
  callId: string
  kind: string
  state: AgentToolState
  targetLabel?: string
  accountChoices?: ManualAccountChoice[]
}

function mergeToolInPlace(next: TaskStreamState, inc: IncomingTool) {
  const callId = (inc.callId || '').trim()
  if (!callId) return
  let cur = next.toolsByCallId[callId]
  if (!cur) {
    cur = {
      call_id: callId,
      kind: inc.kind || 'other',
      state: inc.state || 'unknown',
    }
    next.toolOrder.push(callId)
    next.toolsByCallId[callId] = cur
  }

  const kind = (inc.kind || '').trim()
  if (kind && (!cur.kind || (cur.kind === 'other' && kind !== 'other'))) {
    cur.kind = kind
  }
  if (!cur.state || cur.state === 'running' || cur.state === 'unknown') {
    if (!cur.state || inc.state !== 'running') {
      cur.state = inc.state || 'unknown'
    }
  }
  if (inc.targetLabel && inc.targetLabel.trim()) {
    cur.target_label = inc.targetLabel.trim()
  }
  if (inc.accountChoices && inc.accountChoices.length > 0) {
    cur.account_choices = inc.accountChoices
    const key = clarificationKey(cur.account_choices)
    if (!next.clarificationKeys.has(key)) {
      next.clarificationKeys.add(key)
      next.accountClarifications.push({
        status: 'account_clarification_required',
        requires_account_selection: true,
        message: '',
        accounts: cur.account_choices,
      })
    }
  }

  if (cur.state === 'completed' && isMutatingToolKind(cur.kind)) {
    next.ranMutatingTool = true
  }
}

export function createTaskStreamState(
  taskId: string,
  sessionVersion: number,
  initialLastSeq = 0,
  initialText = '',
  existingTools?: AgentToolCallTrace[],
  existingProposals?: MessageActionProposal[],
  existingClarifications?: ManualAccountClarification[]
): TaskStreamState {
  const state: TaskStreamState = {
    taskId,
    sessionVersion,
    lastContiguousSeq: initialLastSeq,
    snapshotAppliedSeq: 0,
    highestSeenSeq: initialLastSeq,
    buffered: new Map(),
    text: initialText,
    toolOrder: [],
    toolsByCallId: {},
    proposals: [],
    proposalIds: new Set(),
    accountClarifications: [],
    clarificationKeys: new Set(),
    needsBackfill: false,
    connectionState: 'connecting',
    cancelPending: false,
    ranMutatingTool: false,
  }

  if (existingTools) {
    for (const tool of existingTools) {
      if (!tool || typeof tool.call_id !== 'string' || !tool.call_id.trim()) {
        continue
      }
      mergeToolInPlace(state, {
        callId: tool.call_id,
        kind: tool.kind || 'other',
        state: parseToolState(tool.state),
        targetLabel: tool.target_label,
        accountChoices: tool.account_choices,
      })
    }
  }

  if (existingProposals) {
    for (const p of existingProposals) {
      if (!p.proposal_id || state.proposalIds.has(p.proposal_id)) continue
      state.proposalIds.add(p.proposal_id)
      state.proposals.push(p)
    }
  }

  if (existingClarifications) {
    for (const item of existingClarifications) {
      const key = clarificationKey(item.accounts)
      if (state.clarificationKeys.has(key)) continue
      state.clarificationKeys.add(key)
      state.accountClarifications.push(item)
    }
  }

  return state
}

function cloneState(state: TaskStreamState): TaskStreamState {
  return {
    ...state,
    buffered: new Map(state.buffered),
    toolOrder: [...state.toolOrder],
    toolsByCallId: Object.fromEntries(
      Object.entries(state.toolsByCallId).map(([k, v]) => [k, { ...v }])
    ),
    proposals: state.proposals.map((p) => ({ ...p })),
    proposalIds: new Set(state.proposalIds),
    accountClarifications: [...state.accountClarifications],
    clarificationKeys: new Set(state.clarificationKeys),
  }
}

function parseJSONObject(raw: string): Record<string, unknown> | null {
  try {
    const parsed: unknown = JSON.parse(raw)
    return typeof parsed === 'object' &&
      parsed !== null &&
      !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : null
  } catch {
    return null
  }
}

const RESOLUTION_STATUSES = new Set([
  'confirmed',
  'cancelled',
  'expired',
  'superseded',
  'failed',
  'executing',
])

export function buildProposalResolvedPatch(
  payload: Record<string, unknown>
): Partial<MessageActionProposal> {
  const rawStatus = payload.status
  const validStatus =
    typeof rawStatus === 'string' && RESOLUTION_STATUSES.has(rawStatus)
      ? (rawStatus as ProposalStatus)
      : undefined
  const patch: Partial<MessageActionProposal> = {}
  if (validStatus) {
    patch.status = validStatus
  } else {
    patch.alreadyResolved = true
    patch.reconcileRequired = true
  }
  if (typeof payload.option === 'string') patch.resolvedOption = payload.option
  if (typeof payload.operation_id === 'string') {
    patch.operationId = payload.operation_id
  }
  if (typeof payload.stage === 'string') patch.stage = payload.stage
  const warnings = parseProposalWarnings(payload.warnings)
  if (warnings) patch.resolutionWarnings = warnings
  const result = sanitizeProposalResult(payload.result)
  if (result && Object.keys(result).length > 0) patch.resultPayload = result
  const code = typeof payload.code === 'string' ? payload.code.trim() : ''
  const params = sanitizeProposalParams(payload.params)
  if (code) {
    patch.code = code
    patch.params = params
  }
  if (validStatus === 'failed') {
    patch.errorCode = code || 'PROPOSAL_EXECUTION_FAILED'
    patch.reasonParams = params
    patch.alreadyResolved = false
    patch.reconcileRequired = false
  } else if (validStatus) {
    patch.errorCode = undefined
    patch.reconcileRequired = false
    patch.alreadyResolved = false
  }
  return patch
}

function completeToolsInPlace(next: TaskStreamState) {
  for (const callId of next.toolOrder) {
    const tool = next.toolsByCallId[callId]
    if (tool && (!tool.state || tool.state === 'running')) {
      next.toolsByCallId[callId] = { ...tool, state: 'unknown' }
    }
  }
}

function applyOneContiguousEvent(next: TaskStreamState, event: AgentTaskEvent) {
  next.lastContiguousSeq = event.seq
  if (event.seq > next.highestSeenSeq) {
    next.highestSeenSeq = event.seq
  }
  if (
    next.connectionState === 'connecting' ||
    next.connectionState === 'reconnecting'
  ) {
    next.connectionState = 'streaming'
  }

  switch (event.type) {
    case 'delta': {
      if (next.terminalState) return
      const payload = parseJSONObject(event.payload)
      if (payload && typeof payload.text === 'string') {
        next.text += payload.text
      }
      break
    }
    case 'tool_granted': {
      const payload = parseJSONObject(event.payload)
      if (!payload) return
      const callId =
        typeof payload.call_id === 'string' ? payload.call_id.trim() : ''
      if (!callId) return
      const kind =
        typeof payload.kind === 'string' && payload.kind.trim()
          ? payload.kind.trim()
          : 'other'
      const state =
        payload.state !== undefined
          ? parseToolState(payload.state)
          : ('running' as AgentToolState)
      const choices = parseAccountChoices(payload.account_choices)
      const targetLabel =
        typeof payload.target_label === 'string'
          ? payload.target_label
          : undefined
      mergeToolInPlace(next, {
        callId,
        kind,
        state,
        targetLabel,
        accountChoices: choices,
      })
      break
    }
    case 'tool_result': {
      const payload = parseJSONObject(event.payload)
      if (!payload) return
      const callId =
        typeof payload.call_id === 'string' ? payload.call_id.trim() : ''
      if (!callId) return
      const kind =
        typeof payload.kind === 'string' && payload.kind.trim()
          ? payload.kind.trim()
          : next.toolsByCallId[callId]?.kind || 'other'
      const state = parseToolState(payload.state)
      const choices = parseAccountChoices(payload.account_choices)
      const targetLabel =
        typeof payload.target_label === 'string'
          ? payload.target_label
          : undefined
      mergeToolInPlace(next, {
        callId,
        kind,
        state,
        targetLabel,
        accountChoices: choices,
      })
      break
    }
    case 'action_proposal': {
      const proposal = parseActionProposal(parseJSONObject(event.payload))
      if (!proposal || next.proposalIds.has(proposal.proposal_id)) return
      next.proposalIds.add(proposal.proposal_id)
      next.proposals.push(proposal)
      break
    }
    case 'action_proposal_resolved': {
      const payload = parseJSONObject(event.payload)
      const proposalId =
        payload && typeof payload.proposal_id === 'string'
          ? payload.proposal_id
          : ''
      if (!proposalId || !payload) return
      const patch = buildProposalResolvedPatch(payload)
      next.proposals = next.proposals.map((p) =>
        p.proposal_id === proposalId ? { ...p, ...patch } : p
      )
      break
    }
    case 'cancel_requested': {
      if (!next.terminalState) {
        next.cancelPending = true
        next.connectionState = 'cancel_pending'
      }
      break
    }
    case 'terminal': {
      if (next.terminalState) return
      const payload = parseJSONObject(event.payload)
      const rawState =
        payload && typeof payload.state === 'string' ? payload.state : ''
      if (
        rawState === 'completed' ||
        rawState === 'failed' ||
        rawState === 'interrupted' ||
        rawState === 'cancelled'
      ) {
        next.terminalState = rawState
        next.terminalReason =
          payload && typeof payload.reason === 'string' && payload.reason
            ? payload.reason
            : undefined
        next.cancelPending = false
        next.connectionState = 'terminal'
        completeToolsInPlace(next)
      }
      break
    }
    default:
      break
  }
}

function flushPendingTerminal(next: TaskStreamState) {
  const pending = next.pendingTerminal
  if (!pending) return
  if (next.terminalState) {
    if (!next.completedAt && pending.terminal_committed_at) {
      next.completedAt = pending.terminal_committed_at
    }
    next.pendingTerminal = undefined
    return
  }
  if (next.buffered.size > 0 || pending.seq > next.lastContiguousSeq + 1) {
    return
  }
  next.terminalState = pending.state
  next.terminalReason = pending.terminal_reason
  next.completedAt = pending.terminal_committed_at
  if (pending.seq > next.lastContiguousSeq) {
    next.lastContiguousSeq = pending.seq
  }
  next.pendingTerminal = undefined
  next.cancelPending = false
  next.connectionState = 'terminal'
  completeToolsInPlace(next)
}

function drainBuffered(next: TaskStreamState) {
  while (next.buffered.has(next.lastContiguousSeq + 1)) {
    const candidate = next.buffered.get(next.lastContiguousSeq + 1)!
    next.buffered.delete(candidate.seq)
    applyOneContiguousEvent(next, candidate)
  }
  flushPendingTerminal(next)
  next.needsBackfill = next.buffered.size > 0 || Boolean(next.pendingTerminal)
}

export function applyTaskEvent(
  state: TaskStreamState,
  event: AgentTaskEvent,
  sessionVersion?: number
): TaskStreamState {
  if (event.task_id && event.task_id !== state.taskId) {
    return state
  }
  if (sessionVersion !== undefined && sessionVersion !== state.sessionVersion) {
    return state
  }
  if (event.seq <= state.lastContiguousSeq) {
    if (event.type === 'terminal' && !state.terminalState) {
      const next = cloneState(state)
      applyOneContiguousEvent(next, event)
      return next
    }
    return state
  }

  const next = cloneState(state)
  if (event.seq > next.highestSeenSeq) {
    next.highestSeenSeq = event.seq
  }
  if (event.seq > next.lastContiguousSeq + 1) {
    if (!next.buffered.has(event.seq)) {
      next.buffered.set(event.seq, event)
    }
    next.needsBackfill = true
    return next
  }

  applyOneContiguousEvent(next, event)
  drainBuffered(next)
  return next
}

export function applyTaskSnapshot(
  state: TaskStreamState,
  frame: Extract<AgentTaskStreamFrame, { type: 'snapshot' }>
): TaskStreamState {
  if (
    frame.task_id !== state.taskId ||
    frame.session_version !== state.sessionVersion
  ) {
    return state
  }
  if (
    frame.seq < state.lastContiguousSeq ||
    (frame.seq === state.snapshotAppliedSeq && state.snapshotAppliedSeq > 0)
  ) {
    return state
  }

  const next = cloneState(state)
  next.text = frame.snapshot.text
  next.snapshotAppliedSeq = frame.seq
  if (frame.seq > next.lastContiguousSeq) {
    next.lastContiguousSeq = frame.seq
  }
  if (frame.seq > next.highestSeenSeq) {
    next.highestSeenSeq = frame.seq
  }
  if (frame.snapshot.tools) {
    for (const tool of frame.snapshot.tools) {
      if (!tool.call_id) continue
      mergeToolInPlace(next, {
        callId: tool.call_id,
        kind: tool.kind || 'other',
        state: parseToolState(tool.state),
        targetLabel: tool.target_label,
        accountChoices: tool.account_choices,
      })
    }
  }
  if (
    isTerminalTaskState(frame.state) ||
    isTerminalTaskState(frame.snapshot.state) ||
    next.terminalState
  ) {
    completeToolsInPlace(next)
  }
  for (const seq of Array.from(next.buffered.keys())) {
    if (seq <= next.lastContiguousSeq) {
      next.buffered.delete(seq)
    }
  }
  drainBuffered(next)
  return next
}

export function applyTaskTerminal(
  state: TaskStreamState,
  frame: Extract<AgentTaskStreamFrame, { type: 'terminal' }>
): TaskStreamState {
  if (
    frame.task_id !== state.taskId ||
    frame.session_version !== state.sessionVersion
  ) {
    return state
  }
  const next = cloneState(state)
  if (frame.seq > next.highestSeenSeq) {
    next.highestSeenSeq = frame.seq
  }
  const hasGap =
    frame.seq > next.lastContiguousSeq + 1 || next.buffered.size > 0
  if (hasGap && !next.terminalState) {
    if (!next.pendingTerminal) {
      next.pendingTerminal = frame
    } else if (
      !next.pendingTerminal.terminal_committed_at &&
      frame.terminal_committed_at
    ) {
      next.pendingTerminal = {
        ...next.pendingTerminal,
        terminal_committed_at: frame.terminal_committed_at,
      }
    }
    next.needsBackfill = true
    return next
  }
  if (!next.terminalState) {
    next.terminalState = frame.state
    next.terminalReason = frame.terminal_reason
    next.completedAt = frame.terminal_committed_at
  } else if (!next.completedAt && frame.terminal_committed_at) {
    next.completedAt = frame.terminal_committed_at
  }
  if (!hasGap && frame.seq > next.lastContiguousSeq) {
    next.lastContiguousSeq = frame.seq
  }
  next.pendingTerminal = undefined
  next.cancelPending = false
  next.connectionState = 'terminal'
  next.needsBackfill = false
  completeToolsInPlace(next)
  return next
}

export function taskStreamToolCalls(
  state: TaskStreamState
): AgentToolCallTrace[] | undefined {
  if (state.toolOrder.length === 0) return undefined
  return state.toolOrder
    .map((id) => state.toolsByCallId[id])
    .filter((item): item is AgentToolCallTrace => Boolean(item))
}

function definedFields<T extends Record<string, unknown>>(obj: T): Partial<T> {
  const out: Partial<T> = {}
  for (const [k, v] of Object.entries(obj)) {
    if (v !== undefined) (out as Record<string, unknown>)[k] = v
  }
  return out
}

export function mergeStreamProposals(
  streamProposals: MessageActionProposal[],
  existingProposals: MessageActionProposal[] | undefined
): MessageActionProposal[] {
  if (streamProposals.length === 0) return existingProposals ?? []
  if (!existingProposals?.length) return streamProposals
  const byId = new Map(existingProposals.map((p) => [p.proposal_id, p]))
  const seen = new Set(streamProposals.map((p) => p.proposal_id))
  const merged = streamProposals.map((p) => {
    const existing = byId.get(p.proposal_id)
    if (!existing) return p
    if (p.status === 'pending') {
      const locallyTouched =
        existing.status !== 'pending' ||
        Boolean(existing.alreadyResolved) ||
        Boolean(existing.errorCode) ||
        Boolean(existing.code) ||
        Boolean(existing.invalidated) ||
        Boolean(existing.reconcileRequired)
      return locallyTouched ? { ...p, ...existing } : p
    }
    return {
      ...existing,
      ...definedFields(p as unknown as Record<string, unknown>),
    } as MessageActionProposal
  })
  for (const existing of existingProposals) {
    if (!seen.has(existing.proposal_id)) merged.push(existing)
  }
  return merged
}

export function applyTaskStreamStateToMessages(
  messages: AgentMessage[],
  botId: string,
  state: TaskStreamState,
  fallbackTimeLabel: string
): AgentMessage[] {
  const isTerminal = isTerminalTaskState(state.terminalState)
  return messages.map((m) => {
    if (m.id !== botId) return m
    const toolCalls = taskStreamToolCalls(state)
    const timeLabel = state.completedAt
      ? formatCompletedTimeLabel(state.completedAt)
      : m.time || fallbackTimeLabel
    return {
      ...m,
      text: state.text,
      taskId: state.taskId,
      sessionVersion: state.sessionVersion,
      lastSeq: state.lastContiguousSeq,
      taskState: state.terminalState ?? m.taskState ?? 'running',
      terminalReason: state.terminalReason,
      completedAt: state.completedAt,
      connectionState: state.connectionState,
      cancelPending: state.cancelPending,
      toolCalls: toolCalls ?? m.toolCalls,
      proposals:
        state.proposals.length > 0
          ? mergeStreamProposals(state.proposals, m.proposals)
          : m.proposals,
      accountClarifications:
        state.accountClarifications.length > 0
          ? state.accountClarifications
          : m.accountClarifications,
      streaming: !isTerminal,
      time: timeLabel,
    }
  })
}

