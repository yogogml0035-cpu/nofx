import type { AgentStreamEvent } from '../../lib/api/agent'
import type { AgentMessage, AgentStep } from '../../types/agent'
import type { AgentToolCallTrace } from '../../types'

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

export function mergeStreamText(current: string, incoming: string): string {
  if (!incoming) return current
  if (!current) return incoming
  if (incoming === current) return current
  if (incoming.startsWith(current)) return incoming
  if (current.startsWith(incoming)) return current
  return current + incoming
}

export function appendToolCall(
  existing: AgentToolCallTrace[] | undefined,
  toolName: string
): AgentToolCallTrace[] {
  const prev = existing ?? []
  const last = prev[prev.length - 1]
  if (last && last.name === toolName) {
    return prev.map((item, idx) =>
      idx === prev.length - 1
        ? { ...item, status: 'running', count: (item.count ?? 1) + 1 }
        : { ...item, status: 'completed' }
    )
  }
  return [
    ...prev.map((item) =>
      item.status === 'running'
        ? { ...item, status: 'completed' as const }
        : item
    ),
    { name: toolName, status: 'running', count: 1 },
  ]
}

export function completeToolCalls(
  existing: AgentToolCallTrace[] | undefined
): AgentToolCallTrace[] | undefined {
  if (!existing || existing.length === 0) return existing
  return existing.map((item) =>
    item.status === 'running' ? { ...item, status: 'completed' as const } : item
  )
}

export function appendStep(
  existing: AgentStep[] | undefined,
  step: AgentStep
): AgentStep[] {
  const prev = existing ?? []
  const index = prev.findIndex((item) => item.id === step.id)
  if (index === -1) return [...prev, step]
  return prev.map((item, idx) => (idx === index ? { ...item, ...step } : item))
}

export function parsePlanSteps(data: string): AgentStep[] {
  const text = data.replace(/^🗺️\s*(Plan|计划):\s*/i, '').trim()
  if (!text) return []
  return text.split(/\s*->\s*/).map((part, idx) => ({
    id: `action-${idx + 1}`,
    label: part.replace(/^\d+\./, '').trim() || `Step ${idx + 1}`,
    status: 'pending',
  }))
}

export function parseStepEvent(data: string, fallbackIndex: number): AgentStep {
  const match =
    data.match(/Step\s+(\d+)\/(\d+):\s+(.+)$/i) ||
    data.match(/步骤\s+(\d+)\/(\d+):\s+(.+)$/)
  if (match) {
    return {
      id: `action-${match[1]}`,
      label: match[3].trim(),
      status: 'running',
      detail: data,
    }
  }
  return {
    id: `step-${fallbackIndex}`,
    label: data,
    status: 'running',
    detail: data,
  }
}

export function markLatestRunningStepCompleted(
  existing: AgentStep[] | undefined,
  detail: string
): AgentStep[] {
  const prev = existing ?? []
  for (let i = prev.length - 1; i >= 0; i -= 1) {
    if (prev[i].status === 'running') {
      return prev.map((step, idx) =>
        idx === i ? { ...step, status: 'completed', detail } : step
      )
    }
  }
  return prev
}

export interface StreamReducerContext {
  botId: string
  finalText: string
  stepCounter: number
  timeLabel: string
}

export function applyStreamEventToMessages(
  messages: AgentMessage[],
  event: Exclude<
    AgentStreamEvent,
    { type: 'error' } | { type: 'action_proposal_resolved' }
  >,
  ctx: StreamReducerContext
): AgentMessage[] {
  const { botId, finalText, stepCounter, timeLabel } = ctx
  switch (event.type) {
    case 'tool':
      return messages.map((m) =>
        m.id === botId
          ? {
              ...m,
              toolCalls: appendToolCall(m.toolCalls, event.name),
              time: timeLabel,
            }
          : m
      )
    case 'action_proposal':
      return messages.map((m) => {
        if (m.id !== botId) return m
        const prevProposals = m.proposals ?? []
        const exists = prevProposals.some(
          (p) => p.proposal_id === event.proposal.proposal_id
        )
        return {
          ...m,
          toolCalls: completeToolCalls(m.toolCalls),
          proposals: exists
            ? prevProposals
            : [...prevProposals, event.proposal],
          time: timeLabel,
        }
      })
    case 'delta':
      return messages.map((m) =>
        m.id === botId
          ? {
              ...m,
              text: finalText,
              toolCalls: completeToolCalls(m.toolCalls),
              time: timeLabel,
            }
          : m
      )
    case 'plan': {
      const parsedSteps = parsePlanSteps(event.text)
      if (parsedSteps.length === 0) return messages
      return messages.map((m) =>
        m.id === botId ? { ...m, steps: parsedSteps, time: timeLabel } : m
      )
    }
    case 'step_start':
      return messages.map((m) =>
        m.id === botId
          ? {
              ...m,
              steps: appendStep(
                m.steps,
                parseStepEvent(event.text, stepCounter)
              ),
              time: timeLabel,
            }
          : m
      )
    case 'step_complete':
      return messages.map((m) =>
        m.id === botId
          ? {
              ...m,
              steps: markLatestRunningStepCompleted(m.steps, event.text),
              time: timeLabel,
            }
          : m
      )
    case 'replan':
      return messages.map((m) =>
        m.id === botId
          ? {
              ...m,
              steps: appendStep(m.steps, {
                id: `replan-${Date.now()}`,
                label: event.text,
                status: 'replanned',
                detail: event.text,
              }),
              time: timeLabel,
            }
          : m
      )
    case 'done':
      return messages.map((m) =>
        m.id === botId
          ? {
              ...m,
              text: finalText || m.text || event.text,
              toolCalls: completeToolCalls(m.toolCalls),
              streaming: false,
              time: timeLabel,
            }
          : m
      )
  }
}

export function finalizeStreamingMessage(
  messages: AgentMessage[],
  botId: string,
  finalText: string,
  noResponseFallback: string,
  timeLabel: string
): AgentMessage[] {
  return messages.map((m) =>
    m.id === botId && m.streaming
      ? {
          ...m,
          text:
            finalText ||
            m.text ||
            (m.proposals && m.proposals.length > 0 ? '' : noResponseFallback),
          toolCalls: completeToolCalls(m.toolCalls),
          streaming: false,
          time: timeLabel,
        }
      : m
  )
}

export function applyAbortToMessage(
  messages: AgentMessage[],
  botId: string,
  timeLabel: string
): AgentMessage[] {
  return messages.map((m) =>
    m.id === botId
      ? {
          ...m,
          toolCalls: completeToolCalls(m.toolCalls),
          streaming: false,
          time: m.time || timeLabel,
        }
      : m
  )
}

export function applyErrorToMessage(
  messages: AgentMessage[],
  botId: string,
  errorText: string,
  timeLabel: string
): AgentMessage[] {
  return messages.map((m) =>
    m.id === botId
      ? {
          ...m,
          text: `⚠️ Error: ${errorText}`,
          toolCalls: completeToolCalls(m.toolCalls),
          streaming: false,
          time: timeLabel,
        }
      : m
  )
}

export function applyStopToStreamingMessages(
  messages: AgentMessage[],
  stoppedText: string,
  timeLabel: string
): AgentMessage[] {
  return messages.map((m) => {
    if (m.role !== 'bot' || !m.streaming) return m
    const nextText = m.text.trim()
      ? `${m.text.trimEnd()}\n\n${stoppedText}`
      : stoppedText
    return {
      ...m,
      text: nextText,
      toolCalls: completeToolCalls(m.toolCalls),
      streaming: false,
      time: m.time || timeLabel,
    }
  })
}
