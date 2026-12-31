import '@/components/ui/test-dom'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  act,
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
import { persistAgentMessages } from '../../lib/agentChatStorage'
import { api } from '../../lib/api'
import { Sheet, SheetContent, SheetTitle } from '../ui/sheet'
import { SWRConfig } from 'swr'
import { ConfirmDialogProvider } from '../common/ConfirmDialog'
import { WorkspacePage } from '../../pages/WorkspacePage'
import { LanguageProvider } from '../../contexts/LanguageContext'
import {
  buildWorkspacePath,
  getTraderSlug,
} from '../../router/paths'

vi.mock('../charts/ChartTabs', () => ({
  ChartTabs: () => <div data-testid="mock-chart-tabs" />,
}))
vi.mock('../trader/PositionHistory', () => ({
  PositionHistory: () => <div data-testid="mock-position-history" />,
}))
vi.mock('../strategy/GridRiskPanel', () => ({
  GridRiskPanel: () => <div data-testid="mock-grid-risk" />,
}))
import { formatProposalReason } from './proposalV2Labels'
import type {
  ActionProposal,
  AskNofxiPayload,
  AIModel,
  MessageActionProposal,
  StartContextResponse,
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
  if (!window.ResizeObserver) {
    class ResizeObserverStub {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    window.ResizeObserver =
      ResizeObserverStub as unknown as typeof window.ResizeObserver
    globalThis.ResizeObserver = window.ResizeObserver
  }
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
      target_name: 'Alpha',
      diff: [
        {
          field: 'is_running',
          before: 'running',
          after: 'stopped',
        },
      ],
      affected_traders: [
        { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
      ],
      warnings: [{ code: 'positions_protection_retained', params: {} }],
      options: [
        { key: 'confirm', style: 'danger' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
      params: {},
    }

    let resolveConfirm: ((res: Response) => void) | undefined
    const { mock: fetchMock } = installTaskFetchMock(
      [
        (id) =>
          taskSSEResponse(id, [
            {
              type: 'tool_granted',
              payload: { call_id: 'c-1', kind: 'protection_status', state: 'running' },
            },
            {
              type: 'tool_granted',
              payload: { call_id: 'c-2', kind: 'positions', state: 'running' },
            },
            {
              type: 'tool_result',
              payload: { call_id: 'c-1', kind: 'protection_status', state: 'completed' },
            },
            {
              type: 'tool_result',
              payload: { call_id: 'c-2', kind: 'positions', state: 'completed' },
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
      name: /2 tool checks completed/i,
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
      within(tracePanel).queryByText('get_trader_protection_status')
    ).toBeNull()
    expect(tracePanel.textContent).not.toContain('protection_status')

    const card = await screen.findByTestId('action-proposal-card-prop_stop_1')
    expect(card).toHaveTextContent('Confirm stopping trader: Alpha')
    expect(card).toHaveTextContent('Status')
    expect(card).toHaveTextContent('Running')
    expect(card).toHaveTextContent('Stopped')
    expect(card).toHaveTextContent('Existing positions and protective stop-loss/take-profit orders are retained.')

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

    resolveConfirm?.(
      new Response(
        JSON.stringify({
          proposal_id: 'prop_stop_1',
          status: 'confirmed',
          action_kind: 'trader.stop',
          option: 'confirm',
          warnings: [{ code: 'in_flight_order_stop', params: {} }],
          result: { in_flight_cancel_risk: true },
          refresh_scopes: ['workspace_summary', 'traders', 'trader:tr-alpha'],
        }),
        { status: 200 }
      )
    )

    await waitFor(() => expect(card).toHaveTextContent('cannot be recalled'))
    expect(card.textContent?.match(/cannot be recalled/g)).toHaveLength(1)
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
      target_name: 'Beta',
      diff: [
        {
          field: 'trader',
          before: 'Beta',
          after: 'deleted',
        },
      ],
      affected_traders: [
        { trader_id: 'tr-beta', trader_name: 'Beta', is_running: false },
      ],
      warnings: [],
      params: {},
      options: [
        { key: 'confirm', style: 'danger' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }
    const expiredProposal: ActionProposal = {
      ...cancelProposal,
      proposal_id: 'prop_expired_1',
      action_kind: 'trader.update',
    }
    const alreadyResolvedProposal: ActionProposal = {
      ...cancelProposal,
      proposal_id: 'prop_resolved_1',
      action_kind: 'trader.start',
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
      expect(cancelCard).toHaveTextContent('Action cancelled')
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
    expect(
      within(expiredCard).queryByRole('button', {
        name: /^(Confirm|Cancel)$/i,
      })
    ).toBeNull()
    expect(
      within(expiredCard).queryByTestId('proposal-countdown')
    ).toBeNull()
    expect(
      within(expiredCard)
        .queryAllByRole('button')
        .every((btn) => /详情|Details/.test(btn.textContent || ''))
    ).toBe(true)

    const resolvedCard = screen.getByTestId(
      'action-proposal-card-prop_resolved_1'
    )
    fireEvent.click(
      within(resolvedCard).getByRole('button', { name: /^Confirm$/i })
    )
    await waitFor(() =>
      expect(resolvedCard).toHaveTextContent(/already been resolved/i)
    )
    expect(
      within(resolvedCard).queryByRole('button', {
        name: /^(Confirm|Cancel)$/i,
      })
    ).toBeNull()
    expect(
      within(resolvedCard).queryByTestId('proposal-countdown')
    ).toBeNull()
    expect(
      within(resolvedCard)
        .queryAllByRole('button')
        .every((btn) => /详情|Details/.test(btn.textContent || ''))
    ).toBe(true)
  })

  it('supports shared-strategy apply_shared and fork_for_trader with target trader picker', async () => {
    const sharedProposal: ActionProposal = {
      proposal_id: 'prop_shared_1',
      action_kind: 'strategy.update',
      target_name: 'Momentum',
      diff: [
        {
          field: 'risk_control.position_percent',
          before: '10',
          after: '20',
        },
      ],
      affected_traders: [
        { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
        { trader_id: 'tr-beta', trader_name: 'Beta', is_running: false },
      ],
      warnings: [{ code: 'strategy_shared_scope', params: { count: 2 } }],
      options: [
        { key: 'apply_shared', style: 'danger' },
        { key: 'fork_for_trader', style: 'primary' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
      params: {},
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
    expect(card).toHaveTextContent('shared by 2 traders')
    const forkBtn = within(card).getByRole('button', {
      name: /Fork independent strategy/i,
    })
    expect(forkBtn).toBeInTheDocument()

    const selectTrigger = screen.getByTestId(
      'proposal-fork-target-prop_shared_1'
    )
    expect(selectTrigger).toHaveTextContent('Alpha')

    fireEvent.click(selectTrigger)
    fireEvent.click(screen.getByRole('option', { name: /Beta/i }))
    expect(selectTrigger).toHaveTextContent('Beta')
    expect(forkBtn).toHaveTextContent('Beta')

    fireEvent.click(forkBtn)

    await waitFor(() =>
      expect(card).toHaveTextContent('Strategy updated.')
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
      target_name: 'Alpha',
      diff: [],
      affected_traders: [
        { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
      ],
      warnings: [],
      options: [
        { key: 'confirm', style: 'danger' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
      params: {},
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
      warnings: [{ code: 'positions_protection_retained', params: {} }],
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
      expect(card).toHaveTextContent('Existing positions and protective stop-loss/take-profit orders are retained.')
    )
    expect(card).toHaveTextContent('Stopped')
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
            payload: { call_id: 'c-mut', kind: 'trader_write', state: 'completed' },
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
      "Couldn't clear the conversation on the server:"
    )
    expect(alert).toHaveTextContent(
      formatProposalReason('PROPOSAL_INTERNAL_ERROR', undefined, 'en')
    )
    expect(alert).not.toHaveTextContent('server down')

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
      target_name: 'Grid Alpha',
      diff: [],
      affected_traders: [
        { trader_id: 'tr-grid-1', trader_name: 'Grid Alpha', is_running: true },
      ],
      warnings: [{ code: 'in_flight_order_stop', params: {} }],
      options: [
        { key: 'confirm', style: 'danger' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
      params: {},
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
    await waitFor(() => expect(card).toHaveTextContent('Action cancelled'))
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
      target_name: 'Momentum',
      diff: [],
      affected_traders: [],
      options: [
        { key: 'confirm', label: 'Confirm', style: 'primary' },
        { key: 'cancel', style: 'secondary' },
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

describe('T09 position draft target binding and cross-account protection', () => {
  const targetA = {
    traderId: 'tr-alpha',
    traderName: 'Account A Alpha',
    symbol: 'ETHUSDT',
    side: 'short' as const,
    positionRef: {
      position_side: 'short' as const,
      lifecycle_id: 'lc-alpha-eth-short',
      revision: 7,
    },
    quantity: 1.285,
  }

  it('shows original target chip with no UUID, keeps account A binding after switching focus to account B and switching language, with zero POST until Send', async () => {
    const { createdBodies, mock: fetchMock } = installTaskFetchMock([
      (id) => taskSSEResponse(id, [{ type: 'delta', payload: { text: 'Done A.' } }]),
    ])

    const { rerender } = renderPanel({
      focusContext: {
        view_mode: 'trader',
        trader_id: 'tr-alpha',
        trader_name: 'Account A Alpha',
        active_symbol: 'ETHUSDT',
      },
      pendingAsk: { prompt: 'Help tune ETH take profit', target: targetA },
    })

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('Help tune ETH take profit'))

    const targetBar = screen.getByTestId('copilot-draft-target')
    expect(targetBar).toHaveTextContent('Account A Alpha')
    expect(targetBar).toHaveTextContent('ETHUSDT')
    expect(targetBar.textContent).toMatch(/short/i)
    expect(targetBar).not.toHaveTextContent('tr-alpha')
    expect(screen.getByTestId('copilot-focus-bar')).toBeInTheDocument()
    expect(createdBodies).toHaveLength(0)
    expect(
      fetchMock.mock.calls.filter(
        ([url, init]) =>
          url === '/api/agent/tasks' && init?.method === 'POST'
      )
    ).toHaveLength(0)

    rerender(
      panelElement({
        focusContext: traderBFocus,
        pendingAsk: null,
        language: 'zh',
      })
    )
    const zhTargetBar = screen.getByTestId('copilot-draft-target')
    expect(zhTargetBar).toHaveTextContent('提问对象')
    expect(zhTargetBar).toHaveTextContent('Account A Alpha')
    expect(zhTargetBar).not.toHaveTextContent('Beta')
    expect(zhTargetBar.textContent).toContain('空头')
    expect(input.value).toBe('Help tune ETH take profit')

    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(createdBodies).toHaveLength(1))

    const body = createdBodies[0]
    const wc = body.workspace_context as Record<string, unknown>
    expect(wc.trader_id).toBe('tr-alpha')
    expect(wc.active_symbol).toBe('ETHUSDT')
    expect(wc.position_ref).toEqual({
      position_side: 'short',
      lifecycle_id: 'lc-alpha-eth-short',
      revision: 7,
    })
    expect(Object.keys(wc.position_ref as object).sort()).toEqual([
      'lifecycle_id',
      'position_side',
      'revision',
    ])
  })

  it('keeps bound position_ref to account A even when environment focus chip is detached', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) => taskSSEResponse(id, [{ type: 'delta', payload: { text: 'OK' } }]),
    ])

    renderPanel({
      focusContext: traderBFocus,
      pendingAsk: { prompt: 'Check ETH short protection', target: targetA },
    })

    const input = screen.getByPlaceholderText(/Ask NOFXi anything/i)
    await waitFor(() => expect(input).toHaveValue('Check ETH short protection'))

    const focusBar = screen.getByTestId('copilot-focus-bar')
    fireEvent.click(
      within(focusBar).getByRole('button', { name: /Detach focus/i })
    )
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent(
      /Global scope/i
    )
    expect(screen.getByTestId('copilot-draft-target')).toHaveTextContent(
      'Account A Alpha'
    )

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(createdBodies).toHaveLength(1))
    const wc = createdBodies[0].workspace_context as Record<string, unknown>
    expect(wc.trader_id).toBe('tr-alpha')
    expect(wc.position_ref).toEqual(targetA.positionRef)
  })

  it('clears target keeping draft verbatim and omits position_ref key on next send with normal focus context', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) => taskSSEResponse(id, [{ type: 'delta', payload: { text: 'Plain reply' } }]),
    ])

    const { rerender } = renderPanel({
      focusContext: traderAFocus,
      pendingAsk: { prompt: '原始止盈草稿一字不动', target: targetA },
    })

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('原始止盈草稿一字不动'))

    rerender(panelElement({ focusContext: traderBFocus, pendingAsk: null }))
    fireEvent.click(
      screen.getByRole('button', {
        name: 'Clear position target and keep draft',
      })
    )

    await waitFor(() =>
      expect(screen.queryByTestId('copilot-draft-target')).toBeNull()
    )
    expect(input.value).toBe('原始止盈草稿一字不动')
    expect(createdBodies).toHaveLength(0)

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(createdBodies).toHaveLength(1))

    const body = createdBodies[0]
    expect(body.message).toBe('原始止盈草稿一字不动')
    const wc = (body.workspace_context ?? {}) as Record<string, unknown>
    expect('position_ref' in wc).toBe(false)
    expect(wc.trader_id).toBe('tr-beta')
  })
})

describe('T09 draft conflict AlertDialog (N7)', () => {
  const targetA = {
    traderId: 'tr-alpha',
    traderName: 'Account A Alpha',
    symbol: 'ETHUSDT',
    side: 'short' as const,
    positionRef: {
      position_side: 'short' as const,
      lifecycle_id: 'lc-alpha-eth-short',
      revision: 7,
    },
  }
  const targetB = {
    traderId: 'tr-beta',
    traderName: 'Account B Beta',
    symbol: 'ETHUSDT',
    side: 'long' as const,
    positionRef: {
      position_side: 'long' as const,
      lifecycle_id: 'lc-beta-eth-long',
      revision: 2,
    },
  }

  it('never overwrites non-empty draft without choice: Keep, Escape and Replace handle text and target atomically', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) => taskSSEResponse(id, [{ type: 'delta', payload: { text: 'OK' } }]),
    ])
    const onConsumePendingAsk = vi.fn()

    const { rerender } = renderPanel({
      focusContext: traderAFocus,
      pendingAsk: { prompt: 'First position prompt', target: targetA },
      onConsumePendingAsk,
    })

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('First position prompt'))
    expect(screen.queryByRole('alertdialog')).toBeNull()

    fireEvent.change(input, {
      target: { value: '用户手动写了一半的草稿' },
    })

    const decisionAsk = {
      prompt: 'Explain decision cycle 15',
      focus: { active_symbol: 'BTCUSDT' },
    }
    rerender(
      panelElement({
        pendingAsk: decisionAsk,
        onConsumePendingAsk,
      })
    )

    const firstDialog = await screen.findByRole('alertdialog', {
      name: 'Composer already has a draft',
    })
    expect(firstDialog).toHaveTextContent(/Keep the current draft/i)
    expect(input.value).toBe('用户手动写了一半的草稿')
    expect(onConsumePendingAsk).toHaveBeenCalled()

    fireEvent.click(
      within(firstDialog).getByRole('button', {
        name: 'Keep current draft',
      })
    )
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).toBeNull()
    )
    expect(input.value).toBe('用户手动写了一半的草稿')
    expect(screen.getByTestId('copilot-draft-target')).toHaveTextContent(
      'Account A Alpha'
    )
    expect(createdBodies).toHaveLength(0)

    rerender(panelElement({ pendingAsk: null, onConsumePendingAsk }))
    const positionAskB = { prompt: 'Replace with B prompt', target: targetB }
    rerender(
      panelElement({ pendingAsk: positionAskB, onConsumePendingAsk })
    )
    await screen.findByRole('alertdialog')
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).toBeNull()
    )
    expect(input.value).toBe('用户手动写了一半的草稿')
    expect(screen.getByTestId('copilot-draft-target')).toHaveTextContent(
      'Account A Alpha'
    )
    expect(createdBodies).toHaveLength(0)

    rerender(panelElement({ pendingAsk: null, onConsumePendingAsk }))
    rerender(
      panelElement({
        pendingAsk: { ...positionAskB },
        onConsumePendingAsk,
      })
    )
    const thirdDialog = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(thirdDialog).getByRole('button', {
        name: 'Replace with new prompt',
      })
    )
    await waitFor(() =>
      expect(input.value).toBe('Replace with B prompt')
    )
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).toBeNull()
    )
    const newTargetBar = screen.getByTestId('copilot-draft-target')
    expect(newTargetBar).toHaveTextContent('Account B Beta')
    expect(newTargetBar).not.toHaveTextContent('Account A Alpha')
    expect(createdBodies).toHaveLength(0)
    await waitFor(() => expect(document.activeElement).toBe(input))
  })

  it('replacing a position draft with a target-less decision prefill clears old draftTarget and position_ref; whitespace draft applies directly', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) => taskSSEResponse(id, [{ type: 'delta', payload: { text: 'OK' } }]),
    ])
    const onConsumePendingAsk = vi.fn()

    const { rerender } = renderPanel({
      focusContext: traderAFocus,
      pendingAsk: { prompt: 'Position prompt with ref', target: targetA },
      onConsumePendingAsk,
    })
    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('Position prompt with ref'))

    rerender(
      panelElement({
        pendingAsk: { prompt: 'Decision prompt without target' },
        onConsumePendingAsk,
      })
    )
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(dialog).getByRole('button', {
        name: 'Replace with new prompt',
      })
    )
    await waitFor(() =>
      expect(input.value).toBe('Decision prompt without target')
    )
    expect(screen.queryByTestId('copilot-draft-target')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(createdBodies).toHaveLength(1))
    const wc = (createdBodies[0].workspace_context ?? {}) as Record<
      string,
      unknown
    >
    expect('position_ref' in wc).toBe(false)

    fireEvent.change(input, { target: { value: '   ' } })
    rerender(panelElement({ pendingAsk: null, onConsumePendingAsk }))
    rerender(
      panelElement({
        pendingAsk: { prompt: 'Fresh ask on blank draft', target: targetA },
        onConsumePendingAsk,
      })
    )
    await waitFor(() => expect(input.value).toBe('Fresh ask on blank draft'))
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })
})

describe('T09 position_ref recovery and send failure rollback (D2 / N6)', () => {
  const targetA = {
    traderId: 'tr-alpha',
    traderName: 'Account A Alpha',
    symbol: 'ETHUSDT',
    side: 'short' as const,
    positionRef: {
      position_side: 'short' as const,
      lifecycle_id: 'lc-old-eth',
      revision: 7,
    },
  }

  function makeStartPosition(
    overrides: Partial<StartContextResponse['positions'][number]> = {}
  ): StartContextResponse['positions'][number] {
    return {
      lifecycle_id: 'lc-new-eth-opened',
      revision: 5,
      symbol: 'ETHUSDT',
      contract: 'ETHUSDT',
      side: 'short',
      quantity: 1.285,
      entry_price: 3200,
      mark_price: 3180,
      mark_time: 1766916000000,
      origin: 'external',
      protection: {
        status: 'both_active',
        stop_loss: 3350,
        take_profit: 2950,
        coverage_valid: true,
        readable: true,
      },
      pending_orders: [],
      permissions: { visible: true, manage: true, add_risk: false },
      restriction: { type: '', until: 0, active: false },
      handover: { candidate: false, default: '', choices: [] },
      exposure_known: true,
      conflict_pending: false,
      worst_case_exposure: 3180,
      ...overrides,
    } as StartContextResponse['positions'][number]
  }

  function installControllableTaskFetch(
    taskResponses: Array<Response | Promise<Response>>
  ) {
    let seq = 0
    const taskPosts: Array<Record<string, unknown>> = []
    const mock = vi.fn().mockImplementation(
      (url: string, init?: RequestInit): Promise<Response> | Response => {
        if (url === '/api/agent/session' && (!init?.method || init.method === 'GET')) {
          return Promise.resolve(
            new Response(
              JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
              { status: 200 }
            )
          )
        }
        if (url === '/api/agent/tasks' && init?.method === 'POST') {
          const body = JSON.parse(String(init.body || '{}')) as Record<string, unknown>
          taskPosts.push(body)
          const queued = taskResponses.shift()
          if (queued) return queued
          seq += 1
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: `task-ok-${seq}`,
                state: 'queued',
                session_version: 0,
              }),
              { status: 202 }
            )
          )
        }
        const eventsMatch = /^\/api\/agent\/tasks\/([^/]+)\/events/.exec(url)
        if (eventsMatch) {
          return Promise.resolve(
            taskSSEResponse(decodeURIComponent(eventsMatch[1]), [
              { type: 'delta', payload: { text: 'Sent ok.' } },
            ])
          )
        }
        if (url.includes('/cancel')) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: 'task-cancel',
                state: 'running',
                cancel_requested: true,
                pending: true,
                already_terminal: false,
              }),
              { status: 200 }
            )
          )
        }
        return Promise.resolve(new Response('{}', { status: 200 }))
      }
    )
    vi.stubGlobal('fetch', mock)
    return { mock, taskPosts }
  }

  function jsonError(status: number, code: string, params?: Record<string, unknown>) {
    return new Response(JSON.stringify({ code, ...(params ? { params } : {}) }), {
      status,
      headers: { 'Content-Type': 'application/json' },
    })
  }

  it('409 STALE restores draft verbatim, removes optimistic bubbles, blocks repeat send, rebinds via one getStartContext GET on A without POST or draft change, and sends new ref on explicit Send', async () => {
    const { taskPosts } = installControllableTaskFetch([
      jsonError(409, 'POSITION_REF_STALE', {
        lifecycle_id: 'lc-old-eth',
        revision: 7,
        current_revision: 8,
      }),
    ])
    const getStartContextSpy = vi
      .spyOn(api, 'getStartContext')
      .mockResolvedValue({
        positions: [
          makeStartPosition({
            lifecycle_id: 'lc-new-eth-opened',
            revision: 5,
            contract: 'ETH_USDT',
            symbol: 'ETHUSDT',
            side: 'SHORT',
          }),
        ],
      } as unknown as StartContextResponse)

    renderPanel({
      focusContext: traderBFocus,
      pendingAsk: { prompt: '帮我看看止盈要不要调', target: targetA },
    })

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('帮我看看止盈要不要调'))
    expect(getStartContextSpy).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(
        screen.getByTestId('position-ref-issue-banner')
      ).toBeInTheDocument()
    )

    expect(taskPosts).toHaveLength(1)
    expect(getStartContextSpy).not.toHaveBeenCalled()
    await waitFor(() => expect(input.value).toBe('帮我看看止盈要不要调'))

    const banner = screen.getByTestId('position-ref-issue-banner')
    expect(banner).toHaveAttribute('role', 'alert')
    expect(banner).toHaveTextContent('The position changed. Your draft is kept.')
    expect(banner).not.toHaveTextContent(/position reference is stale|Request failed/i)
    expect(
      screen
        .queryAllByText('帮我看看止盈要不要调')
        .filter((el) => el.tagName !== 'TEXTAREA')
    ).toHaveLength(0)
    expect(screen.queryByText(/⚠️|Request failed/i)).toBeNull()
    expect(screen.getByTestId('copilot-draft-target')).toHaveTextContent(
      'Account A Alpha'
    )

    const sendBtn = screen.getByRole('button', { name: 'Send' })
    expect(sendBtn).toBeDisabled()
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(taskPosts).toHaveLength(1)
    for (const chip of within(
      screen.getByTestId('copilot-quick-prompts')
    ).getAllByRole('button')) {
      expect(chip).toBeDisabled()
    }

    const rebindBtn = within(banner).getByRole('button', {
      name: 'Re-bind target',
    })
    expect(rebindBtn).toBeEnabled()
    fireEvent.click(rebindBtn)

    await waitFor(() =>
      expect(screen.queryByTestId('position-ref-issue-banner')).toBeNull()
    )
    expect(getStartContextSpy).toHaveBeenCalledTimes(1)
    expect(getStartContextSpy).toHaveBeenCalledWith('tr-alpha', true)
    expect(input.value).toBe('帮我看看止盈要不要调')
    expect(taskPosts).toHaveLength(1)
    expect(
      JSON.parse(localStorage.getItem('nofxi-agent-draft-target:u-1') || '{}')
        .positionRef
    ).toEqual({
      position_side: 'short',
      lifecycle_id: 'lc-new-eth-opened',
      revision: 5,
    })

    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Send' })).toBeEnabled()
    )
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(taskPosts).toHaveLength(2))
    await waitFor(() => expect(screen.getByText('Sent ok.')).toBeInTheDocument())

    expect(taskPosts[1].message).toBe('帮我看看止盈要不要调')
    const wc2 = taskPosts[1].workspace_context as Record<string, unknown>
    expect(wc2.trader_id).toBe('tr-alpha')
    expect(wc2.position_ref).toEqual({
      position_side: 'short',
      lifecycle_id: 'lc-new-eth-opened',
      revision: 5,
    })
  })

  it('rebind not-found sets not_found guidance and network failure keeps issue; Clear target keeps draft verbatim and omits position_ref on next send', async () => {
    const { taskPosts } = installControllableTaskFetch([
      jsonError(409, 'POSITION_REF_STALE'),
    ])
    let resolvePendingRebind: ((v: StartContextResponse) => void) | undefined
    const getStartContextSpy = vi
      .spyOn(api, 'getStartContext')
      .mockImplementationOnce(
        () =>
          new Promise<StartContextResponse>((resolve) => {
            resolvePendingRebind = resolve
          })
      )
      .mockRejectedValueOnce(new Error('offline rebind'))

    renderPanel({
      focusContext: traderBFocus,
      pendingAsk: { prompt: 'Keep this exact draft text 123', target: targetA },
    })

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() =>
      expect(input.value).toBe('Keep this exact draft text 123')
    )
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    const banner = await screen.findByTestId('position-ref-issue-banner')

    fireEvent.click(
      within(banner).getByRole('button', { name: 'Re-bind target' })
    )
    await waitFor(() => {
      const btn = within(
        screen.getByTestId('position-ref-issue-banner')
      ).getByRole('button', { name: /Checking…|Re-bind target/ })
      expect(btn).toBeDisabled()
      expect(btn).toHaveAttribute('aria-busy', 'true')
    })

    resolvePendingRebind?.({
      positions: [],
    } as unknown as StartContextResponse)

    await waitFor(() =>
      expect(
        screen.getByTestId('position-ref-issue-banner')
      ).toHaveTextContent(
        'The position is closed or not bindable yet. Your draft is kept.'
      )
    )
    expect(input.value).toBe('Keep this exact draft text 123')
    expect(taskPosts).toHaveLength(1)

    fireEvent.click(
      within(screen.getByTestId('position-ref-issue-banner')).getByRole(
        'button',
        { name: 'Re-bind target' }
      )
    )
    await waitFor(() => expect(getStartContextSpy).toHaveBeenCalledTimes(2))
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
    expect(
      screen.getByTestId('position-ref-issue-banner')
    ).toHaveTextContent('The position is closed or not bindable yet.')
    expect(input.value).toBe('Keep this exact draft text 123')
    expect(taskPosts).toHaveLength(1)

    fireEvent.click(
      within(screen.getByTestId('position-ref-issue-banner')).getByRole(
        'button',
        { name: 'Clear target' }
      )
    )
    await waitFor(() =>
      expect(screen.queryByTestId('position-ref-issue-banner')).toBeNull()
    )
    expect(screen.queryByTestId('copilot-draft-target')).toBeNull()
    expect(input.value).toBe('Keep this exact draft text 123')
    expect(taskPosts).toHaveLength(1)
    expect(localStorage.getItem('nofxi-agent-draft-target:u-1')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(taskPosts).toHaveLength(2))
    const wc2 = taskPosts[1].workspace_context as Record<string, unknown>
    expect('position_ref' in wc2).toBe(false)
    expect(wc2.trader_id).toBe('tr-beta')
    expect(taskPosts[1].message).toBe('Keep this exact draft text 123')
  })

  it.each([
    {
      status: 404,
      code: 'POSITION_REF_NOT_FOUND',
      title: 'The position is closed or not bindable yet. Your draft is kept.',
    },
    {
      status: 400,
      code: 'POSITION_REF_INVALID',
      title: 'The position reference is invalid. Your draft is kept.',
    },
  ])(
    '$status $code keeps draft and shows typed recovery banner',
    async ({ status, code, title }) => {
      const { taskPosts } = installControllableTaskFetch([
        jsonError(status, code),
      ])
      const getStartContextSpy = vi.spyOn(api, 'getStartContext')

      renderPanel({
        focusContext: traderBFocus,
        pendingAsk: { prompt: 'Bound position question', target: targetA },
      })

      const input = screen.getByPlaceholderText(
        /Ask NOFXi anything/i
      ) as HTMLTextAreaElement
      await waitFor(() => expect(input.value).toBe('Bound position question'))
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))

      const banner = await screen.findByTestId('position-ref-issue-banner')
      expect(banner).toHaveAttribute('role', 'alert')
      expect(banner).toHaveTextContent(title)
      await waitFor(() => expect(input.value).toBe('Bound position question'))
      expect(
        screen
          .queryAllByText('Bound position question')
          .filter((el) => el.tagName !== 'TEXTAREA')
      ).toHaveLength(0)
      expect(getStartContextSpy).not.toHaveBeenCalled()
      expect(taskPosts).toHaveLength(1)
    }
  )

  it('generic 400 INVALID_TASK_REQUEST with position_ref is NOT misclassified as position_ref issue and uses localized send alert', async () => {
    installControllableTaskFetch([jsonError(400, 'INVALID_TASK_REQUEST')])

    renderPanel({
      focusContext: traderAFocus,
      pendingAsk: { prompt: 'Draft survives generic 400', target: targetA },
    })

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() =>
      expect(input.value).toBe('Draft survives generic 400')
    )
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    const alertBox = await screen.findByTestId('copilot-send-error')
    expect(alertBox).toHaveAttribute('role', 'alert')
    expect(alertBox).toHaveTextContent(
      'Message was not sent. Your draft is kept. Please retry.'
    )
    expect(screen.queryByTestId('position-ref-issue-banner')).toBeNull()
    expect(screen.queryByText(/INVALID_TASK_REQUEST|Request failed/)).toBeNull()
    expect(input.value).toBe('Draft survives generic 400')
  })

  it('network rejection during task creation rolls back optimistic bubbles, restores draft, shows localized alert and never auto-retries', async () => {
    let calls = 0
    const taskPosts: Array<Record<string, unknown>> = []
    const mock = vi.fn().mockImplementation(
      (url: string, init?: RequestInit): Promise<Response> => {
        if (url === '/api/agent/tasks' && init?.method === 'POST') {
          calls += 1
          taskPosts.push(JSON.parse(String(init.body || '{}')))
          if (calls === 1) {
            return Promise.reject(new Error('socket hang up secret detail'))
          }
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: 'task-recovered',
                state: 'queued',
                session_version: 0,
              }),
              { status: 202 }
            )
          )
        }
        if (url.includes('/api/agent/tasks/task-recovered/events')) {
          return Promise.resolve(
            taskSSEResponse('task-recovered', [
              { type: 'delta', payload: { text: 'Recovered reply.' } },
            ])
          )
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
            { status: 200 }
          )
        )
      }
    )
    vi.stubGlobal('fetch', mock)

    renderPanel()
    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))

    fireEvent.change(input, { target: { value: '网络异常时别丢我的草稿' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    const alertBox = await screen.findByTestId('copilot-send-error')
    expect(alertBox).toHaveAttribute('role', 'alert')
    expect(input.value).toBe('网络异常时别丢我的草稿')
    expect(
      screen
        .queryAllByText('网络异常时别丢我的草稿')
        .filter((el) => el.tagName !== 'TEXTAREA')
    ).toHaveLength(0)
    expect(screen.queryByText(/socket hang up secret detail/)).toBeNull()
    expect(calls).toBe(1)

    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 30))
    })
    expect(calls).toBe(1)
    expect(useAgentChatStore.getState().loading).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() =>
      expect(screen.getByText('Recovered reply.')).toBeInTheDocument()
    )
    expect(calls).toBe(2)
    expect(screen.queryByTestId('copilot-send-error')).toBeNull()
    expect(taskPosts).toHaveLength(2)
  })
})

describe('T09 no-model round-trip, user isolation and logout memory (N7)', () => {
  const targetA = {
    traderId: 'tr-alpha',
    traderName: 'Account A Alpha',
    symbol: 'ETHUSDT',
    side: 'short' as const,
    positionRef: {
      position_side: 'short' as const,
      lifecycle_id: 'lc-alpha-eth-short',
      revision: 7,
    },
  }

  it('locks send and quick prompts with zero usable models, keeps ModelGuide settings link, restores draft and target after route unmount/remount with zero POST', async () => {
    const { mock: fetchMock, createdBodies } = installTaskFetchMock([
      (id) => taskSSEResponse(id, [{ type: 'delta', payload: { text: 'Should not run' } }]),
    ])

    const first = renderPanel({
      models: [],
      modelsState: 'loaded',
      pendingAsk: { prompt: '无模型时的止盈草稿', target: targetA },
    })

    const input = screen.getByRole('textbox') as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('无模型时的止盈草稿'))
    expect(input).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled()
    for (const chip of within(
      screen.getByTestId('copilot-quick-prompts')
    ).getAllByRole('button')) {
      expect(chip).toBeDisabled()
    }
    expect(screen.getByTestId('copilot-draft-target')).toHaveTextContent(
      'Account A Alpha'
    )

    const guide = screen.getByTestId('copilot-model-guide')
    fireEvent.click(
      within(guide).getByRole('button', { name: 'Configure models' })
    )
    expect(screen.getByTestId('panel-location')).toHaveTextContent(
      '/settings?tab=models'
    )
    expect(createdBodies).toHaveLength(0)
    await waitFor(() =>
      expect(localStorage.getItem('nofxi-agent-chat-draft:u-1')).toBe(
        '无模型时的止盈草稿'
      )
    )
    expect(localStorage.getItem('nofxi-agent-draft-target:u-1')).toContain(
      'lc-alpha-eth-short'
    )

    first.unmount()

    const second = renderPanel({
      models: [usableModel],
      modelsState: 'loaded',
      pendingAsk: null,
      language: 'zh',
    })
    const restoredInput = screen.getByRole('textbox') as HTMLTextAreaElement
    await waitFor(() =>
      expect(restoredInput.value).toBe('无模型时的止盈草稿')
    )
    const restoredTarget = screen.getByTestId('copilot-draft-target')
    expect(restoredTarget).toHaveTextContent('Account A Alpha')
    expect(restoredTarget).toHaveTextContent('ETHUSDT')
    expect(restoredTarget.textContent).toContain('空头')

    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 30))
    })
    expect(createdBodies).toHaveLength(0)
    expect(
      fetchMock.mock.calls.filter(
        ([url, init]) =>
          url === '/api/agent/tasks' && init?.method === 'POST'
      )
    ).toHaveLength(0)
    expect(screen.getByRole('button', { name: '发送' })).toBeEnabled()
    second.unmount()
  })

  it('keeps user B isolated from user A draft and target, and clears memory draft, messages, focus and target on clearAllSessionMemory + logout', async () => {
    installTaskFetchMock([
      (id) => taskSSEResponse(id, [{ type: 'delta', payload: { text: 'Reply' } }]),
    ])
    const { rerender } = renderPanel({
      pendingAsk: { prompt: 'User A secret draft', target: targetA },
    })
    const input = screen.getByRole('textbox') as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('User A secret draft'))
    await waitFor(() =>
      expect(localStorage.getItem('nofxi-agent-draft-target:u-1')).toContain(
        'lc-alpha-eth-short'
      )
    )

    fireEvent.click(
      within(screen.getByTestId('copilot-focus-bar')).getByRole('button', {
        name: /Detach focus/i,
      })
    )
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent(
      /Global scope/i
    )

    h.user = { id: 'u-2', email: 'user-b@example.com' }
    rerender(panelElement({ pendingAsk: null }))

    await waitFor(() => expect(input.value).toBe(''))
    expect(screen.queryByTestId('copilot-draft-target')).toBeNull()
    expect(useAgentChatStore.getState().messages).toHaveLength(0)

    fireEvent.change(input, { target: { value: 'User B private draft' } })
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 10))
    })

    h.user = { id: 'u-1', email: 'trader@example.com' }
    rerender(panelElement({ pendingAsk: null }))
    await waitFor(() => expect(input.value).toBe('User A secret draft'))
    await waitFor(() =>
      expect(screen.getByTestId('copilot-draft-target')).toHaveTextContent(
        'Account A Alpha'
      )
    )
    expect(input.value).not.toContain('User B')

    act(() => {
      useAgentChatStore.getState().clearAllSessionMemory()
      h.user = undefined as unknown as { id: string; email: string }
      h.token = ''
      rerender(panelElement({ pendingAsk: null }))
    })
    await waitFor(() => expect(input.value).toBe(''))
    expect(screen.queryByTestId('copilot-draft-target')).toBeNull()
    expect(useAgentChatStore.getState().messages).toHaveLength(0)
    expect(screen.getByTestId('copilot-focus-bar')).not.toHaveTextContent(
      /Global scope/i
    )

    const storeMap = (localStorage as unknown as { _store: Record<string, string> })
      ._store
    for (const key of Object.keys(storeMap)) {
      expect(key).not.toBe('nofxi-agent-draft-target:')
    }
  })

  it('clear chat removes draftTarget and its storage key while keeping quick prompt chips immediate-send when model is usable', async () => {
    const { createdBodies } = installTaskFetchMock([
      (id) =>
        taskSSEResponse(id, [
          { type: 'delta', payload: { text: 'Checked setup.' } },
        ]),
    ])
    renderPanel({
      pendingAsk: { prompt: 'Prefill with target', target: targetA },
    })
    const input = screen.getByRole('textbox') as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toBe('Prefill with target'))
    expect(screen.getByTestId('copilot-draft-target')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Clear chat' }))
    await waitFor(() =>
      expect(screen.queryByTestId('copilot-draft-target')).toBeNull()
    )
    await waitFor(() => expect(input.value).toBe(''))
    expect(localStorage.getItem('nofxi-agent-draft-target:u-1')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: /Analyze setup/i }))
    await waitFor(() => expect(createdBodies).toHaveLength(1))
    expect(createdBodies[0].message).not.toBe('Prefill with target')
  })
})

describe('T09 preferences Popover, IME guard and scroll-up protection (AC-03 / N5)', () => {
  it('renders preferences in a portalled Popover inside Sheet, guards IME Enter, and Escape closes only Popover returning focus to trigger', async () => {
    const postSpy = vi.spyOn(httpClient, 'post').mockResolvedValue({
      success: true,
      data: { preferences: [] },
    })
    const sheetOpenChange = vi.fn()

    render(
      <MemoryRouter>
        <Sheet open onOpenChange={sheetOpenChange}>
          <SheetContent aria-describedby={undefined}>
            <SheetTitle>NOFXi</SheetTitle>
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
            />
          </SheetContent>
        </Sheet>
      </MemoryRouter>
    )

    await screen.findByRole('dialog', { name: 'NOFXi' })
    const prefTrigger = screen.getByRole('button', {
      name: 'Preferences',
    })
    fireEvent.click(prefTrigger)

    const popover = await screen.findByTestId(
      'copilot-preferences-popover'
    )
    expect(popover.getAttribute('role')).toBe('dialog')
    expect(
      screen
        .getByTestId('workspace-copilot-inner')
        .contains(popover)
    ).toBe(false)
    expect(screen.getByRole('dialog', { name: 'NOFXi' })).toBeInTheDocument()

    const prefInput = popover.querySelector<HTMLInputElement>(
      '[data-agent-preferences-input="true"]'
    )!
    expect(prefInput).not.toBeNull()
    fireEvent.change(prefInput, { target: { value: '默认用中文回答' } })

    fireEvent.compositionStart(prefInput)
    fireEvent.keyDown(prefInput, { key: 'Enter' })
    fireEvent.compositionEnd(prefInput)
    fireEvent.keyDown(prefInput, { key: 'Enter', isComposing: true })
    fireEvent.keyDown(prefInput, { key: 'Enter', keyCode: 229 })
    expect(postSpy).not.toHaveBeenCalled()

    fireEvent.keyDown(prefInput, { key: 'Enter' })
    await waitFor(() => expect(postSpy).toHaveBeenCalledTimes(1))
    expect(postSpy).toHaveBeenCalledWith('/api/agent/preferences', {
      text: '默认用中文回答',
    })

    const buttons = Array.from(popover.querySelectorAll('button'))
    expect(buttons.length).toBeGreaterThan(0)
    for (const btn of buttons) {
      expect(btn.getAttribute('type')).toBe('button')
    }

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(
        screen.queryByTestId('copilot-preferences-popover')
      ).toBeNull()
    )
    expect(screen.getByRole('dialog', { name: 'NOFXi' })).toBeInTheDocument()
    expect(sheetOpenChange).not.toHaveBeenCalledWith(false)
    await waitFor(() => expect(prefTrigger).toHaveFocus())
  })

  it('does not force-scroll message list to bottom when user scrolls up, and scrolls again once back near bottom', async () => {
    let streamController: ReadableStreamDefaultController<Uint8Array> | null =
      null
    const encoder = new TextEncoder()
    const sseDelta = (taskId: string, seq: number, text: string) => {
      const raw = JSON.stringify({ text })
      return `id: ${seq}\nevent: delta\ndata: ${JSON.stringify({
        task_id: taskId,
        session_version: 0,
        seq,
        attempt: 1,
        source_seq: seq,
        type: 'delta',
        payload: raw,
        size_bytes: raw.length,
        created_at: '2026-12-28T10:00:00Z',
      })}\n\n`
    }
    const sseTerminal = (taskId: string, seq: number) =>
      `id: ${seq}\nevent: terminal\ndata: ${JSON.stringify({
        task_id: taskId,
        session_version: 0,
        seq,
        state: 'completed',
        terminal_committed_at: '2026-12-28T10:00:05Z',
      })}\n\n`

    installTaskFetchMock([
      () =>
        new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              streamController = controller
            },
          }),
          {
            status: 200,
            headers: { 'Content-Type': 'text/event-stream' },
          }
        ),
    ])

    renderPanel()
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'stream please' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(streamController).not.toBeNull())

    const scrollBox = screen.getByTestId('copilot-messages-scroll')
    Object.defineProperty(scrollBox, 'scrollHeight', {
      value: 1000,
      configurable: true,
    })
    Object.defineProperty(scrollBox, 'clientHeight', {
      value: 300,
      configurable: true,
    })
    const scrollIntoViewSpy = vi.mocked(
      window.HTMLElement.prototype.scrollIntoView
    )
    scrollIntoViewSpy.mockClear()

    scrollBox.scrollTop = 100
    fireEvent.scroll(scrollBox)

    act(() => {
      streamController!.enqueue(
        encoder.encode(sseDelta('task-1', 1, 'First chunk'))
      )
    })
    await waitFor(() =>
      expect(screen.getByText('First chunk')).toBeInTheDocument()
    )
    expect(scrollBox.scrollTop).toBe(100)
    expect(scrollIntoViewSpy).not.toHaveBeenCalled()

    scrollBox.scrollTop = 700
    fireEvent.scroll(scrollBox)

    act(() => {
      streamController!.enqueue(
        encoder.encode(sseDelta('task-1', 2, 'Second chunk'))
      )
    })
    await waitFor(() =>
      expect(screen.getByText(/First chunk\s*Second chunk/)).toBeInTheDocument()
    )
    await waitFor(() => expect(scrollBox.scrollTop).toBe(1000))

    act(() => {
      streamController!.enqueue(encoder.encode(sseTerminal('task-1', 3)))
      streamController!.close()
    })
    await waitFor(() =>
      expect(useAgentChatStore.getState().loading).toBe(false)
    )
  })
})

describe('T09 single SSE owner across shell switches (AC-02 / N3 / N4 / N5)', () => {
  const openaiModel: AIModel = {
    id: 'openai',
    name: 'OpenAI',
    provider: 'openai',
    enabled: true,
    usable: true,
  }
  const deepseekModel: AIModel = {
    id: 'deepseek',
    name: 'DeepSeek',
    provider: 'deepseek',
    enabled: true,
    usable: true,
  }

  afterEach(() => {
    Object.defineProperty(window, 'innerWidth', {
      writable: true,
      configurable: true,
      value: 1440,
    })
  })

  function setInnerWidth(width: number) {
    Object.defineProperty(window, 'innerWidth', {
      writable: true,
      configurable: true,
      value: width,
    })
  }

  function sseFrame(
    taskId: string,
    seq: number,
    type: string,
    payload?: unknown
  ): string {
    if (type === 'terminal') {
      const body = JSON.stringify({
        task_id: taskId,
        session_version: 0,
        seq,
        state: payload,
        terminal_committed_at: '2026-12-28T10:00:05Z',
      })
      return `id: ${seq}\nevent: terminal\ndata: ${body}\n\n`
    }
    const raw = JSON.stringify(payload)
    return `id: ${seq}\nevent: ${type}\ndata: ${JSON.stringify({
      task_id: taskId,
      session_version: 0,
      seq,
      attempt: 1,
      source_seq: seq,
      type,
      payload: raw,
      size_bytes: raw.length,
      created_at: '2026-12-28T10:00:00Z',
    })}\n\n`
  }

  function setupRealWorkspaceNetwork(taskId: string) {
    vi.mocked(httpClient.get).mockImplementation((url: string) =>
      Promise.resolve({
        success: true,
        data: String(url).includes('/api/models')
          ? [deepseekModel, openaiModel]
          : [],
      })
    )
    vi.mocked(httpClient.request).mockImplementation((url: string) =>
      Promise.resolve({
        success: true,
        data: String(url).includes('/workspace/summary')
          ? { traders: [], running_count: 0, total_equity: 0 }
          : [],
      })
    )

    const taskPosts: Array<Record<string, unknown>> = []
    const cancelPosts: string[] = []
    const stopOrCloseRequests: string[] = []
    const sseSignals: AbortSignal[] = []
    let sseFetchCount = 0
    let streamController: ReadableStreamDefaultController<Uint8Array> | null =
      null

    const mock = vi.fn().mockImplementation(
      (url: string, init?: RequestInit): Promise<Response> => {
        if (String(url).includes('/traders/') || String(url).includes('close-position')) {
          stopOrCloseRequests.push(`${init?.method || 'GET'} ${url}`)
        }
        if (url === '/api/agent/session' && (!init?.method || init.method === 'GET')) {
          return Promise.resolve(
            new Response(
              JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
              { status: 200 }
            )
          )
        }
        if (url === '/api/agent/tasks' && init?.method === 'POST') {
          taskPosts.push(JSON.parse(String(init.body || '{}')))
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: taskId,
                state: 'running',
                session_version: 0,
              }),
              { status: 202 }
            )
          )
        }
        if (url === `/api/agent/tasks/${taskId}/cancel` && init?.method === 'POST') {
          cancelPosts.push(url)
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: taskId,
                state: 'running',
                cancel_requested: true,
                pending: true,
                already_terminal: false,
              }),
              { status: 200 }
            )
          )
        }
        if (url === `/api/agent/tasks/${taskId}/events`) {
          sseFetchCount += 1
          if (init?.signal) sseSignals.push(init.signal)
          return Promise.resolve(
            new Response(
              new ReadableStream<Uint8Array>({
                start(controller) {
                  streamController = controller
                },
              }),
              {
                status: 200,
                headers: { 'Content-Type': 'text/event-stream' },
              }
            )
          )
        }
        if (url.includes(`/api/agent/tasks/${taskId}/events`)) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: taskId,
                session_version: 0,
                state: 'running',
                cancel_requested: false,
                last_seq: 0,
                snapshot_seq: 0,
                resume_from: 0,
                events: [],
              }),
              { status: 200 }
            )
          )
        }
        return Promise.resolve(
          new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
        )
      }
    )
    vi.stubGlobal('fetch', mock)

    const encoder = new TextEncoder()
    return {
      taskPosts,
      cancelPosts,
      stopOrCloseRequests,
      sseSignals,
      getSseFetchCount: () => sseFetchCount,
      push: (chunk: string) => {
        if (!streamController) throw new Error('SSE stream not started')
        streamController.enqueue(encoder.encode(chunk))
      },
      close: () => {
        streamController?.close()
      },
    }
  }

  function renderRealWorkspace() {
    return render(
      <LanguageProvider>
        <SWRConfig value={{ provider: () => new Map(), dedupingInterval: 0 }}>
          <MemoryRouter initialEntries={['/workspace?view=overview']}>
            <ConfirmDialogProvider>
              <WorkspacePage />
            </ConfirmDialogProvider>
          </MemoryRouter>
        </SWRConfig>
      </LanguageProvider>
    )
  }

  it('keeps one live ReadableStream task, draft, focus detach, selected model and proposal card across 1024->1023->1024 and drawer close/reopen without extra POST', async () => {
    setInnerWidth(1024)
    const net = setupRealWorkspaceNetwork('task-live-1')

    renderRealWorkspace()
    await screen.findByTestId('workspace-copilot-panel')
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))

    const modelTrigger = await screen.findByRole('button', { name: 'DeepSeek' })
    fireEvent.click(modelTrigger)
    const listbox = await screen.findByRole('listbox')
    fireEvent.click(
      within(listbox).getByRole('option', { name: /OpenAI/ })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'OpenAI' })).toBeInTheDocument()
    )

    const input = screen.getByRole('textbox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: 'first question' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() => expect(net.taskPosts).toHaveLength(1))
    await waitFor(() => expect(net.getSseFetchCount()).toBe(1))
    expect(net.taskPosts[0].model_id).toBe('openai')
    const signal = net.sseSignals[0]
    expect(signal?.aborted).toBe(false)

    act(() => {
      net.push(
        sseFrame('task-live-1', 1, 'action_proposal', {
          proposal_id: 'prop-live-1',
          action_kind: 'strategy.update',
          target_name: 'Momentum',
          status: 'pending',
          session_generation: 0,
          expires_at: '2099-01-01T12:05:00Z',
          diff: [],
          warnings: [],
          affected_traders: [],
          options: [
            { key: 'confirm', style: 'primary' },
            { key: 'cancel', style: 'secondary' },
          ],
        })
      )
      net.push(sseFrame('task-live-1', 2, 'delta', { text: 'Partial ' }))
    })
    await screen.findByTestId('action-proposal-card-prop-live-1')
    await screen.findByText(/Partial/)

    fireEvent.change(input, { target: { value: 'unsent next draft' } })
    fireEvent.click(
      within(screen.getByTestId('copilot-focus-bar')).getByRole('button', {
        name: /Detach focus/i,
      })
    )
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent(
      /Global scope/i
    )

    setInnerWidth(1023)
    fireEvent(window, new Event('resize'))

    const sheetDialog = await screen.findByRole('dialog', { name: 'NOFXi' })
    expect(sheetDialog).toBeInTheDocument()
    expect((within(sheetDialog).getByRole('textbox') as HTMLTextAreaElement).value).toBe(
      'unsent next draft'
    )
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent(
      /Global scope/i
    )
    expect(screen.getByRole('button', { name: 'OpenAI' })).toBeInTheDocument()
    expect(screen.getAllByTestId('action-proposal-card-prop-live-1')).toHaveLength(1)

    fireEvent.click(
      within(sheetDialog).getByRole('button', { name: 'Close NOFXi' })
    )
    await waitFor(() =>
      expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
    )
    expect(signal.aborted).toBe(false)
    expect(net.getSseFetchCount()).toBe(1)

    act(() => {
      net.push(sseFrame('task-live-1', 3, 'delta', { text: 'in background ' }))
    })
    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.some((m) => m.text.includes('in background'))).toBe(true)
    )

    const strip = screen.getByTestId('workspace-overview-strip')
    fireEvent.click(within(strip).getByRole('button', { name: 'Open NOFXi' }))
    await screen.findByRole('dialog', { name: 'NOFXi' })

    const reopenedInput = screen.getByRole('textbox') as HTMLTextAreaElement
    expect(reopenedInput.value).toBe('unsent next draft')
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent(
      /Global scope/i
    )
    expect(screen.getByRole('button', { name: 'OpenAI' })).toBeInTheDocument()
    expect(screen.getAllByTestId('action-proposal-card-prop-live-1')).toHaveLength(1)
    expect(useAgentChatStore.getState().messages.filter((m) => m.role === 'bot')).toHaveLength(1)

    setInnerWidth(1024)
    fireEvent(window, new Event('resize'))
    const backAside = await screen.findByTestId('workspace-copilot-panel')
    await waitFor(() => expect(backAside.tagName).toBe('ASIDE'))
    expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe(
      'unsent next draft'
    )
    expect(signal.aborted).toBe(false)
    expect(net.sseSignals).toHaveLength(1)
    expect(net.getSseFetchCount()).toBe(1)
    expect(net.taskPosts).toHaveLength(1)

    act(() => {
      net.push(sseFrame('task-live-1', 4, 'delta', { text: 'and more' }))
      net.push(sseFrame('task-live-1', 5, 'terminal', 'completed'))
      net.close()
    })
    await waitFor(() =>
      expect(useAgentChatStore.getState().loading).toBe(false)
    )
    await waitFor(() =>
      expect(screen.getByText(/Partial\s*in background\s*and more/)).toBeInTheDocument()
    )
    expect(useAgentChatStore.getState().messages.filter((m) => m.role === 'bot')).toHaveLength(1)
    expect(net.taskPosts).toHaveLength(1)
    expect(net.getSseFetchCount()).toBe(1)
  })

  it('Stop after 1024->1023->1024 and drawer close/reopen cancels the original task once and never stops traders or closes positions', async () => {
    setInnerWidth(1024)
    const net = setupRealWorkspaceNetwork('task-stop-1')

    renderRealWorkspace()
    await screen.findByTestId('workspace-copilot-panel')
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))

    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'start long task' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(net.getSseFetchCount()).toBe(1))

    setInnerWidth(1023)
    fireEvent(window, new Event('resize'))
    const sheetDialog = await screen.findByRole('dialog', { name: 'NOFXi' })
    fireEvent.click(
      within(sheetDialog).getByRole('button', { name: 'Close NOFXi' })
    )
    await waitFor(() =>
      expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
    )

    const strip = screen.getByTestId('workspace-overview-strip')
    fireEvent.click(within(strip).getByRole('button', { name: 'Open NOFXi' }))
    await screen.findByRole('dialog', { name: 'NOFXi' })

    setInnerWidth(1024)
    fireEvent(window, new Event('resize'))
    await screen.findByTestId('workspace-copilot-panel')

    fireEvent.click(
      screen.getByRole('button', { name: 'Stop current response' })
    )
    const httpPostSpy = vi.spyOn(httpClient, 'post')
    await waitFor(() => expect(net.cancelPosts).toHaveLength(1))
    expect(net.cancelPosts[0]).toBe('/api/agent/tasks/task-stop-1/cancel')
    expect(net.stopOrCloseRequests).toHaveLength(0)
    expect(
      httpPostSpy.mock.calls.filter(
        ([url]) =>
          String(url).includes('/stop') ||
          String(url).includes('close-position')
      )
    ).toHaveLength(0)
    expect(screen.getByTestId('copilot-cancel-pending')).toBeInTheDocument()

    act(() => {
      net.push(sseFrame('task-stop-1', 1, 'terminal', 'cancelled'))
    })
    await waitFor(() =>
      expect(screen.getByTestId('copilot-task-cancelled')).toBeInTheDocument()
    )
    expect(net.cancelPosts).toHaveLength(1)
    expect(net.stopOrCloseRequests).toHaveLength(0)
  })

  it('inside narrow Sheet, model Popover Escape closes only the listbox and returns focus to model trigger while Sheet stays open', async () => {
    setInnerWidth(390)
    setupRealWorkspaceNetwork('task-unused')
    renderRealWorkspace()

    const strip = screen.getByTestId('workspace-overview-strip')
    fireEvent.click(within(strip).getByRole('button', { name: 'Open NOFXi' }))
    const sheetDialog = await screen.findByRole('dialog', { name: 'NOFXi' })

    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'DeepSeek' })).toBeEnabled()
    )
    const modelTrigger = screen.getByRole('button', { name: 'DeepSeek' })
    fireEvent.click(modelTrigger)
    const listbox = await screen.findByRole('listbox')
    expect(sheetDialog.contains(listbox)).toBe(false)

    fireEvent.keyDown(listbox, { key: 'Escape', code: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(screen.getByRole('dialog', { name: 'NOFXi' })).toBeInTheDocument()
    await waitFor(() => expect(modelTrigger).toHaveFocus())
  })
})

describe('T09 end-to-end Ask NOFXi, empty-state conflict and standalone fallback', () => {
  it('standalone fallback without Provider preserves draft, detached focus and active stream across open prop toggle and still stops original task', async () => {
    let resolveStream: ((res: Response) => void) | undefined
    const cancelUrls: string[] = []
    const createBodies: Array<Record<string, unknown>> = []
    const mock = vi.fn().mockImplementation(
      (url: string, init?: RequestInit): Promise<Response> => {
        if (url === '/api/agent/tasks' && init?.method === 'POST') {
          createBodies.push(JSON.parse(String(init.body || '{}')))
          return Promise.resolve(
            new Response(
              JSON.stringify({ task_id: 'task-standalone-1', state: 'queued', session_version: 0 }),
              { status: 202 }
            )
          )
        }
        if (url === '/api/agent/tasks/task-standalone-1/cancel') {
          cancelUrls.push(url)
          return Promise.resolve(
            new Response(
              JSON.stringify({
                task_id: 'task-standalone-1',
                state: 'running',
                cancel_requested: true,
                pending: true,
                already_terminal: false,
              }),
              { status: 200 }
            )
          )
        }
        if (url.includes('/api/agent/tasks/task-standalone-1/events')) {
          return new Promise<Response>((resolve) => {
            resolveStream = resolve
          })
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }),
            { status: 200 }
          )
        )
      }
    )
    vi.stubGlobal('fetch', mock)

    const { rerender } = renderPanel({ open: true })
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'run stream' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(resolveStream).toBeDefined())

    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'fallback draft preserved' },
    })
    fireEvent.click(
      within(screen.getByTestId('copilot-focus-bar')).getByRole('button', {
        name: /Detach focus/i,
      })
    )

    rerender(panelElement({ open: false }))
    rerender(panelElement({ open: true }))

    const input = screen.getByRole('textbox') as HTMLTextAreaElement
    expect(input.value).toBe('fallback draft preserved')
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent(
      /Global scope/i
    )
    expect(createBodies).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: 'Stop current response' }))
    await waitFor(() => expect(cancelUrls).toEqual(['/api/agent/tasks/task-standalone-1/cancel']))
  })

  function makeSummaryTrader(
    traderId: string,
    traderName: string,
    exchangeName: string
  ) {
    return {
      trader_id: traderId,
      trader_name: traderName,
      is_running: true,
      ai_model: 'deepseek',
      exchange_id: `ex-${traderId}`,
      exchange_name: exchangeName,
      shared_account: false,
      strategy_id: `strat-${traderId}`,
      strategy_name: 'Momentum',
      present: true,
      amount_known: true,
      state: 'known',
      net: '10',
      known_subtotal: '10',
      complete: true,
      pending_review: false,
      gaps: [],
      position_count: 1,
      safe_mode: false,
    }
  }

  it('position Ask NOFXi on account A ETH short -> switch to same-symbol B via strip capsule -> keeps A target and ref -> 409 -> clear target -> sends with B normal focus and no position_ref', async () => {
    const traderA = makeSummaryTrader('tr-A-1111', 'Account A Alpha', 'Gate-A')
    const traderB = makeSummaryTrader('tr-B-2222', 'Account B Beta', 'Gate-B')
    const summary = { traders: [traderA, traderB], running_count: 2 }

    const posRow = {
      symbol: 'ETHUSDT',
      side: 'short',
      entry_price: 3200,
      mark_price: 3180,
      quantity: 1.285,
      leverage: 5,
      unrealized_pnl: 25.7,
      unrealized_pnl_pct: 0.8,
      liquidation_price: 3600,
      margin_used: 640,
      protection_status: 'both_active',
      protection_coverage_valid: true,
    }
    const startPos = {
      lifecycle_id: 'lc-A-eth-short-9',
      revision: 3,
      symbol: 'ETHUSDT',
      contract: 'ETHUSDT',
      side: 'short',
      quantity: 1.285,
      entry_price: 3200,
      mark_price: 3180,
      mark_time: Date.now(),
      origin: 'external',
      protection: {
        status: 'both_active',
        stop_loss: 3350,
        take_profit: 2950,
        coverage_valid: true,
        readable: true,
      },
      pending_orders: [],
      permissions: { visible: true, manage: true, add_risk: false },
      restriction: { type: '', until: 0, active: false },
      handover: { candidate: false, default: '', choices: [] },
      exposure_known: true,
      conflict_pending: false,
      worst_case_exposure: 3180,
    }

    vi.mocked(httpClient.get).mockImplementation((url: string) =>
      Promise.resolve({
        success: true,
        data: String(url).includes('/api/models') ? [usableModel] : [],
      })
    )
    vi.mocked(httpClient.request).mockImplementation((url: string) => {
      const u = String(url)
      if (u.includes('/workspace/summary')) return Promise.resolve({ success: true, data: summary })
      if (u.includes('/positions')) return Promise.resolve({ success: true, data: [posRow] })
      if (u.includes('/status')) return Promise.resolve({ success: true, data: { is_running: true, trader_id: u.split('trader_id=')[1] } })
      if (u.includes('/account')) return Promise.resolve({ success: true, data: { total_equity: 1000, balance: 1000, available_balance: 500, unrealized_pnl: 10 } })
      if (u.includes('/decisions/latest')) return Promise.resolve({ success: true, data: [] })
      return Promise.resolve({ success: true, data: [] })
    })
    const getStartContextSpy = vi
      .spyOn(api, 'getStartContext')
      .mockImplementation((traderId: string) =>
        Promise.resolve({
          trader_id: traderId,
          positions: traderId === 'tr-A-1111' ? [startPos] : [{ ...startPos, lifecycle_id: 'lc-B-eth-short-1', revision: 8 }],
        } as unknown as StartContextResponse)
      )

    const taskPosts: Array<Record<string, unknown>> = []
    let rejectWith409 = true
    const mock = vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      if (url === '/api/agent/session') {
        return Promise.resolve(new Response(JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }), { status: 200 }))
      }
      if (url === '/api/agent/tasks' && init?.method === 'POST') {
        taskPosts.push(JSON.parse(String(init.body || '{}')))
        if (rejectWith409) {
          rejectWith409 = false
          return Promise.resolve(
            new Response(
              JSON.stringify({ code: 'POSITION_REF_STALE', params: { revision: 3, current_revision: 4 } }),
              { status: 409, headers: { 'Content-Type': 'application/json' } }
            )
          )
        }
        return Promise.resolve(
          new Response(JSON.stringify({ task_id: 'task-plain-b', state: 'queued', session_version: 0 }), { status: 202 })
        )
      }
      if (url.includes('/events')) {
        return Promise.resolve(
          taskSSEResponse('task-plain-b', [{ type: 'delta', payload: { text: 'Plain answer.' } }])
        )
      }
      return Promise.resolve(new Response('{}', { status: 200 }))
    })
    vi.stubGlobal('fetch', mock)

    const initialPath = buildWorkspacePath({
      traderSlug: getTraderSlug(traderA as never),
    })
    render(
      <LanguageProvider>
        <SWRConfig value={{ provider: () => new Map(), dedupingInterval: 0 }}>
          <MemoryRouter initialEntries={[initialPath]}>
            <ConfirmDialogProvider>
              <WorkspacePage />
            </ConfirmDialogProvider>
          </MemoryRouter>
        </SWRConfig>
      </LanguageProvider>
    )

    let positionRow: HTMLElement | undefined
    await waitFor(() => {
      positionRow = screen
        .getAllByRole('row')
        .find(
          (r) =>
            r.textContent?.includes('ETHUSDT') &&
            within(r).queryByRole('button', { name: 'More actions' })
        )
      expect(positionRow).toBeTruthy()
    })
    const rowMenuTrigger = within(positionRow as HTMLElement).getByRole(
      'button',
      { name: 'More actions' }
    )
    fireEvent(
      rowMenuTrigger,
      new MouseEvent('pointerdown', {
        bubbles: true,
        cancelable: true,
        button: 0,
        ctrlKey: false,
      })
    )
    fireEvent.click(rowMenuTrigger)
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Ask NOFXi' }))

    const targetBar = await screen.findByTestId('copilot-draft-target')
    expect(targetBar).toHaveTextContent('Account A Alpha')
    expect(targetBar).toHaveTextContent('ETHUSDT')
    expect(targetBar).not.toHaveTextContent('tr-A-1111')
    expect(taskPosts).toHaveLength(0)

    const input = screen.getByRole('textbox') as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toContain('ETHUSDT'))
    const originalDraft = input.value

    // Switch focus to account B (same ETHUSDT symbol) via second-layer strip capsule.
    const capsules = screen.getAllByTestId('workspace-trader-capsule')
    const capsuleB = capsules.find((el) => el.textContent?.includes('Account B Beta'))!
    expect(capsuleB).toBeTruthy()
    fireEvent.click(capsuleB)
    await waitFor(() =>
      expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent('Account B Beta')
    )
    expect(screen.getByTestId('copilot-draft-target')).toHaveTextContent('Account A Alpha')
    expect(input.value).toBe(originalDraft)

    // First send gets 409 from server -> draft and original target preserved.
    getStartContextSpy.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    const banner = await screen.findByTestId('position-ref-issue-banner')
    expect(banner).toHaveTextContent('The position changed. Your draft is kept.')
    await waitFor(() => expect(input.value).toBe(originalDraft))
    expect(taskPosts).toHaveLength(1)
    expect(
      getStartContextSpy.mock.calls.filter(
        ([traderIdArg]) => traderIdArg === 'tr-A-1111'
      )
    ).toHaveLength(0)
    const firstWc = taskPosts[0].workspace_context as Record<string, unknown>
    expect(firstWc.trader_id).toBe('tr-A-1111')
    expect(firstWc.position_ref).toEqual({
      position_side: 'short',
      lifecycle_id: 'lc-A-eth-short-9',
      revision: 3,
    })
    expect(Object.keys(firstWc.position_ref as object).sort()).toEqual([
      'lifecycle_id',
      'position_side',
      'revision',
    ])

    // Explicitly clear target -> second send omits position_ref and uses normal focus B.
    fireEvent.click(
      within(banner).getByRole('button', { name: 'Clear target' })
    )
    await waitFor(() => expect(screen.queryByTestId('position-ref-issue-banner')).toBeNull())
    expect(input.value).toBe(originalDraft)
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(taskPosts).toHaveLength(2))
    const secondWc = taskPosts[1].workspace_context as Record<string, unknown>
    expect('position_ref' in secondWc).toBe(false)
    expect(secondWc.trader_id).toBe('tr-B-2222')
    expect(taskPosts[1].message).toBe(originalDraft)
    await waitFor(() => expect(screen.getByText('Plain answer.')).toBeInTheDocument())
  })

  it('empty-state Ask NOFXi button triggers draft-conflict dialog over existing text with zero task POST until choice and after choice', async () => {
    const netPosts: Array<Record<string, unknown>> = []
    vi.mocked(httpClient.get).mockImplementation((url: string) =>
      Promise.resolve({
        success: true,
        data: String(url).includes('/api/models') ? [usableModel] : [],
      })
    )
    vi.mocked(httpClient.request).mockImplementation((url: string) =>
      Promise.resolve({
        success: true,
        data: String(url).includes('/workspace/summary')
          ? { traders: [], running_count: 0 }
          : [],
      })
    )
    const mock = vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      if (url === '/api/agent/tasks' && init?.method === 'POST') {
        netPosts.push(JSON.parse(String(init.body || '{}')))
      }
      return Promise.resolve(
        new Response(JSON.stringify({ session_version: 0, channel: 'web', tasks: [] }), { status: 200 })
      )
    })
    vi.stubGlobal('fetch', mock)

    render(
      <LanguageProvider>
        <SWRConfig value={{ provider: () => new Map(), dedupingInterval: 0 }}>
          <MemoryRouter initialEntries={['/workspace?view=overview']}>
            <ConfirmDialogProvider>
              <WorkspacePage />
            </ConfirmDialogProvider>
          </MemoryRouter>
        </SWRConfig>
      </LanguageProvider>
    )

    const input = (await screen.findByRole('textbox')) as HTMLTextAreaElement
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))
    fireEvent.change(input, { target: { value: '已有未发送草稿' } })

    const emptyStateAsk = screen.getByRole('button', { name: /Ask NOFXi/i })
    fireEvent.click(emptyStateAsk)

    const dialog = await screen.findByRole('alertdialog', {
      name: 'Composer already has a draft',
    })
    expect(input.value).toBe('已有未发送草稿')
    expect(netPosts).toHaveLength(0)

    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Keep current draft' })
    )
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(input.value).toBe('已有未发送草稿')

    fireEvent.click(screen.getByRole('button', { name: /Ask NOFXi/i }))
    const dialog2 = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(dialog2).getByRole('button', { name: 'Replace with new prompt' })
    )
    await waitFor(() =>
      expect(input.value).toContain('Help me set up my first trader')
    )
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
    expect(netPosts).toHaveLength(0)
  })
})

describe('T10 AC-04 copilot panel language fidelity and wiring', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  const jointExpiresAt = '2026-12-30T12:05:00Z'

  function seedJointMessages() {
    const freeMarkdown =
      '自由回答：先核对 0.64 / 1.285，**结果待核实**。\nSecond line stays English verbatim.'
    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      loading: false,
      messages: [
        {
          id: 'm-joint',
          role: 'bot',
          text: freeMarkdown,
          time: '12:00',
          taskState: 'completed',
          toolCalls: [
            { call_id: 'joint-t1', kind: 'positions', state: 'completed' },
            { call_id: 'joint-t2', kind: 'positions', state: 'failed' },
            { call_id: 'joint-t3', kind: 'positions', state: 'unknown' },
          ],
          proposals: [
            {
              proposal_id: 'prop-joint-fork',
              action_kind: 'strategy.update',
              target_name: 'SharedStrategyMomentum',
              diff: [
                {
                  field: 'risk_control.max_positions',
                  before: '2',
                  after: '3',
                },
              ],
              affected_traders: [
                { trader_id: 'tr-beta', trader_name: 'Beta', is_running: false },
                { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
              ],
              warnings: [
                { code: 'strategy_shared_scope', params: { count: 2 } },
              ],
              options: [
                { key: 'apply_shared', style: 'secondary' },
                { key: 'fork_for_trader', style: 'primary' },
                { key: 'cancel', style: 'secondary' },
              ],
              expires_at: jointExpiresAt,
              status: 'pending',
              session_generation: 0,
              params: {},
            },
            {
              proposal_id: 'prop-joint-failed',
              action_kind: 'trader.start',
              target_name: '短线',
              diff: [],
              affected_traders: [],
              warnings: [],
              options: [
                { key: 'confirm', style: 'primary' },
                { key: 'cancel', style: 'secondary' },
              ],
              expires_at: jointExpiresAt,
              status: 'failed',
              errorCode: 'ACCOUNT_BUSY',
              reasonParams: { occupant_name: '长线' },
              operationId: 'op-joint-err',
              session_generation: 0,
              params: {},
            },
          ],
        },
      ],
    })
    return freeMarkdown
  }

  it('joint language switch re-renders all system UI with zero fetch/API calls, keeps expansions, countdown, fork choice and free text', async () => {
    const fixedNow = new Date('2026-12-30T12:00:00Z').getTime()
    vi.spyOn(Date, 'now').mockReturnValue(fixedNow)
    const freeMarkdown = seedJointMessages()
    const getSessionSpy = vi
      .spyOn(api, 'getAgentSession')
      .mockResolvedValue({
        session_version: 0,
        channel: 'web',
        tasks: [],
      })
    const createTaskSpy = vi.spyOn(api, 'createAgentTask')
    const confirmSpy = vi.spyOn(api, 'confirmAgentProposal')
    const cancelSpy = vi.spyOn(api, 'cancelAgentProposal')
    const getStopSpy = vi
      .spyOn(api, 'getStopContext')
      .mockRejectedValue(new Error('no stop context'))

    const { rerender } = renderPanel({ language: 'en' })
    await act(async () => {
      await Promise.resolve()
    })
    const fetchMock = vi.mocked(fetch)

    const trace = screen.getByTestId('copilot-tool-trace')
    const traceTrigger = within(trace).getByRole('button')
    expect(traceTrigger.textContent).toContain('failed: 1')
    fireEvent.click(traceTrigger)
    expect(traceTrigger).toHaveAttribute('aria-expanded', 'true')

    const failedCard = screen.getByTestId('action-proposal-card-prop-joint-failed')
    fireEvent.click(within(failedCard).getByRole('button', { name: 'Details' }))
    expect(
      within(failedCard).getByRole('button', { name: 'Details' })
    ).toHaveAttribute('aria-expanded', 'true')

    const forkCard = screen.getByTestId('action-proposal-card-prop-joint-fork')
    const forkTrigger = within(forkCard).getByTestId(
      'proposal-fork-target-prop-joint-fork'
    )
    fireEvent.click(forkTrigger)
    fireEvent.click(await screen.findByRole('option', { name: /Beta/ }))
    expect(forkTrigger).toHaveTextContent('Beta')
    expect(forkCard).toHaveTextContent('Expires in 5 min 0 s')

    const freeLineExpected = '自由回答：先核对 0.64 / 1.285，结果待核实。'
    const findFreeLine = () =>
      screen.getByText(
        (_, el) => el?.tagName === 'DIV' && el.textContent === freeLineExpected
      )
    const freeLineBefore = findFreeLine().textContent

    const countsBefore = {
      fetch: fetchMock.mock.calls.length,
      getSession: getSessionSpy.mock.calls.length,
      createTask: createTaskSpy.mock.calls.length,
      confirm: confirmSpy.mock.calls.length,
      cancel: cancelSpy.mock.calls.length,
      getStop: getStopSpy.mock.calls.length,
    }

    rerender(panelElement({ language: 'zh' }))
    await act(async () => {
      await Promise.resolve()
    })

    expect(fetchMock.mock.calls.length).toBe(countsBefore.fetch)
    expect(getSessionSpy.mock.calls.length).toBe(countsBefore.getSession)
    expect(createTaskSpy.mock.calls.length).toBe(countsBefore.createTask)
    expect(confirmSpy.mock.calls.length).toBe(countsBefore.confirm)
    expect(cancelSpy.mock.calls.length).toBe(countsBefore.cancel)
    expect(getStopSpy.mock.calls.length).toBe(countsBefore.getStop)

    expect(forkCard.textContent).toContain('确认修改策略')
    expect(forkCard.textContent).toContain('全部修改')
    expect(forkCard.textContent).toContain('共用')
    expect(forkCard.textContent).not.toContain('Apply to all')
    expect(forkCard.textContent).toContain('确认有效期剩余 5 分 0 秒')
    expect(forkTrigger).toHaveTextContent('Beta')

    const zhDetailsBtn = within(failedCard).getByRole('button', { name: '详情' })
    expect(zhDetailsBtn).toHaveAttribute('aria-expanded', 'true')
    expect(failedCard.textContent).toContain('错误码')
    expect(failedCard.textContent).toContain('ACCOUNT_BUSY')
    expect(failedCard.textContent).toContain('长线')
    expect(failedCard.textContent).not.toContain('Error code')

    expect(traceTrigger).toHaveAttribute('aria-expanded', 'true')
    expect(traceTrigger.textContent).toContain('失败 1')
    const rows = screen.getAllByTestId('copilot-tool-row')
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain('当前持仓')
    expect(rows[0].textContent).toContain('失败 1')
    expect(rows[0].textContent).toContain('未知 1')

    expect(findFreeLine().textContent).toBe(freeLineBefore)
    expect(useAgentChatStore.getState().messages[0].text).toBe(freeMarkdown)
    expect(
      useAgentChatStore
        .getState()
        .messages[0].proposals?.find((p) => p.proposal_id === 'prop-joint-fork')
        ?.expires_at
    ).toBe(jointExpiresAt)

    rerender(panelElement({ language: 'en' }))
    await act(async () => {
      await Promise.resolve()
    })
    expect(forkCard.textContent).toContain('Confirm updating strategy')
    expect(
      within(failedCard).getByRole('button', { name: 'Details' })
    ).toHaveAttribute('aria-expanded', 'true')
    expect(failedCard.textContent).toContain('Error code')
    expect(traceTrigger.textContent).toContain('failed: 1')
    expect(screen.getAllByTestId('copilot-tool-row')[0].textContent).toContain(
      'Positions'
    )
    expect(forkCard.textContent).toContain('Expires in 5 min 0 s')
    expect(findFreeLine().textContent).toBe(freeLineBefore)
    expect(fetchMock.mock.calls.length).toBe(countsBefore.fetch)
    expect(getSessionSpy.mock.calls.length).toBe(countsBefore.getSession)
    expect(createTaskSpy.mock.calls.length).toBe(countsBefore.createTask)
    expect(confirmSpy.mock.calls.length).toBe(countsBefore.confirm)
    expect(cancelSpy.mock.calls.length).toBe(countsBefore.cancel)
  })

  it('passes overview focus without trader_id to cards when focus is detached so single scope list appears', () => {
    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'm-focus-card',
          role: 'bot',
          text: '',
          time: '12:00',
          proposals: [
            {
              proposal_id: 'prop-focus-only',
              action_kind: 'strategy.update',
              target_name: 'FocusTarget',
              diff: [{ field: 'leverage', before: '3', after: '4' }],
              affected_traders: [
                { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
              ],
              warnings: [],
              options: [{ key: 'confirm' }, { key: 'cancel' }],
              expires_at: '2099-01-01T12:05:00Z',
              status: 'pending',
              params: {},
            },
          ],
        },
      ],
    })
    renderPanel({ language: 'en' })
    const card = screen.getByTestId('action-proposal-card-prop-focus-only')
    expect(within(card).queryByTestId('proposal-affected-traders')).toBeNull()

    fireEvent.click(
      within(screen.getByTestId('copilot-focus-bar')).getByRole('button', {
        name: /Detach focus/i,
      })
    )
    expect(
      within(card).getByTestId('proposal-affected-traders')
    ).toHaveTextContent('Alpha')

    fireEvent.click(
      within(screen.getByTestId('copilot-focus-bar')).getByRole('button', {
        name: /Restore focus/i,
      })
    )
    expect(within(card).queryByTestId('proposal-affected-traders')).toBeNull()
  })

  it('S6: confirmed but pending_verification card plus free answer switches language with 0 new requests and identical free text', async () => {
    const freeText = '结果待核实：已确认成交量 0.2，不重复下单。 Pending verification.'
    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'm-s6',
          role: 'bot',
          text: freeText,
          time: '12:00',
          taskState: 'completed',
          toolCalls: [{ call_id: 's6-call', kind: 'positions', state: 'completed' }],
          proposals: [
            {
              proposal_id: 'prop-s6',
              action_kind: 'trade.execute',
              target_name: 'BTCUSDT',
              diff: [{ field: 'quantity', before: '', after: '0.2' }],
              affected_traders: [],
              warnings: [],
              options: [{ key: 'confirm' }, { key: 'cancel' }],
              expires_at: '2099-01-01T12:05:00Z',
              status: 'confirmed',
              stage: 'pending_verification',
              resultPayload: {
                stage: 'pending_verification',
                filled_quantity: 0.2,
              },
              params: {},
            },
          ],
        },
      ],
    })
    const createTaskSpy = vi.spyOn(api, 'createAgentTask')
    const confirmSpy = vi.spyOn(api, 'confirmAgentProposal')
    const { rerender } = renderPanel({ language: 'en' })

    const traceTrigger = within(
      screen.getByTestId('copilot-tool-trace')
    ).getByRole('button')
    fireEvent.click(traceTrigger)
    const banner = screen.getByTestId('proposal-outcome-banner')
    expect(banner.textContent).toContain('Outcome pending verification')
    expect(banner.textContent).toContain('0.2')
    expect(screen.getByText(freeText).textContent).toBe(freeText)

    const fetchMock = vi.mocked(fetch)
    const fetchBefore = fetchMock.mock.calls.length
    rerender(panelElement({ language: 'zh' }))
    await act(async () => {
      await Promise.resolve()
    })

    expect(banner.textContent).toContain('结果待核实')
    expect(banner.textContent).toContain('0.2')
    expect(traceTrigger).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByTestId('copilot-tool-row').textContent).toContain('当前持仓')
    expect(screen.getByText(freeText).textContent).toBe(freeText)
    expect(fetchMock.mock.calls.length).toBe(fetchBefore)
    expect(createTaskSpy).not.toHaveBeenCalled()
    expect(confirmSpy).not.toHaveBeenCalled()
  })

  it('re-entering session from persisted structured cards keeps target, values, expires_at and current language without new POSTs', async () => {
    const fixedNow = new Date('2026-12-30T12:00:00Z').getTime()
    vi.spyOn(Date, 'now').mockReturnValue(fixedNow)
    const expiresAt = '2026-12-30T12:03:00Z'
    const serverCard = {
      proposal_id: 'prop-reentry',
      action_kind: 'strategy.update',
      target_name: 'ReentryTarget',
      diff: [{ field: 'leverage', before: '3', after: '5' }],
      affected_traders: [],
      warnings: [],
      options: [
        { key: 'confirm', style: 'primary' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: expiresAt,
      status: 'pending' as const,
      session_generation: 0,
      object_version: 4,
      params: {},
    } satisfies MessageActionProposal
    persistAgentMessages(
      window.localStorage,
      'u-1',
      [
        {
          id: 'persisted-bot',
          role: 'bot',
          text: '持久化自由正文 Persisted free text',
          time: '12:00',
          taskId: 'task-persisted',
          taskState: 'completed',
          completedAt: '12:01',
          sessionVersion: 0,
          proposals: [serverCard],
        },
      ],
      { clearEpoch: 0 }
    )
    const getSessionSpy = vi
      .spyOn(api, 'getAgentSession')
      .mockResolvedValue({
        session_version: 0,
        channel: 'web',
        tasks: [],
        pending_proposals: [serverCard],
        recent_proposals: [serverCard],
      })
    const createTaskSpy = vi.spyOn(api, 'createAgentTask')
    const confirmSpy = vi.spyOn(api, 'confirmAgentProposal')
    const postSpy = vi.spyOn(httpClient, 'post')

    const first = renderPanel({ language: 'en' })
    const card = await screen.findByTestId('action-proposal-card-prop-reentry')
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))
    expect(card).toHaveTextContent('ReentryTarget')
    expect(card).toHaveTextContent('Expires in 3 min 0 s')
    expect(createTaskSpy).not.toHaveBeenCalled()
    expect(confirmSpy).not.toHaveBeenCalled()
    expect(postSpy).not.toHaveBeenCalled()

    const getCalls = getSessionSpy.mock.calls.length
    first.rerender(panelElement({ language: 'zh' }))
    await act(async () => {
      await Promise.resolve()
    })
    expect(card).toHaveTextContent('ReentryTarget')
    expect(card).toHaveTextContent('确认有效期剩余 3 分 0 秒')
    expect(getSessionSpy.mock.calls.length).toBe(getCalls)
    expect(createTaskSpy).not.toHaveBeenCalled()
    expect(confirmSpy).not.toHaveBeenCalled()

    first.unmount()
    renderPanel({ language: 'zh' })
    const cardAgain = await screen.findByTestId('action-proposal-card-prop-reentry')
    expect(cardAgain).toHaveTextContent('ReentryTarget')
    expect(cardAgain).toHaveTextContent('确认有效期剩余 3 分 0 秒')
    expect(createTaskSpy).not.toHaveBeenCalled()
    expect(confirmSpy).not.toHaveBeenCalled()
    expect(postSpy).not.toHaveBeenCalled()
  })

  it('system task prompts prefer localized terminalReason and never print raw m.errorText while m.text stays verbatim', () => {
    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'sys-1',
          role: 'bot',
          text: '自由正文 M1 keep',
          time: '12:00',
          taskState: 'failed',
          terminalReason: 'MODEL_REQUEST_REJECTED',
          errorText: 'RAW_UPSTREAM_400_SECRET',
        },
        {
          id: 'sys-2',
          role: 'bot',
          text: '自由正文 M2 keep',
          time: '12:00',
          taskState: 'interrupted',
          errorText: 'RAW_STREAM_ERR_OLD_LANG',
        },
        {
          id: 'sys-3',
          role: 'bot',
          text: '自由正文 M3 keep',
          time: '12:00',
          taskState: 'running',
          cancelPending: true,
          errorText: 'OLD_LANG_CANCEL_ERROR',
        },
      ],
    })
    const { rerender } = renderPanel({ language: 'en' })
    expect(screen.getByTestId('copilot-task-failed').textContent).toContain(
      'The model service rejected this request.'
    )
    expect(screen.getByTestId('copilot-task-failed').textContent).not.toContain(
      'RAW_UPSTREAM_400_SECRET'
    )
    expect(screen.getByTestId('copilot-interrupted').textContent).toBe(
      'Response interrupted before completion.'
    )
    expect(screen.getByTestId('copilot-cancel-pending').textContent).toContain(
      'Stop requested; waiting for server confirmation'
    )

    rerender(panelElement({ language: 'zh' }))
    expect(screen.getByTestId('copilot-task-failed').textContent).toContain(
      '模型服务拒绝了本次请求'
    )
    expect(screen.getByTestId('copilot-task-failed').textContent).not.toContain(
      'RAW_UPSTREAM_400_SECRET'
    )
    expect(screen.getByTestId('copilot-interrupted').textContent).toBe(
      '回复在完成前中断。'
    )
    expect(screen.getByTestId('copilot-cancel-pending').textContent).toContain(
      '已请求停止'
    )
    for (const tLine of ['自由正文 M1 keep', '自由正文 M2 keep', '自由正文 M3 keep']) {
      expect(screen.getByText(tLine).textContent).toBe(tLine)
    }
  })
})
