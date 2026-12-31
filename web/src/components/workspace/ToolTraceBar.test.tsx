import '@/components/ui/test-dom'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { AgentStep, AgentTaskEvent } from '../../types/agent'
import type { AgentToolCallTrace } from '../../types'
import {
  applyTaskEvent,
  applyTaskSnapshot,
  applyTaskTerminal,
  createTaskStreamState,
  taskStreamToolCalls,
} from './copilotStream'
import { TOOL_KIND_KEYS, formatToolKindLabel } from './proposalV2Labels'
import * as toolTraceExports from './ToolTraceBar'
import { ToolTraceBar } from './ToolTraceBar'

interface GroupSummary {
  kind: string
  total: number
  failedCount: number
  unknownCount: number
  runningCount: number
  pendingCount: number
  completedCount: number
}

function groupToolTrace(
  calls: AgentToolCallTrace[],
  streaming?: boolean
): GroupSummary[] {
  const fn = (toolTraceExports as unknown as Record<string, unknown>)
    .groupToolTrace
  expect(fn).toBeTypeOf('function')
  return (fn as (c: AgentToolCallTrace[], s?: boolean) => GroupSummary[])(
    calls,
    streaming
  )
}

function call(
  callId: string,
  kind: string,
  state: string,
  extra: Record<string, unknown> = {}
): AgentToolCallTrace {
  return { call_id: callId, kind, state, ...extra } as AgentToolCallTrace
}

function taskEvent(
  taskId: string,
  seq: number,
  type: string,
  payload: Record<string, unknown>
): AgentTaskEvent {
  const body = JSON.stringify(payload)
  return {
    task_id: taskId,
    seq,
    attempt: 1,
    source_seq: seq,
    type,
    payload: body,
    size_bytes: body.length,
    created_at: '2027-01-01T00:00:00Z',
  }
}

const BACKEND_KINDS = [
  'preferences',
  'preferences_write',
  'backend_logs',
  'workspace_summary',
  'trader_evidence',
  'protection_status',
  'trader_memory',
  'decisions',
  'exchange_query',
  'exchange_write',
  'model_query',
  'model_write',
  'strategy_query',
  'strategy_write',
  'trader_write',
  'stock_search',
  'trade_execute',
  'trade_draft',
  'trade_analysis',
  'order_book_flow',
  'trade_simulation',
  'market_reference',
  'market_intelligence',
  'watchpoints_write',
  'watchlist_write',
  'positions',
  'balance',
  'market_price',
  'market_snapshot',
  'kline',
  'trade_history',
  'candidate_coins',
  'watchlist',
]

describe('ToolTraceBar groupToolTrace and AC-01 tool trace', () => {
  it('deduplicates call_id replay and keeps failed independent from later completed', () => {
    const groups = groupToolTrace([
      call('c1', 'decisions', 'completed'),
      call('c2', 'decisions', 'failed'),
      call('c2', 'decisions', 'failed'),
      call('c2', 'decisions', 'completed'),
      call('c2', 'decisions', 'running'),
      call('c3', 'decisions', 'running'),
      call('c3', 'decisions', 'completed'),
    ])
    expect(groups).toHaveLength(1)
    expect(groups[0]).toMatchObject({
      kind: 'decisions',
      total: 3,
      failedCount: 1,
      unknownCount: 0,
      runningCount: 0,
      completedCount: 2,
    })
  })

  it('does not let late running overwrite non-running states and advances pending_confirmation', () => {
    const groups = groupToolTrace([
      call('a', 'positions', 'completed'),
      call('a', 'positions', 'running'),
      call('b', 'positions', 'unknown'),
      call('b', 'positions', 'running'),
      call('c', 'positions', 'pending_confirmation'),
      call('c', 'positions', 'running'),
      call('d', 'positions', 'pending_confirmation'),
      call('d', 'positions', 'completed'),
      call('e', 'positions', 'running'),
      call('e', 'positions', 'pending_confirmation'),
    ])
    expect(groups).toHaveLength(1)
    expect(groups[0]).toMatchObject({
      total: 5,
      completedCount: 2,
      unknownCount: 1,
      pendingCount: 2,
      runningCount: 0,
      failedCount: 0,
    })
  })

  it('normalizes unknown state strings to unknown and ignores empty call_id', () => {
    const groups = groupToolTrace([
      call('u1', 'balance', 'future_state_not_in_v2'),
      call('', 'balance', 'completed'),
      call('   ', 'balance', 'failed'),
    ])
    expect(groups).toHaveLength(1)
    expect(groups[0]).toMatchObject({ total: 1, unknownCount: 1 })
  })

  it('S2: one kind row, real deduped count and constant failed count across replays and later success', () => {
    const firstTwo = [
      call('c1', 'trader_evidence', 'completed'),
      call('c2', 'trader_evidence', 'failed'),
      call('c2', 'trader_evidence', 'failed'),
      call('c2', 'trader_evidence', 'failed'),
    ]
    expect(groupToolTrace(firstTwo)[0]).toMatchObject({
      total: 2,
      failedCount: 1,
      unknownCount: 0,
    })

    const withThird = [
      ...firstTwo,
      call('c3', 'trader_evidence', 'completed'),
    ]
    expect(groupToolTrace(withThird)[0]).toMatchObject({
      total: 3,
      failedCount: 1,
      unknownCount: 0,
    })

    render(<ToolTraceBar toolCalls={withThird} streaming={false} language="zh" />)
    const trace = screen.getByTestId('copilot-tool-trace')
    const trigger = within(trace).getByRole('button')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger.textContent).toContain('失败 1')
    expect(within(trace).queryAllByTestId('copilot-tool-row')).toHaveLength(0)

    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    const rows = within(trace).getAllByTestId('copilot-tool-row')
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveTextContent(formatToolKindLabel('trader_evidence', 'zh'))
    expect(rows[0]).toHaveTextContent('×3')
    expect(rows[0]).toHaveTextContent('失败 1')
    expect(rows[0]).not.toHaveTextContent('失败 0')
    expect(rows[0].getAttribute('data-tool-state')).toBe('failed')
  })

  it('shows separate failed, unknown, and pending_confirmation badges without mixing counts', () => {
    render(
      <ToolTraceBar
        toolCalls={[
          call('c1', 'positions', 'completed'),
          call('c2', 'positions', 'failed'),
          call('c3', 'positions', 'unknown'),
          call('c4', 'positions', 'pending_confirmation'),
        ]}
        streaming={true}
        language="zh"
      />
    )
    const trigger = screen.getByRole('button')
    fireEvent.click(trigger)
    const row = screen.getByTestId('copilot-tool-row')
    expect(row).toHaveTextContent('失败 1')
    expect(row).toHaveTextContent('未知 1')
    expect(row).toHaveTextContent('待确认 1')
    expect(row).toHaveTextContent('×4')
    expect(row).not.toHaveTextContent('未知 2')
  })

  it('treats leftover running as unknown when streaming is false and never paints it completed', () => {
    const tools = [
      call('r1', 'kline', 'running'),
      call('r2', 'kline', 'completed'),
    ]
    const { rerender } = render(
      <ToolTraceBar toolCalls={tools} streaming={true} language="zh" />
    )
    expect(groupToolTrace(tools, true)[0]).toMatchObject({
      runningCount: 1,
      unknownCount: 0,
    })

    rerender(<ToolTraceBar toolCalls={tools} streaming={false} language="zh" />)
    expect(groupToolTrace(tools, false)[0]).toMatchObject({
      runningCount: 0,
      unknownCount: 1,
      completedCount: 1,
    })
    const trigger = screen.getByRole('button')
    expect(trigger.textContent).toContain('未知 1')
    fireEvent.click(trigger)
    const row = screen.getByTestId('copilot-tool-row')
    expect(row.getAttribute('data-tool-state')).toBe('unknown')
    expect(row).toHaveTextContent('未知 1')
    expect(row).not.toHaveTextContent('已完成')
    expect(row.querySelector('svg.lucide-check')).toBeNull()
  })

  it('S3: continuous SSE and compacted snapshot plus incremental recovery render identical results', () => {
    const taskId = 'task-s3'
    const events = [
      taskEvent(taskId, 1, 'tool_granted', {
        call_id: 's1',
        kind: 'trader_evidence',
        state: 'running',
      }),
      taskEvent(taskId, 2, 'tool_result', {
        call_id: 's1',
        kind: 'trader_evidence',
        state: 'completed',
      }),
      taskEvent(taskId, 3, 'tool_granted', {
        call_id: 's2',
        kind: 'trader_evidence',
        state: 'running',
      }),
      taskEvent(taskId, 4, 'tool_result', {
        call_id: 's2',
        kind: 'trader_evidence',
        state: 'failed',
      }),
      taskEvent(taskId, 5, 'tool_granted', {
        call_id: 's3',
        kind: 'positions',
        state: 'running',
      }),
      taskEvent(taskId, 6, 'tool_result', {
        call_id: 's2',
        kind: 'trader_evidence',
        state: 'failed',
      }),
    ]

    let live = createTaskStreamState(taskId, 0)
    for (const ev of events) {
      live = applyTaskEvent(live, ev, 0)
    }
    live = applyTaskEvent(live, events[3], 0)
    live = applyTaskTerminal(live, {
      type: 'terminal',
      task_id: taskId,
      session_version: 0,
      seq: 7,
      state: 'interrupted',
      terminal_reason: 'deadline_exceeded',
      terminal_committed_at: '2027-01-01T00:01:00Z',
    })

    let offline = createTaskStreamState(taskId, 0)
    offline = applyTaskSnapshot(offline, {
      type: 'snapshot',
      task_id: taskId,
      session_version: 0,
      seq: 4,
      state: 'running',
      snapshot: {
        task_id: taskId,
        state: 'running',
        text: '',
        tools: [
          { seq: 1, call_id: 's1', kind: 'trader_evidence', state: 'completed' },
          { seq: 3, call_id: 's2', kind: 'trader_evidence', state: 'failed' },
        ],
        steps: [
          { seq: 4, type: 'budget' },
          { seq: 5, type: 'planning' },
        ],
        proposals: [],
        prompt_tokens: 100,
        completion_tokens: 10,
        event_count: 4,
        last_seq: 4,
      },
    })
    for (const ev of events.slice(4)) {
      offline = applyTaskEvent(offline, ev, 0)
    }
    offline = applyTaskTerminal(offline, {
      type: 'terminal',
      task_id: taskId,
      session_version: 0,
      seq: 7,
      state: 'interrupted',
      terminal_reason: 'deadline_exceeded',
      terminal_committed_at: '2027-01-01T00:01:00Z',
    })

    const liveTools = taskStreamToolCalls(live) ?? []
    const offlineTools = taskStreamToolCalls(offline) ?? []
    expect(groupToolTrace(liveTools, false)).toEqual(
      groupToolTrace(offlineTools, false)
    )
    expect(groupToolTrace(liveTools, false)).toEqual([
      expect.objectContaining({
        kind: 'trader_evidence',
        total: 2,
        completedCount: 1,
        failedCount: 1,
      }),
      expect.objectContaining({
        kind: 'positions',
        total: 1,
        unknownCount: 1,
        completedCount: 0,
      }),
    ])

    const liveView = render(
      <ToolTraceBar toolCalls={liveTools} streaming={false} language="zh" />
    )
    fireEvent.click(screen.getByRole('button'))
    const liveText = screen.getByTestId('copilot-tool-trace').textContent
    liveView.unmount()

    render(<ToolTraceBar toolCalls={offlineTools} streaming={false} language="zh" />)
    fireEvent.click(screen.getByRole('button'))
    expect(screen.getByTestId('copilot-tool-trace').textContent).toBe(liveText)
    expect(screen.getAllByTestId('copilot-tool-row')).toHaveLength(2)
    for (const row of screen.getAllByTestId('copilot-tool-row')) {
      expect(row.getAttribute('data-tool-state')).not.toBe('completed')
      expect(row.querySelector('svg.lucide-check')).toBeNull()
    }
  })

  it('switches title and expanded rows between zh and en without collapsing', () => {
    const tools = [
      call('t1', 'positions', 'completed'),
      call('t2', 'positions', 'failed'),
      call('t3', 'balance', 'unknown'),
    ]
    const { rerender } = render(
      <ToolTraceBar toolCalls={tools} streaming={false} language="zh" />
    )
    const trigger = screen.getByRole('button')
    const zhTitle = trigger.textContent || ''
    fireEvent.click(trigger)
    const zhRows = screen
      .getAllByTestId('copilot-tool-row')
      .map((el) => el.textContent)
      .join('|')

    rerender(<ToolTraceBar toolCalls={tools} streaming={false} language="en" />)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    const enTitle = trigger.textContent || ''
    const enRows = screen
      .getAllByTestId('copilot-tool-row')
      .map((el) => el.textContent)
      .join('|')
    expect(enTitle).not.toBe(zhTitle)
    expect(enRows).not.toBe(zhRows)
    expect(trigger.textContent).toBe(
      (trigger.textContent || '').trim()
    )
    expect(enTitle).toMatch(/Tool checks/i)
    expect(enRows).toContain('Positions')
    expect(enRows).toContain('1 failed')
    expect(enRows).toContain('1 unknown')

    rerender(<ToolTraceBar toolCalls={tools} streaming={false} language="zh" />)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(trigger.textContent).toBe(zhTitle)
    expect(
      screen
        .getAllByTestId('copilot-tool-row')
        .map((el) => el.textContent)
        .join('|')
    ).toBe(zhRows)
  })

  it('uses accessible trigger name equal to localized summary and toggles with Collapsible', () => {
    render(
      <ToolTraceBar
        toolCalls={[call('a1', 'balance', 'completed')]}
        streaming={false}
        language="zh"
      />
    )
    const trigger = screen.getByRole('button', { name: '已完成 1 项查询' })
    expect(trigger).toHaveAttribute('type', 'button')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByRole('button', { name: '已完成 1 项查询' })).toBe(trigger)
  })

  it('gives every backend tool kind a non-generic localized label and generic fallback for unknown kinds', () => {
    const zhOther = formatToolKindLabel('other', 'zh')
    const enOther = formatToolKindLabel('other', 'en')
    for (const kind of BACKEND_KINDS) {
      expect(TOOL_KIND_KEYS.has(kind)).toBe(true)
      const zh = formatToolKindLabel(kind, 'zh')
      const en = formatToolKindLabel(kind, 'en')
      expect(zh).not.toBe(zhOther)
      expect(en).not.toBe(enOther)
      expect(zh).not.toBe(kind)
      expect(en).not.toBe(kind)
    }

    render(
      <ToolTraceBar
        toolCalls={[call('x1', 'mystery_unregistered_kind', 'completed')]}
        streaming={false}
        language="zh"
      />
    )
    const trace = screen.getByTestId('copilot-tool-trace')
    fireEvent.click(screen.getByRole('button'))
    expect(trace.textContent).toContain(zhOther)
    expect(trace.textContent).not.toContain('mystery_unregistered_kind')
    expect(trace.textContent).not.toContain('copilotUi.')
  })

  it('never exposes function names, args, raw result, log paths, target_label, or call_id', () => {
    const secretId = '550e8400-e29b-41d4-a716-446655440000'
    render(
      <ToolTraceBar
        toolCalls={[
          call(secretId, 'backend_logs', 'failed', {
            name: 'get_backend_logs',
            target_label: '/var/log/nofx/host-backend.log',
            args: { symbol: 'BTCUSDT' },
            result: 'raw upstream secret payload',
          }),
          call('c2-private', 'get_trader_protection_status', 'completed'),
        ]}
        streaming={false}
        language="en"
      />
    )
    fireEvent.click(screen.getByRole('button'))
    const text = screen.getByTestId('copilot-tool-trace').textContent || ''
    for (const forbidden of [
      'get_backend_logs',
      'get_trader_protection_status',
      '/var/log',
      '.log',
      'BTCUSDT',
      'raw upstream secret payload',
      secretId,
      'c2-private',
    ]) {
      expect(text).not.toContain(forbidden)
    }
  })

  it('maps legacy steps safely without rendering step.label function names or budget text', () => {
    const steps: AgentStep[] = [
      { id: 's1', label: 'get_backend_logs', status: 'completed' },
      {
        id: 's2',
        label: 'call get_positions {"symbol":"ETHUSDT"} in /var/log/app.log',
        status: 'completed',
      },
      { id: 's3', label: 'budget_exhausted skipped placeholder', status: 'pending' },
    ]
    render(<ToolTraceBar toolCalls={[]} steps={steps} streaming={false} language="zh" />)
    const trigger = screen.getByRole('button')
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    const text = screen.getByTestId('copilot-tool-trace').textContent || ''
    expect(text).toContain(formatToolKindLabel('backend_logs', 'zh'))
    expect(text).toContain(formatToolKindLabel('positions', 'zh'))
    for (const forbidden of [
      'get_backend_logs',
      'get_positions',
      'ETHUSDT',
      '/var/log',
      'app.log',
      'budget_exhausted',
      'placeholder',
      's1',
      's2',
    ]) {
      expect(text).not.toContain(forbidden)
    }
  })
})

describe('T10 R2 legacy steps budget placeholder truth (S3)', () => {
  it('excludes budget placeholder steps from legacy rows and summary counts while keeping real tools', () => {
    const steps: AgentStep[] = [
      { id: 's1', label: 'get_positions', status: 'completed' },
      { id: 's2', label: 'get_balance', status: 'completed' },
      {
        id: 's3',
        label: 'budget_exhausted skipped placeholder',
        status: 'pending',
      },
    ]
    render(
      <ToolTraceBar
        toolCalls={[]}
        steps={steps}
        streaming={false}
        language="zh"
      />
    )
    const trigger = screen.getByRole('button')
    fireEvent.click(trigger)
    const trace = screen.getByTestId('copilot-tool-trace')
    expect(screen.getAllByTestId('copilot-tool-row')).toHaveLength(2)
    expect(trace.textContent).toContain(formatToolKindLabel('positions', 'zh'))
    expect(trace.textContent).toContain(formatToolKindLabel('balance', 'zh'))
    expect(trace.textContent).not.toContain('budget_exhausted')
    expect(trace.textContent).not.toContain('placeholder')
    expect(trace.textContent).not.toContain('未知')
    expect(trigger.textContent).toContain('2')
    expect(trigger.textContent).not.toContain('3')
  })

  it('renders no tool trace bar when legacy steps contain only budget placeholders', () => {
    const steps = [
      { id: 'b1', label: 'budget', status: 'pending', type: 'budget' },
      {
        id: 'b2',
        label: 'budget_exhausted skipped placeholder',
        status: 'pending',
      },
    ] as unknown as AgentStep[]
    render(
      <ToolTraceBar
        toolCalls={[]}
        steps={steps}
        streaming={false}
        language="en"
      />
    )
    expect(screen.queryByTestId('copilot-tool-trace')).toBeNull()
  })

  it('keeps structured toolCalls dedup and failed count authoritative over legacy budget steps', () => {
    render(
      <ToolTraceBar
        toolCalls={[
          call('c1', 'positions', 'completed'),
          call('c2', 'decisions', 'failed'),
          call('c2', 'decisions', 'failed'),
          call('c3', 'decisions', 'completed'),
        ]}
        steps={[
          {
            id: 's3',
            label: 'budget_exhausted skipped placeholder',
            status: 'pending',
          },
        ]}
        streaming={false}
        language="zh"
      />
    )
    fireEvent.click(screen.getByRole('button'))
    expect(screen.getAllByTestId('copilot-tool-row')).toHaveLength(2)
    expect(screen.getByTestId('copilot-tool-trace').textContent).toContain(
      '失败 1'
    )
  })
})
