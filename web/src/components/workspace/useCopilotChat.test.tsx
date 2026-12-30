import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { AgentApiError } from '../../lib/api/agent'
import { useAgentChatStore } from '../../stores/agentChatStore'
import type {
  ActionProposal,
  AIModel,
  AskNofxiPayload,
  MessageActionProposal,
} from '../../types'
import type { AgentTaskStreamFrame } from '../../types/agent'
import { useCopilotChat } from './useCopilotChat'

const h = vi.hoisted(() => ({
  user: { id: 'u-1', email: 'trader@example.com' } as
    | { id: string; email: string }
    | { id: undefined; email: undefined },
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({
    user: h.user,
    token: 'jwt-token',
    isLoading: false,
    logout: vi.fn(),
  }),
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    warning: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('../../lib/api', () => ({
  api: {
    createAgentTask: vi.fn(),
    getAgentSession: vi.fn(),
    subscribeAgentTaskEvents: vi.fn(),
    getAgentTaskEvents: vi.fn(),
    cancelAgentTask: vi.fn(),
    confirmAgentProposal: vi.fn(),
    cancelAgentProposal: vi.fn(),
    clearAgentSession: vi.fn(),
    getStopOperation: vi.fn(),
    getStopContext: vi.fn(),
  },
}))

import { toast } from 'sonner'
import { api } from '../../lib/api'
import { persistAgentMessages } from '../../lib/agentChatStorage'

function model(id: string, name: string, usable?: boolean): AIModel {
  return { id, name, provider: 'openai', enabled: true, usable }
}

const alpha = model('alpha', 'Alpha', true)
const zeta = model('zeta', 'Zeta', true)
const focus = { view_mode: 'trader' as const, trader_id: 'tr-alpha' }

function renderChat(
  overrides: Partial<Parameters<typeof useCopilotChat>[0]> = {}
) {
  return renderHook(
    (props: Partial<Parameters<typeof useCopilotChat>[0]>) =>
      useCopilotChat({
        focusContext: focus,
        pendingAsk: null,
        onConsumePendingAsk: vi.fn(),
        onRefreshScopes: vi.fn(),
        language: 'en',
        models: [alpha, zeta],
        modelsState: 'loaded',
        reconnectDelaysMs: [10, 20],
        ...props,
      }),
    { initialProps: overrides }
  )
}

function deltaFrame(
  taskId: string,
  seq: number,
  text: string,
  sessionVersion = 0
): AgentTaskStreamFrame {
  return {
    type: 'event',
    session_version: sessionVersion,
    event: {
      task_id: taskId,
      seq,
      attempt: 1,
      source_seq: seq,
      type: 'delta',
      payload: JSON.stringify({ text }),
      size_bytes: text.length,
      created_at: '2026-12-28T10:00:00Z',
    },
  }
}

function proposalFixture(
  overrides: Partial<MessageActionProposal> = {}
): MessageActionProposal {
  return {
    proposal_id: 'prop_1',
    action_kind: 'strategy.update',
    title: 'Confirm strategy update: Momentum',
    summary: 'Update 1 field on Momentum.',
    diff: [],
    affected_traders: [],
    options: [
      { key: 'confirm', label: 'Confirm', style: 'primary' },
      { key: 'cancel', label: 'Cancel', style: 'secondary' },
    ],
    expires_at: '2099-01-01T00:05:00Z',
    status: 'pending',
    ...overrides,
  }
}

function seedProposal(proposal: MessageActionProposal) {
  act(() => {
    useAgentChatStore.setState({
      activeUserId: 'u-1',
      hydrated: true,
      messages: [
        {
          id: 'bot-proposal',
          role: 'bot',
          text: 'Confirm the change.',
          time: '12:00',
          proposals: [proposal],
        },
      ],
    })
  })
}

function wireProposal(
  proposalId: string,
  overrides: Partial<ActionProposal> = {}
): ActionProposal {
  return {
    proposal_id: proposalId,
    action_kind: 'strategy.update',
    title: `Confirm strategy update: ${proposalId}`,
    summary: 'Update 1 field.',
    diff: [],
    affected_traders: [],
    options: [
      { key: 'confirm', label: 'Confirm', style: 'primary' },
      { key: 'cancel', label: 'Cancel', style: 'secondary' },
    ],
    expires_at: '2099-01-01T00:05:00Z',
    status: 'pending',
    channel: 'web',
    session_generation: 1,
    task_id: 'task-1',
    object_type: 'strategy',
    object_id: 'strat-1',
    object_version: 2,
    risk: 'medium',
    ...overrides,
  }
}

function firstProposal(): MessageActionProposal {
  const proposal = useAgentChatStore.getState().messages[0]?.proposals?.[0]
  if (!proposal) throw new Error('proposal missing')
  return proposal
}

function proposalsById(proposalId: string): MessageActionProposal[] {
  return useAgentChatStore
    .getState()
    .messages.flatMap((message) => message.proposals ?? [])
    .filter((proposal) => proposal.proposal_id === proposalId)
}

beforeEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  h.user = { id: 'u-1', email: 'trader@example.com' }
  useAgentChatStore.setState({
    activeUserId: undefined,
    messages: [],
    draftText: '',
    loading: false,
    hydrated: false,
    streamController: null,
  })
  let taskCounter = 0
  vi.mocked(api.getAgentSession).mockReset()
  vi.mocked(api.getAgentSession).mockResolvedValue({
    session_version: 0,
    channel: 'web',
    tasks: [],
  })
  vi.mocked(api.createAgentTask).mockReset()
  vi.mocked(api.createAgentTask).mockImplementation(async (payload) => ({
    task_id: `task-${++taskCounter}`,
    state: 'queued',
    session_version: payload.session_version,
  }))
  vi.mocked(api.subscribeAgentTaskEvents).mockReset()
  vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
    async ({ taskId, onFrame }) => {
      onFrame(deltaFrame(taskId, 1, 'ok'))
      onFrame({
        type: 'terminal',
        task_id: taskId,
        session_version: 0,
        seq: 2,
        state: 'completed',
        terminal_committed_at: '2026-12-28T10:00:02Z',
      })
    }
  )
  vi.mocked(api.getAgentTaskEvents).mockReset()
  vi.mocked(api.confirmAgentProposal).mockReset()
  vi.mocked(api.cancelAgentProposal).mockReset()
  vi.mocked(api.cancelAgentTask).mockReset()
  vi.mocked(api.cancelAgentTask).mockResolvedValue({
    task_id: 'task-1',
    state: 'running',
    cancel_requested: true,
    pending: true,
    already_terminal: false,
  })
  vi.mocked(api.clearAgentSession).mockReset()
  vi.mocked(api.clearAgentSession).mockResolvedValue({
    cleared: true,
    session_version: 1,
    cancelled_tasks: 0,
  })
  vi.mocked(api.getStopOperation).mockReset()
  vi.mocked(api.getStopContext).mockReset()
  vi.mocked(toast.success).mockReset()
  vi.mocked(toast.warning).mockReset()
  vi.mocked(toast.error).mockReset()
})

describe('useCopilotChat proposal resolution', () => {
  it('renders a 200 already_processed response as resolved with the original result', async () => {
    const { result } = renderChat()
    const proposal = proposalFixture()
    seedProposal(proposal)
    vi.mocked(api.confirmAgentProposal).mockResolvedValueOnce({
      proposal_id: proposal.proposal_id,
      status: 'confirmed',
      action_kind: proposal.action_kind,
      option: 'confirm',
      message:
        'This action was already processed. Returning the original result.',
      warnings: ['Config saved but the trader did not restart.'],
      result: {
        initial_balance_reset: true,
        start_blocked: true,
        last_stop_reason: 'model_unavailable',
      },
      refresh_scopes: ['strategies'],
      operation_id: 'op_prop_1',
      stage: 'saved',
      processed_at: 123456,
      already_processed: true,
    })

    await act(async () => {
      await result.current.handleResolveProposal(proposal, proposal.options[0])
    })

    expect(api.confirmAgentProposal).toHaveBeenCalledTimes(1)
    expect(firstProposal()).toMatchObject({
      status: 'confirmed',
      resolvedOption: 'confirm',
      resolutionMessage:
        'This action was already processed. Returning the original result.',
      resolutionWarnings: ['Config saved but the trader did not restart.'],
      alreadyProcessed: true,
    })
    expect(firstProposal().alreadyResolved).not.toBe(true)
  })

  it('marks a 409 PROPOSAL_STALE card as stale instead of already resolved', async () => {
    const { result } = renderChat()
    const proposal = proposalFixture()
    seedProposal(proposal)
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        'action proposal no longer matches the current object; review the refreshed card and confirm again',
        409,
        'PROPOSAL_STALE'
      )
    )

    await act(async () => {
      await result.current.handleResolveProposal(proposal, proposal.options[0])
    })

    expect(firstProposal()).toMatchObject({
      status: 'superseded',
      stale: true,
      resolutionMessage:
        'This proposal no longer matches the current object. Review the refreshed card and confirm again.',
    })
    expect(firstProposal().alreadyResolved).not.toBe(true)
  })

  it('keeps a 409 PROPOSAL_ALREADY_RESOLVED card resolved', async () => {
    const { result } = renderChat()
    const proposal = proposalFixture()
    seedProposal(proposal)
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        'action proposal has already been resolved',
        409,
        'PROPOSAL_ALREADY_RESOLVED'
      )
    )

    await act(async () => {
      await result.current.handleResolveProposal(proposal, proposal.options[0])
    })

    expect(firstProposal()).toMatchObject({
      alreadyResolved: true,
      resolutionMessage:
        'This confirmation proposal has already been resolved.',
    })
    expect(firstProposal().stale).toBeUndefined()
  })

  it('restores pending proposals from the session by proposal_id without duplicates or execution', async () => {
    localStorage.setItem(
      'nofxi-agent-chat:u-1',
      JSON.stringify([
        {
          id: 'bot-proposal',
          role: 'bot',
          text: 'Confirm the change.',
          time: '12:00',
          proposals: [proposalFixture({ proposal_id: 'prop_1' })],
        },
      ])
    )
    vi.mocked(api.getAgentSession).mockResolvedValueOnce({
      session_version: 1,
      channel: 'web',
      tasks: [],
      pending_proposals: [
        wireProposal('prop_1', { title: 'Refreshed prop_1' }),
        wireProposal('prop_2', { title: 'New prop_2' }),
      ],
    })

    renderChat()

    await waitFor(() => {
      expect(proposalsById('prop_1')).toHaveLength(1)
      expect(proposalsById('prop_2')).toHaveLength(1)
    })
    expect(proposalsById('prop_1')[0]).toMatchObject({
      proposal_id: 'prop_1',
      title: 'Refreshed prop_1',
      object_version: 2,
    })
    expect(proposalsById('prop_2')[0]).toMatchObject({
      proposal_id: 'prop_2',
      status: 'pending',
    })
    expect(api.confirmAgentProposal).not.toHaveBeenCalled()
    expect(api.cancelAgentProposal).not.toHaveBeenCalled()
  })

  it('re-displays the refreshed card from a 409 PROPOSAL_STALE body', async () => {
    const { result } = renderChat()
    const proposal = proposalFixture()
    seedProposal(proposal)
    const refreshed = wireProposal('prop_2', {
      title: 'Confirm strategy update: Momentum v2',
      object_version: 8,
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        'action proposal no longer matches the current object; review the refreshed card and confirm again',
        409,
        'PROPOSAL_STALE',
        refreshed
      )
    )

    await act(async () => {
      await result.current.handleResolveProposal(proposal, proposal.options[0])
    })

    expect(proposalsById('prop_1')).toHaveLength(1)
    expect(proposalsById('prop_1')[0]).toMatchObject({
      status: 'superseded',
      stale: true,
    })
    expect(proposalsById('prop_2')).toHaveLength(1)
    expect(proposalsById('prop_2')[0]).toMatchObject({
      proposal_id: 'prop_2',
      status: 'pending',
      title: 'Confirm strategy update: Momentum v2',
      object_version: 8,
    })
  })

  it('persists structured execution results on the original card without calling createAgentTask (AC-02)', async () => {
    const onRefreshScopes = vi.fn()
    const { result } = renderChat({ onRefreshScopes })
    const proposal = proposalFixture({
      proposal_id: 'prop_trade_1',
      action_kind: 'trade.execute',
      options: [
        { key: 'confirm_large', label: 'Confirm large trade', style: 'danger' },
        { key: 'cancel', label: 'Cancel', style: 'secondary' },
      ],
    })
    seedProposal(proposal)
    vi.mocked(api.confirmAgentProposal).mockResolvedValueOnce({
      proposal_id: 'prop_trade_1',
      status: 'confirmed',
      action_kind: 'trade.execute',
      option: 'confirm_large',
      message: 'Trade submitted.',
      operation_id: 'op_trade_1',
      stage: 'protection_unverified',
      result: {
        order_id: 'ord-123',
        protection: {
          status: 'unverified',
          known: false,
          coverage_valid: false,
        },
        verification: { checked: true, resent: false },
        remaining: { remaining_quantity: 0.5 },
        emergency_close: { stage: 'sent', order_id: 'em-1' },
      },
      refresh_scopes: ['positions', 'account', 'workspace_summary'],
    })

    await act(async () => {
      await result.current.handleResolveProposal(proposal, proposal.options[0])
    })

    expect(api.createAgentTask).not.toHaveBeenCalled()
    expect(onRefreshScopes).toHaveBeenCalledWith([
      'positions',
      'account',
      'workspace_summary',
    ])
    expect(firstProposal()).toMatchObject({
      status: 'confirmed',
      operationId: 'op_trade_1',
      stage: 'protection_unverified',
      resultPayload: {
        order_id: 'ord-123',
        emergency_close: { stage: 'sent', order_id: 'em-1' },
      },
    })
  })

  it('guards duplicate synchronous confirm calls and surfaces PROPOSAL_INVALID_OPTION with re-propose guidance (AC-03)', async () => {
    const { result } = renderChat()
    const proposal = proposalFixture({ proposal_id: 'prop_dup' })
    seedProposal(proposal)
    let resolveConfirm: ((value: unknown) => void) | undefined
    vi.mocked(api.confirmAgentProposal).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveConfirm = resolve
        }) as never
    )

    await act(async () => {
      const p1 = result.current.handleResolveProposal(
        proposal,
        proposal.options[0]
      )
      const p2 = result.current.handleResolveProposal(
        proposal,
        proposal.options[0]
      )
      resolveConfirm?.({
        proposal_id: 'prop_dup',
        status: 'confirmed',
        action_kind: 'strategy.update',
        option: 'confirm',
        message: 'Strategy updated.',
      })
      await Promise.all([p1, p2])
    })
    expect(api.confirmAgentProposal).toHaveBeenCalledTimes(1)

    const invalidProposal = proposalFixture({ proposal_id: 'prop_invalid_opt' })
    act(() => {
      useAgentChatStore.setState({
        activeUserId: 'u-1',
        hydrated: true,
        messages: [
          {
            id: 'bot-invalid',
            role: 'bot',
            text: 'Confirm.',
            time: '12:00',
            proposals: [invalidProposal],
          },
        ],
      })
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        'option "bogus" is not valid for this proposal',
        400,
        'PROPOSAL_INVALID_OPTION'
      )
    )

    await act(async () => {
      await result.current.handleResolveProposal(invalidProposal, {
        key: 'bogus',
        label: 'Bogus',
      })
    })
    expect(firstProposal().errorCode).toBe('PROPOSAL_INVALID_OPTION')
    expect(firstProposal().errorMessage).toContain('Ask NOFXi again')
  })

  it('polls pending grid stop cancels by operation_id and updates the original card in place with zero toasts or duplicate warnings (AC-04)', async () => {
    const onRefreshScopes = vi.fn()
    const { result } = renderChat({
      onRefreshScopes,
      stopPollDelaysMs: [15, 15],
    } as never)
    const stopCard = proposalFixture({
      proposal_id: 'prop_grid_stop',
      action_kind: 'trader.stop',
      object_type: 'trader',
      object_id: 'tr-grid-1',
      affected_traders: [
        { trader_id: 'tr-grid-1', trader_name: 'Grid Alpha', is_running: true },
      ],
    })
    seedProposal(stopCard)

    const inFlightWarning =
      'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.'
    vi.mocked(api.confirmAgentProposal).mockResolvedValueOnce({
      proposal_id: 'prop_grid_stop',
      status: 'confirmed',
      action_kind: 'trader.stop',
      option: 'confirm',
      message: 'Trader stopped.',
      warnings: [inFlightWarning],
      operation_id: 'op-grid-77',
      stage: 'succeeded',
      result: {
        object_id: 'tr-grid-1',
        warning: inFlightWarning,
        cancel_items: [
          { order_id: 'g-1', status: 'pending' },
          { order_id: 'g-2', status: 'cancelled' },
        ],
      },
      refresh_scopes: ['workspace_summary', 'traders', 'trader:tr-grid-1'],
    })

    vi.mocked(api.getStopOperation).mockResolvedValueOnce({
      operation_id: 'op-grid-77',
      trader_id: 'tr-grid-1',
      status: 'succeeded',
      reason: 'agent',
      run_id: 2,
      intent_written: true,
      authority_revoked: true,
      mark_written: false,
      cancel_items: [
        { order_id: 'g-1', status: 'filled' },
        { order_id: 'g-2', status: 'cancelled' },
      ],
      created_at: 1,
      updated_at: 2,
    })

    await act(async () => {
      await result.current.handleResolveProposal(stopCard, stopCard.options[0])
    })

    expect(firstProposal()).toMatchObject({
      proposal_id: 'prop_grid_stop',
      operationId: 'op-grid-77',
      stopPolling: true,
      stopOutcomeKind: 'warning',
    })
    expect(firstProposal().resolutionMessage).toContain(
      '1 grid cancel(s) pending'
    )
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.warning).not.toHaveBeenCalled()
    expect(toast.error).not.toHaveBeenCalled()

    await waitFor(() =>
      expect(api.getStopOperation).toHaveBeenCalledWith(
        'tr-grid-1',
        'op-grid-77',
        true
      )
    )
    await waitFor(() =>
      expect(firstProposal()).toMatchObject({
        proposal_id: 'prop_grid_stop',
        stopPolling: false,
        stopOutcomeKind: 'success',
      })
    )
    expect(firstProposal().resolutionMessage).toContain(
      '1 cancelled, 1 filled during race'
    )
    // No duplicate warnings or second notification toast emitted.
    expect(firstProposal().resolutionWarnings ?? []).toHaveLength(0)
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.warning).not.toHaveBeenCalled()
    expect(toast.error).not.toHaveBeenCalled()
    expect(api.createAgentTask).not.toHaveBeenCalled()
  })

  it('refuses to confirm a proposal invalidated by clear chat or a cross-tab clear epoch bump (AC-07)', async () => {
    const { result } = renderChat()
    const pending = proposalFixture({
      proposal_id: 'prop_clear_1',
      clearEpoch: 0,
    })
    seedProposal(pending)

    act(() => result.current.handleClearChat())
    expect(useAgentChatStore.getState().messages).toEqual([])

    await act(async () => {
      await result.current.handleResolveProposal(pending, pending.options[0])
    })
    expect(api.confirmAgentProposal).not.toHaveBeenCalled()

    // Cross-tab clear: epoch in localStorage is higher than the card's stamped clearEpoch.
    const crossTab = proposalFixture({
      proposal_id: 'prop_crosstab',
      clearEpoch: 0,
    })
    seedProposal(crossTab)
    localStorage.setItem('nofxi-agent-clear-epoch:u-1', '5')

    await act(async () => {
      await result.current.handleResolveProposal(crossTab, crossTab.options[0])
    })
    expect(api.confirmAgentProposal).not.toHaveBeenCalled()
    expect(firstProposal().invalidated).toBe(true)
  })
})

describe('useCopilotChat model selection', () => {
  it('lists only usable === true models in name-then-id order and treats a missing usable flag as unusable', () => {
    const { result } = renderChat({
      models: [
        zeta,
        alpha,
        model('same-b', 'Same', true),
        model('no-flag', 'No Flag'),
        model('off', 'Off', false),
        model('same-a', 'Same', true),
      ],
    })

    expect(result.current.usableModels.map((m) => m.id)).toEqual([
      'alpha',
      'same-a',
      'same-b',
      'zeta',
    ])
    expect(result.current.selectedModelId).toBe('alpha')
    expect(result.current.locked).toBe(false)
    expect(result.current.showModelGuide).toBe(false)
  })

  it('restores the remembered model per user, persists a new choice, and writes nothing for an unknown user', () => {
    localStorage.setItem('nofxi:selectedModel:u-1', 'zeta')
    const { result } = renderChat()
    expect(result.current.selectedModelId).toBe('zeta')

    act(() => result.current.selectModel('alpha'))
    expect(result.current.selectedModelId).toBe('alpha')
    expect(localStorage.getItem('nofxi:selectedModel:u-1')).toBe('alpha')

    localStorage.clear()
    h.user = { id: undefined, email: undefined }
    const { result: guest } = renderChat()
    act(() => guest.current.selectModel('zeta'))
    expect(guest.current.selectedModelId).toBe('zeta')
    expect(
      Object.keys(localStorage).filter((key) =>
        key.startsWith('nofxi:selectedModel:')
      )
    ).toEqual([])
  })

  it('falls back to the first usable model in stable order when the remembered model is gone', () => {
    localStorage.setItem('nofxi:selectedModel:u-1', 'retired')
    const { result, rerender } = renderChat({ models: [zeta, alpha] })
    expect(result.current.selectedModelId).toBe('alpha')
    rerender({ models: [alpha, zeta] })
    expect(result.current.selectedModelId).toBe('alpha')
    rerender({ models: [model('no-flag', 'AAA'), zeta] })
    expect(result.current.selectedModelId).toBe('zeta')
  })

  it('resets the selection when the user changes', () => {
    localStorage.setItem('nofxi:selectedModel:u-1', 'zeta')
    const { result, rerender } = renderChat()
    expect(result.current.selectedModelId).toBe('zeta')
    h.user = { id: 'u-2', email: 'other@example.com' }
    rerender({})
    expect(result.current.selectedModelId).toBe('alpha')
    expect(localStorage.getItem('nofxi:selectedModel:u-1')).toBe('zeta')
    expect(localStorage.getItem('nofxi:selectedModel:u-2')).toBeNull()
  })

  it('locks only when the list is loaded with zero usable models', () => {
    const { result, rerender } = renderChat({
      models: [],
      modelsState: 'loading',
    })
    expect(result.current.locked).toBe(false)
    rerender({ models: [], modelsState: 'error' })
    expect(result.current.showModelGuide).toBe(true)
    rerender({ models: [], modelsState: 'loaded' })
    expect(result.current.locked).toBe(true)
    expect(result.current.showModelGuide).toBe(true)
  })
})

describe('useCopilotChat send gate', () => {
  it('refuses a non-/clear message without a usable model and routes /clear directly to DELETE /session', async () => {
    const { result } = renderChat({ models: [], modelsState: 'loaded' })

    await act(async () => {
      await result.current.sendMessage('hello')
    })
    expect(api.createAgentTask).not.toHaveBeenCalled()
    expect(result.current.showModelGuide).toBe(true)

    await act(async () => {
      await result.current.sendMessage('/clear')
    })
    expect(api.createAgentTask).not.toHaveBeenCalled()
    expect(api.clearAgentSession).toHaveBeenCalledTimes(1)
  })

  it('refreshes session via getAgentSession on 400 PROPOSAL_TARGET_REQUIRED without retrying task create', async () => {
    const { result } = renderChat()
    await waitFor(() => expect(api.getAgentSession).toHaveBeenCalled())
    vi.mocked(api.getAgentSession).mockClear()
    const pendingCard = proposalFixture({
      proposal_id: 'prop_refresh_visible',
      status: 'pending',
      session_generation: 0,
    })
    vi.mocked(api.getAgentSession).mockResolvedValueOnce({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [pendingCard],
      recent_proposals: [],
    })
    vi.mocked(api.createAgentTask).mockRejectedValueOnce(
      new AgentApiError('target required', 400, 'PROPOSAL_TARGET_REQUIRED')
    )

    await act(async () => {
      await result.current.sendMessage('确认')
    })
    await waitFor(() => expect(api.getAgentSession).toHaveBeenCalledTimes(1))
    expect(api.createAgentTask).toHaveBeenCalledTimes(1)
    expect(result.current.messages.some((m) =>
      (m.proposals ?? []).some((p) => p.proposal_id === 'prop_refresh_visible')
    )).toBe(true)
  })

  it('reads the selected model at call time so a stale sendMessage reference cannot send the previous model', async () => {
    const { result, rerender } = renderChat()
    act(() => result.current.selectModel('zeta'))
    rerender({})
    const sendBeforeSwitch = result.current.sendMessage
    act(() => result.current.selectModel('alpha'))
    rerender({})

    await act(async () => {
      await sendBeforeSwitch('after the switch')
    })
    expect(api.createAgentTask).toHaveBeenCalledWith(
      expect.objectContaining({ model_id: 'alpha' }),
      expect.any(Object)
    )
  })

  it('only prefills and focuses an autoSend pendingAsk while no model is usable', async () => {
    const onFocusInput = vi.fn()
    const ask: AskNofxiPayload = { prompt: 'Why no entries?', autoSend: true }
    const { result, rerender } = renderChat({
      models: [],
      modelsState: 'loaded',
      pendingAsk: ask,
      onFocusInput,
    })

    await waitFor(() =>
      expect(result.current.draftText).toBe('Why no entries?')
    )
    expect(api.createAgentTask).not.toHaveBeenCalled()

    rerender({ models: [alpha], pendingAsk: { ...ask } })
    await waitFor(() => expect(api.createAgentTask).toHaveBeenCalledTimes(1))
    expect(api.createAgentTask).toHaveBeenCalledWith(
      expect.objectContaining({
        message: 'Why no entries?',
        model_id: 'alpha',
      }),
      expect.any(Object)
    )
  })

  it('surfaces the guide and asks for a model refresh on a backend model-gate rejection', async () => {
    vi.mocked(api.createAgentTask).mockRejectedValueOnce(
      new AgentApiError(
        'no usable AI model is configured',
        400,
        'MODEL_NOT_CONFIGURED'
      )
    )
    const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
    const { result } = renderChat({ models: [alpha], modelsState: 'loading' })

    await act(async () => {
      await result.current.sendMessage('hello')
    })
    expect(result.current.loading).toBe(false)
    expect(result.current.showModelGuide).toBe(true)
    expect(
      dispatchSpy.mock.calls.some(
        ([event]) =>
          event instanceof CustomEvent && event.type === 'agent-config-refresh'
      )
    ).toBe(true)
  })
})

describe('useCopilotChat subscription, reconnect, gap backfill, stop, clear, and recovery', () => {
  it('reconnects with backoff on mid-reply disconnect without calling createAgentTask again', async () => {
    let subCalls = 0
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, lastEventId, onFrame }) => {
        subCalls += 1
        if (subCalls === 1) {
          expect(lastEventId).toBe(0)
          onFrame(deltaFrame(taskId, 1, '0.'))
          // Disconnect without terminal frame.
          return
        }
        expect(lastEventId).toBe(1)
        onFrame(deltaFrame(taskId, 2, '05 USDT\n'))
        onFrame({
          type: 'terminal',
          task_id: taskId,
          session_version: 0,
          seq: 3,
          state: 'completed',
          terminal_committed_at: '2026-12-28T10:00:05Z',
        })
      }
    )

    const { result } = renderChat()
    await act(async () => {
      await result.current.sendMessage('price?')
    })

    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)).toMatchObject({
        text: '0.05 USDT\n',
        taskState: 'completed',
        connectionState: 'terminal',
        completedAt: '2026-12-28T10:00:05Z',
      })
    )
    expect(api.createAgentTask).toHaveBeenCalledTimes(1)
    expect(subCalls).toBe(2)
  })

  it('marks interrupted instead of succeeded when stream drops without terminal past retry budget', async () => {
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, onFrame }) => {
        onFrame(deltaFrame(taskId, 1, 'partial '))
        throw new Error('network down')
      }
    )

    const { result } = renderChat({ reconnectDelaysMs: [5, 5] })
    await act(async () => {
      await result.current.sendMessage('hi')
    })

    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)).toMatchObject({
        text: 'partial ',
        connectionState: 'interrupted',
        streaming: false,
      })
    )
    expect(useAgentChatStore.getState().messages.at(-1)?.taskState).not.toBe(
      'completed'
    )
    expect(api.createAgentTask).toHaveBeenCalledTimes(1)
    expect(api.subscribeAgentTaskEvents).toHaveBeenCalledTimes(3)
  })

  it('backfills sequence gaps via GET /events when out-of-order frame arrives', async () => {
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, onFrame }) => {
        onFrame(deltaFrame(taskId, 1, '0.'))
        onFrame(deltaFrame(taskId, 2, '0'))
        onFrame(deltaFrame(taskId, 2, '0')) // duplicate
        onFrame(deltaFrame(taskId, 4, ' USDT\n')) // gap at 3
      }
    )
    vi.mocked(api.getAgentTaskEvents).mockResolvedValueOnce({
      task_id: 'task-1',
      session_version: 0,
      state: 'completed',
      cancel_requested: false,
      last_seq: 5,
      snapshot_seq: 0,
      resume_from: 2,
      terminal_committed_at: '2026-12-28T10:00:03Z',
      events: [
        {
          task_id: 'task-1',
          seq: 3,
          attempt: 1,
          source_seq: 3,
          type: 'delta',
          payload: JSON.stringify({ text: '5' }),
          size_bytes: 12,
          created_at: '2026-12-28T10:00:01Z',
        },
        {
          task_id: 'task-1',
          seq: 4,
          attempt: 1,
          source_seq: 4,
          type: 'delta',
          payload: JSON.stringify({ text: ' USDT\n' }),
          size_bytes: 17,
          created_at: '2026-12-28T10:00:02Z',
        },
      ],
    })

    const { result } = renderChat()
    await act(async () => {
      await result.current.sendMessage('exact')
    })

    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)?.text).toBe(
        '0.05 USDT\n'
      )
    )
    expect(api.getAgentTaskEvents).toHaveBeenCalledWith(
      'task-1',
      { after: 2 },
      expect.any(Object)
    )
  })

  it('keeps stop as pending confirmation while offline until server confirms cancelled', async () => {
    let emitFrame: ((f: AgentTaskStreamFrame) => void) | undefined
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, onFrame, signal }) => {
        emitFrame = onFrame
        onFrame(deltaFrame(taskId, 1, 'working...'))
        await new Promise<void>((resolve) => {
          signal?.addEventListener('abort', () => resolve(), { once: true })
        })
      }
    )
    vi.mocked(api.cancelAgentTask).mockRejectedValueOnce(new Error('offline'))

    const { result } = renderChat()
    await act(async () => {
      await result.current.sendMessage('long task')
    })
    await waitFor(() => expect(emitFrame).toBeDefined())

    act(() => result.current.handleStopStream())
    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)).toMatchObject({
        cancelPending: true,
        connectionState: 'cancel_pending',
        errorText:
          'Could not reach server to confirm stop; still pending confirmation.',
      })
    )
    expect(useAgentChatStore.getState().messages.at(-1)?.taskState).not.toBe(
      'cancelled'
    )

    act(() => {
      emitFrame?.({
        type: 'terminal',
        task_id: 'task-1',
        session_version: 0,
        seq: 2,
        state: 'cancelled',
        terminal_reason: 'cancelled',
        terminal_committed_at: '2026-12-28T10:00:08Z',
      })
    })
    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)).toMatchObject({
        cancelPending: false,
        taskState: 'cancelled',
        connectionState: 'terminal',
        streaming: false,
      })
    )
  })

  it('drops late old events after clear and prevents cache backfill', async () => {
    let emitFrame: ((f: AgentTaskStreamFrame) => void) | undefined
    let aborted = false
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, onFrame, signal }) => {
        emitFrame = onFrame
        onFrame(deltaFrame(taskId, 1, 'before clear'))
        await new Promise<void>((resolve) => {
          signal?.addEventListener(
            'abort',
            () => {
              aborted = true
              resolve()
            },
            { once: true }
          )
        })
      }
    )

    const { result } = renderChat()
    await act(async () => {
      await result.current.sendMessage('old')
    })
    await waitFor(() => expect(emitFrame).toBeDefined())

    act(() => result.current.handleClearChat())
    expect(aborted).toBe(true)
    expect(useAgentChatStore.getState().messages).toEqual([])
    expect(localStorage.getItem('nofxi-agent-chat:u-1')).toBeNull()

    act(() => {
      emitFrame?.(deltaFrame('task-1', 2, 'late event'))
    })
    await new Promise((r) => setTimeout(r, 15))
    expect(useAgentChatStore.getState().messages).toEqual([])
    expect(localStorage.getItem('nofxi-agent-chat:u-1')).toBeNull()
  })

  it('recovers completed answer and real completion time when local cache is missing without re-POSTing', async () => {
    vi.mocked(api.getAgentSession).mockResolvedValueOnce({
      session_version: 2,
      channel: 'web',
      tasks: [
        {
          task_id: 'task-recovered',
          state: 'completed',
          terminal_committed_at: '2026-12-28T09:59:59.500Z',
          session_version: 2,
          cancel_requested: false,
          last_seq: 4,
          model_id: 'alpha',
          created_at: '2026-12-28T09:59:00Z',
          updated_at: '2026-12-28T09:59:59.500Z',
        },
      ],
    })
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementationOnce(
      async ({ taskId, lastEventId, onFrame }) => {
        expect(taskId).toBe('task-recovered')
        expect(lastEventId).toBe(0)
        onFrame({
          type: 'snapshot',
          task_id: taskId,
          session_version: 2,
          seq: 4,
          state: 'completed',
          terminal_committed_at: '2026-12-28T09:59:59.500Z',
          snapshot: {
            task_id: taskId,
            state: 'completed',
            text: 'recovered reply',
            prompt_tokens: 1,
            completion_tokens: 2,
            event_count: 4,
            last_seq: 4,
          },
        })
        onFrame({
          type: 'terminal',
          task_id: taskId,
          session_version: 2,
          seq: 4,
          state: 'completed',
          terminal_committed_at: '2026-12-28T09:59:59.500Z',
        })
      }
    )

    renderChat()

    await waitFor(() =>
      expect(useAgentChatStore.getState().messages).toHaveLength(1)
    )
    expect(useAgentChatStore.getState().messages[0]).toMatchObject({
      taskId: 'task-recovered',
      text: 'recovered reply',
      taskState: 'completed',
      completedAt: '2026-12-28T09:59:59.500Z',
    })
    expect(api.createAgentTask).not.toHaveBeenCalled()
  })

  it('keeps clearing locally with zero models, surfaces a failed backend clear, and retries it', async () => {
    localStorage.setItem(
      'nofxi-agent-chat:u-1',
      JSON.stringify([{ id: 'm1', role: 'user', text: 'old', time: '' }])
    )
    vi.mocked(api.clearAgentSession).mockRejectedValueOnce(
      new Error('server down')
    )
    const { result } = renderChat({ models: [], modelsState: 'loaded' })
    expect(useAgentChatStore.getState().messages).toHaveLength(1)

    act(() => result.current.handleClearChat())
    expect(useAgentChatStore.getState().messages).toEqual([])
    expect(localStorage.getItem('nofxi-agent-chat:u-1')).toBeNull()
    await waitFor(() => expect(result.current.clearError).toBe('server down'))

    await act(async () => {
      await result.current.retryClear()
    })
    expect(api.clearAgentSession).toHaveBeenCalledTimes(2)
    expect(result.current.clearError).toBeUndefined()
  })

  it('backfills a sequence gap opened by a standalone terminal frame before finalizing', async () => {
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementationOnce(
      async ({ taskId, onFrame }) => {
        onFrame(deltaFrame(taskId, 1, '0.'))
        onFrame({
          type: 'terminal',
          task_id: taskId,
          session_version: 0,
          seq: 4,
          state: 'completed',
          terminal_committed_at: '2026-12-28T10:00:05Z',
        })
      }
    )
    vi.mocked(api.getAgentTaskEvents).mockResolvedValueOnce({
      task_id: 'task-1',
      session_version: 0,
      state: 'completed',
      cancel_requested: false,
      last_seq: 4,
      snapshot_seq: 4,
      resume_from: 4,
      terminal_committed_at: '2026-12-28T10:00:05Z',
      snapshot: {
        task_id: 'task-1',
        state: 'completed',
        text: '0.05 USDT\n',
        prompt_tokens: 1,
        completion_tokens: 2,
        event_count: 4,
        last_seq: 4,
      },
      events: [],
    })

    const { result } = renderChat({ reconnectDelaysMs: [500, 500] })
    await act(async () => {
      await result.current.sendMessage('exact-terminal-gap')
    })

    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)).toMatchObject({
        text: '0.05 USDT\n',
        taskState: 'completed',
        connectionState: 'terminal',
        completedAt: '2026-12-28T10:00:05Z',
        streaming: false,
      })
    )
    expect(api.getAgentTaskEvents).toHaveBeenCalledWith(
      'task-1',
      { after: 1 },
      expect.any(Object)
    )
  })

  it('sends the known sessionVersion on clear, handles 409 by refreshing session version and notifying user, and does not wipe newer sessions', async () => {
    vi.mocked(api.getAgentSession)
      .mockResolvedValueOnce({ session_version: 0, channel: 'web', tasks: [] })
      .mockResolvedValueOnce({ session_version: 1, channel: 'web', tasks: [] })
    vi.mocked(api.clearAgentSession)
      .mockRejectedValueOnce(
        new AgentApiError(
          'the session generation is no longer current',
          409,
          'SESSION_EXPIRED'
        )
      )
      .mockResolvedValueOnce({
        cleared: true,
        session_version: 2,
        cancelled_tasks: 0,
      })

    const { result } = renderChat()
    await waitFor(() => expect(api.getAgentSession).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(localStorage.getItem('nofxi-agent-session-version:u-1')).toBe('0')
    )

    act(() => result.current.handleClearChat())

    await waitFor(() =>
      expect(result.current.clearError).toBe(
        'the session generation is no longer current'
      )
    )
    expect(api.clearAgentSession).toHaveBeenNthCalledWith(1, 'en', 0, {
      token: 'jwt-token',
    })
    await waitFor(() => expect(api.getAgentSession).toHaveBeenCalledTimes(2))
    await waitFor(() =>
      expect(localStorage.getItem('nofxi-agent-session-version:u-1')).toBe('1')
    )

    await act(async () => {
      await result.current.retryClear()
    })
    expect(api.clearAgentSession).toHaveBeenNthCalledWith(2, 'en', 1, {
      token: 'jwt-token',
    })
    expect(api.getAgentSession).toHaveBeenCalledTimes(2)
    expect(result.current.clearError).toBeUndefined()
    expect(localStorage.getItem('nofxi-agent-session-version:u-1')).toBe('2')
  })

  it('shows the 409 clear conflict error before a slow session refresh resolves', async () => {
    let resolveRefresh:
      | ((value: {
          session_version: number
          channel: string
          tasks: []
        }) => void)
      | undefined
    vi.mocked(api.getAgentSession)
      .mockResolvedValueOnce({ session_version: 0, channel: 'web', tasks: [] })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveRefresh = resolve
          })
      )
    vi.mocked(api.clearAgentSession).mockRejectedValueOnce(
      new AgentApiError(
        'the session generation is no longer current',
        409,
        'SESSION_EXPIRED'
      )
    )

    const { result } = renderChat()
    await waitFor(() =>
      expect(localStorage.getItem('nofxi-agent-session-version:u-1')).toBe('0')
    )

    act(() => result.current.handleClearChat())

    await waitFor(() =>
      expect(result.current.clearError).toBe(
        'the session generation is no longer current'
      )
    )
    // Refresh GET has NOT resolved yet.
    expect(resolveRefresh).toBeDefined()
    expect(localStorage.getItem('nofxi-agent-session-version:u-1')).toBe('0')

    await act(async () => {
      resolveRefresh?.({ session_version: 3, channel: 'web', tasks: [] })
    })
    await waitFor(() =>
      expect(localStorage.getItem('nofxi-agent-session-version:u-1')).toBe('3')
    )
  })

  it('preserves history across model switch and focus switch, and never re-picks model on reconnect (AC-09, AC-12)', async () => {
    let subCalls = 0
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, lastEventId, onFrame }) => {
        subCalls += 1
        if (subCalls === 1) {
          onFrame(deltaFrame(taskId, 1, 'part-1 '))
          return // drop to trigger resubscribe
        }
        if (subCalls === 2) {
          expect(lastEventId).toBe(1)
          onFrame(deltaFrame(taskId, 2, 'part-2'))
          onFrame({
            type: 'terminal',
            task_id: taskId,
            session_version: 0,
            seq: 3,
            state: 'completed',
            terminal_committed_at: '2026-12-28T10:00:05Z',
          })
          return
        }
        onFrame(deltaFrame(taskId, 1, 'second-model-reply'))
        onFrame({
          type: 'terminal',
          task_id: taskId,
          session_version: 0,
          seq: 2,
          state: 'completed',
          terminal_committed_at: '2026-12-28T10:00:09Z',
        })
      }
    )

    const { result, rerender } = renderChat({
      models: [alpha, zeta],
      focusContext: { view_mode: 'trader', trader_id: 'tr-alpha' },
    })

    act(() => result.current.selectModel('zeta'))
    await act(async () => {
      await result.current.sendMessage('turn 1 on zeta')
    })

    // Switch model while the first task is reconnecting; resubscribe must not reset model or re-POST.
    act(() => result.current.selectModel('alpha'))
    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)).toMatchObject({
        text: 'part-1 part-2',
        taskState: 'completed',
      })
    )
    expect(result.current.selectedModelId).toBe('alpha')
    expect(api.createAgentTask).toHaveBeenCalledTimes(1)
    expect(api.createAgentTask).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({
        model_id: 'zeta',
        workspace_context: { view_mode: 'trader', trader_id: 'tr-alpha' },
      }),
      expect.any(Object)
    )
    const subCallsBeforeNextTurn = vi.mocked(api.subscribeAgentTaskEvents).mock
      .calls
    for (const [subArg] of subCallsBeforeNextTurn) {
      expect('model_id' in subArg).toBe(false)
    }

    // Switch left trader focus; history stays intact and next message uses new focus + explicit mention verbatim.
    const nextFocus = { view_mode: 'trader' as const, trader_id: 'tr-beta' }
    rerender({ focusContext: nextFocus })
    expect(useAgentChatStore.getState().messages).toHaveLength(2)

    await act(async () => {
      await result.current.sendMessage('Check Alpha specifically')
    })
    await waitFor(() =>
      expect(useAgentChatStore.getState().messages.at(-1)?.text).toBe(
        'second-model-reply'
      )
    )
    expect(useAgentChatStore.getState().messages).toHaveLength(4)
    expect(api.createAgentTask).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({
        model_id: 'alpha',
        message: 'Check Alpha specifically',
        workspace_context: nextFocus,
      }),
      expect.any(Object)
    )
  })
})

describe('useCopilotChat proposal runtime failure state sync', () => {
  it('passes card session_generation as session_version on confirm and cancel', async () => {
    const { result } = renderChat()
    const card = proposalFixture({
      proposal_id: 'prop_session_bound',
      session_generation: 0,
      status: 'pending',
    })
    seedProposal(card)
    vi.mocked(api.confirmAgentProposal).mockResolvedValueOnce({
      proposal_id: card.proposal_id,
      status: 'confirmed',
      action_kind: card.action_kind,
      message: 'ok',
    })
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })
    expect(api.confirmAgentProposal).toHaveBeenCalledWith(
      card.proposal_id,
      expect.objectContaining({ option: 'confirm', session_version: 0 }),
      expect.any(Object)
    )

    const cancelCard = proposalFixture({
      proposal_id: 'prop_cancel_bound',
      session_generation: 2,
      status: 'pending',
    })
    seedProposal(cancelCard)
    vi.mocked(api.cancelAgentProposal).mockResolvedValueOnce({
      proposal_id: cancelCard.proposal_id,
      status: 'cancelled',
      action_kind: cancelCard.action_kind,
      message: 'cancelled',
    })
    const cancelOpt =
      cancelCard.options.find((o) => o.key === 'cancel') ?? cancelCard.options[1]
    await act(async () => {
      await result.current.handleResolveProposal(cancelCard, cancelOpt)
    })
    expect(api.cancelAgentProposal).toHaveBeenCalledWith(
      cancelCard.proposal_id,
      expect.objectContaining({ session_version: 2 }),
      expect.any(Object)
    )
  })

  it('moves card to failed terminal status on ACCOUNT_BUSY 409 and hides actionable state', async () => {
    const { result } = renderChat()
    const card = proposalFixture({
      proposal_id: 'prop_busy_start',
      action_kind: 'trader.start',
      status: 'pending',
    })
    seedProposal(card)
    const failedWire = wireProposal('prop_busy_start', {
      action_kind: 'trader.start',
      status: 'failed',
    })
    const message = 'This account is currently run autonomously by "Alpha".'
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(message, 409, 'ACCOUNT_BUSY', failedWire)
    )

    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })

    expect(firstProposal().status).toBe('failed')
    expect(firstProposal().resolutionMessage).toContain(message)
    expect(firstProposal().errorCode).toBe('ACCOUNT_BUSY')
  })

  it('moves card to failed terminal status on PROPOSAL_EXECUTION_FAILED 500 with failed proposal', async () => {
    const { result } = renderChat()
    const card = proposalFixture({
      proposal_id: 'prop_exec_failed_with_card',
      action_kind: 'trader.start',
      status: 'pending',
    })
    seedProposal(card)
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        'start failed: gate refused',
        500,
        'PROPOSAL_EXECUTION_FAILED',
        wireProposal('prop_exec_failed_with_card', {
          action_kind: 'trader.start',
          status: 'failed',
        })
      )
    )

    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })

    expect(firstProposal().status).toBe('failed')
    expect(firstProposal().resolutionMessage).toContain(
      'start failed: gate refused'
    )
  })

  it('does NOT fake failed status on bare PROPOSAL_EXECUTION_FAILED without proposal payload', async () => {
    const { result } = renderChat()
    const card = proposalFixture({
      proposal_id: 'prop_exec_failed',
      action_kind: 'trader.start',
      status: 'pending',
    })
    seedProposal(card)
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError('start failed: gate refused', 500, 'PROPOSAL_EXECUTION_FAILED')
    )

    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })

    expect(firstProposal().status).toBe('pending')
    expect(firstProposal().errorMessage).toBe('start failed: gate refused')
  })

  it('reconciles stale localStorage pending cards with session recent_proposals even when pending_proposals is empty', async () => {
    const staleFailed = proposalFixture({
      proposal_id: 'prop_zombie_failed',
      status: 'pending',
      clearEpoch: 0,
    })
    const staleMissing = proposalFixture({
      proposal_id: 'prop_zombie_missing',
      status: 'pending',
      clearEpoch: 0,
    })
    persistAgentMessages(
      window.localStorage,
      'u-1',
      [
        {
          id: 'bot-persisted',
          role: 'bot',
          text: 'Confirm.',
          time: '12:00',
          taskId: 'task-old',
          taskState: 'completed',
          completedAt: '12:01',
          sessionVersion: 0,
          proposals: [staleFailed, staleMissing],
        },
      ],
      { clearEpoch: 0 }
    )
    const serverFailed = {
      ...wireProposal('prop_zombie_failed', { status: 'failed' }),
      error_message: '这个交易所账户当前由「Alpha」自主运行。',
    } as ActionProposal
    vi.mocked(api.getAgentSession).mockResolvedValueOnce({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [],
      recent_proposals: [serverFailed],
    } as never)

    renderChat()

    await waitFor(() => {
      const found = useAgentChatStore
        .getState()
        .messages.flatMap((m) => m.proposals ?? [])
        .find((p) => p.proposal_id === 'prop_zombie_failed')
      expect(found?.status).toBe('failed')
    })
    const proposals = useAgentChatStore
      .getState()
      .messages.flatMap((m) => m.proposals ?? [])
    const failedCard = proposals.find(
      (p) => p.proposal_id === 'prop_zombie_failed'
    )
    expect(
      failedCard?.resolutionMessage + (failedCard?.errorMessage ?? '')
    ).toContain('Alpha')
    expect(failedCard?.alreadyResolved).not.toBe(true)

    const missingCard = proposals.find(
      (p) => p.proposal_id === 'prop_zombie_missing'
    )
    expect(
      missingCard?.status !== 'pending' || missingCard?.alreadyResolved === true
    ).toBe(true)
  })

  it('does not disable a brand-new pending card that arrived while session fetch was in flight', async () => {
    const staleCard = proposalFixture({
      proposal_id: 'prop_preexisting_stale',
      status: 'pending',
      clearEpoch: 0,
    })
    persistAgentMessages(
      window.localStorage,
      'u-1',
      [
        {
          id: 'bot-old',
          role: 'bot',
          text: 'Old',
          time: '12:00',
          proposals: [staleCard],
        },
      ],
      { clearEpoch: 0 }
    )
    let resolveSession:
      | ((value: {
          session_version: number
          channel: string
          tasks: never[]
          pending_proposals: []
          recent_proposals: []
        }) => void)
      | undefined
    const sessionPromise = new Promise<{
      session_version: number
      channel: string
      tasks: never[]
      pending_proposals: []
      recent_proposals: []
    }>((resolve) => {
      resolveSession = resolve
    })
    vi.mocked(api.getAgentSession).mockImplementationOnce(
      () => sessionPromise as never
    )

    renderChat()
    // Simulate an SSE card arriving AFTER the session request started.
    const freshCard = proposalFixture({
      proposal_id: 'prop_arrived_during_fetch',
      status: 'pending',
      clearEpoch: 0,
    })
    act(() => {
      useAgentChatStore.setState({
        messages: [
          ...useAgentChatStore.getState().messages,
          {
            id: 'bot-live-new',
            role: 'bot',
            text: 'New',
            time: '12:01',
            proposals: [freshCard],
          },
        ],
      })
    })

    await act(async () => {
      resolveSession?.({
        session_version: 0,
        channel: 'web',
        tasks: [],
        pending_proposals: [],
        recent_proposals: [],
      })
      await sessionPromise
    })

    await waitFor(() => {
      const all = useAgentChatStore
        .getState()
        .messages.flatMap((m) => m.proposals ?? [])
      const pre = all.find((p) => p.proposal_id === 'prop_preexisting_stale')
      expect(pre?.alreadyResolved).toBe(true)
    })
    const all = useAgentChatStore
      .getState()
      .messages.flatMap((m) => m.proposals ?? [])
    const fresh = all.find((p) => p.proposal_id === 'prop_arrived_during_fetch')
    expect(fresh?.status).toBe('pending')
    expect(fresh?.alreadyResolved ?? false).toBe(false)
  })

  it('does not downgrade a card confirmed while session fetch was in flight back to pending', async () => {
    const card = proposalFixture({
      proposal_id: 'prop_confirm_inflight',
      status: 'pending',
      clearEpoch: 0,
    })
    persistAgentMessages(
      window.localStorage,
      'u-1',
      [
        {
          id: 'bot-c',
          role: 'bot',
          text: 'Confirm',
          time: '12:00',
          proposals: [card],
        },
      ],
      { clearEpoch: 0 }
    )
    let resolveSession:
      | ((value: {
          session_version: number
          channel: string
          tasks: never[]
          pending_proposals: ReturnType<typeof wireProposal>[]
          recent_proposals: ReturnType<typeof wireProposal>[]
        }) => void)
      | undefined
    const sessionPromise = new Promise<{
      session_version: number
      channel: string
      tasks: never[]
      pending_proposals: ReturnType<typeof wireProposal>[]
      recent_proposals: ReturnType<typeof wireProposal>[]
    }>((resolve) => {
      resolveSession = resolve
    })
    vi.mocked(api.getAgentSession).mockImplementationOnce(
      () => sessionPromise as never
    )
    vi.mocked(api.confirmAgentProposal).mockResolvedValueOnce({
      proposal_id: 'prop_confirm_inflight',
      status: 'confirmed',
      action_kind: 'strategy.update',
      option: 'confirm',
      message: 'Started and confirmed.',
      operation_id: 'op_c1',
      stage: 'running',
    })

    const { result } = renderChat()
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })
    expect(firstProposal().status).toBe('confirmed')

    await act(async () => {
      resolveSession?.({
        session_version: 0,
        channel: 'web',
        tasks: [],
        pending_proposals: [wireProposal('prop_confirm_inflight', { status: 'pending' })],
        recent_proposals: [wireProposal('prop_confirm_inflight', { status: 'pending' })],
      })
      await sessionPromise
    })
    // Give hydrate .then() a tick to apply if scheduled.
    await act(async () => {
      await Promise.resolve()
    })

    expect(firstProposal().status).toBe('confirmed')
    expect(firstProposal().resolutionMessage).toBe('Started and confirmed.')
  })

  it('marks card failed for HANDOVER_REQUIRED 409 when response carries failed proposal', async () => {
    const { result } = renderChat()
    const card = proposalFixture({
      proposal_id: 'prop_handover_card',
      action_kind: 'trader.start',
      status: 'pending',
    })
    seedProposal(card)
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        '账户存在持仓，需要先确认持仓交接后再启动。',
        409,
        'HANDOVER_REQUIRED',
        wireProposal('prop_handover_card', {
          action_kind: 'trader.start',
          status: 'failed',
        })
      )
    )
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })
    expect(firstProposal().status).toBe('failed')
    expect(firstProposal().resolutionMessage).toContain('持仓')
  })
})
