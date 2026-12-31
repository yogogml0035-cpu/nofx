import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import { AgentApiError } from '../../lib/api/agent'
import { useAgentChatStore } from '../../stores/agentChatStore'
import type {
  ActionProposal,
  AIModel,
  AskNofxiPayload,
  MessageActionProposal,
  ProposalOption,
} from '../../types'
import type { AgentTaskStreamFrame } from '../../types/agent'
import { useCopilotChat } from './useCopilotChat'
import { ActionProposalCard } from './ActionProposalCard'
import {
  buildProposalResolvedPatch,
  mergeStreamProposals,
} from './copilotStream'
import { formatProposalCardReason, formatProposalOutcomeMessage, formatProposalReason } from './proposalV2Labels'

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
    getStartContext: vi.fn(),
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
    target_name: 'Momentum',
    warnings: [],
    params: {},
    diff: [],
    affected_traders: [],
    options: [
      { key: 'confirm', style: 'primary' },
      { key: 'cancel', style: 'secondary' },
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
    target_name: `Strategy ${proposalId}`,
    warnings: [],
    params: {},
    diff: [],
    affected_traders: [],
    options: [
      { key: 'confirm', style: 'primary' },
      { key: 'cancel', style: 'secondary' },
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
  vi.mocked(api.getStartContext).mockReset()
  vi.mocked(api.getStartContext).mockResolvedValue({
    trader_id: 'tr-alpha',
    positions: [],
  } as never)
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
      warnings: [{ code: 'initial_balance_reset', params: {} }],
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
      resolutionWarnings: [{ code: 'initial_balance_reset', params: {} }],
      alreadyProcessed: true,
    })
    expect(firstProposal()).not.toHaveProperty('resolutionMessage')
    expect(formatProposalOutcomeMessage(firstProposal(), 'en')).toBe('Strategy updated.')
    expect(firstProposal().alreadyResolved).not.toBe(true)
  })

  it('marks a 409 PROPOSAL_STALE card as stale instead of already resolved', async () => {
    const { result } = renderChat()
    const proposal = proposalFixture()
    seedProposal(proposal)
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError('Request failed (409)', 409, 'PROPOSAL_STALE', undefined, {})
    )

    await act(async () => {
      await result.current.handleResolveProposal(proposal, proposal.options[0])
    })

    expect(firstProposal()).toMatchObject({
      status: 'superseded',
      stale: true,
      errorCode: 'PROPOSAL_STALE',
    })
    expect(formatProposalCardReason(firstProposal(), 'en')).toContain('Review the refreshed card')
    expect(firstProposal().alreadyResolved).not.toBe(true)
  })

  it('keeps a 409 PROPOSAL_ALREADY_RESOLVED card resolved', async () => {
    const { result } = renderChat()
    const proposal = proposalFixture()
    seedProposal(proposal)
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError('Request failed (409)', 409, 'PROPOSAL_ALREADY_RESOLVED', undefined, {})
    )

    await act(async () => {
      await result.current.handleResolveProposal(proposal, proposal.options[0])
    })

    expect(firstProposal()).toMatchObject({
      alreadyResolved: true,
      errorCode: 'PROPOSAL_ALREADY_RESOLVED',
    })
    expect(formatProposalCardReason(firstProposal(), 'en')).toContain('already been resolved')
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
        wireProposal('prop_1', { target_name: 'Refreshed prop_1' }),
        wireProposal('prop_2', { target_name: 'New prop_2' }),
      ],
    })

    renderChat()

    await waitFor(() => {
      expect(proposalsById('prop_1')).toHaveLength(1)
      expect(proposalsById('prop_2')).toHaveLength(1)
    })
    expect(proposalsById('prop_1')[0]).toMatchObject({
      proposal_id: 'prop_1',
      target_name: 'Refreshed prop_1',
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
      target_name: 'Momentum v2',
      object_version: 8,
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        'Request failed (409)',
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
      target_name: 'Momentum v2',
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
      new AgentApiError('Request failed (400)', 400, 'PROPOSAL_INVALID_OPTION')
    )

    await act(async () => {
      await result.current.handleResolveProposal(invalidProposal, {
        key: 'bogus',
      })
    })
    expect(firstProposal().errorCode).toBe('PROPOSAL_INVALID_OPTION')
    expect(firstProposal().status).toBe('pending')
    expect(formatProposalCardReason(firstProposal(), 'en')).toContain('Ask NOFXi again')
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

    vi.mocked(api.confirmAgentProposal).mockResolvedValueOnce({
      proposal_id: 'prop_grid_stop',
      status: 'confirmed',
      action_kind: 'trader.stop',
      option: 'confirm',
      warnings: [{ code: 'in_flight_order_stop', params: {} }],
      operation_id: 'op-grid-77',
      stage: 'succeeded',
      result: {
        object_id: 'tr-grid-1',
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
    expect(formatProposalOutcomeMessage(firstProposal(), 'en')).toContain(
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
    expect(formatProposalOutcomeMessage(firstProposal(), 'en')).toContain(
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
    const { result: noUserSession } = renderChat()
    act(() => noUserSession.current.selectModel('zeta'))
    expect(noUserSession.current.selectedModelId).toBe('zeta')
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

  it('prefills draft target without network requests and never auto-sends when model becomes usable or language changes', async () => {
    const onFocusInput = vi.fn()
    const ask: AskNofxiPayload = {
      prompt: 'Why no entries?',
      target: {
        traderId: 'tr-alpha',
        traderName: 'Alpha',
        symbol: 'ETHUSDT',
        side: 'short',
        positionRef: {
          position_side: 'short',
          lifecycle_id: 'lc-eth-1',
          revision: 4,
        },
      },
    }
    const { result, rerender } = renderChat({
      models: [],
      modelsState: 'loaded',
      pendingAsk: ask,
      onFocusInput,
    })

    await waitFor(() =>
      expect(result.current.draftText).toBe('Why no entries?')
    )
    await waitFor(() =>
      expect(result.current.draftTarget?.traderId).toBe('tr-alpha')
    )
    expect(api.createAgentTask).not.toHaveBeenCalled()

    rerender({ models: [alpha], pendingAsk: { ...ask } })
    rerender({ models: [alpha], language: 'zh', pendingAsk: null })
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 30))
    })
    expect(api.createAgentTask).not.toHaveBeenCalled()
    expect(result.current.draftText).toBe('Why no entries?')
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
    await waitFor(() => expect(result.current.clearError).toBe(formatProposalReason('PROPOSAL_INTERNAL_ERROR', undefined, 'en')))
    expect(result.current.clearError).not.toContain('server down')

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
        new AgentApiError('Request failed (409)', 409, 'SESSION_EXPIRED', undefined, {})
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
        formatProposalReason('SESSION_EXPIRED', {}, 'en')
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
        formatProposalReason('SESSION_EXPIRED', {}, 'en')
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
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: 'Alpha' },
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError('Request failed (409)', 409, 'ACCOUNT_BUSY', failedWire, {
        occupant_name: 'Alpha',
      })
    )

    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })

    expect(firstProposal().status).toBe('failed')
    expect(firstProposal().errorCode).toBe('ACCOUNT_BUSY')
    expect(formatProposalCardReason(firstProposal(), 'en')).toContain('Alpha')
    expect(formatProposalCardReason(firstProposal(), 'zh')).toContain('Alpha')
  })

  it('moves card to failed terminal status on PROPOSAL_EXECUTION_FAILED 500 with failed proposal', async () => {
    const { result } = renderChat()
    const card = proposalFixture({
      proposal_id: 'prop_exec_failed_with_card',
      action_kind: 'trader.start',
      status: 'pending',
    })
    seedProposal(card)
    const failedWire = wireProposal('prop_exec_failed_with_card', {
      action_kind: 'trader.start',
      status: 'failed',
      code: 'PROPOSAL_EXECUTION_FAILED',
      params: { reason_key: 'start_failed' },
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError(
        'Request failed (500)',
        500,
        'PROPOSAL_EXECUTION_FAILED',
        failedWire,
        { reason_key: 'start_failed' }
      )
    )

    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })

    expect(firstProposal().status).toBe('failed')
    expect(firstProposal().errorCode).toBe('PROPOSAL_EXECUTION_FAILED')
    expect(formatProposalCardReason(firstProposal(), 'en')).toContain(
      'Starting the trader failed'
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
    vi.mocked(api.confirmAgentProposal).mockRejectedValue(
      new AgentApiError('Request failed (500)', 500, 'PROPOSAL_EXECUTION_FAILED')
    )

    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })

    expect(firstProposal().status).toBe('pending')
    expect(firstProposal().errorCode).toBe('PROPOSAL_EXECUTION_FAILED')
    expect(firstProposal().reconcileRequired).toBe(true)
    expect(formatProposalCardReason(firstProposal(), 'en').length).toBeGreaterThan(0)

    await act(async () => {
      await result.current.handleResolveProposal(firstProposal(), firstProposal().options[0])
    })
    expect(api.confirmAgentProposal).toHaveBeenCalledTimes(1)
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
    const serverFailed = wireProposal('prop_zombie_failed', {
      status: 'failed',
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: 'Alpha' },
    })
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
    expect(formatProposalCardReason(failedCard!, 'zh')).toContain('Alpha')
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
    await act(async () => {
      await Promise.resolve()
    })

    expect(firstProposal().status).toBe('confirmed')
    expect(firstProposal().resolvedOption).toBe('confirm')
    expect(firstProposal().stage).toBe('running')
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
        'Request failed (409)',
        409,
        'HANDOVER_REQUIRED',
        wireProposal('prop_handover_card', {
          action_kind: 'trader.start',
          status: 'failed',
          code: 'HANDOVER_REQUIRED',
        })
      )
    )
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })
    expect(firstProposal().status).toBe('failed')
    expect(formatProposalCardReason(firstProposal(), 'zh')).toContain('持仓')
  })
})

function LiveCardFromStore(props: {
  proposalId: string
  language?: 'zh' | 'en'
  onResolve: (
    proposal: MessageActionProposal,
    option: ProposalOption,
    targetTraderId?: string
  ) => Promise<void>
  onRecheck?: (proposal: MessageActionProposal) => void
}) {
  const proposal = useAgentChatStore((s) =>
    s.messages
      .flatMap((m) => m.proposals ?? [])
      .find((p) => p.proposal_id === props.proposalId)
  )
  if (!proposal) return <div data-testid="live-card-absent" />
  return (
    <ActionProposalCard
      proposal={proposal}
      focusContext={focus}
      language={props.language ?? 'zh'}
      onResolve={props.onResolve}
      onRecheckProposal={props.onRecheck}
    />
  )
}

function getRecheck(
  chat: ReturnType<typeof useCopilotChat>
): (p: MessageActionProposal) => Promise<void> {
  const fn = (
    chat as unknown as {
      handleRecheckProposal?: (p: MessageActionProposal) => Promise<void>
    }
  ).handleRecheckProposal
  expect(fn).toBeTypeOf('function')
  return fn!
}

describe('T10 AC-03 bare PROPOSAL_EXECUTION_FAILED lock and handleRecheckProposal', () => {
  async function mountHydrated() {
    const hook = renderChat()
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))
    vi.mocked(api.getAgentSession).mockClear()
    return hook
  }

  it.each([500, 409])(
    'bare PROPOSAL_EXECUTION_FAILED HTTP %i without proposal keeps status, locks, blocks stale snapshot resubmits, and renders Recheck plus Details',
    async (httpStatus) => {
      const { result } = await mountHydrated()
      const card = proposalFixture({
        proposal_id: `prop_bare_${httpStatus}`,
        action_kind: 'trader.start',
        status: 'pending',
        session_generation: 0,
        options: [{ key: 'confirm' }, { key: 'cancel' }],
      })
      seedProposal(card)
      const serverPending = wireProposal(card.proposal_id, {
        action_kind: 'trader.start',
        target_name: card.target_name,
        status: 'pending',
        session_generation: 0,
        expires_at: card.expires_at,
      })
      vi.mocked(api.getAgentSession).mockResolvedValue({
        session_version: 0,
        channel: 'web',
        tasks: [],
        pending_proposals: [serverPending],
        recent_proposals: [],
      })
      vi.mocked(api.confirmAgentProposal).mockRejectedValue(
        new AgentApiError(
          'start failed: gate refused',
          httpStatus,
          'PROPOSAL_EXECUTION_FAILED',
          undefined,
          {},
          httpStatus === 500 ? 'op_bare_500' : undefined
        )
      )

      render(
        <LiveCardFromStore
          proposalId={card.proposal_id}
          language="zh"
          onResolve={result.current.handleResolveProposal}
          onRecheck={result.current.handleRecheckProposal}
        />
      )
      fireEvent.click(screen.getByRole('button', { name: '确认执行' }))
      await waitFor(() => expect(firstProposal().reconcileRequired).toBe(true))

      expect(firstProposal().status).toBe('pending')
      expect(firstProposal().alreadyResolved ?? false).toBe(false)
      expect(firstProposal().errorCode).toBe('PROPOSAL_EXECUTION_FAILED')
      expect(screen.getByTestId('proposal-status-badge')).toHaveTextContent('待确认')
      expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
      expect(screen.queryByRole('button', { name: '取消' })).toBeNull()
      expect(screen.queryByTestId('proposal-countdown')).toBeNull()
      expect(document.body.textContent).not.toContain('start failed: gate refused')
      expect(screen.getByRole('button', { name: '重新核对' })).toBeInTheDocument()
      expect(screen.getByRole('button', { name: '详情' })).toBeInTheDocument()

      await act(async () => {
        await result.current.handleResolveProposal(
          card,
          card.options[0]
        )
        await result.current.handleResolveProposal(
          firstProposal(),
          firstProposal().options[0]
        )
      })
      expect(api.confirmAgentProposal).toHaveBeenCalledTimes(1)
    }
  )

  it('bare PROPOSAL_EXECUTION_FAILED with reason_key renders safe localized reason while keeping lock', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture({ session_generation: 0 })
    seedProposal(card)
    vi.mocked(api.getAgentSession).mockResolvedValue({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [
        wireProposal(card.proposal_id, { status: 'pending', session_generation: 0 }),
      ],
      recent_proposals: [],
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError('raw upstream', 409, 'PROPOSAL_EXECUTION_FAILED', undefined, {
        reason_key: 'model_disabled',
      })
    )
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })
    expect(firstProposal().status).toBe('pending')
    expect(firstProposal().reconcileRequired).toBe(true)
    render(
      <ActionProposalCard
        proposal={firstProposal()}
        focusContext={focus}
        language="zh"
        onResolve={vi.fn()}
        onRecheckProposal={vi.fn()}
      />
    )
    expect(screen.getByRole('alert').textContent).toContain('模型当前已停用')
    expect(screen.getByRole('alert').textContent).not.toContain('raw upstream')
    expect(screen.getByRole('button', { name: '重新核对' })).toBeInTheDocument()
  })

  it('blocks stale pending snapshot handleResolveProposal after reconcileRequired lock without DOM dependency', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture({
      session_generation: 0,
      options: [{ key: 'confirm' }, { key: 'cancel' }],
    })
    seedProposal(card)
    vi.mocked(api.getAgentSession).mockResolvedValue({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [
        wireProposal(card.proposal_id, {
          status: 'pending',
          session_generation: 0,
          expires_at: card.expires_at,
        }),
      ],
      recent_proposals: [],
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValue(
      new AgentApiError(
        'start failed: gate refused',
        409,
        'PROPOSAL_EXECUTION_FAILED',
        undefined,
        {}
      )
    )
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })
    expect(firstProposal().reconcileRequired).toBe(true)
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
      await result.current.handleResolveProposal(
        firstProposal(),
        firstProposal().options[0]
      )
    })
    expect(api.confirmAgentProposal).toHaveBeenCalledTimes(1)
  })

  it('pure network error without code sets hasLocalError and reconcileRequired without safe code so no Details renders', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture()
    seedProposal(card)
    vi.mocked(api.getAgentSession).mockRejectedValue(new Error('offline'))
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new Error('TypeError: fetch failed')
    )
    await act(async () => {
      await result.current.handleResolveProposal(card, card.options[0])
    })
    const got = firstProposal()
    expect(got.status).toBe('pending')
    expect(got.hasLocalError).toBe(true)
    expect(got.reconcileRequired).toBe(true)
    expect(got.errorCode ?? '').toBe('')
    render(
      <ActionProposalCard
        proposal={got}
        focusContext={focus}
        language="zh"
        onResolve={vi.fn()}
        onRecheckProposal={vi.fn()}
      />
    )
    expect(screen.getByRole('alert').textContent).toMatch(/未确认|核对/)
    expect(screen.queryByRole('button', { name: /^(详情|Details)$/ })).toBeNull()
    expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
  })

  it('handleRecheckProposal branch 1: server pending unexpired unlocks with exact expires_at and fresh versions then confirm succeeds', async () => {
    const { result } = await mountHydrated()
    const originalExpiry = new Date(Date.now() + 200_000).toISOString()
    const card = proposalFixture({
      proposal_id: 'prop_recheck_unlock',
      session_generation: 0,
      expires_at: originalExpiry,
      options: [{ key: 'confirm' }, { key: 'cancel' }],
    })
    seedProposal({
      ...card,
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
      reasonParams: {},
    })

    const sp = wireProposal(card.proposal_id, {
      target_name: '服务端最新策略名',
      status: 'pending',
      session_generation: 3,
      object_version: 9,
      expires_at: originalExpiry,
      options: [{ key: 'confirm', style: 'primary' }, { key: 'cancel' }],
    })
    vi.mocked(api.getAgentSession).mockResolvedValue({
      session_version: 3,
      channel: 'web',
      tasks: [],
      pending_proposals: [sp],
      recent_proposals: [],
    })
    vi.mocked(api.confirmAgentProposal).mockResolvedValueOnce({
      proposal_id: card.proposal_id,
      status: 'confirmed',
      action_kind: card.action_kind,
      option: 'confirm',
      stage: 'saved',
    })

    render(
      <LiveCardFromStore
        proposalId={card.proposal_id}
        language="zh"
        onResolve={result.current.handleResolveProposal}
        onRecheck={result.current.handleRecheckProposal}
      />
    )
    expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
    expect(screen.getByRole('button', { name: '重新核对' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: '重新核对' }))
    await screen.findByRole('button', { name: '确认执行' })

    expect(api.getAgentSession).toHaveBeenCalledTimes(1)
    expect(api.confirmAgentProposal).not.toHaveBeenCalled()
    expect(api.createAgentTask).not.toHaveBeenCalled()
    const got = firstProposal()
    expect(got.reconcileRequired).toBe(false)
    expect(got.errorCode).toBeUndefined()
    expect(got.recheckNotice).toBeUndefined()
    expect(got.rechecking ?? false).toBe(false)
    expect(got.expires_at).toBe(originalExpiry)
    const remainMs = Date.parse(got.expires_at) - Date.now()
    expect(remainMs).toBeGreaterThan(185_000)
    expect(remainMs).toBeLessThan(205_000)
    expect(got.object_version).toBe(9)
    expect(got.session_generation).toBe(3)
    expect(got.target_name).toBe('服务端最新策略名')
    expect(screen.getByTestId('proposal-countdown')).toBeInTheDocument()
    expect(screen.getByTestId('proposal-countdown').textContent).not.toContain('5 分 0 秒')

    fireEvent.click(screen.getByRole('button', { name: '确认执行' }))
    await waitFor(() => expect(firstProposal().status).toBe('confirmed'))
    expect(api.confirmAgentProposal).toHaveBeenCalledTimes(1)
    expect(api.confirmAgentProposal).toHaveBeenCalledWith(
      card.proposal_id,
      expect.objectContaining({
        option: 'confirm',
        session_version: 3,
      }),
      expect.any(Object)
    )
  })

  it('handleRecheckProposal branch 1b: server pending but already expired transitions to local expired without unlocking buttons', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture({ proposal_id: 'prop_recheck_expired' })
    seedProposal({
      ...card,
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
    })
    const sp = wireProposal(card.proposal_id, {
      status: 'pending',
      expires_at: new Date(Date.now() - 10_000).toISOString(),
    })
    vi.mocked(api.getAgentSession).mockResolvedValue({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [sp],
      recent_proposals: [],
    })
    await act(async () => {
      await getRecheck(result.current)(firstProposal())
    })
    expect(firstProposal().status).toBe('expired')
    expect(firstProposal().reconcileRequired).toBe(false)
    render(
      <ActionProposalCard
        proposal={firstProposal()}
        focusContext={focus}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
    expect(screen.queryByTestId('proposal-countdown')).toBeNull()
  })

  it.each([
    ['failed', 'ACCOUNT_BUSY'],
    ['confirmed', undefined],
  ] as const)(
    'handleRecheckProposal branch 2: server authoritative %s settles card and clears lock',
    async (serverStatus, serverCode) => {
      const { result } = await mountHydrated()
      const card = proposalFixture({
        proposal_id: `prop_recheck_${serverStatus}`,
        action_kind: serverStatus === 'confirmed' ? 'trade.execute' : 'trader.start',
        target_name: 'ETHUSDT',
      })
      seedProposal({
        ...card,
        reconcileRequired: true,
        errorCode: 'PROPOSAL_EXECUTION_FAILED',
      })
      const sp = wireProposal(card.proposal_id, {
        action_kind: card.action_kind,
        status: serverStatus,
        code: serverCode,
        params: serverCode === 'ACCOUNT_BUSY' ? { occupant_name: '长线' } : {},
        result:
          serverStatus === 'confirmed'
            ? {
                stage: 'pending_verification',
                filled_quantity: 0.25,
                operation_id: 'op-sp-conf',
              }
            : {
                stage: 'failed',
                operation_id: 'op-sp-fail',
              },
      })
      vi.mocked(api.getAgentSession).mockResolvedValue({
        session_version: 0,
        channel: 'web',
        tasks: [],
        pending_proposals: [],
        recent_proposals: [sp],
      })

      render(
        <LiveCardFromStore
          proposalId={card.proposal_id}
          language="zh"
          onResolve={result.current.handleResolveProposal}
          onRecheck={result.current.handleRecheckProposal}
        />
      )
      await act(async () => {
        await getRecheck(result.current)(firstProposal())
      })
      const got = firstProposal()
      expect(got.status).toBe(serverStatus)
      expect(got.reconcileRequired).toBe(false)
      expect(got.alreadyResolved ?? false).toBe(false)
      expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
      expect(screen.queryByTestId('proposal-countdown')).toBeNull()
      expect(screen.queryByRole('button', { name: '重新核对' })).toBeNull()

      if (serverStatus === 'failed') {
        expect(got.errorCode).toBe('ACCOUNT_BUSY')
        expect(screen.getByTestId('proposal-status-badge')).toHaveTextContent('失败')
        expect(document.body.textContent).toContain('长线')
        fireEvent.click(screen.getByRole('button', { name: '详情' }))
        expect(document.body.textContent).toContain('ACCOUNT_BUSY')
      } else {
        expect(got.errorCode).toBeUndefined()
        expect(got.stage).toBe('pending_verification')
        expect(screen.getByTestId('proposal-status-badge')).toHaveTextContent('已确认')
        expect(screen.getByTestId('proposal-outcome-banner').textContent).toContain('结果待核实')
        expect(screen.getByTestId('proposal-outcome-banner').textContent).toContain('0.25')
        expect(screen.queryByRole('button', { name: /^(详情|Details)$/ })).toBeNull()
      }
    }
  )

  it('handleRecheckProposal branch 3: missing from both session lists keeps status, lock, errorCode and adds not_found notice', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture({ proposal_id: 'prop_recheck_missing' })
    seedProposal({
      ...card,
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
      reasonParams: {},
    })
    vi.mocked(api.getAgentSession).mockResolvedValue({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [],
      recent_proposals: [],
    })

    render(
      <LiveCardFromStore
        proposalId={card.proposal_id}
        language="zh"
        onResolve={result.current.handleResolveProposal}
        onRecheck={result.current.handleRecheckProposal}
      />
    )
    fireEvent.click(screen.getByRole('button', { name: '重新核对' }))
    await waitFor(() =>
      expect(firstProposal().recheckNotice).toBe('not_found')
    )
    const got = firstProposal()
    expect(got.status).toBe('pending')
    expect(got.reconcileRequired).toBe(true)
    expect(got.errorCode).toBe('PROPOSAL_EXECUTION_FAILED')
    expect(got.rechecking ?? false).toBe(false)
    expect(screen.getByTestId('proposal-status-badge')).toHaveTextContent('待确认')
    expect(document.body.textContent).toContain('暂未核实到原卡状态')
    expect(screen.getByRole('button', { name: '重新核对' })).toBeEnabled()
    expect(screen.getByRole('button', { name: '详情' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
    expect(screen.queryByTestId('proposal-countdown')).toBeNull()

    await act(async () => {
      await result.current.handleResolveProposal(got, got.options[0])
      await result.current.handleResolveProposal(card, card.options[0])
    })
    expect(api.confirmAgentProposal).not.toHaveBeenCalled()
    expect(api.createAgentTask).not.toHaveBeenCalled()
  })

  it('handleRecheckProposal branch 4: getAgentSession rejection keeps lock and allows retry to succeed later', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture({ proposal_id: 'prop_recheck_fail' })
    seedProposal({
      ...card,
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
    })
    vi.mocked(api.getAgentSession).mockRejectedValueOnce(new Error('network down'))

    render(
      <LiveCardFromStore
        proposalId={card.proposal_id}
        language="en"
        onResolve={result.current.handleResolveProposal}
        onRecheck={result.current.handleRecheckProposal}
      />
    )
    fireEvent.click(screen.getByRole('button', { name: 'Re-check' }))
    await waitFor(() => expect(firstProposal().recheckNotice).toBe('failed'))
    expect(firstProposal().status).toBe('pending')
    expect(firstProposal().reconcileRequired).toBe(true)
    expect(firstProposal().errorCode).toBe('PROPOSAL_EXECUTION_FAILED')
    expect(document.body.textContent).toContain('Re-check failed')
    expect(screen.getByRole('button', { name: 'Re-check' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Details' })).toBeInTheDocument()

    const sp = wireProposal(card.proposal_id, {
      status: 'pending',
      session_generation: 0,
      expires_at: card.expires_at,
    })
    vi.mocked(api.getAgentSession).mockResolvedValueOnce({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [sp],
      recent_proposals: [],
    })
    fireEvent.click(screen.getByRole('button', { name: 'Re-check' }))
    await screen.findByRole('button', { name: 'Confirm' })
    expect(firstProposal().reconcileRequired).toBe(false)
    expect(api.confirmAgentProposal).not.toHaveBeenCalled()
  })

  it('handleRecheckProposal branch 5: clearing chat while getAgentSession in flight discards late response and never revives card', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture({ proposal_id: 'prop_recheck_clear_race' })
    seedProposal({
      ...card,
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
    })
    let resolveSession:
      | ((value: {
          session_version: number
          channel: string
          tasks: never[]
          pending_proposals: ReturnType<typeof wireProposal>[]
          recent_proposals: ReturnType<typeof wireProposal>[]
        }) => void)
      | undefined
    const hanging = new Promise<{
      session_version: number
      channel: string
      tasks: never[]
      pending_proposals: ReturnType<typeof wireProposal>[]
      recent_proposals: ReturnType<typeof wireProposal>[]
    }>((resolve) => {
      resolveSession = resolve
    })
    vi.mocked(api.getAgentSession).mockImplementationOnce(() => hanging as never)

    render(
      <LiveCardFromStore
        proposalId={card.proposal_id}
        language="zh"
        onResolve={result.current.handleResolveProposal}
        onRecheck={result.current.handleRecheckProposal}
      />
    )
    fireEvent.click(screen.getByRole('button', { name: '重新核对' }))
    await waitFor(() => expect(firstProposal().rechecking).toBe(true))
    expect(api.getAgentSession).toHaveBeenCalledTimes(1)

    act(() => {
      result.current.handleClearChat()
    })
    expect(useAgentChatStore.getState().messages).toHaveLength(0)

    const sp = wireProposal(card.proposal_id, { status: 'pending' })
    await act(async () => {
      resolveSession?.({
        session_version: 0,
        channel: 'web',
        tasks: [],
        pending_proposals: [sp],
        recent_proposals: [sp],
      })
      await hanging
      await Promise.resolve()
    })
    const found = useAgentChatStore
      .getState()
      .messages.flatMap((m) => m.proposals ?? [])
      .filter((p) => p.proposal_id === card.proposal_id)
    expect(found).toHaveLength(0)
    expect(screen.getByTestId('live-card-absent')).toBeInTheDocument()
  })

  it('handleRecheckProposal ignores concurrent reentry while one recheck is in flight', async () => {
    const { result } = await mountHydrated()
    const card = proposalFixture({ proposal_id: 'prop_recheck_reentry' })
    seedProposal({ ...card, reconcileRequired: true })
    let resolveSession: ((v: unknown) => void) | undefined
    vi.mocked(api.getAgentSession).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveSession = resolve
        }) as never
    )
    const fn = getRecheck(result.current)
    let p1: Promise<void> | undefined
    await act(async () => {
      p1 = fn(firstProposal())
      await fn(firstProposal())
    })
    expect(api.getAgentSession).toHaveBeenCalledTimes(1)
    await act(async () => {
      resolveSession?.({
        session_version: 0,
        channel: 'web',
        tasks: [],
        pending_proposals: [],
        recent_proposals: [],
      })
      await p1
    })
    expect(firstProposal().rechecking ?? false).toBe(false)
  })

  it('mergeStreamProposals keeps local reconcileRequired on pending stream snapshots and failed authoritative patch settles', () => {
    const locked = proposalFixture({
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
      reasonParams: {},
    })
    const streamPending = proposalFixture({ status: 'pending' })
    const mergedPending = mergeStreamProposals([streamPending], [locked])
    expect(mergedPending[0].reconcileRequired).toBe(true)
    expect(mergedPending[0].errorCode).toBe('PROPOSAL_EXECUTION_FAILED')

    const failedPatch = buildProposalResolvedPatch({
      proposal_id: locked.proposal_id,
      status: 'failed',
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: '长线' },
      result: { stage: 'failed', operation_id: 'op-auth-f' },
    })
    const streamFailed = { ...streamPending, ...failedPatch }
    const mergedFailed = mergeStreamProposals([streamFailed], [locked])
    expect(mergedFailed[0].status).toBe('failed')
    expect(mergedFailed[0].reconcileRequired).toBe(false)
    expect(mergedFailed[0].errorCode).toBe('ACCOUNT_BUSY')
  })

  it('authoritative action_proposal_resolved SSE confirmed event clears local reconcileRequired and errorCode', async () => {
    const card = proposalFixture({ proposal_id: 'prop_sse_authority' })
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, onFrame }) => {
        const payload = JSON.stringify({
          proposal_id: card.proposal_id,
          action_kind: card.action_kind,
          status: 'confirmed',
          option: 'confirm',
          operation_id: 'op-sse-1',
          stage: 'saved',
          result: { stage: 'saved', operation_id: 'op-sse-1' },
        })
        onFrame({
          type: 'event',
          session_version: 0,
          event: {
            task_id: taskId,
            seq: 1,
            attempt: 1,
            source_seq: 1,
            type: 'action_proposal_resolved',
            payload,
            size_bytes: payload.length,
            created_at: '2027-01-01T00:00:01Z',
          },
        })
        onFrame({
          type: 'terminal',
          task_id: taskId,
          session_version: 0,
          seq: 2,
          state: 'completed',
          terminal_committed_at: '2027-01-01T00:00:02Z',
        })
      }
    )
    const { result } = await mountHydrated()
    seedProposal({
      ...card,
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
    })
    await act(async () => {
      await result.current.sendMessage('check original card')
    })
    await waitFor(() => expect(firstProposal().status).toBe('confirmed'))
    const got = firstProposal()
    expect(got.reconcileRequired).toBe(false)
    expect(got.errorCode).toBeUndefined()
    expect(got.operationId).toBe('op-sse-1')
  })
})
