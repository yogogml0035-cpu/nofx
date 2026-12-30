import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import {
  WorkspaceCopilotPanel,
  type WorkspaceCopilotPanelProps,
} from './WorkspaceCopilotPanel'
import { useAgentChatStore } from '../../stores/agentChatStore'
import { httpClient } from '../../lib/httpClient'
import type {
  ActionProposal,
  AskNofxiPayload,
  AIModel,
  WorkspaceFocusContext,
} from '../../types'

const h = vi.hoisted(() => ({
  user: { id: 'u-1', email: 'trader@example.com' },
  token: 'jwt-token',
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({
    user: h.user,
    token: h.token,
    isLoading: false,
    logout: vi.fn(),
  }),
}))

function createSSEBody(chunks: string[]): ReadableStream<Uint8Array> {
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

function taskSSEResponse(
  taskId: string,
  events: Array<{ type: string; payload: unknown }>,
  options: {
    sessionVersion?: number
    terminalState?: string
    terminalReason?: string
    completedAt?: string
  } = {}
): Response {
  const sessionVersion = options.sessionVersion ?? 0
  const terminalState = options.terminalState ?? 'completed'
  const completedAt = options.completedAt ?? '2026-12-28T10:00:05Z'
  const chunks = events.map((ev, idx) => {
    const seq = idx + 1
    const rawPayload = JSON.stringify(ev.payload)
    return `id: ${seq}\nevent: ${ev.type}\ndata: ${JSON.stringify({
      task_id: taskId,
      session_version: sessionVersion,
      seq,
      attempt: 1,
      source_seq: seq,
      type: ev.type,
      payload: rawPayload,
      size_bytes: rawPayload.length,
      created_at: '2026-12-28T10:00:00Z',
    })}\n\n`
  })
  const termSeq = events.length + 1
  chunks.push(
    `id: ${termSeq}\nevent: terminal\ndata: ${JSON.stringify({
      task_id: taskId,
      session_version: sessionVersion,
      seq: termSeq,
      state: terminalState,
      ...(options.terminalReason
        ? { terminal_reason: options.terminalReason }
        : {}),
      terminal_committed_at: completedAt,
    })}\n\n`
  )
  return new Response(createSSEBody(chunks), {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}

function installTaskFetchMock(
  turns: Array<
    (
      taskId: string,
      body: Record<string, unknown>,
      init?: RequestInit
    ) => Response | Promise<Response>
  >,
  extra?: (
    url: string,
    init?: RequestInit
  ) => Response | Promise<Response> | undefined
) {
  let seq = 0
  const createdBodies: Array<Record<string, unknown>> = []
  const createdById = new Map<string, Record<string, unknown>>()
  const turnIdxById = new Map<string, number>()

  const mock = vi.fn().mockImplementation((url: string, init?: RequestInit) => {
    const custom = extra?.(url, init)
    if (custom) return custom
    if (
      url === '/api/agent/session' &&
      (!init?.method || init.method === 'GET')
    ) {
      return Promise.resolve(
        new Response(
          JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
          { status: 200 }
        )
      )
    }
    if (url === '/api/agent/tasks' && init?.method === 'POST') {
      const body = JSON.parse(String(init.body || '{}')) as Record<
        string,
        unknown
      >
      const taskId = `task-${++seq}`
      createdBodies.push(body)
      createdById.set(taskId, body)
      turnIdxById.set(taskId, seq - 1)
      return Promise.resolve(
        new Response(
          JSON.stringify({
            task_id: taskId,
            state: 'queued',
            session_version: body.session_version ?? 0,
          }),
          { status: 202 }
        )
      )
    }
    const eventsMatch = /^\/api\/agent\/tasks\/([^/]+)\/events/.exec(url)
    if (eventsMatch) {
      const taskId = decodeURIComponent(eventsMatch[1])
      const idx = turnIdxById.get(taskId) ?? 0
      const body = createdById.get(taskId) ?? {}
      const responder = turns[Math.min(idx, turns.length - 1)]
      return Promise.resolve(responder(taskId, body, init))
    }
    return Promise.resolve(new Response('{}', { status: 200 }))
  })
  vi.stubGlobal('fetch', mock)
  return { mock, createdBodies }
}

const traderAFocus: WorkspaceFocusContext = {
  view_mode: 'trader',
  trader_id: 'tr-alpha',
  trader_name: 'Alpha',
  strategy_id: 'strat-1',
  strategy_name: 'Momentum',
  active_symbol: 'BTCUSDT',
}

const traderBFocus: WorkspaceFocusContext = {
  view_mode: 'trader',
  trader_id: 'tr-beta',
  trader_name: 'Beta',
  strategy_id: 'strat-2',
  strategy_name: 'MeanRev',
  active_symbol: 'ETHUSDT',
}

const usableModel: AIModel = {
  id: 'openai',
  name: 'OpenAI',
  provider: 'openai',
  enabled: true,
  usable: true,
}

function LocationProbe() {
  const location = useLocation()
  return (
    <div data-testid="panel-location">
      {location.pathname}
      {location.search}
    </div>
  )
}

function panelElement(props: Partial<WorkspaceCopilotPanelProps> = {}) {
  return (
    <MemoryRouter>
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={vi.fn()}
        focusContext={traderAFocus}
        pendingAsk={null}
        onConsumePendingAsk={vi.fn()}
        onRefreshScopes={vi.fn()}
        language="en"
        models={[usableModel]}
        modelsState="loaded"
        onRetryModels={vi.fn()}
        {...props}
      />
      <LocationProbe />
    </MemoryRouter>
  )
}

function renderPanel(props: Partial<WorkspaceCopilotPanelProps> = {}) {
  return render(panelElement(props))
}

beforeAll(() => {
  window.HTMLElement.prototype.scrollIntoView = vi.fn()
})

beforeEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  h.user = { id: 'u-1', email: 'trader@example.com' }
  h.token = 'jwt-token'
  vi.spyOn(httpClient, 'get').mockResolvedValue({
    success: true,
    data: { preferences: [] },
  })
  vi.spyOn(httpClient, 'request').mockResolvedValue({
    success: false,
    message: 'not mocked',
    statusCode: 404,
  })
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockResolvedValue(
        new Response(
          JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
          { status: 200 }
        )
      )
  )
  useAgentChatStore.setState({
    activeUserId: undefined,
    messages: [],
    draftText: '',
    loading: false,
    hydrated: false,
    streamController: null,
  })
})

describe('WorkspaceCopilotPanel', () => {
  it('binds focusContext, detaches focus to omit workspace_context, and preserves thread across trader switches', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [
          { type: 'delta', payload: { text: 'Alpha looks healthy.' } },
        ]),
      (id) =>
        taskSSEResponse(id, [
          { type: 'delta', payload: { text: 'Global overview checked.' } },
        ]),
      (id) =>
        taskSSEResponse(id, [
          { type: 'delta', payload: { text: 'Beta checked.' } },
        ]),
    ])

    const onOpenChange = vi.fn()
    const onConsumePendingAsk = vi.fn()
    const onRefreshScopes = vi.fn()

    const { rerender } = renderPanel({
      onOpenChange,
      onConsumePendingAsk,
      onRefreshScopes,
    })

    const focusBar = screen.getByTestId('copilot-focus-bar')
    expect(focusBar).toHaveTextContent('Alpha')
    expect(focusBar).toHaveTextContent('Momentum')
    expect(focusBar).toHaveTextContent('BTCUSDT')

    const input = screen.getByPlaceholderText(/Ask NOFXi anything/i)
    fireEvent.change(input, { target: { value: 'Check Alpha status' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() =>
      expect(screen.getByText('Alpha looks healthy.')).toBeInTheDocument()
    )

    expect(createdBodies[0]).toMatchObject({
      message: 'Check Alpha status',
      lang: 'en',
      model_id: 'openai',
      workspace_context: traderAFocus,
    })

    fireEvent.click(
      within(focusBar).getByRole('button', { name: /Detach focus/i })
    )
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent(
      /Global scope/i
    )

    fireEvent.change(input, { target: { value: 'Compare everything' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() =>
      expect(screen.getByText('Global overview checked.')).toBeInTheDocument()
    )

    expect(createdBodies[1]).toMatchObject({
      message: 'Compare everything',
      lang: 'en',
      model_id: 'openai',
    })
    expect('workspace_context' in createdBodies[1]).toBe(false)

    rerender(panelElement({ focusContext: traderBFocus }))

    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent('Beta')
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent('MeanRev')
    expect(screen.getByText('Alpha looks healthy.')).toBeInTheDocument()
    expect(screen.getByText('Global overview checked.')).toBeInTheDocument()

    fireEvent.change(input, { target: { value: 'Check Beta' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() =>
      expect(screen.getByText('Beta checked.')).toBeInTheDocument()
    )
    expect(createdBodies[2].workspace_context).toEqual(traderBFocus)
  })

  it('consumes pendingAsk into chat input, adapts quick prompts to focus, opens preferences popover, and clears chat', async () => {
    const { mock: fetchMock } = installTaskFetchMock(
      [
        (id) =>
          taskSSEResponse(id, [
            { type: 'delta', payload: { text: 'Checked setup.' } },
          ]),
      ],
      (url, init) => {
        if (
          url === '/api/agent/session?session_version=0' &&
          init?.method === 'DELETE'
        ) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                cleared: true,
                session_version: 1,
                cancelled_tasks: 0,
              }),
              { status: 200 }
            )
          )
        }
        return undefined
      }
    )

    const onConsumePendingAsk = vi.fn()
    const pendingAsk: AskNofxiPayload = {
      prompt: 'Analyze my BTCUSDT long position',
      focus: { active_symbol: 'BTCUSDT' },
    }

    const { rerender } = renderPanel({ pendingAsk, onConsumePendingAsk })

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() =>
      expect(input.value).toBe('Analyze my BTCUSDT long position')
    )
    expect(onConsumePendingAsk).toHaveBeenCalledTimes(1)

    expect(
      screen.getByRole('button', { name: /Why no entries\?/i })
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: /Check protection/i })
    ).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /Analyze setup/i }))
    await waitFor(() =>
      expect(screen.getByText('Checked setup.')).toBeInTheDocument()
    )

    rerender(panelElement({ focusContext: { view_mode: 'overview' } }))
    expect(
      screen.queryByRole('button', { name: /Compare traders/i })
    ).toBeNull()
    expect(screen.queryByTestId('copilot-quick-prompts')).toBeNull()
    expect(screen.getByTestId('copilot-focus-bar')).toHaveAttribute(
      'aria-label',
      'All Overview'
    )
    expect(screen.getByText('Checked setup.')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /Preferences/i }))
    expect(
      await screen.findByText(/Persistent Preferences/i)
    ).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /Clear chat/i }))
    await waitFor(() => expect(screen.queryByText('Checked setup.')).toBeNull())
    expect(localStorage.getItem('nofxi-agent-chat:u-1')).toBeNull()
    expect(
      fetchMock.mock.calls.some(
        ([url, init]) =>
          url === '/api/agent/session?session_version=0' &&
          init?.method === 'DELETE'
      )
    ).toBe(true)
  })

  it('renders collapsible ToolTraceBar and ActionProposalCard, confirms with anti-double-click + warnings + SWR refresh', async () => {
    const stopProposal: ActionProposal = {
      proposal_id: 'prop_stop_1',
      action_kind: 'trader.stop',
      title: 'Confirm stop trader: Alpha',
      summary: 'Stop running trader Alpha.',
      diff: [
        {
          field: 'is_running',
          label: 'Run Status',
          before: 'Running',
          after: 'Stopped',
        },
      ],
      affected_traders: [
        { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
      ],
      warnings: ['Open positions remain on the exchange.'],
      options: [
        { key: 'confirm', label: 'Confirm', style: 'danger' },
        { key: 'cancel', label: 'Cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }

    let resolveConfirm: ((res: Response) => void) | undefined
    const { mock: fetchMock } = installTaskFetchMock(
      [
        (id) =>
          taskSSEResponse(id, [
            {
              type: 'tool_granted',
              payload: { call_id: 'c-1', name: 'get_trader_protection_status' },
            },
            {
              type: 'tool_granted',
              payload: { call_id: 'c-2', name: 'get_positions' },
            },
            { type: 'action_proposal', payload: stopProposal },
            {
              type: 'delta',
              payload: { text: 'Please confirm stopping Alpha.' },
            },
          ]),
      ],
      (url) => {
        if (url === '/api/agent/proposals/prop_stop_1/confirm') {
          return new Promise<Response>((resolve) => {
            resolveConfirm = resolve
          })
        }
        return undefined
      }
    )

    const onRefreshScopes = vi.fn()
    renderPanel({ onRefreshScopes })

    fireEvent.change(screen.getByPlaceholderText(/Ask NOFXi anything/i), {
      target: { value: 'Stop Alpha' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    const traceToggle = await screen.findByRole('button', {
      name: /2 checks completed/i,
    })
    expect(traceToggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('get_trader_protection_status')).toBeNull()

    fireEvent.click(traceToggle)
    expect(traceToggle).toHaveAttribute('aria-expanded', 'true')
    const tracePanel = screen.getByTestId('copilot-tool-trace')
    expect(
      within(tracePanel).getByText('Protection status')
    ).toBeInTheDocument()
    expect(within(tracePanel).getByText('Positions')).toBeInTheDocument()
    expect(
      within(tracePanel).getByText('get_trader_protection_status')
    ).toBeInTheDocument()

    const card = await screen.findByTestId('action-proposal-card-prop_stop_1')
    expect(card).toHaveTextContent('Confirm stop trader: Alpha')
    expect(card).toHaveTextContent('Run Status')
    expect(card).toHaveTextContent('Running')
    expect(card).toHaveTextContent('Stopped')
    expect(card).toHaveTextContent('Open positions remain on the exchange.')

    const confirmBtn = within(card).getByRole('button', { name: /^Confirm$/i })
    fireEvent.click(confirmBtn)
    fireEvent.click(confirmBtn)

    const confirmCalls = fetchMock.mock.calls.filter(
      ([url]) => url === '/api/agent/proposals/prop_stop_1/confirm'
    )
    expect(confirmCalls).toHaveLength(1)
    expect(JSON.parse(String(confirmCalls[0][1].body))).toEqual({
      option: 'confirm',
      lang: 'en',
      session_version: 0,
    })

    const inFlightWarning =
      'Stopped. In-flight exchange requests cannot be recalled.'
    resolveConfirm?.(
      new Response(
        JSON.stringify({
          proposal_id: 'prop_stop_1',
          status: 'confirmed',
          action_kind: 'trader.stop',
          option: 'confirm',
          message: 'Trader stopped.',
          warnings: [inFlightWarning],
          refresh_scopes: ['workspace_summary', 'traders', 'trader:tr-alpha'],
        }),
        { status: 200 }
      )
    )

    await waitFor(() => expect(card).toHaveTextContent('Trader stopped.'))
    expect(card).toHaveTextContent(inFlightWarning)
    expect(
      within(card).queryByRole('button', { name: /^Confirm$/i })
    ).toBeNull()
    expect(within(card).queryByRole('button', { name: /^Cancel$/i })).toBeNull()
    expect(onRefreshScopes).toHaveBeenCalledWith([
      'workspace_summary',
      'traders',
      'trader:tr-alpha',
    ])
  })

  it('cancels a proposal and transitions to expired on 410 or resolved feedback on 409', async () => {
    const cancelProposal: ActionProposal = {
      proposal_id: 'prop_cancel_1',
      action_kind: 'trader.delete',
      title: 'Confirm trader deletion: Beta',
      summary: 'Delete Beta.',
      diff: [
        {
          field: 'trader',
          label: 'Trader',
          before: 'Beta',
          after: '(deleted)',
        },
      ],
      affected_traders: [
        { trader_id: 'tr-beta', trader_name: 'Beta', is_running: false },
      ],
      options: [
        { key: 'confirm', label: 'Confirm', style: 'danger' },
        { key: 'cancel', label: 'Cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }
    const expiredProposal: ActionProposal = {
      ...cancelProposal,
      proposal_id: 'prop_expired_1',
      title: 'Confirm trader update: Beta',
    }
    const alreadyResolvedProposal: ActionProposal = {
      ...cancelProposal,
      proposal_id: 'prop_resolved_1',
      title: 'Confirm trader start: Beta',
    }

    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'bot-1',
          role: 'bot',
          text: 'Three proposals ready.',
          time: '12:00',
          proposals: [cancelProposal, expiredProposal, alreadyResolvedProposal],
        },
      ],
    })

    const fetchMock = vi.fn().mockImplementation((url: string) => {
      if (url === '/api/agent/proposals/prop_cancel_1/cancel') {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              proposal_id: 'prop_cancel_1',
              status: 'cancelled',
              action_kind: 'trader.delete',
              option: 'cancel',
              message: 'Action proposal cancelled.',
            }),
            { status: 200 }
          )
        )
      }
      if (url === '/api/agent/proposals/prop_expired_1/confirm') {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              error: 'action proposal has expired',
              code: 'PROPOSAL_EXPIRED',
            }),
            { status: 410 }
          )
        )
      }
      if (url === '/api/agent/proposals/prop_resolved_1/confirm') {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              error: 'action proposal has already been resolved',
              code: 'PROPOSAL_ALREADY_RESOLVED',
            }),
            { status: 409 }
          )
        )
      }
      return Promise.resolve(new Response('{}', { status: 200 }))
    })
    vi.stubGlobal('fetch', fetchMock)

    const onRefreshScopes = vi.fn()
    renderPanel({ onRefreshScopes })

    const cancelCard = screen.getByTestId('action-proposal-card-prop_cancel_1')
    fireEvent.click(
      within(cancelCard).getByRole('button', { name: /^Cancel$/i })
    )

    await waitFor(() =>
      expect(cancelCard).toHaveTextContent('Action proposal cancelled.')
    )
    expect(within(cancelCard).queryByRole('button')).toBeNull()
    expect(onRefreshScopes).not.toHaveBeenCalled()

    const expiredCard = screen.getByTestId(
      'action-proposal-card-prop_expired_1'
    )
    fireEvent.click(
      within(expiredCard).getByRole('button', { name: /^Confirm$/i })
    )

    await waitFor(() => expect(expiredCard).toHaveTextContent(/Expired/i))
    expect(within(expiredCard).queryByRole('button')).toBeNull()

    const resolvedCard = screen.getByTestId(
      'action-proposal-card-prop_resolved_1'
    )
    fireEvent.click(
      within(resolvedCard).getByRole('button', { name: /^Confirm$/i })
    )
    await waitFor(() =>
      expect(resolvedCard).toHaveTextContent(/already been resolved/i)
    )
    expect(within(resolvedCard).queryByRole('button')).toBeNull()
  })

  it('supports shared-strategy apply_shared and fork_for_trader with target trader picker', async () => {
    const sharedProposal: ActionProposal = {
      proposal_id: 'prop_shared_1',
      action_kind: 'strategy.update',
      title: 'Confirm strategy update: Momentum',
      summary: 'Update 1 field on strategy "Momentum".',
      diff: [
        {
          field: 'risk_control.position_percent',
          label: 'Position Percent (%)',
          before: '10',
          after: '20',
        },
      ],
      affected_traders: [
        { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
        { trader_id: 'tr-beta', trader_name: 'Beta', is_running: false },
      ],
      warnings: ['This strategy is shared by 2 traders (Alpha, Beta).'],
      options: [
        {
          key: 'apply_shared',
          label: 'Apply to all 2 traders',
          style: 'danger',
        },
        {
          key: 'fork_for_trader',
          label: 'Fork independent strategy for one trader',
          style: 'primary',
        },
        {
          key: 'cancel',
          label: 'Cancel',
          style: 'secondary',
        },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }

    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'bot-shared',
          role: 'bot',
          text: 'Shared strategy detected.',
          time: '12:01',
          proposals: [sharedProposal],
        },
      ],
    })

    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          proposal_id: 'prop_shared_1',
          status: 'confirmed',
          action_kind: 'strategy.update',
          option: 'fork_for_trader',
          message: 'Forked independent strategy for Beta.',
          refresh_scopes: [
            'workspace_summary',
            'traders',
            'strategies',
            'trader:tr-beta',
          ],
        }),
        { status: 200 }
      )
    )
    vi.stubGlobal('fetch', fetchMock)

    const onRefreshScopes = vi.fn()
    const { container } = renderPanel({ onRefreshScopes })

    expect(container.querySelectorAll('select')).toHaveLength(0)

    const card = screen.getByTestId('action-proposal-card-prop_shared_1')
    expect(
      within(card).getByRole('button', { name: /Apply to all 2 traders/i })
    ).toBeInTheDocument()
    const forkBtn = within(card).getByRole('button', {
      name: /Fork independent strategy for one trader/i,
    })
    expect(forkBtn).toBeInTheDocument()

    const selectTrigger = screen.getByTestId(
      'proposal-fork-target-prop_shared_1'
    )
    expect(selectTrigger).toHaveTextContent('Alpha')

    fireEvent.click(selectTrigger)
    fireEvent.click(screen.getByRole('option', { name: /Beta/i }))
    expect(selectTrigger).toHaveTextContent('Beta')

    fireEvent.click(forkBtn)

    await waitFor(() =>
      expect(card).toHaveTextContent('Forked independent strategy for Beta.')
    )

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/agent/proposals/prop_shared_1/confirm',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({
          session_version: 0,
          option: 'fork_for_trader',
          target_trader_id: 'tr-beta',
          lang: 'en',
        }),
      })
    )
    expect(onRefreshScopes).toHaveBeenCalledWith([
      'workspace_summary',
      'traders',
      'strategies',
      'trader:tr-beta',
    ])
  })

  it('updates proposal card and refreshes scopes immediately when action_proposal_resolved SSE event arrives', async () => {
    const pendingProposal: ActionProposal = {
      proposal_id: 'prop_text_1',
      action_kind: 'trader.stop',
      title: 'Confirm stop trader: Alpha',
      summary: 'Stop Alpha.',
      diff: [],
      affected_traders: [
        { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
      ],
      options: [
        { key: 'confirm', label: 'Confirm', style: 'danger' },
        { key: 'cancel', label: 'Cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }

    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'bot-pending',
          role: 'bot',
          text: 'Confirm stopping Alpha?',
          time: '12:00',
          proposals: [pendingProposal],
        },
      ],
    })

    const resolvedPayload = {
      proposal_id: 'prop_text_1',
      status: 'confirmed',
      action_kind: 'trader.stop',
      option: 'confirm',
      message: 'Stopped Alpha via chat confirmation.',
      warnings: ['Open positions remain on the exchange.'],
      refresh_scopes: ['workspace_summary', 'traders', 'trader:tr-alpha'],
    }

    installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [
          { type: 'action_proposal_resolved', payload: resolvedPayload },
          { type: 'delta', payload: { text: 'Alpha has been stopped.' } },
        ]),
    ])

    const onRefreshScopes = vi.fn()
    renderPanel({ onRefreshScopes })

    fireEvent.change(screen.getByPlaceholderText(/Ask NOFXi anything/i), {
      target: { value: 'Yes, confirm' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    const card = screen.getByTestId('action-proposal-card-prop_text_1')
    await waitFor(() =>
      expect(card).toHaveTextContent('Stopped Alpha via chat confirmation.')
    )
    expect(card).toHaveTextContent('Open positions remain on the exchange.')
    expect(
      within(card).queryByRole('button', { name: /^Confirm$/i })
    ).toBeNull()
    expect(onRefreshScopes).toHaveBeenCalledWith([
      'workspace_summary',
      'traders',
      'trader:tr-alpha',
    ])
  })

  it('triggers workspace hot refresh on stream end when a mutating tool ran', async () => {
    installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [
          {
            type: 'tool_result',
            payload: { call_id: 'c-mut', name: 'manage_trader', ok: true },
          },
          { type: 'delta', payload: { text: 'Created trader Gamma.' } },
        ]),
    ])

    const onRefreshScopes = vi.fn()
    renderPanel({
      focusContext: { view_mode: 'overview' },
      onRefreshScopes,
    })

    fireEvent.change(screen.getByPlaceholderText(/Ask NOFXi anything/i), {
      target: { value: 'Create trader Gamma' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() =>
      expect(screen.getByText('Created trader Gamma.')).toBeInTheDocument()
    )
    expect(onRefreshScopes).toHaveBeenCalledWith([
      'workspace_summary',
      'traders',
      'strategies',
      'exchanges',
      'models',
      'status',
      'account',
      'positions',
      'decisions',
    ])
  })

  it('aborts in-flight stream on account switch without contaminating storage or flipping new user loading', async () => {
    let user1Signal: AbortSignal | undefined
    let resolveUser1Fetch: ((res: Response) => void) | undefined
    let resolveUser2Fetch: ((res: Response) => void) | undefined
    let streamCalls = 0

    installTaskFetchMock([
      (_id, _body, init) => {
        streamCalls += 1
        user1Signal = init?.signal ?? undefined
        return new Promise<Response>((resolve) => {
          resolveUser1Fetch = resolve
        })
      },
      () => {
        streamCalls += 1
        return new Promise<Response>((resolve) => {
          resolveUser2Fetch = resolve
        })
      },
    ])

    const { rerender } = renderPanel()

    const input = screen.getByPlaceholderText(/Ask NOFXi anything/i)
    fireEvent.change(input, { target: { value: 'User 1 secret question' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() => expect(streamCalls).toBe(1))
    expect(user1Signal?.aborted).toBe(false)

    h.user = { id: 'u-2', email: 'other@example.com' }
    rerender(panelElement())

    await waitFor(() => expect(user1Signal?.aborted).toBe(true))
    expect(useAgentChatStore.getState().activeUserId).toBe('u-2')
    expect(useAgentChatStore.getState().loading).toBe(false)

    fireEvent.change(screen.getByPlaceholderText(/Ask NOFXi anything/i), {
      target: { value: 'User 2 live question' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(streamCalls).toBe(2))
    expect(useAgentChatStore.getState().loading).toBe(true)

    resolveUser1Fetch?.(
      taskSSEResponse('task-1', [
        { type: 'delta', payload: { text: 'Late reply for user 1.' } },
      ])
    )
    await new Promise((resolve) => setTimeout(resolve, 20))

    expect(useAgentChatStore.getState().loading).toBe(true)
    expect(screen.queryByText('Late reply for user 1.')).toBeNull()
    expect(localStorage.getItem('nofxi-agent-chat:u-1') ?? '').not.toContain(
      'User 2 live question'
    )
    expect(localStorage.getItem('nofxi-agent-chat:u-2') ?? '').not.toContain(
      'User 1 secret question'
    )
    expect(localStorage.getItem('nofxi-agent-chat:u-2') ?? '').not.toContain(
      'Late reply for user 1.'
    )

    resolveUser2Fetch?.(
      taskSSEResponse('task-2', [
        { type: 'delta', payload: { text: 'User 2 reply.' } },
      ])
    )
    await waitFor(() =>
      expect(screen.getByText('User 2 reply.')).toBeInTheDocument()
    )
    expect(useAgentChatStore.getState().loading).toBe(false)
  })

  it('shows centered quick prompts only in the empty state, adapts them to focus, and drops them after the first message', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [
          { type: 'delta', payload: { text: 'Checked ETH.' } },
        ]),
    ])

    const { rerender } = renderPanel({
      focusContext: { view_mode: 'overview' },
      hasTraders: false,
    })

    const quickPrompts = screen.getByTestId('copilot-quick-prompts')
    expect(quickPrompts.className).toContain('flex-wrap')
    expect(quickPrompts.className).toContain('justify-center')
    expect(quickPrompts.className).not.toContain('overflow-x-auto')
    expect(
      within(quickPrompts).getByRole('button', { name: /Set up first trader/i })
    ).toBeInTheDocument()
    expect(
      within(quickPrompts).queryByRole('button', { name: /Compare traders/i })
    ).toBeNull()

    rerender(
      panelElement({
        hasTraders: true,
        pendingAsk: {
          prompt: 'Analyze BTCUSDT',
          focus: { active_symbol: 'BTCUSDT' },
        },
      })
    )

    rerender(
      panelElement({
        focusContext: { ...traderAFocus, active_symbol: 'ETHUSDT' },
        hasTraders: true,
      })
    )

    const focusBar = screen.getByTestId('copilot-focus-bar')
    expect(focusBar).toHaveTextContent('ETHUSDT')
    expect(focusBar).not.toHaveTextContent('BTCUSDT')
    expect(focusBar).toHaveAttribute('aria-label', 'Alpha · Momentum · ETHUSDT')
    expect(
      within(screen.getByTestId('copilot-quick-prompts')).getByRole('button', {
        name: /Analyze setup/i,
      })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /Compare traders/i })
    ).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(screen.getByText('Checked ETH.')).toBeInTheDocument()
    )
    expect(screen.queryByTestId('copilot-quick-prompts')).toBeNull()
    expect(createdBodies[0].workspace_context).toMatchObject({
      active_symbol: 'ETHUSDT',
    })
    expect(createdBodies[0].model_id).toBe('openai')
  })

  it('locks input, quick prompts and send with zero usable models, offers Check again, and links to the models settings tab', () => {
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    const onRetryModels = vi.fn()
    renderPanel({
      focusContext: { view_mode: 'overview' },
      models: [
        {
          id: 'no-key',
          name: 'No Key',
          provider: 'qwen',
          enabled: true,
          usable: false,
        },
      ],
      modelsState: 'loaded',
      onRetryModels,
    })

    expect(screen.getByRole('textbox')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'No usable model configured' })
    ).toBeDisabled()
    const chips = within(
      screen.getByTestId('copilot-quick-prompts')
    ).getAllByRole('button')
    expect(chips.length).toBeGreaterThan(0)
    for (const chip of chips) expect(chip).toBeDisabled()

    const guide = screen.getByTestId('copilot-model-guide')
    expect(guide).toHaveTextContent(
      'NOFXi is locked until you enable a model with valid credentials.'
    )
    fireEvent.click(within(guide).getByRole('button', { name: 'Check again' }))
    expect(onRetryModels).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect(
      fetchMock.mock.calls.some(([url]) => url === '/api/agent/tasks')
    ).toBe(false)

    fireEvent.click(
      within(guide).getByRole('button', { name: 'Configure models' })
    )
    expect(screen.getByTestId('panel-location')).toHaveTextContent(
      '/settings?tab=models'
    )
  })

  it('offers Retry and Configure models when the list fails to load, and no configure action while loading', () => {
    const onRetryModels = vi.fn()
    const { rerender } = renderPanel({
      models: [],
      modelsState: 'error',
      onRetryModels,
    })

    const guide = screen.getByTestId('copilot-model-guide')
    expect(guide).toHaveTextContent("The model list didn't load")
    fireEvent.click(within(guide).getByRole('button', { name: 'Retry' }))
    expect(onRetryModels).toHaveBeenCalledTimes(1)
    expect(
      within(guide).getByRole('button', { name: 'Configure models' })
    ).toBeInTheDocument()
    expect(screen.getByRole('textbox')).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled()

    rerender(
      panelElement({ models: [], modelsState: 'loading', onRetryModels })
    )

    expect(screen.queryByTestId('copilot-model-guide')).toBeNull()
    expect(
      screen.queryByRole('button', { name: /Configure models/i })
    ).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Loading models...' })
    ).toBeDisabled()
    expect(screen.getByRole('textbox')).toBeEnabled()
  })

  it('switches the model mid-conversation without clearing the thread or the focus context', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [{ type: 'delta', payload: { text: 'Reply.' } }]),
    ])
    renderPanel({
      models: [
        usableModel,
        {
          id: 'deepseek',
          name: 'DeepSeek',
          provider: 'deepseek',
          enabled: true,
          usable: true,
        },
        {
          id: 'no-key',
          name: 'No Key',
          provider: 'qwen',
          enabled: true,
          usable: false,
        },
      ],
    })

    const input = screen.getByRole('textbox')
    fireEvent.change(input, { target: { value: 'first' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(createdBodies).toHaveLength(1))
    await waitFor(() => expect(screen.getAllByText('Reply.')).toHaveLength(1))
    expect(createdBodies[0]).toMatchObject({
      message: 'first',
      model_id: 'deepseek',
    })

    fireEvent.click(screen.getByRole('button', { name: 'DeepSeek' }))
    const options = within(screen.getByRole('listbox')).getAllByRole('option')
    expect(options).toHaveLength(2)
    expect(options[0]).toHaveTextContent('DeepSeek')
    expect(options[0]).toHaveTextContent('deepseek')
    expect(options[1]).toHaveTextContent('OpenAI')
    expect(options[1]).toHaveTextContent('openai')
    fireEvent.click(options[1])
    expect(screen.getByRole('button', { name: 'OpenAI' })).toBeInTheDocument()

    fireEvent.change(input, { target: { value: 'second' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(createdBodies).toHaveLength(2))

    expect(createdBodies[0].model_id).toBe('deepseek')
    expect(createdBodies[1].model_id).toBe('openai')
    expect(createdBodies[1].workspace_context).toEqual(
      createdBodies[0].workspace_context
    )
    expect(createdBodies[1].workspace_context).toEqual(traderAFocus)
    expect(screen.getByText('first')).toBeInTheDocument()
    expect(screen.getByText('second')).toBeInTheDocument()
    expect(localStorage.getItem('nofxi:selectedModel:u-1')).toBe('openai')
  })

  it('disables the model picker while a reply streams and re-enables it for the next turn', async () => {
    let resolveStream: ((res: Response) => void) | undefined
    installTaskFetchMock([
      () =>
        new Promise<Response>((resolve) => {
          resolveStream = resolve
        }),
    ])
    renderPanel()

    const trigger = screen.getByRole('button', { name: 'OpenAI' })
    expect(trigger).toBeEnabled()
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'streaming turn' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() => expect(trigger).toBeDisabled())
    fireEvent.click(trigger)
    expect(screen.queryByRole('listbox')).toBeNull()

    resolveStream?.(
      taskSSEResponse('task-1', [
        { type: 'delta', payload: { text: 'Done streaming.' } },
      ])
    )

    await waitFor(() => expect(trigger).toBeEnabled())
    expect(screen.getByText('Done streaming.')).toBeInTheDocument()
  })

  it('surfaces a failed backend clear with a Retry that retries DELETE /api/agent/session', async () => {
    localStorage.setItem(
      'nofxi-agent-chat:u-1',
      JSON.stringify([
        { id: 'old-1', role: 'user', text: 'old question', time: '12:00' },
      ])
    )
    let deleteAttempt = 0
    const fetchMock = vi
      .fn()
      .mockImplementation((url: string, init?: RequestInit) => {
        if (
          url === '/api/agent/session' &&
          (!init?.method || init.method === 'GET')
        ) {
          return Promise.resolve(
            new Response(
              JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
              { status: 200 }
            )
          )
        }
        if (
          url === '/api/agent/session?session_version=0' &&
          init?.method === 'DELETE'
        ) {
          deleteAttempt += 1
          if (deleteAttempt === 1) {
            return Promise.resolve(
              new Response(JSON.stringify({ error: 'server down' }), {
                status: 500,
              })
            )
          }
          return Promise.resolve(
            new Response(
              JSON.stringify({
                cleared: true,
                session_version: 1,
                cancelled_tasks: 0,
              }),
              { status: 200 }
            )
          )
        }
        return Promise.resolve(new Response('{}', { status: 200 }))
      })
    vi.stubGlobal('fetch', fetchMock)
    renderPanel()
    expect(await screen.findByText('old question')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Clear chat' }))

    expect(screen.queryByText('old question')).toBeNull()
    expect(localStorage.getItem('nofxi-agent-chat:u-1')).toBeNull()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(
      "Couldn't clear the conversation on the server: server down"
    )

    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))

    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(deleteAttempt).toBe(2)
  })

  it('shows explicit failure alerts for deadline and retention limit terminals', async () => {
    installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [], {
          terminalState: 'interrupted',
          terminalReason: 'deadline_exceeded',
        }),
      (id) =>
        taskSSEResponse(id, [], {
          terminalState: 'failed',
          terminalReason: 'event_retention_age',
        }),
      (id) =>
        taskSSEResponse(id, [], {
          terminalState: 'failed',
          terminalReason: 'event_retention_bytes',
        }),
    ])
    renderPanel()
    const input = screen.getByRole('textbox')

    fireEvent.change(input, { target: { value: 'one' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect(await screen.findByTestId('copilot-interrupted')).toHaveTextContent(
      'Task exceeded the 10-minute deadline.'
    )

    fireEvent.change(input, { target: { value: 'two' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(screen.getByTestId('copilot-task-failed')).toHaveTextContent(
        'Task event history exceeded 24 hours.'
      )
    )

    fireEvent.change(input, { target: { value: 'three' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(screen.getAllByTestId('copilot-task-failed')).toHaveLength(2)
    )
    expect(screen.getAllByTestId('copilot-task-failed')[1]).toHaveTextContent(
      'Task event history exceeded 16 MiB.'
    )
  })

  it('renders safe localized model rejection text instead of raw codes or terminal reason strings', async () => {
    installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [], {
          terminalState: 'failed',
          terminalReason: 'MODEL_REQUEST_REJECTED',
        }),
      (id) =>
        taskSSEResponse(id, [], {
          terminalState: 'failed',
          terminalReason:
            'API returned error (status 400): {"error":{"message":"http://10.99.9.9/raw"}}',
        }),
    ])
    renderPanel({ language: 'en' })
    const input = screen.getByRole('textbox')

    fireEvent.change(input, { target: { value: 'first' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(screen.getByTestId('copilot-task-failed')).toHaveTextContent(
        'The model service rejected this request.'
      )
    )
    expect(screen.getByTestId('copilot-task-failed')).not.toHaveTextContent(
      'MODEL_REQUEST_REJECTED'
    )

    fireEvent.change(input, { target: { value: 'second' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(screen.getAllByTestId('copilot-task-failed')).toHaveLength(2)
    )
    const secondText =
      screen.getAllByTestId('copilot-task-failed')[1]?.textContent || ''
    expect(secondText).not.toContain('http://')
    expect(secondText).not.toContain('10.99.9.9')
    expect(secondText).not.toContain('API returned error')
  })

  it('renders reasoning-effort rejection in Chinese business language without enum codes', async () => {
    installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [], {
          terminalState: 'failed',
          terminalReason: 'REASONING_EFFORT_UNSUPPORTED',
        }),
    ])
    renderPanel({ language: 'zh' })
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: '为什么失败' },
    })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(screen.getByTestId('copilot-task-failed')).toHaveTextContent(
        '当前模型不支持所选思考强度'
      )
    )
    expect(screen.getByTestId('copilot-task-failed')).not.toHaveTextContent(
      'REASONING_EFFORT_UNSUPPORTED'
    )
  })

  it('stops only the currently active task when Stop is clicked in the send slot (AC-04)', async () => {
    let emitSecond: ((chunk: string) => void) | undefined
    const cancelledUrls: string[] = []
    const { mock: fetchMock } = installTaskFetchMock(
      [
        (id) =>
          taskSSEResponse(id, [
            { type: 'delta', payload: { text: 'First completed reply.' } },
          ]),
        (id, _body, init) =>
          new Response(
            new ReadableStream({
              start(controller) {
                const enc = new TextEncoder()
                controller.enqueue(
                  enc.encode(
                    `id: 1\nevent: delta\ndata: ${JSON.stringify({
                      task_id: id,
                      session_version: 0,
                      seq: 1,
                      attempt: 1,
                      source_seq: 1,
                      type: 'delta',
                      payload: JSON.stringify({ text: 'Streaming second...' }),
                      size_bytes: 30,
                      created_at: '2026-12-28T10:00:00Z',
                    })}\n\n`
                  )
                )
                emitSecond = (chunk) => controller.enqueue(enc.encode(chunk))
                init?.signal?.addEventListener(
                  'abort',
                  () => {
                    try {
                      controller.close()
                    } catch {
                      // stream already closed
                    }
                  },
                  { once: true }
                )
              },
            }),
            { status: 200, headers: { 'Content-Type': 'text/event-stream' } }
          ),
      ],
      (url, init) => {
        if (url.endsWith('/cancel') && init?.method === 'POST') {
          cancelledUrls.push(url)
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: 'task-2',
                state: 'running',
                cancel_requested: true,
                pending: true,
                already_terminal: false,
              }),
              { status: 200 }
            )
          )
        }
        return undefined
      }
    )

    renderPanel()
    const input = screen.getByRole('textbox')
    fireEvent.change(input, { target: { value: 'first task' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(screen.getByText('First completed reply.')).toBeInTheDocument()
    )

    fireEvent.change(input, { target: { value: 'second task' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    const stopBtn = await screen.findByRole('button', {
      name: 'Stop current response',
    })
    await waitFor(() =>
      expect(screen.getByText('Streaming second...')).toBeInTheDocument()
    )

    fireEvent.click(stopBtn)
    await waitFor(() =>
      expect(cancelledUrls).toEqual(['/api/agent/tasks/task-2/cancel'])
    )
    expect(
      fetchMock.mock.calls.some(
        ([url]) => url === '/api/agent/tasks/task-1/cancel'
      )
    ).toBe(false)
    expect(screen.getByText('First completed reply.')).toBeInTheDocument()
    emitSecond?.(
      `id: 2\nevent: terminal\ndata: ${JSON.stringify({
        task_id: 'task-2',
        session_version: 0,
        seq: 2,
        state: 'cancelled',
        terminal_reason: 'cancelled',
        terminal_committed_at: '2026-12-28T10:00:08Z',
      })}\n\n`
    )
    await waitFor(() =>
      expect(screen.getByTestId('copilot-task-cancelled')).toBeInTheDocument()
    )
  })

  it('shows grid stop preview, sends zero stop/cancel requests on cancel, and updates pending cancels in place on confirm (AC-04, AC-05, AC-07)', async () => {
    vi.spyOn(httpClient, 'request').mockImplementation(async (url: string) => {
      if (url.endsWith('/stop-context')) {
        return {
          success: true,
          data: {
            trader_id: 'tr-grid-1',
            operation_id: 'op-grid-pre',
            desired_state: 'running',
            runtime_status: 'running',
            reason: '',
            run_id: 3,
            is_running: true,
            in_flight_may_fill: true,
            in_flight_warning:
              'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.',
            emergency_actions: [],
            positions_retained: true,
            protection_retained: true,
            grid_cancel_scope: null,
            cancel_changes_nothing: true,
            run_strategy_version: 1,
          },
        }
      }
      if (url.includes('/stop-operations/op-grid-live')) {
        return {
          success: true,
          data: {
            operation_id: 'op-grid-live',
            trader_id: 'tr-grid-1',
            status: 'succeeded',
            reason: 'agent',
            run_id: 3,
            intent_written: true,
            authority_revoked: true,
            mark_written: false,
            cancel_items: [{ order_id: 'g-1', status: 'cancelled' }],
            created_at: 1,
            updated_at: 2,
          },
        }
      }
      return { success: false, message: 'not mocked', statusCode: 404 }
    })

    const gridStopProposal: ActionProposal = {
      proposal_id: 'prop_grid_panel_1',
      action_kind: 'trader.stop',
      object_type: 'trader',
      object_id: 'tr-grid-1',
      title: 'Confirm stopping Grid Alpha',
      summary: 'Stop Grid Alpha.',
      diff: [],
      affected_traders: [
        { trader_id: 'tr-grid-1', trader_name: 'Grid Alpha', is_running: true },
      ],
      warnings: [
        'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.',
      ],
      options: [
        { key: 'confirm', label: 'Confirm', style: 'danger' },
        { key: 'cancel', label: 'Cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }

    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'bot-grid-stop',
          role: 'bot',
          text: 'Review before stopping.',
          time: '12:00',
          proposals: [gridStopProposal],
        },
      ],
    })

    const fetchMock = vi.fn().mockImplementation((url: string) => {
      if (url === '/api/agent/proposals/prop_grid_panel_1/cancel') {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              proposal_id: 'prop_grid_panel_1',
              status: 'cancelled',
              action_kind: 'trader.stop',
              option: 'cancel',
              message: 'Cancelled.',
            }),
            { status: 200 }
          )
        )
      }
      return Promise.resolve(
        new Response(
          JSON.stringify({
            session_version: 0,
            channel: 'web',
            tasks: [],
          }),
          { status: 200 }
        )
      )
    })
    vi.stubGlobal('fetch', fetchMock)

    renderPanel()
    const card = screen.getByTestId('action-proposal-card-prop_grid_panel_1')
    expect(
      await within(card).findByTestId('proposal-stop-preview')
    ).toBeInTheDocument()
    expect(card).toHaveTextContent(/manual orders/i)
    expect(card).not.toHaveTextContent(
      /no unfilled risk-increasing grid orders/i
    )

    fireEvent.click(within(card).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(card).toHaveTextContent('Cancelled.'))
    expect(
      vi
        .mocked(httpClient.request)
        .mock.calls.some(
          ([url]) =>
            String(url).includes('/stop') &&
            !String(url).endsWith('/stop-context')
        )
    ).toBe(false)
    expect(
      fetchMock.mock.calls.some(([url]) =>
        String(url).includes('/api/traders/')
      )
    ).toBe(false)
  })

  it('keeps an open pending proposal invalidated and unusable after clear chat (AC-07)', async () => {
    const pendingProposal: ActionProposal = {
      proposal_id: 'prop_clear_panel',
      action_kind: 'strategy.update',
      title: 'Confirm update before clear',
      summary: 'Update leverage.',
      diff: [],
      affected_traders: [],
      options: [
        { key: 'confirm', label: 'Confirm', style: 'primary' },
        { key: 'cancel', label: 'Cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }
    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'bot-clear',
          role: 'bot',
          text: 'Pending confirmation.',
          time: '12:00',
          proposals: [pendingProposal],
        },
      ],
    })
    const fetchMock = vi
      .fn()
      .mockImplementation((url: string, init?: RequestInit) => {
        if (url.startsWith('/api/agent/session') && init?.method === 'DELETE') {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                cleared: true,
                session_version: 1,
                cancelled_tasks: 0,
              }),
              { status: 200 }
            )
          )
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
            { status: 200 }
          )
        )
      })
    vi.stubGlobal('fetch', fetchMock)

    renderPanel()
    expect(
      screen.getByTestId('action-proposal-card-prop_clear_panel')
    ).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Clear chat' }))
    await waitFor(() =>
      expect(
        screen.queryByTestId('action-proposal-card-prop_clear_panel')
      ).toBeNull()
    )
    expect(
      fetchMock.mock.calls.some(([url]) =>
        String(url).includes('/proposals/prop_clear_panel/confirm')
      )
    ).toBe(false)
  })
})
