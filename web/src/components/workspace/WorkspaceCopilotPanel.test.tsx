import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { WorkspaceCopilotPanel } from './WorkspaceCopilotPanel'
import { useAgentChatStore } from '../../stores/agentChatStore'
import { httpClient } from '../../lib/httpClient'
import type {
  ActionProposal,
  AskNofxiPayload,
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

beforeAll(() => {
  window.HTMLElement.prototype.scrollIntoView = vi.fn()
})

beforeEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  vi.spyOn(httpClient, 'get').mockResolvedValue({
    success: true,
    data: { preferences: [] },
  })
  useAgentChatStore.setState({
    activeUserId: undefined,
    messages: [],
    draftText: '',
    loading: false,
    hydrated: false,
  })
})

describe('WorkspaceCopilotPanel', () => {
  it('binds focusContext, detaches focus to omit workspace_context, and preserves thread across trader switches', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          createSSEBody([
            'event: delta\ndata: "Alpha looks healthy."\n\n',
            'event: done\ndata: "Alpha looks healthy."\n\n',
          ]),
          { status: 200 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          createSSEBody([
            'event: delta\ndata: "Global overview checked."\n\n',
            'event: done\ndata: "Global overview checked."\n\n',
          ]),
          { status: 200 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          createSSEBody([
            'event: delta\ndata: "Beta checked."\n\n',
            'event: done\ndata: "Beta checked."\n\n',
          ]),
          { status: 200 }
        )
      )
    vi.stubGlobal('fetch', fetchMock)

    const onOpenChange = vi.fn()
    const onConsumePendingAsk = vi.fn()
    const onRefreshScopes = vi.fn()

    const { rerender } = render(
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={onOpenChange}
        focusContext={traderAFocus}
        pendingAsk={null}
        onConsumePendingAsk={onConsumePendingAsk}
        onRefreshScopes={onRefreshScopes}
        language="en"
      />
    )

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

    const firstBody = JSON.parse(fetchMock.mock.calls[0][1].body)
    expect(firstBody).toEqual({
      message: 'Check Alpha status',
      lang: 'en',
      workspace_context: traderAFocus,
    })

    // Detach focus -> next message omits workspace_context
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

    const secondBody = JSON.parse(fetchMock.mock.calls[1][1].body)
    expect(secondBody).toEqual({
      message: 'Compare everything',
      lang: 'en',
    })
    expect('workspace_context' in secondBody).toBe(false)

    // Switch to Trader B -> automatically re-attaches focus AND preserves prior chat history
    rerender(
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={onOpenChange}
        focusContext={traderBFocus}
        pendingAsk={null}
        onConsumePendingAsk={onConsumePendingAsk}
        onRefreshScopes={onRefreshScopes}
        language="en"
      />
    )

    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent('Beta')
    expect(screen.getByTestId('copilot-focus-bar')).toHaveTextContent('MeanRev')
    expect(screen.getByText('Alpha looks healthy.')).toBeInTheDocument()
    expect(screen.getByText('Global overview checked.')).toBeInTheDocument()

    fireEvent.change(input, { target: { value: 'Check Beta' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    await waitFor(() =>
      expect(screen.getByText('Beta checked.')).toBeInTheDocument()
    )
    const thirdBody = JSON.parse(fetchMock.mock.calls[2][1].body)
    expect(thirdBody.workspace_context).toEqual(traderBFocus)
  })

  it('consumes pendingAsk into chat input, adapts quick prompts to focus, opens preferences popover, and clears chat', async () => {
    const fetchMock = vi.fn().mockImplementation((url: string) => {
      if (url === '/api/agent/chat/stream') {
        return Promise.resolve(
          new Response(
            createSSEBody([
              'event: delta\ndata: "Checked setup."\n\n',
              'event: done\ndata: "Checked setup."\n\n',
            ]),
            { status: 200 }
          )
        )
      }
      return Promise.resolve(
        new Response(JSON.stringify({ response: 'cleared' }), { status: 200 })
      )
    })
    vi.stubGlobal('fetch', fetchMock)

    const onConsumePendingAsk = vi.fn()
    const pendingAsk: AskNofxiPayload = {
      prompt: 'Analyze my BTCUSDT long position',
      focus: { active_symbol: 'BTCUSDT' },
    }

    const { rerender } = render(
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={vi.fn()}
        focusContext={traderAFocus}
        pendingAsk={pendingAsk}
        onConsumePendingAsk={onConsumePendingAsk}
        onRefreshScopes={vi.fn()}
        language="en"
      />
    )

    // pendingAsk populates input and calls onConsumePendingAsk immediately
    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() =>
      expect(input.value).toBe('Analyze my BTCUSDT long position')
    )
    expect(onConsumePendingAsk).toHaveBeenCalledTimes(1)

    // Single-trader quick prompts are displayed
    expect(
      screen.getByRole('button', { name: /Why no entries\?/i })
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: /Check protection/i })
    ).toBeInTheDocument()

    // Clicking a quick prompt sends it
    fireEvent.click(screen.getByRole('button', { name: /Analyze setup/i }))
    await waitFor(() =>
      expect(screen.getByText('Checked setup.')).toBeInTheDocument()
    )

    // Overview focus switches quick prompts to portfolio-level ones
    rerender(
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={vi.fn()}
        focusContext={{ view_mode: 'overview' }}
        pendingAsk={null}
        onConsumePendingAsk={onConsumePendingAsk}
        onRefreshScopes={vi.fn()}
        language="en"
      />
    )
    expect(
      screen.getByRole('button', { name: /Compare traders/i })
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: /Check all alerts/i })
    ).toBeInTheDocument()

    // Preferences button opens UserPreferencesPanel popover
    fireEvent.click(screen.getByRole('button', { name: /Preferences/i }))
    expect(
      await screen.findByText(/Persistent Preferences/i)
    ).toBeInTheDocument()

    // Clear chat clears visible thread, localStorage, and calls backend /clear
    fireEvent.click(screen.getByRole('button', { name: /Clear chat/i }))
    await waitFor(() => expect(screen.queryByText('Checked setup.')).toBeNull())
    expect(localStorage.getItem('nofxi-agent-chat:u-1')).toBeNull()
    expect(
      fetchMock.mock.calls.some(
        ([url, init]) =>
          url === '/api/agent/chat' &&
          JSON.parse(String(init?.body ?? '{}')).message === '/clear'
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
    const fetchMock = vi.fn().mockImplementation((url: string) => {
      if (url === '/api/agent/chat/stream') {
        return Promise.resolve(
          new Response(
            createSSEBody([
              'event: tool\ndata: "get_trader_protection_status"\n\n',
              'event: tool\ndata: "get_positions"\n\n',
              `event: action_proposal\ndata: ${JSON.stringify(stopProposal)}\n\n`,
              'event: delta\ndata: "Please confirm stopping Alpha."\n\n',
              'event: done\ndata: "Please confirm stopping Alpha."\n\n',
            ]),
            { status: 200 }
          )
        )
      }
      if (url === '/api/agent/proposals/prop_stop_1/confirm') {
        return new Promise<Response>((resolve) => {
          resolveConfirm = resolve
        })
      }
      return Promise.resolve(new Response('{}', { status: 200 }))
    })
    vi.stubGlobal('fetch', fetchMock)

    const onRefreshScopes = vi.fn()
    render(
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={vi.fn()}
        focusContext={traderAFocus}
        pendingAsk={null}
        onConsumePendingAsk={vi.fn()}
        onRefreshScopes={onRefreshScopes}
        language="en"
      />
    )

    fireEvent.change(screen.getByPlaceholderText(/Ask NOFXi anything/i), {
      target: { value: 'Stop Alpha' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    // ToolTraceBar starts collapsed with summary count, expands on click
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

    // ActionProposalCard displays diff, affected traders, warnings, and buttons
    const card = await screen.findByTestId('action-proposal-card-prop_stop_1')
    expect(card).toHaveTextContent('Confirm stop trader: Alpha')
    expect(card).toHaveTextContent('Run Status')
    expect(card).toHaveTextContent('Running')
    expect(card).toHaveTextContent('Stopped')
    expect(card).toHaveTextContent('Open positions remain on the exchange.')

    // Rapid double-click on Confirm submits only once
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
    render(
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={vi.fn()}
        focusContext={traderAFocus}
        pendingAsk={null}
        onConsumePendingAsk={vi.fn()}
        onRefreshScopes={onRefreshScopes}
        language="en"
      />
    )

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

  it('supports shared-strategy apply_shared and fork_for_trader with NofxSelect target trader picker', async () => {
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
    const { container } = render(
      <WorkspaceCopilotPanel
        open={true}
        onOpenChange={vi.fn()}
        focusContext={traderAFocus}
        pendingAsk={null}
        onConsumePendingAsk={vi.fn()}
        onRefreshScopes={onRefreshScopes}
        language="en"
      />
    )

    expect(container.querySelectorAll('select')).toHaveLength(0)

    const card = screen.getByTestId('action-proposal-card-prop_shared_1')
    expect(
      within(card).getByRole('button', { name: /Apply to all 2 traders/i })
    ).toBeInTheDocument()
    const forkBtn = within(card).getByRole('button', {
      name: /Fork independent strategy for one trader/i,
    })
    expect(forkBtn).toBeInTheDocument()

    // Target selector defaults to focused trader Alpha, and switches to Beta via NofxSelect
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
})
