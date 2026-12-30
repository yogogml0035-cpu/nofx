import { parseActionProposal } from '../../lib/api/agent'
import type {
  AgentMessage,
  AgentTaskConnectionState,
  AgentTaskEvent,
  AgentTaskState,
  AgentTaskStreamFrame,
} from '../../types/agent'
import type {
  AgentToolCallTrace,
  ManualAccountClarification,
  MessageActionProposal,
} from '../../types'

export const MUTATING_AGENT_TOOLS = new Set<string>([
  'manage_trader',
  'manage_strategy',
  'manage_exchange_config',
  'manage_model_config',
  'execute_trade',
  'manage_watchpoints',
])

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

export function isMutatingAgentTool(name: string): boolean {
  return MUTATING_AGENT_TOOLS.has(name.trim().toLowerCase())
}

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

export function createTaskStreamState(
  taskId: string,
  sessionVersion: number,
  initialLastSeq = 0,
  initialText = '',
  existingTools?: AgentToolCallTrace[],
  existingProposals?: MessageActionProposal[],
  existingClarifications?: ManualAccountClarification[]
): TaskStreamState {
  const toolOrder: string[] = []
  const toolsByCallId: Record<string, AgentToolCallTrace> = {}
  if (existingTools) {
    existingTools.forEach((tool, idx) => {
      const key = `existing-${idx}-${tool.name}`
      toolOrder.push(key)
      toolsByCallId[key] = { ...tool }
    })
  }
  const proposals: MessageActionProposal[] = []
  const proposalIds = new Set<string>()
  if (existingProposals) {
    for (const p of existingProposals) {
      if (!proposalIds.has(p.proposal_id)) {
        proposalIds.add(p.proposal_id)
        proposals.push(p)
      }
    }
  }
  const accountClarifications: ManualAccountClarification[] = []
  const clarificationKeys = new Set<string>()
  if (existingClarifications) {
    for (const item of existingClarifications) {
      const key = JSON.stringify(item.accounts.map((a) => a.exchange_id))
      if (!clarificationKeys.has(key)) {
        clarificationKeys.add(key)
        accountClarifications.push(item)
      }
    }
  }
  return {
    taskId,
    sessionVersion,
    lastContiguousSeq: initialLastSeq,
    snapshotAppliedSeq: 0,
    highestSeenSeq: initialLastSeq,
    buffered: new Map(),
    text: initialText,
    toolOrder,
    toolsByCallId,
    proposals,
    proposalIds,
    accountClarifications,
    clarificationKeys,
    needsBackfill: false,
    connectionState: 'connecting',
    cancelPending: false,
    ranMutatingTool: false,
  }
}

function cloneState(state: TaskStreamState): TaskStreamState {
  return {
    ...state,
    buffered: new Map(state.buffered),
    toolOrder: [...state.toolOrder],
    toolsByCallId: { ...state.toolsByCallId },
    proposals: [...state.proposals],
    proposalIds: new Set(state.proposalIds),
    accountClarifications: [...state.accountClarifications],
    clarificationKeys: new Set(state.clarificationKeys),
  }
}

function parseAccountClarification(
  raw: unknown
): ManualAccountClarification | null {
  const obj = typeof raw === 'string' ? parseJSONObject(raw) : raw
  if (
    !obj ||
    typeof obj !== 'object' ||
    Array.isArray(obj) ||
    (obj as Record<string, unknown>).status !==
      'account_clarification_required' ||
    (obj as Record<string, unknown>).requires_account_selection !== true
  ) {
    return null
  }
  const rec = obj as Record<string, unknown>
  if (!Array.isArray(rec.accounts)) return null
  const accounts = rec.accounts
    .filter(
      (item): item is Record<string, unknown> =>
        typeof item === 'object' && item !== null && !Array.isArray(item)
    )
    .map((item) => ({
      exchange_id: typeof item.exchange_id === 'string' ? item.exchange_id : '',
      exchange: typeof item.exchange === 'string' ? item.exchange : '',
      name: typeof item.name === 'string' ? item.name : '',
      account_name:
        typeof item.account_name === 'string' ? item.account_name : '',
      testnet: item.testnet === true,
    }))
    .filter((acc) => acc.exchange_id.length > 0)
  if (accounts.length === 0) return null
  return {
    status: 'account_clarification_required',
    requires_account_selection: true,
    message: typeof rec.message === 'string' ? rec.message : '',
    accounts,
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
      // Preserve whitespace, newlines, and repeated characters verbatim.
      if (payload && typeof payload.text === 'string') {
        next.text += payload.text
      }
      break
    }
    case 'tool_granted': {
      const payload = parseJSONObject(event.payload)
      const callId =
        payload && typeof payload.call_id === 'string' ? payload.call_id : ''
      const name =
        payload && typeof payload.name === 'string' ? payload.name : ''
      if (!callId || next.toolsByCallId[callId]) return
      next.toolOrder.push(callId)
      next.toolsByCallId[callId] = {
        name: name || 'tool',
        status: 'running',
        count: 1,
      }
      break
    }
    case 'tool_result': {
      const payload = parseJSONObject(event.payload)
      const callId =
        payload && typeof payload.call_id === 'string' ? payload.call_id : ''
      const name =
        payload && typeof payload.name === 'string' ? payload.name : ''
      if (!callId) return
      const prev = next.toolsByCallId[callId]
      const resolvedName = name || prev?.name || 'tool'
      if (!prev) {
        next.toolOrder.push(callId)
      }
      next.toolsByCallId[callId] = {
        name: resolvedName,
        status: 'completed',
        count: 1,
      }
      if (isMutatingAgentTool(resolvedName)) {
        next.ranMutatingTool = true
      }
      const clarification = parseAccountClarification(payload?.result)
      if (clarification) {
        const key = `${callId}:${JSON.stringify(clarification.accounts.map((a) => a.exchange_id))}`
        if (!next.clarificationKeys.has(key)) {
          next.clarificationKeys.add(key)
          next.accountClarifications.push(clarification)
        }
      }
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
      if (!proposalId) return
      next.proposals = next.proposals.map((p) =>
        p.proposal_id === proposalId
          ? {
              ...p,
              status:
                payload?.status === 'confirmed' ||
                payload?.status === 'cancelled' ||
                payload?.status === 'expired' ||
                payload?.status === 'superseded' ||
                payload?.status === 'failed'
                  ? payload.status
                  : p.status,
              resolvedOption:
                typeof payload?.option === 'string'
                  ? payload.option
                  : p.resolvedOption,
              resolutionMessage:
                typeof payload?.message === 'string'
                  ? payload.message
                  : p.resolutionMessage,
              operationId:
                typeof payload?.operation_id === 'string'
                  ? payload.operation_id
                  : p.operationId,
              stage:
                typeof payload?.stage === 'string' ? payload.stage : p.stage,
              resultPayload:
                payload?.result &&
                typeof payload.result === 'object' &&
                !Array.isArray(payload.result)
                  ? (payload.result as Record<string, unknown>)
                  : p.resultPayload,
            }
          : p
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

function completeToolsInPlace(next: TaskStreamState) {
  for (const callId of next.toolOrder) {
    const tool = next.toolsByCallId[callId]
    if (tool && tool.status === 'running') {
      next.toolsByCallId[callId] = { ...tool, status: 'completed' }
    }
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
      const key = tool.call_id
      if (!key) continue
      if (!next.toolsByCallId[key]) {
        next.toolOrder.push(key)
      }
      next.toolsByCallId[key] = {
        name: tool.name || next.toolsByCallId[key]?.name || 'tool',
        status: 'completed',
        count: 1,
      }
    }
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
    // Keep the contiguous frontier intact so missing deltas/snapshots merge before sealing.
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

// mergeStreamProposals never lets a stale pending snapshot from original
// action_proposal events overwrite a locally resolved card's terminal status
// and outcome fields (e.g. a card that just failed confirmation).
function mergeStreamProposals(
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
      // Stream carries only the original creation snapshot. Preserve any
      // local progress (terminal status, alreadyResolved, errorMessage or
      // invalidation) that happened while the task kept streaming.
      const locallyTouched =
        existing.status !== 'pending' ||
        Boolean(existing.alreadyResolved) ||
        Boolean(existing.errorMessage) ||
        Boolean(existing.invalidated)
      return locallyTouched ? { ...p, ...existing } : p
    }
    // Stream carries a resolution snapshot: apply it while keeping local-only
    // fields it does not carry (stop polling/outcome kind, etc.).
    return { ...existing, ...p }
  })
  // Cards hydrated into this message that are not part of this task's event
  // stream must not be dropped by a stream-state commit.
  for (const existing of existingProposals) {
    if (!seen.has(existing.proposal_id)) merged.push(existing)
  }
  return merged
}
