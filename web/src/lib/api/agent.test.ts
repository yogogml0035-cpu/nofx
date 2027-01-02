import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentApiError,
  cancelAgentProposal,
  cancelAgentTask,
  clearAgentSession,
  confirmAgentProposal,
  createAgentTask,
  getAgentSession,
  getAgentTaskEvents,
  isAgentApiError,
  isModelGateError,
  isPositionRefStaleError,
  isProposalTargetRequiredError,
  parseActionProposal,
  subscribeAgentTaskEvents,
} from './agent'
import type { AgentTaskStreamFrame } from '../../types/agent'

function makeChunkedStream(chunks: string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder()
  return new ReadableStream({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    },
  })
}

describe('agent API client', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('subscribes to task SSE with auth and Last-Event-ID, skips heartbeats without moving cursor, and parses snapshot/event/terminal', async () => {
    const proposalPayload = {
      proposal_id: 'prop_abc123',
      action_kind: 'strategy.update',
      target_name: 'Momentum',
      warnings: [],
      params: {},
      diff: [],
      affected_traders: [
        {
          trader_id: 't-1',
          trader_name: 'Alpha',
          is_running: false,
          desired_state: 'running',
          runtime_status: 'restricted',
        },
      ],
      options: [{ key: 'confirm', style: 'primary' }],
      expires_at: '2099-01-01T00:05:00Z',
      status: 'pending',
    }
    const propEvent = JSON.stringify({
      task_id: 'task-1',
      session_version: 2,
      seq: 3,
      attempt: 1,
      source_seq: 3,
      type: 'action_proposal',
      payload: JSON.stringify(proposalPayload),
      size_bytes: 100,
      created_at: '2026-12-28T10:00:01Z',
    })
    const deltaEvent = JSON.stringify({
      task_id: 'task-1',
      session_version: 2,
      seq: 2,
      attempt: 1,
      source_seq: 2,
      type: 'delta',
      payload: JSON.stringify({ text: '0.05 USDT\n' }),
      size_bytes: 20,
      created_at: '2026-12-28T10:00:00Z',
    })
    const terminalFrame = JSON.stringify({
      task_id: 'task-1',
      session_version: 2,
      seq: 4,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:00:05.123456Z',
    })

    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        makeChunkedStream([
          ': ping\r\n\r\n',
          'id: 2\nevent: delta\ndata: ' + deltaEvent.slice(0, 35),
          deltaEvent.slice(35) + '\n\n',
          ': ping\n\n',
          `id: 3\nevent: action_proposal\ndata: ${propEvent}\n\n`,
          `id: 4\nevent: terminal\ndata: ${terminalFrame}\n\n`,
        ]),
        { status: 200, headers: { 'Content-Type': 'text/event-stream' } }
      )
    )
    vi.stubGlobal('fetch', fetchMock)

    const frames: AgentTaskStreamFrame[] = []
    let heartbeats = 0
    await subscribeAgentTaskEvents({
      taskId: 'task-1',
      lastEventId: 1,
      token: 'jwt-1',
      onFrame: (frame) => frames.push(frame),
      onHeartbeat: () => {
        heartbeats += 1
      },
    })

    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/agent/tasks/task-1/events')
    expect(init.method).toBe('GET')
    expect(init.headers.Authorization).toBe('Bearer jwt-1')
    expect(init.headers.Accept).toBe('text/event-stream')
    expect(init.headers['Last-Event-ID']).toBe('1')
    expect(heartbeats).toBe(2)
    expect(frames).toHaveLength(3)
    expect(frames[0]).toMatchObject({
      type: 'event',
      session_version: 2,
      event: { seq: 2, type: 'delta', payload: JSON.stringify({ text: '0.05 USDT\n' }) },
    })
    expect(frames[1]).toMatchObject({
      type: 'event',
      event: { seq: 3, type: 'action_proposal' },
    })
    expect(
      parseActionProposal({
        proposal_id: 'prop_abc123',
        action_kind: 'strategy.update',
        target_name: 'Momentum',
        status: 'pending',
        affected_traders: [
          {
            trader_id: 't-1',
            trader_name: 'Alpha',
            is_running: false,
            desired_state: 'running',
            runtime_status: 'restricted',
          },
          {
            trader_id: 't-2',
            trader_name: 'Beta',
            is_running: true,
            desired_state: 'invalid',
            runtime_status: 'unknown',
          },
        ],
      })?.affected_traders
    ).toEqual([
      {
        trader_id: 't-1',
        trader_name: 'Alpha',
        is_running: false,
        desired_state: 'running',
        runtime_status: 'restricted',
      },
      {
        trader_id: 't-2',
        trader_name: 'Beta',
        is_running: true,
      },
    ])
    expect(frames[2]).toEqual({
      type: 'terminal',
      task_id: 'task-1',
      session_version: 2,
      seq: 4,
      state: 'completed',
      terminal_reason: undefined,
      terminal_committed_at: '2026-12-28T10:00:05.123456Z',
    })
  })

  it('parses snapshot and session_expired SSE frames', async () => {
    const snapshot = {
      task_id: 'task-2',
      session_version: 1,
      seq: 5,
      state: 'completed',
      terminal_committed_at: '2026-12-28T10:05:00Z',
      snapshot: {
        task_id: 'task-2',
        state: 'completed',
        text: 'full reply\n',
        prompt_tokens: 10,
        completion_tokens: 5,
        event_count: 5,
        last_seq: 5,
      },
    }
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        makeChunkedStream([
          `id: 5\nevent: snapshot\ndata: ${JSON.stringify(snapshot)}\n\n`,
          'event: session_expired\ndata: {"task_id":"task-2","code":"SESSION_EXPIRED"}\n\n',
        ]),
        { status: 200 }
      )
    )
    vi.stubGlobal('fetch', fetchMock)

    const frames: AgentTaskStreamFrame[] = []
    await subscribeAgentTaskEvents({
      taskId: 'task-2',
      token: 'jwt-2',
      onFrame: (f) => frames.push(f),
    })

    expect(frames).toEqual([
      {
        type: 'snapshot',
        task_id: 'task-2',
        session_version: 1,
        seq: 5,
        state: 'completed',
        terminal_reason: undefined,
        terminal_committed_at: '2026-12-28T10:05:00Z',
        snapshot: snapshot.snapshot,
      },
      {
        type: 'session_expired',
        task_id: 'task-2',
        session_version: undefined,
        code: 'SESSION_EXPIRED',
      },
    ])
  })

  it('throws typed AgentApiError for 401/404/410/400/413 subscription errors and model gate rejections', async () => {
    for (const errCase of [
      { status: 401, code: undefined, error: 'Unauthorized' },
      { status: 404, code: 'TASK_NOT_FOUND', error: 'assistant task not found' },
      { status: 410, code: 'SESSION_EXPIRED', error: 'session expired' },
      { status: 400, code: 'INVALID_CURSOR', error: 'invalid event cursor' },
      { status: 413, code: 'EVENT_RETENTION_BYTES', error: 'too large' },
    ]) {
      vi.stubGlobal(
        'fetch',
        vi.fn().mockResolvedValue(
          new Response(JSON.stringify(errCase), { status: errCase.status })
        )
      )
      const err = await subscribeAgentTaskEvents({
        taskId: 'task-err',
        onFrame: () => {},
      }).catch((e: unknown) => e)
      expect(isAgentApiError(err)).toBe(true)
      expect((err as AgentApiError).status).toBe(errCase.status)
      expect((err as AgentApiError).code).toBe(errCase.code)
    }

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({ error: 'no model', code: 'MODEL_NOT_CONFIGURED' }),
          { status: 400 }
        )
      )
    )
    const gateErr = await createAgentTask({
      request_id: 'r1',
      message: 'hi',
      lang: 'en',
      session_version: 0,
    }).catch((e: unknown) => e)
    expect(isModelGateError(gateErr)).toBe(true)

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response('<html>bad gateway</html>', { status: 502 })
      )
    )
    const unreadable = await subscribeAgentTaskEvents({
      taskId: 'task-502',
      onFrame: () => {},
    }).catch((e: unknown) => e)
    expect(caughtStatus(unreadable)).toBe(502)
    expect((unreadable as AgentApiError).code).toBeUndefined()
    expect((unreadable as AgentApiError).message).not.toContain('<html>')
  })

  it('confirms and cancels proposals with typed AgentApiError on 409 / 410', async () => {
    const result = {
      proposal_id: 'prop_1',
      status: 'confirmed',
      action_kind: 'strategy.update',
      option: 'fork_for_trader',
      refresh_scopes: ['workspace_summary', 'traders', 'strategies'],
    }
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify(result), { status: 200 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: 'action proposal has expired',
            code: 'PROPOSAL_EXPIRED',
          }),
          { status: 410 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: 'action proposal has already been resolved',
            code: 'PROPOSAL_ALREADY_RESOLVED',
          }),
          { status: 409 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const out = await confirmAgentProposal(
      'prop_1',
      { option: 'fork_for_trader', target_trader_id: 'tr-2', lang: 'en', session_version: 0 },
      { token: 'jwt-2' }
    )
    expect(out).toEqual(result)
    expect('message' in out).toBe(false)
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toMatchObject({
      option: 'fork_for_trader',
      session_version: 0,
    })

    await expect(
      confirmAgentProposal('prop_expired', { option: 'confirm', lang: 'en', session_version: 0 })
    ).rejects.toMatchObject({ status: 410, code: 'PROPOSAL_EXPIRED' })

    await expect(
      cancelAgentProposal('prop_done', { lang: 'en', session_version: 0 })
    ).rejects.toMatchObject({ status: 409, code: 'PROPOSAL_ALREADY_RESOLVED' })
  })

  it('keeps already_processed, operation_id, stage, and result payload fields on a repeated confirm', async () => {
    const result = {
      proposal_id: 'prop_repeat',
      status: 'confirmed',
      action_kind: 'trader.update',
      option: 'confirm',
      warnings: [{ code: 'initial_balance_reset', params: {} }],
      result: {
        object_type: 'trader',
        object_id: 'trader-1',
        initial_balance_reset: true,
        start_blocked: true,
        last_stop_reason: 'model_unavailable',
      },
      refresh_scopes: ['traders'],
      operation_id: 'op_prop_repeat',
      stage: 'saved',
      processed_at: 123456,
      already_processed: true,
    }
    const fetchMock = vi.fn().mockResolvedValueOnce(
      new Response(JSON.stringify(result), { status: 200 })
    )
    vi.stubGlobal('fetch', fetchMock)

    const out = await confirmAgentProposal(
      'prop_repeat',
      { option: 'confirm', lang: 'en', session_version: 0 },
      { token: 'jwt-2' }
    )
    expect(out).toEqual(result)
  })

  it('keeps the error code for stale, already resolved, and not found proposals', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error:
              'action proposal no longer matches the current object; review the refreshed card and confirm again',
            code: 'PROPOSAL_STALE',
          }),
          { status: 409 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: 'action proposal has already been resolved',
            code: 'PROPOSAL_ALREADY_RESOLVED',
          }),
          { status: 409 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: 'action proposal not found',
            code: 'PROPOSAL_NOT_FOUND',
          }),
          { status: 404 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    await expect(
      confirmAgentProposal('prop_stale', { option: 'confirm', session_version: 0 })
    ).rejects.toMatchObject({ status: 409, code: 'PROPOSAL_STALE' })
    await expect(
      confirmAgentProposal('prop_resolved', { option: 'confirm', session_version: 0 })
    ).rejects.toMatchObject({
      status: 409,
      code: 'PROPOSAL_ALREADY_RESOLVED',
    })
    await expect(
      confirmAgentProposal('prop_missing', { option: 'confirm', session_version: 0 })
    ).rejects.toMatchObject({ status: 404, code: 'PROPOSAL_NOT_FOUND' })
  })

  it('attaches the re-displayed card from a 409 PROPOSAL_STALE body', async () => {
    const reDisplay = {
      proposal_id: 'prop_new',
      action_kind: 'strategy.update',
      target_name: 'Momentum v2',
      diff: [
        {
          field: 'ai_config.risk_control.max_leverage',
          before: '7',
          after: '12',
        },
      ],
      warnings: [],
      affected_traders: [
        { trader_id: 'trader-1', trader_name: 'Trader One', is_running: false },
      ],
      options: [{ key: 'confirm', style: 'primary' }],
      expires_at: '2099-01-01T00:05:00Z',
      status: 'pending',
      channel: 'web',
      session_generation: 3,
      task_id: 'task-7',
      object_type: 'strategy',
      object_id: 'strat-1',
      object_version: 8,
      risk: 'medium',
      params: {},
    }
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error:
              'action proposal no longer matches the current object; review the refreshed card and confirm again',
            code: 'PROPOSAL_STALE',
            proposal: reDisplay,
          }),
          { status: 409 }
        )
      )
    )

    const err = await confirmAgentProposal('prop_old', { option: 'confirm', session_version: 0 })
      .catch((e: unknown) => e)

    expect(isAgentApiError(err)).toBe(true)
    expect((err as AgentApiError).status).toBe(409)
    expect((err as AgentApiError).code).toBe('PROPOSAL_STALE')
    expect((err as AgentApiError).proposal).toMatchObject({
      proposal_id: 'prop_new',
      target_name: 'Momentum v2',
      object_version: 8,
      status: 'pending',
      params: {},
      warnings: [],
    })
    expect(Object.keys((err as AgentApiError).proposal!).sort()).toEqual(
      Object.keys(reDisplay).sort()
    )
    expect('label' in (err as AgentApiError).proposal!.options[0]).toBe(false)
  })

  it('ignores a proposal field on non-stale errors and malformed stale cards', async () => {
    const staleCard = {
      proposal_id: 'prop_new',
      action_kind: 'strategy.update',
      target_name: 'Refreshed',
      warnings: [],
      params: {},
      diff: [],
      affected_traders: [],
      options: [],
      expires_at: '2099-01-01T00:05:00Z',
      status: 'pending',
      channel: 'web',
      session_generation: 1,
      object_type: 'strategy',
      object_id: 'strat-1',
      object_version: 2,
      risk: 'medium',
    }
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValueOnce(
          new Response(
            JSON.stringify({
              error: 'action proposal has already been resolved',
              code: 'PROPOSAL_ALREADY_RESOLVED',
              proposal: staleCard,
            }),
            { status: 409 }
          )
        )
        .mockResolvedValueOnce(
          new Response(
            JSON.stringify({
              error: 'stale',
              code: 'PROPOSAL_STALE',
              proposal: { proposal_id: '' },
            }),
            { status: 409 }
          )
        )
    )

    const resolved = await confirmAgentProposal('prop_1', { option: 'confirm', session_version: 0 })
      .catch((e: unknown) => e)
    expect((resolved as AgentApiError).proposal).toBeUndefined()

    const malformed = await confirmAgentProposal('prop_2', {
      option: 'confirm',
      session_version: 0,
    }).catch((e: unknown) => e)
    expect((malformed as AgentApiError).code).toBe('PROPOSAL_STALE')
    expect((malformed as AgentApiError).proposal).toBeUndefined()
  })

  it('keeps executing, superseded, and failed proposal statuses from the wire', () => {
    const base = {
      proposal_id: 'prop_status',
      action_kind: 'strategy.update',
      target_name: 'Momentum',
      diff: [],
      affected_traders: [],
      options: [{ key: 'confirm' }],
      expires_at: '2099-01-01T00:05:00Z',
    }
    expect(
      parseActionProposal({ ...base, status: 'executing' })?.status
    ).toBe('executing')
    expect(
      parseActionProposal({ ...base, status: 'superseded' })?.status
    ).toBe('superseded')
    expect(parseActionProposal({ ...base, status: 'failed' })?.status).toBe(
      'failed'
    )
  })

  it('parses every ActionProposal wire field and leaves optional fields absent', () => {
    const parsed = parseActionProposal({
      proposal_id: 'prop_full',
      action_kind: 'strategy.create',
      target_name: 'Momentum',
      diff: [
        {
          field: 'name',
          before: '',
          after: 'Momentum',
          unit: 'x',
          label: 'should be dropped',
        },
      ],
      affected_traders: [
        {
          trader_id: 'trader-1',
          trader_name: 'Trader One',
          is_running: false,
        },
      ],
      warnings: [
        { code: 'create_does_not_start', params: {} },
        'legacy string warning must be dropped',
      ],
      options: [{ key: 'confirm', label: 'Confirm', style: 'primary' }],
      expires_at: '2099-01-01T00:05:00Z',
      created_at: '2099-01-01T00:00:00Z',
      status: 'pending',
      channel: 'web',
      session_generation: 4,
      task_id: 'task-9',
      object_type: 'strategy',
      object_id: 'strat-1',
      object_version: 7,
      risk: 'medium',
      params: { occupant_owner_user_id: 'must-strip', safe_reason: 'ok' },
    })

    expect(parsed).toEqual({
      proposal_id: 'prop_full',
      action_kind: 'strategy.create',
      target_name: 'Momentum',
      diff: [{ field: 'name', before: '', after: 'Momentum', unit: 'x' }],
      affected_traders: [
        { trader_id: 'trader-1', trader_name: 'Trader One', is_running: false },
      ],
      warnings: [{ code: 'create_does_not_start', params: {} }],
      options: [{ key: 'confirm', style: 'primary' }],
      expires_at: '2099-01-01T00:05:00Z',
      created_at: '2099-01-01T00:00:00Z',
      status: 'pending',
      channel: 'web',
      session_generation: 4,
      task_id: 'task-9',
      object_type: 'strategy',
      object_id: 'strat-1',
      object_version: 7,
      risk: 'medium',
      params: { safe_reason: 'ok' },
    })
    const expectedKeys = Object.keys(parsed!).sort()
    for (const forbidden of ['title', 'summary', 'parameter_digest', 'error_message', 'label']) {
      expect(expectedKeys).not.toContain(forbidden)
    }

    const minimal = parseActionProposal({
      proposal_id: 'prop_min',
      action_kind: 'trade.execute',
      target_name: 'BTCUSDT',
      diff: [],
      affected_traders: [],
      options: [],
      expires_at: '2099-01-01T00:05:00Z',
      status: 'pending',
      channel: 'web',
      session_generation: 0,
      object_type: 'trade',
      object_id: 'trade-1',
      object_version: 0,
      risk: 'high',
    })
    expect(minimal).toMatchObject({
      proposal_id: 'prop_min',
      action_kind: 'trade.execute',
      target_name: 'BTCUSDT',
      channel: 'web',
      session_generation: 0,
      object_type: 'trade',
      object_id: 'trade-1',
      object_version: 0,
      risk: 'high',
      params: {},
      warnings: [],
    })
    expect(minimal?.task_id).toBeUndefined()
    expect(minimal && 'code' in minimal).toBe(false)
    expect(minimal && 'result' in minimal).toBe(false)
    expect(parseActionProposal({ ...minimal, status: 'unknown_status' } as never)).toBeNull()
  })

  it('clears backend agent session with caller sessionVersion directly without GET', async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(
      new Response(
        JSON.stringify({ session_version: 4, cleared: true, cancelled_tasks: 1 }),
        { status: 200 }
      )
    )
    vi.stubGlobal('fetch', fetchMock)

    const cleared = await clearAgentSession('zh', 3, { token: 'jwt-3' })
    expect(cleared).toEqual({
      session_version: 4,
      cleared: true,
      cancelled_tasks: 1,
      deleted_events: undefined,
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0][0]).toBe('/api/agent/session?session_version=3')
    expect(fetchMock.mock.calls[0][1].method).toBe('DELETE')
  })

  it('surfaces a failed clearAgentSession as AgentApiError', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValue(
        new Response(JSON.stringify({ error: 'boom' }), { status: 500 })
      )
    vi.stubGlobal('fetch', fetchMock)
    await expect(clearAgentSession('en', 2)).rejects.toMatchObject({
      name: 'AgentApiError',
      status: 500,
      message: 'Request failed (500)',
    })
    expect(fetchMock.mock.calls[0][0]).toBe('/api/agent/session?session_version=2')
  })

  it('sends caller sessionVersion directly without GET and surfaces 409 conflict', async () => {
    const calls: string[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(async (url: string, init?: RequestInit) => {
        const method = init?.method ?? 'GET'
        calls.push(`${method} ${url}`)
        if (method === 'GET' && url === '/api/agent/session') {
          return new Response(
            JSON.stringify({ session_version: 1, channel: 'web', tasks: [] }),
            { status: 200 }
          )
        }
        if (url === '/api/agent/session?session_version=0') {
          return new Response(
            JSON.stringify({
              error: 'the session generation is no longer current',
              code: 'SESSION_EXPIRED',
            }),
            { status: 409 }
          )
        }
        return new Response(
          JSON.stringify({
            cleared: true,
            session_version: 2,
            cancelled_tasks: 1,
          }),
          { status: 200 }
        )
      })
    )

    await expect(
      clearAgentSession('zh', 0, { token: 'jwt-3' })
    ).rejects.toMatchObject({
      name: 'AgentApiError',
      status: 409,
      code: 'SESSION_EXPIRED',
    })
    expect(calls).toEqual(['DELETE /api/agent/session?session_version=0'])
  })

  it('creates a task, reads session/events with completion metadata, and cancels a task', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ task_id: 'task-1', state: 'queued', session_version: 2 }),
          { status: 202 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            session_version: 2,
            channel: 'web',
            tasks: [
              {
                task_id: 'task-1',
                state: 'completed',
                terminal_committed_at: '2026-12-28T10:00:05Z',
                session_version: 2,
                cancel_requested: false,
                last_seq: 3,
                model_id: 'model-1',
                created_at: '2026-12-28T10:00:00Z',
                updated_at: '2026-12-28T10:00:05Z',
              },
            ],
          }),
          { status: 200 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            task_id: 'task-1',
            session_version: 2,
            state: 'completed',
            terminal_reason: '',
            terminal_committed_at: '2026-12-28T10:00:05Z',
            cancel_requested: false,
            last_seq: 3,
            snapshot_seq: 3,
            resume_from: 3,
            events: [],
          }),
          { status: 200 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            task_id: 'task-1',
            state: 'running',
            cancel_requested: true,
            pending: true,
            already_terminal: false,
          }),
          { status: 200 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const created = await createAgentTask(
      {
        request_id: 'req-1',
        message: '分析一下',
        lang: 'zh',
        session_version: 2,
        model_id: 'model-1',
        workspace_context: { view_mode: 'trader', trader_id: 'trader-1' },
      },
      { token: 'jwt-1' }
    )
    expect(created).toEqual({
      task_id: 'task-1',
      state: 'queued',
      session_version: 2,
    })

    const session = await getAgentSession({ token: 'jwt-1' })
    expect(session.tasks[0].terminal_committed_at).toBe('2026-12-28T10:00:05Z')

    const events = await getAgentTaskEvents('task-1', { after: 3 }, { token: 'jwt-1' })
    expect(events.terminal_committed_at).toBe('2026-12-28T10:00:05Z')
    expect(fetchMock.mock.calls[2][0]).toBe('/api/agent/tasks/task-1/events?after=3')

    const cancelled = await cancelAgentTask('task-1', { token: 'jwt-1' })
    expect(cancelled.pending).toBe(true)
  })

  it('sends position_ref on task create and surfaces 409 POSITION_REF_STALE as a typed AgentApiError', async () => {
    const sentBodies: Array<Record<string, unknown>> = []
    const fetchMock = vi
      .fn()
      .mockImplementationOnce((_url: string, init?: RequestInit) => {
        sentBodies.push(JSON.parse(String(init?.body || '{}')))
        return Promise.resolve(
          new Response(
            JSON.stringify({
              task_id: 'task-pr-1',
              state: 'queued',
              session_version: 0,
            }),
            { status: 202 }
          )
        )
      })
      .mockImplementationOnce((_url: string, init?: RequestInit) => {
        sentBodies.push(JSON.parse(String(init?.body || '{}')))
        return Promise.resolve(
          new Response(
            JSON.stringify({
              code: 'POSITION_REF_STALE',
              error: 'position reference is stale',
              params: { lifecycle_id: 'lc-1', revision: 2, current_revision: 3 },
            }),
            { status: 409 }
          )
        )
      })
      .mockImplementationOnce(() =>
        Promise.resolve(
          new Response(
            JSON.stringify({
              code: 'POSITION_REF_INVALID',
              error: 'position_ref is invalid',
            }),
            { status: 400 }
          )
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const created = await createAgentTask(
      {
        request_id: 'req-pr-1',
        message: '这个仓止盈够吗',
        lang: 'zh',
        session_version: 0,
        model_id: 'model-1',
        workspace_context: {
          view_mode: 'trader',
          trader_id: 'trader-1',
          active_symbol: 'ETHUSDT',
          position_ref: {
            position_side: 'short',
            lifecycle_id: 'lc-1',
            revision: 2,
          },
        },
      },
      { token: 'jwt-1' }
    )
    expect(created.task_id).toBe('task-pr-1')
    const firstWC = sentBodies[0].workspace_context as Record<string, unknown>
    expect(firstWC.position_ref).toEqual({
      position_side: 'short',
      lifecycle_id: 'lc-1',
      revision: 2,
    })

    let staleErr: unknown
    try {
      await createAgentTask(
        {
          request_id: 'req-pr-2',
          message: '重试旧仓',
          lang: 'zh',
          session_version: 0,
          model_id: 'model-1',
          workspace_context: {
            view_mode: 'trader',
            trader_id: 'trader-1',
            active_symbol: 'ETHUSDT',
            position_ref: {
              position_side: 'short',
              lifecycle_id: 'lc-1',
              revision: 2,
            },
          },
        },
        { token: 'jwt-1' }
      )
    } catch (err) {
      staleErr = err
    }
    expect(isAgentApiError(staleErr)).toBe(true)
    const typedStale = staleErr as AgentApiError
    expect(typedStale.status).toBe(409)
    expect(typedStale.code).toBe('POSITION_REF_STALE')
    expect(typedStale.params).toEqual({
      lifecycle_id: 'lc-1',
      revision: 2,
      current_revision: 3,
    })
    expect(isPositionRefStaleError(typedStale)).toBe(true)

    let invalidErr: unknown
    try {
      await createAgentTask(
        {
          request_id: 'req-pr-3',
          message: '坏引用',
          lang: 'zh',
          session_version: 0,
          model_id: 'model-1',
        },
        { token: 'jwt-1' }
      )
    } catch (err) {
      invalidErr = err
    }
    expect(isAgentApiError(invalidErr)).toBe(true)
    expect((invalidErr as AgentApiError).code).toBe('POSITION_REF_INVALID')
    expect(isPositionRefStaleError(invalidErr)).toBe(false)

    const omittedFetch = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({ task_id: 'task-pr-4', state: 'queued', session_version: 0 }),
        { status: 202 }
      )
    )
    vi.stubGlobal('fetch', omittedFetch)
    await createAgentTask(
      {
        request_id: 'req-pr-4',
        message: '普通对话',
        lang: 'zh',
        session_version: 0,
        model_id: 'model-1',
        workspace_context: { view_mode: 'trader', trader_id: 'trader-1' },
      },
      { token: 'jwt-1' }
    )
    const omittedBody = JSON.parse(
      String(omittedFetch.mock.calls[0][1]?.body || '{}')
    )
    expect('position_ref' in omittedBody.workspace_context).toBe(false)
  })

  it('returns false from isPositionRefStaleError for non-stale 409 codes and codeless 409', async () => {
    const cases: Array<{ code?: string; params?: Record<string, unknown> }> = [
      { code: 'REQUEST_CONFLICT', params: { reason_key: 'not_sent' } },
      { code: 'PROPOSAL_STALE', params: { field: 'option' } },
      {},
    ]
    try {
      for (const [index, tc] of cases.entries()) {
        vi.stubGlobal(
          'fetch',
          vi.fn().mockResolvedValue(
            new Response(
              JSON.stringify({
                error: 'conflict',
                ...(tc.code ? { code: tc.code } : {}),
                ...(tc.params ? { params: tc.params } : {}),
              }),
              { status: 409 }
            )
          )
        )
        let caught: unknown
        try {
          await createAgentTask(
            {
              request_id: `req-pr-non-stale-${index}`,
              message: '非持仓过期冲突',
              lang: 'zh',
              session_version: 0,
              model_id: 'model-1',
            },
            { token: 'jwt-1' }
          )
        } catch (err) {
          caught = err
        }
        expect(isAgentApiError(caught)).toBe(true)
        const err = caught as AgentApiError
        expect(err.status).toBe(409)
        expect(err.code).toBe(tc.code)
        if (tc.params) {
          expect(err.params).toEqual(tc.params)
        }
        expect(isPositionRefStaleError(err)).toBe(false)
      }

      const stale = new AgentApiError('stale', 409, 'POSITION_REF_STALE', undefined, {
        lifecycle_id: 'lc-1',
        revision: 2,
      })
      expect(stale.code).toBe('POSITION_REF_STALE')
      expect(stale.params).toEqual({ lifecycle_id: 'lc-1', revision: 2 })
      expect(isPositionRefStaleError(stale)).toBe(true)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('sends independent model_id payloads for concurrent createAgentTask requests with no shared mutable client state (AC-12)', async () => {
    const sentBodies: Array<Record<string, unknown>> = []
    const fetchMock = vi.fn().mockImplementation((_url: string, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>
      sentBodies.push(body)
      return Promise.resolve(
        new Response(
          JSON.stringify({
            task_id: `task-${body.request_id}`,
            state: 'queued',
            session_version: body.session_version,
          }),
          { status: 202 }
        )
      )
    })
    vi.stubGlobal('fetch', fetchMock)

    const [a, b] = await Promise.all([
      createAgentTask(
        {
          request_id: 'req-ds',
          message: 'question A',
          lang: 'zh',
          session_version: 1,
          model_id: 'deepseek',
        },
        { token: 'jwt-a' }
      ),
      createAgentTask(
        {
          request_id: 'req-oai',
          message: 'question B',
          lang: 'en',
          session_version: 1,
          model_id: 'openai',
        },
        { token: 'jwt-b' }
      ),
    ])

    expect(a.task_id).toBe('task-req-ds')
    expect(b.task_id).toBe('task-req-oai')
    expect(sentBodies.map((entry) => [entry.request_id, entry.model_id])).toEqual([
      ['req-ds', 'deepseek'],
      ['req-oai', 'openai'],
    ])
  })

  it('parses pending_proposals from the session and drops unreadable cards', async () => {
    const pending = [
      {
        proposal_id: 'prop_a',
        action_kind: 'strategy.update',
        target_name: 'Strategy A',
        diff: [],
        affected_traders: [],
        options: [{ key: 'confirm' }],
        expires_at: '2099-01-01T00:05:00Z',
        status: 'pending',
        channel: 'web',
        session_generation: 2,
        task_id: 'task-a',
        object_type: 'strategy',
        object_id: 'strat-a',
        object_version: 3,
        risk: 'medium',
      },
      { proposal_id: '' },
      {
        proposal_id: 'prop_b',
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: [],
        affected_traders: [],
        options: [{ key: 'confirm' }],
        expires_at: '2099-01-01T00:05:00Z',
        status: 'pending',
        channel: 'web',
        session_generation: 2,
        task_id: 'task-b',
        object_type: 'trade',
        object_id: 'trade-b',
        object_version: 1,
        risk: 'high',
      },
    ]
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            session_version: 2,
            channel: 'web',
            tasks: [],
            pending_proposals: pending,
          }),
          { status: 200 }
        )
      )
    )

    const session = await getAgentSession({ token: 'jwt-1' })

    expect(session.pending_proposals?.map((p) => p.proposal_id)).toEqual([
      'prop_a',
      'prop_b',
    ])
    expect(session.pending_proposals?.[0]).toMatchObject({
      task_id: 'task-a',
      object_type: 'strategy',
      object_id: 'strat-a',
      object_version: 3,
      risk: 'medium',
    })
    expect(session.pending_proposals?.[1].action_kind).toBe('trade.execute')
  })

  it('leaves pending_proposals undefined when the session omits it', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({ session_version: 1, channel: 'web', tasks: [] }),
          { status: 200 }
        )
      )
    )

    const session = await getAgentSession({ token: 'jwt-1' })

    expect(session.pending_proposals).toBeUndefined()
  })
})

function caughtStatus(err: unknown): number | undefined {
  return isAgentApiError(err) ? err.status : undefined
}

describe('agent proposal runtime failure error payloads', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('parses failed proposal from ACCOUNT_BUSY and PROPOSAL_EXECUTION_FAILED error bodies', async () => {
    const failedCard = {
      proposal_id: 'prop_failed_busy',
      action_kind: 'trader.start',
      target_name: '短线',
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: '长线' },
      warnings: [],
      diff: [],
      affected_traders: [],
      options: [],
      expires_at: '2026-12-30T05:26:40Z',
      status: 'failed',
      channel: 'web',
      session_generation: 1,
      object_type: 'trader',
      object_id: 'tr-short',
      object_version: 1,
      risk: 'high',
    }
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            code: 'ACCOUNT_BUSY',
            params: { occupant_name: '长线' },
            proposal: failedCard,
          }),
          { status: 409 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            code: 'PROPOSAL_EXECUTION_FAILED',
            params: {},
            proposal: {
              ...failedCard,
              code: 'PROPOSAL_EXECUTION_FAILED',
              params: { reason_key: 'start_failed' },
            },
          }),
          { status: 500 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const first = await confirmAgentProposal('prop_failed_busy', { session_version: 0 }, {}).catch(
      (err: unknown) => err as AgentApiError
    )
    expect(first).toBeInstanceOf(AgentApiError)
    expect(first.code).toBe('ACCOUNT_BUSY')
    expect(first.proposal?.status).toBe('failed')
    expect(first.proposal?.proposal_id).toBe('prop_failed_busy')
    expect(first.proposal?.code).toBe('ACCOUNT_BUSY')
    expect(first.proposal?.params).toEqual({ occupant_name: '长线' })
    expect(first.message).toBe('Request failed (409)')
    expect(first.proposal && 'error_message' in first.proposal).toBe(false)

    const second = await confirmAgentProposal('prop_failed_busy', { session_version: 0 }, {}).catch(
      (err: unknown) => err as AgentApiError
    )
    expect(second.code).toBe('PROPOSAL_EXECUTION_FAILED')
    expect(second.proposal?.status).toBe('failed')
    expect(second.proposal?.code).toBe('PROPOSAL_EXECUTION_FAILED')
  })

  it('parses failed proposal for all runtime domain error codes, not just a whitelist', async () => {
    const baseCard = {
      proposal_id: 'prop_domain_failed',
      action_kind: 'trader.start',
      target_name: 'Alpha',
      warnings: [],
      params: {},
      diff: [],
      affected_traders: [],
      options: [],
      expires_at: '2026-12-30T05:26:40Z',
      status: 'failed',
      channel: 'web',
      session_generation: 1,
      object_type: 'trader',
      object_id: 'tr-1',
      object_version: 1,
      risk: 'high',
    }
    const cases: Array<{ status: number; code: string }> = [
      { status: 409, code: 'HANDOVER_REQUIRED' },
      { status: 409, code: 'ACCOUNT_HANDOFF_REQUIRED' },
      { status: 400, code: 'ACCOUNT_IDENTITY_UNVERIFIED' },
      { status: 400, code: 'ACCOUNT_IDENTITY_UNSUPPORTED' },
      { status: 503, code: 'ACCOUNT_LOCK_UNAVAILABLE' },
      { status: 503, code: 'ACCOUNT_STATE_UNAVAILABLE' },
    ]
    const fetchMock = vi.fn()
    for (const c of cases) {
      fetchMock.mockResolvedValueOnce(
        new Response(
          JSON.stringify({ error: 'domain reason', code: c.code, proposal: baseCard }),
          { status: c.status }
        )
      )
    }
    vi.stubGlobal('fetch', fetchMock)
    for (const c of cases) {
      const err = (await confirmAgentProposal('prop_domain_failed', { session_version: 0 }, {}).catch(
        (e: unknown) => e as AgentApiError
      )) as AgentApiError
      expect(err.code).toBe(c.code)
      expect(err.proposal?.status).toBe('failed')
    }
  })

  it('sends session_version 0 on confirm and non-zero session_version without option/target on cancel', async () => {
    const result = {
      proposal_id: 'prop_sv',
      status: 'confirmed',
      action_kind: 'strategy.update',
      message: 'ok',
    }
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify(result), { status: 200 }))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ ...result, status: 'cancelled' }), { status: 200 })
      )
    vi.stubGlobal('fetch', fetchMock)

    await confirmAgentProposal('prop_sv', { option: 'confirm', session_version: 0 })
    await cancelAgentProposal('prop_sv', { session_version: 3, lang: 'zh' })

    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual({
      session_version: 0,
      option: 'confirm',
    })
    expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body))).toEqual({
      session_version: 3,
      lang: 'zh',
    })
  })

  it('surfaces 400 PROPOSAL_TARGET_REQUIRED from createAgentTask as AgentApiError.code', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: 'use the proposal card buttons',
            code: 'PROPOSAL_TARGET_REQUIRED',
          }),
          { status: 400 }
        )
      )
    )
    const err = await createAgentTask(
      {
        request_id: 'req-target-required-1',
        message: '确认',
        model_id: 'model-1',
        lang: 'zh',
        session_version: 0,
      },
      { token: 'jwt-1' }
    ).catch((e: unknown) => e)
    expect(isAgentApiError(err)).toBe(true)
    expect((err as AgentApiError).status).toBe(400)
    expect((err as AgentApiError).code).toBe('PROPOSAL_TARGET_REQUIRED')
    expect(isProposalTargetRequiredError(err)).toBe(true)
    expect(isPositionRefStaleError(err)).toBe(false)
  })
})

describe('T10 R2 parseActionProposal account_contexts pass-through', () => {
  function baseRaw(overrides: Record<string, unknown> = {}) {
    return {
      proposal_id: 'prop-ac-1',
      action_kind: 'trader.start',
      target_name: '同名交易员',
      diff: [],
      affected_traders: [],
      warnings: [],
      options: [{ key: 'confirm', style: 'primary' }],
      expires_at: new Date(Date.now() + 300_000).toISOString(),
      status: 'pending',
      params: {},
      ...overrides,
    }
  }

  it('passes through valid account_label and boolean testnet and preserves code and result.operation_id', () => {
    const p = parseActionProposal(
      baseRaw({
        status: 'failed',
        code: 'ACCOUNT_BUSY',
        params: { occupant_name: '长线' },
        result: { stage: 'not_sent', operation_id: 'op-1' },
        account_contexts: {
          'tr-1': { account_label: '  Gate（账户甲）  ', testnet: true },
          'tr-2': { account_label: 'Gate Sub B', testnet: false },
          'tr-3': { testnet: true },
        },
      })
    )
    expect(p).not.toBeNull()
    expect(p?.code).toBe('ACCOUNT_BUSY')
    expect(p?.result?.operation_id).toBe('op-1')
    expect(p?.result?.stage).toBe('not_sent')
    expect(p?.account_contexts).toEqual({
      'tr-1': { account_label: 'Gate（账户甲）', testnet: true },
      'tr-2': { account_label: 'Gate Sub B', testnet: false },
      'tr-3': { testnet: true },
    })
  })

  it('caps account_label at 120 runes and skips non-object or empty entries', () => {
    const p = parseActionProposal(
      baseRaw({
        account_contexts: {
          'tr-long': { account_label: '名'.repeat(150), testnet: 'yes' },
          bad1: 'not-an-object',
          bad2: null,
          bad3: 42,
          bad4: [],
          empty1: {},
          empty2: { account_label: '   ', testnet: 'invalid' },
        },
      })
    )
    expect(p?.account_contexts).toEqual({
      'tr-long': { account_label: '名'.repeat(120) },
    })
  })

  it('omits account_contexts when missing, non-object, or all entries invalid', () => {
    expect(parseActionProposal(baseRaw())?.account_contexts).toBeUndefined()
    expect(
      parseActionProposal(baseRaw({ account_contexts: 'bad' }))?.account_contexts
    ).toBeUndefined()
    expect(
      parseActionProposal(baseRaw({ account_contexts: [] }))?.account_contexts
    ).toBeUndefined()
    expect(
      parseActionProposal(
        baseRaw({ account_contexts: { a: null, b: {}, c: 'x' } })
      )?.account_contexts
    ).toBeUndefined()
  })
})
