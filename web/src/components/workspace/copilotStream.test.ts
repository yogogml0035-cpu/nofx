import { describe, expect, it } from 'vitest'
import type { AgentTaskEvent } from '../../types/agent'
import {
  applyTaskEvent,
  applyTaskSnapshot,
  applyTaskTerminal,
  createTaskStreamState,
} from './copilotStream'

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
    const granted = JSON.stringify({ call_id: 'c-1', name: 'get_positions' })
    const result = JSON.stringify({
      call_id: 'c-1',
      name: 'get_positions',
      ok: true,
    })
    const proposal = JSON.stringify({
      proposal_id: 'p-1',
      action_kind: 'trader.stop',
      title: 'Stop Alpha',
      summary: 'Stop Alpha',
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
      name: 'get_positions',
      status: 'completed',
      count: 1,
    })
    expect(state.proposals).toHaveLength(1)
    expect(state.proposals[0].proposal_id).toBe('p-1')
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
      name: 'execute_trade',
      ok: true,
      result: JSON.stringify(clarification),
    })

    state = applyTaskEvent(state, ev(1, 'tool_result', payload))
    state = applyTaskEvent(state, ev(1, 'tool_result', payload))

    expect(state.accountClarifications).toHaveLength(1)
    expect(state.accountClarifications[0]).toEqual(clarification)
  })
})
