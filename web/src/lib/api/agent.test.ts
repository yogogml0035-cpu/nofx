import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentApiError,
  cancelAgentTask,
  cancelAgentProposal,
  clearAgentSession,
  confirmAgentProposal,
  createAgentTask,
  getAgentSession,
  getAgentTaskEvents,
  streamAgentChat,
  type AgentStreamEvent,
  isAgentApiError,
  isModelGateError,
} from './agent'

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

  it('streams SSE events across split chunks, sends workspace_context, and parses action_proposal as raw JSON', async () => {
    const proposalPayload = {
      proposal_id: 'prop_abc123',
      action_kind: 'strategy.update',
      title: 'Confirm strategy update: Momentum',
      summary: 'Update 1 field on Momentum.',
      diff: [
        {
          field: 'risk_control.max_positions',
          label: 'Max Positions',
          before: '3',
          after: '5',
        },
      ],
      affected_traders: [
        { trader_id: 'tr-1', trader_name: 'Alpha', is_running: true },
      ],
      warnings: ['Trader Alpha is currently running.'],
      options: [
        { key: 'confirm', label: 'Confirm', style: 'primary' },
        { key: 'cancel', label: 'Cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T00:05:00Z',
      status: 'pending',
    }

    const fetchMock = vi
      .fn()
      .mockResolvedValue(
        new Response(
          makeChunkedStream([
            'event: tool\n',
            'data: "get_trader_protection_status"\n\n',
            'event: action_proposal\ndata: ' +
              JSON.stringify(proposalPayload).slice(0, 40),
            JSON.stringify(proposalPayload).slice(40) + '\n\n',
            'event: delta\ndata: "Review the card."\n\n',
            'event: done\ndata: "Review the card."\n\n',
          ]),
          { status: 200 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const events: AgentStreamEvent[] = []
    await streamAgentChat({
      message: 'Raise max positions to 5',
      lang: 'en',
      token: 'jwt-1',
      modelId: 'openai',
      workspaceContext: {
        view_mode: 'trader',
        trader_id: 'tr-1',
        trader_name: 'Alpha',
        strategy_id: 'st-1',
        strategy_name: 'Momentum',
        active_symbol: 'BTCUSDT',
      },
      onEvent: (event) => events.push(event),
    })

    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/agent/chat/stream')
    expect(init.method).toBe('POST')
    expect(init.headers.Authorization).toBe('Bearer jwt-1')
    expect(JSON.parse(init.body)).toEqual({
      message: 'Raise max positions to 5',
      lang: 'en',
      model_id: 'openai',
      workspace_context: {
        view_mode: 'trader',
        trader_id: 'tr-1',
        trader_name: 'Alpha',
        strategy_id: 'st-1',
        strategy_name: 'Momentum',
        active_symbol: 'BTCUSDT',
      },
    })

    expect(events).toEqual([
      { type: 'tool', name: 'get_trader_protection_status' },
      { type: 'action_proposal', proposal: proposalPayload },
      { type: 'delta', text: 'Review the card.' },
      { type: 'done', text: 'Review the card.' },
    ])
  })

  it('parses action_proposal_resolved SSE event across chunks and invokes onProposalResolved', async () => {
    const resolvedPayload = {
      proposal_id: 'prop_resolved_sse',
      status: 'confirmed',
      action_kind: 'trader.stop',
      option: 'confirm',
      message: 'Trader stopped via chat confirmation.',
      warnings: ['Open positions remain on the exchange.'],
      result: { trader_id: 'tr-1' },
      refresh_scopes: ['workspace_summary', 'traders', 'trader:tr-1'],
    }
    const rawJson = JSON.stringify(resolvedPayload)
    localStorage.setItem('auth_token', 'stored-jwt')

    const fetchMock = vi
      .fn()
      .mockResolvedValue(
        new Response(
          makeChunkedStream([
            'event: action_proposal_resolved\ndata: ' + rawJson.slice(0, 35),
            rawJson.slice(35) + '\n\n',
            'event: done\ndata: "Done."\n\n',
          ]),
          { status: 200 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const events: AgentStreamEvent[] = []
    const onProposalResolved = vi.fn()
    await streamAgentChat({
      message: 'Confirm',
      lang: 'en',
      onEvent: (event) => events.push(event),
      onProposalResolved,
    })

    const [, init] = fetchMock.mock.calls[0]
    expect(init.headers.Authorization).toBe('Bearer stored-jwt')
    expect(init.headers['Accept-Language']).toBe('en')
    expect(onProposalResolved).toHaveBeenCalledTimes(1)
    expect(onProposalResolved).toHaveBeenCalledWith(resolvedPayload)
    expect(events).toEqual([
      { type: 'action_proposal_resolved', result: resolvedPayload },
      { type: 'done', text: 'Done.' },
    ])
  })

  it('omits workspace_context from stream request when undefined', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(makeChunkedStream(['event: done\ndata: "ok"\n\n']), {
        status: 200,
      })
    )
    vi.stubGlobal('fetch', fetchMock)

    await streamAgentChat({
      message: 'Summarize all traders',
      lang: 'zh',
      token: 'jwt-1',
      onEvent: () => {},
    })

    const [, init] = fetchMock.mock.calls[0]
    const body = JSON.parse(init.body)
    expect(body).toEqual({ message: 'Summarize all traders', lang: 'zh' })
    expect('workspace_context' in body).toBe(false)
    expect('model_id' in body).toBe(false)
  })

  it('throws AgentApiError carrying the JSON code for model gate rejections and never infers it from message text', async () => {
    const gateCases = [
      {
        status: 422,
        body: {
          error: 'no usable AI model is configured',
          code: 'MODEL_NOT_CONFIGURED',
        },
      },
      {
        status: 400,
        body: { error: 'model is not available', code: 'MODEL_UNAVAILABLE' },
      },
    ]
    for (const gate of gateCases) {
      vi.stubGlobal(
        'fetch',
        vi
          .fn()
          .mockResolvedValue(
            new Response(JSON.stringify(gate.body), { status: gate.status })
          )
      )

      const events: AgentStreamEvent[] = []
      let caught: unknown
      try {
        await streamAgentChat({
          message: 'Hello',
          lang: 'en',
          modelId: 'gone',
          onEvent: (event) => events.push(event),
        })
      } catch (err) {
        caught = err
      }

      expect(caught).toBeInstanceOf(AgentApiError)
      expect(isAgentApiError(caught)).toBe(true)
      expect((caught as AgentApiError).status).toBe(gate.status)
      expect((caught as AgentApiError).code).toBe(gate.body.code)
      expect((caught as AgentApiError).message).toBe(gate.body.error)
      expect(isModelGateError(caught)).toBe(true)
      expect(events).toEqual([])
    }

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            error: 'MODEL_NOT_CONFIGURED appears in this message only',
            code: 'SOMETHING_ELSE',
          }),
          { status: 409 }
        )
      )
    )
    const notGate = await streamAgentChat({
      message: 'Hello',
      lang: 'en',
      modelId: 'openai',
      onEvent: () => {},
    }).catch((err: unknown) => err)
    expect(isModelGateError(notGate)).toBe(false)

    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValue(
          new Response('<html>bad gateway</html>', { status: 502 })
        )
    )
    const unreadable = await streamAgentChat({
      message: 'Hello',
      lang: 'en',
      modelId: 'openai',
      onEvent: () => {},
    }).catch((err: unknown) => err)
    expect(caughtStatus(unreadable)).toBe(502)
    expect((unreadable as AgentApiError).code).toBeUndefined()
    expect((unreadable as AgentApiError).message).not.toContain('<html>')
    expect(isModelGateError(unreadable)).toBe(false)
  })

  it('confirms a proposal with option and target_trader_id and returns execution result', async () => {
    const result = {
      proposal_id: 'prop_1',
      status: 'confirmed',
      action_kind: 'strategy.update',
      option: 'fork_for_trader',
      message: 'Forked strategy.',
      refresh_scopes: ['workspace_summary', 'traders', 'strategies'],
    }
    const fetchMock = vi
      .fn()
      .mockResolvedValue(new Response(JSON.stringify(result), { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)

    const out = await confirmAgentProposal(
      'prop_1',
      {
        option: 'fork_for_trader',
        target_trader_id: 'tr-2',
        lang: 'en',
      },
      { token: 'jwt-2' }
    )

    expect(out).toEqual(result)
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/agent/proposals/prop_1/confirm')
    expect(init.headers.Authorization).toBe('Bearer jwt-2')
    expect(JSON.parse(init.body)).toEqual({
      option: 'fork_for_trader',
      target_trader_id: 'tr-2',
      lang: 'en',
    })
  })

  it('throws typed AgentApiError with status and code on 409 / 410 / 403', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            error: 'action proposal has expired',
            code: 'PROPOSAL_EXPIRED',
          }),
          { status: 410 }
        )
      )
    )

    await expect(
      confirmAgentProposal('prop_expired', { option: 'confirm', lang: 'en' })
    ).rejects.toMatchObject({
      name: 'AgentApiError',
      status: 410,
      code: 'PROPOSAL_EXPIRED',
      message: 'action proposal has expired',
    })

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            error: 'action proposal has already been resolved',
            code: 'PROPOSAL_ALREADY_RESOLVED',
          }),
          { status: 409 }
        )
      )
    )

    let caught: unknown
    try {
      await cancelAgentProposal('prop_done', { lang: 'en' })
    } catch (err) {
      caught = err
    }
    expect(caught).toBeInstanceOf(AgentApiError)
    expect((caught as AgentApiError).status).toBe(409)
    expect((caught as AgentApiError).code).toBe('PROPOSAL_ALREADY_RESOLVED')
  })

  it('cancels a proposal and clears backend agent session cleanly', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            proposal_id: 'prop_cancel',
            status: 'cancelled',
            action_kind: 'trader.stop',
            option: 'cancel',
            message: 'Action proposal cancelled.',
          }),
          { status: 200 }
        )
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ session_version: 3, channel: 'web', tasks: [] }), {
          status: 200,
        })
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ session_version: 4, cleared: true, cancelled_tasks: 1 }),
          { status: 200 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const cancelled = await cancelAgentProposal(
      'prop_cancel',
      { lang: 'en' },
      { token: 'jwt-3' }
    )
    expect(cancelled.status).toBe('cancelled')

    await clearAgentSession('zh', { token: 'jwt-3' })
    const [getUrl] = fetchMock.mock.calls[1]
    expect(getUrl).toBe('/api/agent/session')
    const [deleteUrl, deleteInit] = fetchMock.mock.calls[2]
    expect(deleteUrl).toBe('/api/agent/session?session_version=3')
    expect(deleteInit.method).toBe('DELETE')
  })

  it('surfaces a failed clearAgentSession as AgentApiError instead of resolving', async () => {
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValue(
          new Response(JSON.stringify({ error: 'boom' }), { status: 500 })
        )
    )

    const caught = await clearAgentSession('en').catch((err: unknown) => err)

    expect(caught).toBeInstanceOf(AgentApiError)
    expect((caught as AgentApiError).status).toBe(500)
    expect((caught as AgentApiError).message).toBe('boom')
  })

  it('creates a task with the session version and returns the task contract', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValue(
        new Response(
          JSON.stringify({
            task_id: 'task-1',
            state: 'queued',
            session_version: 2,
          }),
          { status: 202 }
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
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/agent/tasks')
    expect(init.method).toBe('POST')
    expect(JSON.parse(init.body)).toEqual({
      request_id: 'req-1',
      message: '分析一下',
      lang: 'zh',
      session_version: 2,
      model_id: 'model-1',
      workspace_context: { view_mode: 'trader', trader_id: 'trader-1' },
    })
  })

  it('reads the session and task events with a cursor', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            session_version: 2,
            channel: 'web',
            tasks: [
              {
                task_id: 'task-1',
                state: 'running',
                session_version: 2,
                cancel_requested: false,
                last_seq: 3,
                model_id: 'model-1',
                created_at: '2026-01-01T00:00:00Z',
                updated_at: '2026-01-01T00:00:01Z',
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
            state: 'running',
            cancel_requested: false,
            last_seq: 3,
            snapshot_seq: 0,
            resume_from: 3,
            events: [
              {
                task_id: 'task-1',
                seq: 4,
                attempt: 1,
                source_seq: 4,
                type: 'delta',
                payload: '{"text":"hi"}',
                size_bytes: 12,
                created_at: '2026-01-01T00:00:02Z',
              },
            ],
          }),
          { status: 200 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const session = await getAgentSession({ token: 'jwt-1' })
    expect(session.session_version).toBe(2)
    expect(session.tasks[0].task_id).toBe('task-1')

    const events = await getAgentTaskEvents(
      'task-1',
      { after: 3 },
      { token: 'jwt-1' }
    )
    expect(events.resume_from).toBe(3)
    expect(events.events[0].seq).toBe(4)
    expect(fetchMock.mock.calls[1][0]).toBe(
      '/api/agent/tasks/task-1/events?after=3'
    )
  })

  it('cancels a task and reports pending until the terminal commit', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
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

    const result = await cancelAgentTask('task-1', { token: 'jwt-1' })
    expect(result.pending).toBe(true)
    expect(result.cancel_requested).toBe(true)
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/agent/tasks/task-1/cancel')
    expect(init.method).toBe('POST')
  })
})

function caughtStatus(err: unknown): number | undefined {
  return isAgentApiError(err) ? err.status : undefined
}
