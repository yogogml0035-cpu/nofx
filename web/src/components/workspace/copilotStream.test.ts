import { describe, expect, it } from 'vitest'
import type { AgentTaskEvent } from '../../types/agent'
import { prepareAgentMessagesForPersistence } from '../../lib/agentChatStorage'
import { formatProposalOutcomeMessage } from './proposalV2Labels'
import {
  applyTaskEvent,
  applyTaskSnapshot,
  applyTaskStreamStateToMessages,
  applyTaskTerminal,
  createTaskStreamState,
  taskStreamToolCalls,
} from './copilotStream'
import type { AgentMessage } from '../../types/agent'

function ev(
  seq: number,
  type: string,
  payload: string,
  taskId = 'task-1'
): AgentTaskEvent {
  return {
    task_id: taskId,
    seq,
    attempt: 1,
    source_seq: seq,
    type,
    payload,
    size_bytes: payload.length,
    created_at: '2026-12-28T10:00:00Z',
  }
}

describe('copilotStream ordered task reducer', () => {
  it('merges duplicate and out-of-order fragments exactly preserving digits, whitespace, and newlines', () => {
    let state = createTaskStreamState('task-1', 0)

    state = applyTaskEvent(
      state,
      ev(1, 'delta', JSON.stringify({ text: '0.' }))
    )
    state = applyTaskEvent(state, ev(2, 'delta', JSON.stringify({ text: '0' })))
    // Duplicate seq 2 must be ignored.
    state = applyTaskEvent(state, ev(2, 'delta', JSON.stringify({ text: '0' })))
    expect(state.text).toBe('0.0')
    expect(state.lastContiguousSeq).toBe(2)

    // Out-of-order seq 4 arrives before seq 3 -> buffered, gap triggers backfill.
    state = applyTaskEvent(
      state,
      ev(4, 'delta', JSON.stringify({ text: ' USDT\n' }))
    )
    expect(state.text).toBe('0.0')
    expect(state.lastContiguousSeq).toBe(2)
    expect(state.needsBackfill).toBe(true)

    // Backfill supplies seq 3 -> drains buffered seq 4 in order.
    state = applyTaskEvent(state, ev(3, 'delta', JSON.stringify({ text: '5' })))
    expect(state.text).toBe('0.05 USDT\n')
    expect(state.lastContiguousSeq).toBe(4)
    expect(state.needsBackfill).toBe(false)

    // Whitespace-only and repeated character deltas are never stripped or deduped by text prefix.
    state = applyTaskEvent(
      state,
      ev(5, 'delta', JSON.stringify({ text: '  ' }))
    )
    state = applyTaskEvent(state, ev(6, 'delta', JSON.stringify({ text: '0' })))
    state = applyTaskEvent(state, ev(7, 'delta', JSON.stringify({ text: '0' })))
    state = applyTaskEvent(
      state,
      ev(8, 'delta', JSON.stringify({ text: '\n' }))
    )
    expect(state.text).toBe('0.05 USDT\n  00\n')
    expect(state.lastContiguousSeq).toBe(8)
  })

  it('never duplicates text on terminal replay or snapshot resume and enforces a single terminal', () => {
    let state = createTaskStreamState('task-1', 1)
    state = applyTaskEvent(
      state,
      ev(1, 'delta', JSON.stringify({ text: '0.05 USDT\n' }))
    )
    state = applyTaskSnapshot(state, {
      type: 'snapshot',
      task_id: 'task-1',
      session_version: 1,
      seq: 2,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:05.123Z',
      snapshot: {
        task_id: 'task-1',
        state: 'completed',
        text: '0.05 USDT\n',
        prompt_tokens: 1,
        completion_tokens: 2,
        event_count: 2,
        last_seq: 2,
      },
    })
    expect(state.text).toBe('0.05 USDT\n')
    expect(state.lastContiguousSeq).toBe(2)

    state = applyTaskTerminal(state, {
      type: 'terminal',
      task_id: 'task-1',
      session_version: 1,
      seq: 2,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:05.123Z',
    })
    // Replaying a conflicting terminal must not overwrite the first terminal or duplicate text.
    state = applyTaskTerminal(state, {
      type: 'terminal',
      task_id: 'task-1',
      session_version: 1,
      seq: 2,
      state: 'failed',
      terminal_reason: 'late_conflict',
      terminal_committed_at: '2026-12-28T10:00:09.000Z',
    })
    expect(state.text).toBe('0.05 USDT\n')
    expect(state.terminalState).toBe('completed')
    expect(state.completedAt).toBe('2026-12-28T10:00:05.123Z')
  })

  it('deduplicates tool calls by call_id and proposals by proposal_id on replay', () => {
    let state = createTaskStreamState('task-1', 0)
    const granted = JSON.stringify({
      call_id: 'c-1',
      kind: 'positions',
      state: 'running',
    })
    const result = JSON.stringify({
      call_id: 'c-1',
      kind: 'positions',
      state: 'completed',
    })
    const proposal = JSON.stringify({
      proposal_id: 'p-1',
      action_kind: 'trader.stop',
      target_name: 'Alpha',
      warnings: [],
      params: {},
      diff: [],
      affected_traders: [],
      options: [],
      expires_at: '2099-01-01T00:00:00Z',
      status: 'pending',
    })
    state = applyTaskEvent(state, ev(1, 'tool_granted', granted))
    state = applyTaskEvent(state, ev(1, 'tool_granted', granted))
    state = applyTaskEvent(state, ev(2, 'tool_result', result))
    state = applyTaskEvent(state, ev(3, 'action_proposal', proposal))
    state = applyTaskEvent(state, ev(3, 'action_proposal', proposal))

    expect(state.toolOrder).toEqual(['c-1'])
    expect(state.toolsByCallId['c-1']).toEqual({
      call_id: 'c-1',
      kind: 'positions',
      state: 'completed',
    })
    expect(state.proposals).toHaveLength(1)
    expect(state.proposals[0].proposal_id).toBe('p-1')
  })

  it('applyTaskStreamStateToMessages never downgrades a locally failed proposal back to pending', () => {
    let state = createTaskStreamState('task-1', 0)
    const proposal = JSON.stringify({
      proposal_id: 'p-live-failed',
      action_kind: 'trader.start',
      target_name: 'Short',
      warnings: [],
      params: {},
      diff: [],
      affected_traders: [],
      options: [
        { key: 'confirm', style: 'primary' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T00:00:00Z',
      status: 'pending',
    })
    state = applyTaskEvent(state, ev(1, 'action_proposal', proposal))

    const messages: AgentMessage[] = [
      {
        id: 'bot-live',
        role: 'bot',
        text: '',
        time: '12:00',
        taskId: 'task-1',
        proposals: [
          {
            ...state.proposals[0],
            status: 'failed',
            code: 'ACCOUNT_BUSY',
            params: { occupant_name: '长线' },
          },
        ],
      },
    ]
    const out = applyTaskStreamStateToMessages(
      messages,
      'bot-live',
      state,
      '12:01'
    )
    expect(out[0].proposals?.[0]?.status).toBe('failed')
    expect(out[0].proposals?.[0]?.code).toBe('ACCOUNT_BUSY')
    expect(out[0].proposals?.[0]?.params).toEqual({ occupant_name: '长线' })
  })

  it('applyTaskStreamStateToMessages keeps locally hydrated cards missing from streamProposals', () => {
    let state = createTaskStreamState('task-1', 0)
    const proposal = JSON.stringify({
      proposal_id: 'p-in-stream',
      action_kind: 'trader.start',
      target_name: 'A',
      warnings: [],
      params: {},
      diff: [],
      affected_traders: [],
      options: [],
      expires_at: '2099-01-01T00:00:00Z',
      status: 'pending',
    })
    state = applyTaskEvent(state, ev(1, 'action_proposal', proposal))
    const messages: AgentMessage[] = [
      {
        id: 'bot-1',
        role: 'bot',
        text: '',
        time: '12:00',
        taskId: 'task-1',
        proposals: [
          state.proposals[0],
          {
            ...state.proposals[0],
            proposal_id: 'p-hydrated-only',
            target_name: 'Hydrated other card',
          },
        ],
      },
    ]
    const out = applyTaskStreamStateToMessages(
      messages,
      'bot-1',
      state,
      '12:01'
    )
    const ids = out[0].proposals?.map((p) => p.proposal_id)
    expect(ids).toEqual(['p-in-stream', 'p-hydrated-only'])
  })

  it('stream commits preserve local errorCode and alreadyResolved on a pending card and stop warning fields', () => {
    const base = (id: string, kind: string, status: string) => ({
      proposal_id: id,
      action_kind: kind,
      target_name: 'Alpha',
      warnings: [],
      params: {},
      diff: [],
      affected_traders: [],
      options: [],
      expires_at: '2099-01-01T00:00:00Z',
      status: status as 'pending',
    })
    const state = {
      ...createTaskStreamState('task-1', 0),
      proposals: [
        base('p-err', 'trader.start', 'pending'),
        base('p-stop', 'trader.stop', 'pending'),
      ],
      proposalIds: new Set(['p-err', 'p-stop']),
    }
    const messages: AgentMessage[] = [
      {
        id: 'bot-1',
        role: 'bot',
        text: '',
        time: '12:00',
        proposals: [
          {
            ...base('p-err', 'trader.start', 'pending'),
            errorCode: 'PROPOSAL_INTERNAL_ERROR',
            reconcileRequired: true,
          },
          {
            ...base('p-stop', 'trader.stop', 'confirmed'),
            status: 'confirmed' as const,
            stopOutcomeKind: 'warning' as const,
            stopPolling: true,
            stage: 'succeeded',
            operationId: 'op-9',
            resultPayload: {
              status: 'succeeded',
              cancel_items: [{ order_id: 'g1', status: 'pending' }],
            },
          },
        ],
      },
    ]
    const out = applyTaskStreamStateToMessages(
      messages,
      'bot-1',
      state as never,
      '12:01'
    )
    const pErr = out[0].proposals?.find((p) => p.proposal_id === 'p-err')
    const pStop = out[0].proposals?.find((p) => p.proposal_id === 'p-stop')
    expect(pErr?.errorCode).toBe('PROPOSAL_INTERNAL_ERROR')
    expect(pErr?.reconcileRequired).toBe(true)
    expect(pStop?.status).toBe('confirmed')
    expect(pStop?.stopOutcomeKind).toBe('warning')
    expect(pStop?.stopPolling).toBe(true)
    expect(formatProposalOutcomeMessage(pStop!, 'en')).toContain(
      '1 grid cancel(s) pending'
    )

    messages[0].proposals![0] = {
      ...messages[0].proposals![0],
      errorCode: undefined,
      reconcileRequired: false,
      alreadyResolved: true,
    }
    const out2 = applyTaskStreamStateToMessages(
      messages,
      'bot-1',
      state as never,
      '12:02'
    )
    expect(
      out2[0].proposals?.find((p) => p.proposal_id === 'p-err')?.alreadyResolved
    ).toBe(true)
  })

  it('ignores events belonging to another task or session generation', () => {
    let state = createTaskStreamState('task-1', 2)
    state = applyTaskEvent(
      state,
      ev(1, 'delta', JSON.stringify({ text: 'wrong-task' }), 'task-2'),
      2
    )
    state = applyTaskEvent(
      state,
      ev(1, 'delta', JSON.stringify({ text: 'stale-gen' }), 'task-1'),
      1
    )
    expect(state.text).toBe('')
    expect(state.lastContiguousSeq).toBe(0)
  })

  it('defers a standalone terminal frame across a sequence gap until missing events or snapshot fill it', () => {
    let state = createTaskStreamState('task-1', 0)
    state = applyTaskEvent(
      state,
      ev(1, 'delta', JSON.stringify({ text: '0.' }))
    )
    state = applyTaskEvent(
      state,
      ev(3, 'delta', JSON.stringify({ text: ' USDT\n' }))
    )

    state = applyTaskTerminal(state, {
      type: 'terminal',
      task_id: 'task-1',
      session_version: 0,
      seq: 4,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:05.123Z',
    })
    expect(state.text).toBe('0.')
    expect(state.lastContiguousSeq).toBe(1)
    expect(state.highestSeenSeq).toBe(4)
    expect(state.buffered.size).toBe(1)
    expect(state.needsBackfill).toBe(true)
    expect(state.terminalState).toBeUndefined()
    expect(state.connectionState).not.toBe('terminal')

    // Missing seq 2 drains buffered seq 3 and then promotes the deferred terminal once without duplicating text.
    state = applyTaskEvent(
      state,
      ev(2, 'delta', JSON.stringify({ text: '05' }))
    )
    expect(state.text).toBe('0.05 USDT\n')
    expect(state.lastContiguousSeq).toBe(4)
    expect(state.buffered.size).toBe(0)
    expect(state.needsBackfill).toBe(false)
    expect(state.terminalState).toBe('completed')
    expect(state.completedAt).toBe('2026-12-28T10:00:05.123Z')
    expect(state.connectionState).toBe('terminal')
  })

  it('resolves a deferred terminal via snapshot or synthesized last_seq without losing text or leaving backfill stuck', () => {
    let snapState = createTaskStreamState('task-1', 0)
    snapState = applyTaskEvent(
      snapState,
      ev(1, 'delta', JSON.stringify({ text: '0.' }))
    )
    snapState = applyTaskEvent(
      snapState,
      ev(3, 'delta', JSON.stringify({ text: ' USDT\n' }))
    )
    snapState = applyTaskTerminal(snapState, {
      type: 'terminal',
      task_id: 'task-1',
      session_version: 0,
      seq: 4,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:05.123Z',
    })
    snapState = applyTaskSnapshot(snapState, {
      type: 'snapshot',
      task_id: 'task-1',
      session_version: 0,
      seq: 4,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:05.123Z',
      snapshot: {
        task_id: 'task-1',
        state: 'completed',
        text: '0.05 USDT\n',
        prompt_tokens: 1,
        completion_tokens: 2,
        event_count: 4,
        last_seq: 4,
      },
    })
    expect(snapState.text).toBe('0.05 USDT\n')
    expect(snapState.lastContiguousSeq).toBe(4)
    expect(snapState.buffered.size).toBe(0)
    expect(snapState.needsBackfill).toBe(false)
    expect(snapState.terminalState).toBe('completed')

    // Empty-buffer gap stays pending until all missing seqs arrive.
    let emptyGap = createTaskStreamState('task-1', 0)
    emptyGap = applyTaskEvent(
      emptyGap,
      ev(1, 'delta', JSON.stringify({ text: '0.' }))
    )
    emptyGap = applyTaskTerminal(emptyGap, {
      type: 'terminal',
      task_id: 'task-1',
      session_version: 0,
      seq: 4,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:06.000Z',
    })
    expect(emptyGap.needsBackfill).toBe(true)
    expect(emptyGap.terminalState).toBeUndefined()
    emptyGap = applyTaskEvent(
      emptyGap,
      ev(2, 'delta', JSON.stringify({ text: '05' }))
    )
    expect(emptyGap.lastContiguousSeq).toBe(2)
    expect(emptyGap.needsBackfill).toBe(true)
    expect(emptyGap.terminalState).toBeUndefined()
    emptyGap = applyTaskEvent(
      emptyGap,
      ev(3, 'delta', JSON.stringify({ text: ' USDT\n' }))
    )
    expect(emptyGap.text).toBe('0.05 USDT\n')
    expect(emptyGap.lastContiguousSeq).toBe(4)
    expect(emptyGap.needsBackfill).toBe(false)
    expect(emptyGap.terminalState).toBe('completed')

    // Synthesized terminal whose seq equals the last event seq (no separate terminal event row).
    let synthState = createTaskStreamState('task-1', 0)
    synthState = applyTaskEvent(
      synthState,
      ev(1, 'delta', JSON.stringify({ text: '0.' }))
    )
    synthState = applyTaskEvent(
      synthState,
      ev(3, 'delta', JSON.stringify({ text: ' USDT\n' }))
    )
    synthState = applyTaskTerminal(synthState, {
      type: 'terminal',
      task_id: 'task-1',
      session_version: 0,
      seq: 3,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:07.000Z',
    })
    expect(synthState.terminalState).toBeUndefined()
    expect(synthState.needsBackfill).toBe(true)
    synthState = applyTaskEvent(
      synthState,
      ev(2, 'delta', JSON.stringify({ text: '05' }))
    )
    expect(synthState.text).toBe('0.05 USDT\n')
    expect(synthState.lastContiguousSeq).toBe(3)
    expect(synthState.needsBackfill).toBe(false)
    expect(synthState.terminalState).toBe('completed')
  })

  it('extracts structured account_clarification_required payloads from tool_result events without duplicating', () => {
    let state = createTaskStreamState('task-1', 0)
    const clarification = {
      status: 'account_clarification_required',
      requires_account_selection: true,
      message: 'Multiple usable accounts exist. Specify exchange_id.',
      accounts: [
        {
          exchange_id: 'gate-1',
          exchange: 'gate',
          name: 'Gate Main',
          account_name: 'Main',
          testnet: false,
        },
        {
          exchange_id: 'gate-2',
          exchange: 'gate',
          name: 'Gate Test',
          account_name: 'Paper',
          testnet: true,
        },
      ],
    }
    const payload = JSON.stringify({
      call_id: 'call-clarify',
      kind: 'trade_execute',
      state: 'completed',
      account_choices: clarification.accounts.map((a) => ({
        ...a,
        internal_secret: 'must-drop',
      })),
      result: JSON.stringify(clarification),
    })

    state = applyTaskEvent(state, ev(1, 'tool_result', payload))
    state = applyTaskEvent(state, ev(1, 'tool_result', payload))

    expect(state.accountClarifications).toHaveLength(1)
    expect(state.accountClarifications[0]).toEqual({
      status: 'account_clarification_required',
      requires_account_selection: true,
      message: '',
      accounts: clarification.accounts,
    })
  })
})

describe('copilotStream call_id correlation preservation', () => {
  it('preserves UUID and 64-hex call_id verbatim across stream replay, live snapshot and snapshot-only reload', () => {
    const uuidA = '550e8400-e29b-41d4-a716-446655440000'
    const uuidB = '7c9e6679-7425-40de-944b-e07fc1f90ae7'
    const hexA = '0123456789abcdef'.repeat(4)
    const hexB = 'fedcba9876543210'.repeat(4)
    const ids = [uuidA, uuidB, hexA, hexB]
    const snapTools = ids.map((id, i) => ({
      seq: i + 1,
      call_id: id,
      kind: 'positions',
      state: (i === 1 ? 'failed' : 'completed') as 'failed' | 'completed',
    }))

    let live = createTaskStreamState('task-1', 0)
    ids.forEach((id, i) => {
      live = applyTaskEvent(
        live,
        ev(
          i * 2 + 1,
          'tool_granted',
          JSON.stringify({ call_id: id, kind: 'positions', state: 'running' })
        )
      )
      live = applyTaskEvent(
        live,
        ev(
          i * 2 + 2,
          'tool_result',
          JSON.stringify({
            call_id: id,
            kind: 'positions',
            state: i === 1 ? 'failed' : 'completed',
          })
        )
      )
    })
    live = applyTaskEvent(
      live,
      ev(
        20,
        'tool_result',
        JSON.stringify({
          call_id: uuidA,
          kind: 'positions',
          state: 'completed',
        })
      )
    )
    expect(live.toolOrder).toEqual(ids)

    const frame = {
      type: 'snapshot' as const,
      task_id: 'task-1',
      session_version: 0,
      seq: 21,
      state: 'completed' as const,
      terminal_committed_at: '2026-12-31T00:00:00.000Z',
      snapshot: {
        task_id: 'task-1',
        state: 'completed' as const,
        text: '',
        tools: snapTools,
        proposals: [],
        prompt_tokens: 0,
        completion_tokens: 0,
        event_count: 21,
        last_seq: 21,
      },
    }
    const merged = applyTaskSnapshot(live, frame)
    expect(merged.toolOrder).toEqual(ids)
    expect(merged.toolsByCallId[uuidA].state).toBe('completed')
    expect(merged.toolsByCallId[uuidB].state).toBe('failed')
    expect(merged.toolsByCallId[hexA].call_id).toBe(hexA)
    expect(merged.toolsByCallId[hexB].call_id).toBe(hexB)

    const reloaded = applyTaskSnapshot(
      createTaskStreamState('task-1', 0),
      frame
    )
    expect(reloaded.toolOrder).toEqual(ids)
    expect(Object.keys(reloaded.toolsByCallId).sort()).toEqual([...ids].sort())
  })
})

describe('copilotStream unknown tool state recovery', () => {
  it('advances unknown mutating tool to completed on tool_result and sets ranMutatingTool', () => {
    const initial = createTaskStreamState('task-1', 0, 0, '', [
      { call_id: 'c1', kind: 'trade_execute', state: 'unknown' },
    ])
    expect(initial.ranMutatingTool).toBe(false)

    const next = applyTaskEvent(
      initial,
      ev(
        1,
        'tool_result',
        JSON.stringify({
          call_id: 'c1',
          kind: 'trade_execute',
          state: 'completed',
        })
      )
    )
    expect(next.toolsByCallId.c1.state).toBe('completed')
    expect(next.ranMutatingTool).toBe(true)
  })

  it('advances unknown tool to failed from snapshot without reporting success', () => {
    const initial = createTaskStreamState('task-1', 0, 0, '', [
      { call_id: 'c2', kind: 'strategy_write', state: 'unknown' },
    ])
    const next = applyTaskSnapshot(initial, {
      type: 'snapshot',
      task_id: 'task-1',
      session_version: 0,
      seq: 2,
      state: 'running',
      snapshot: {
        task_id: 'task-1',
        state: 'running',
        text: '',
        tools: [
          { seq: 2, call_id: 'c2', kind: 'strategy_write', state: 'failed' },
        ],
        proposals: [],
        prompt_tokens: 0,
        completion_tokens: 0,
        event_count: 2,
        last_seq: 2,
      },
    })
    expect(next.toolsByCallId.c2.state).toBe('failed')
    expect(next.ranMutatingTool).toBe(false)
  })

  it('keeps terminal completed tool state against late running and unknown updates', () => {
    let state = createTaskStreamState('task-1', 0)
    state = applyTaskEvent(
      state,
      ev(
        1,
        'tool_granted',
        JSON.stringify({
          call_id: 'c3',
          kind: 'trade_execute',
          state: 'running',
        })
      )
    )
    state = applyTaskEvent(
      state,
      ev(
        2,
        'tool_result',
        JSON.stringify({ call_id: 'c3', state: 'completed' })
      )
    )
    state = applyTaskEvent(
      state,
      ev(3, 'tool_granted', JSON.stringify({ call_id: 'c3', state: 'running' }))
    )
    state = applyTaskEvent(
      state,
      ev(4, 'tool_result', JSON.stringify({ call_id: 'c3', state: 'unknown' }))
    )
    expect(state.toolsByCallId.c3.state).toBe('completed')
    expect(state.ranMutatingTool).toBe(true)
  })

  it('matches continuous subscription after persistence turns running tools unknown and backfill arrives', () => {
    const granted = (seq: number, callId: string, kind: string) =>
      ev(
        seq,
        'tool_granted',
        JSON.stringify({ call_id: callId, kind, state: 'running' })
      )
    let continuous = createTaskStreamState('task-1', 0)
    continuous = applyTaskEvent(continuous, granted(1, 'c1', 'trade_execute'))
    continuous = applyTaskEvent(continuous, granted(2, 'c2', 'get_positions'))

    const projected = applyTaskStreamStateToMessages(
      [{ id: 'bot-1', role: 'bot', text: '', time: '' }],
      'bot-1',
      continuous,
      ''
    )
    const persisted = prepareAgentMessagesForPersistence(projected)
    expect(persisted[0].toolCalls?.map((t) => t.state)).toEqual([
      'unknown',
      'unknown',
    ])

    const r1 = ev(
      3,
      'tool_result',
      JSON.stringify({
        call_id: 'c1',
        kind: 'trade_execute',
        state: 'completed',
      })
    )
    const r2 = ev(
      4,
      'tool_result',
      JSON.stringify({
        call_id: 'c2',
        kind: 'get_positions',
        state: 'completed',
      })
    )
    continuous = applyTaskEvent(applyTaskEvent(continuous, r1), r2)

    const resumedFromEvents = applyTaskEvent(
      applyTaskEvent(
        createTaskStreamState('task-1', 0, 2, '', persisted[0].toolCalls),
        r1
      ),
      r2
    )
    expect(taskStreamToolCalls(resumedFromEvents)).toEqual(
      taskStreamToolCalls(continuous)
    )
    expect(resumedFromEvents.ranMutatingTool).toBe(true)

    const frame = {
      type: 'snapshot' as const,
      task_id: 'task-1',
      session_version: 0,
      seq: 5,
      state: 'completed' as const,
      snapshot: {
        task_id: 'task-1',
        state: 'completed' as const,
        text: '',
        tools: [
          {
            seq: 3,
            call_id: 'c1',
            kind: 'trade_execute',
            state: 'completed' as const,
          },
          {
            seq: 4,
            call_id: 'c2',
            kind: 'get_positions',
            state: 'completed' as const,
          },
        ],
        proposals: [],
        prompt_tokens: 0,
        completion_tokens: 0,
        event_count: 5,
        last_seq: 5,
      },
    }
    continuous = applyTaskSnapshot(continuous, frame)
    const resumedFromSnapshot = applyTaskSnapshot(
      createTaskStreamState('task-1', 0, 2, '', persisted[0].toolCalls),
      frame
    )
    expect(taskStreamToolCalls(resumedFromSnapshot)).toEqual(
      taskStreamToolCalls(continuous)
    )
    expect(resumedFromSnapshot.ranMutatingTool).toBe(true)
  })
})
