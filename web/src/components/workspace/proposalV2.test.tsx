import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { ActionProposalCard } from './ActionProposalCard'
import { ToolTraceBar } from './ToolTraceBar'
import { useCopilotChat } from './useCopilotChat'
import { AgentApiError, parseActionProposal } from '../../lib/api/agent'
import { useAgentChatStore } from '../../stores/agentChatStore'
import { t } from '../../i18n/translations'
import {
  FIELD_LABEL_KEYS,
  formatCardDiffFieldLabel,
  formatCardDiffValue,
} from './proposalV2Labels'
import type { ActionProposal, MessageActionProposal, ProposalWarning } from '../../types'

const h = vi.hoisted(() => ({
  user: { id: 'u-1', email: 'a@b.c' } as { id: string; email: string } | null,
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ user: h.user, token: h.user ? 'tok' : null, isLoading: false, logout: vi.fn() }),
}))

vi.mock('../../lib/api', () => ({
  api: {
    getStopContext: vi.fn(),
    getStopOperation: vi.fn(),
    getAgentSession: vi.fn(),
    createAgentTask: vi.fn(),
    subscribeAgentTaskEvents: vi.fn(),
    getAgentTaskEvents: vi.fn(),
    confirmAgentProposal: vi.fn(),
    cancelAgentProposal: vi.fn(),
    clearAgentSession: vi.fn(),
    cancelAgentTask: vi.fn(),
  },
}))

import { api } from '../../lib/api'

const focus = { view_mode: 'trader' as const, trader_id: 'tr-1', trader_name: '短线Alpha' }

function cardV2(overrides: Record<string, unknown> = {}): MessageActionProposal {
  return {
    proposal_id: 'prop-ui-1',
    action_kind: 'trader.start',
    target_name: '短线Alpha',
    diff: [{ field: 'leverage', before: '3', after: '5' }],
    affected_traders: [],
    warnings: [{ code: 'create_does_not_start', params: {} }] as ProposalWarning[],
    options: [
      { key: 'confirm', style: 'primary' },
      { key: 'cancel', style: 'secondary' },
    ],
    expires_at: '2099-01-01T00:05:00Z',
    created_at: '2099-01-01T00:00:00Z',
    status: 'pending',
    channel: 'web',
    session_generation: 0,
    object_type: 'trader',
    object_id: 'tr-1',
    object_version: 1,
    risk: 'high',
    params: {},
    ...overrides,
  } as MessageActionProposal
}

beforeEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  h.user = { id: 'u-1', email: 'a@b.c' }
  useAgentChatStore.setState({
    activeUserId: undefined,
    messages: [],
    draftText: '',
    loading: false,
    hydrated: false,
    streamController: null,
  })
  vi.mocked(api.getStopContext).mockReset().mockRejectedValue(new Error('no preview'))
  vi.mocked(api.getStopOperation).mockReset()
  vi.mocked(api.getAgentSession).mockReset().mockResolvedValue({ session_version: 0, channel: 'web', tasks: [] })
  vi.mocked(api.createAgentTask).mockReset().mockResolvedValue({ task_id: 'task-1', state: 'queued', session_version: 0 })
  vi.mocked(api.subscribeAgentTaskEvents).mockReset().mockResolvedValue(undefined)
  vi.mocked(api.getAgentTaskEvents).mockReset()
  vi.mocked(api.confirmAgentProposal).mockReset()
  vi.mocked(api.cancelAgentProposal).mockReset()
  vi.mocked(api.clearAgentSession).mockReset().mockResolvedValue({ cleared: true, session_version: 1, cancelled_tasks: 0 })
})

describe('T08 ActionProposalCard minimal v2 consumer and C3 live language switch', () => {
  it('renders structured diff/warnings/options from v2 keys and switches zh->en with ZERO network calls', () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    const p = cardV2()
    const { rerender } = render(
      <ActionProposalCard proposal={p} focusContext={focus} language="zh" onResolve={vi.fn()} />
    )
    const card = screen.getByTestId('action-proposal-card-prop-ui-1')
    expect(card).toHaveTextContent('确认启动交易员')
    expect(card).toHaveTextContent('短线Alpha')
    expect(card).toHaveTextContent('杠杆')
    expect(card).toHaveTextContent('确认执行')
    expect(card.textContent).not.toContain('trader.start')

    rerender(
      <ActionProposalCard proposal={p} focusContext={focus} language="en" onResolve={vi.fn()} />
    )
    expect(card).toHaveTextContent('Confirm starting trader')
    expect(card).toHaveTextContent('短线Alpha')
    expect(card).toHaveTextContent('Leverage')
    expect(card).toHaveTextContent('Confirm')
    expect(p.expires_at).toBe('2099-01-01T00:05:00Z')
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('unknown status or unparseable status is non-actionable with zero buttons and zero expiry countdown', () => {
    expect(parseActionProposal(cardV2({ status: 'not-a-status' }))).toBeNull()
    const { rerender } = render(
      <ActionProposalCard
        proposal={cardV2({ status: 'not-a-status' } as never)}
        focusContext={focus}
        language="en"
        onResolve={vi.fn()}
      />
    )
    let card = screen.getByTestId('action-proposal-card-prop-ui-1')
    expect(within(card).queryAllByRole('button')).toHaveLength(0)
    expect(card).not.toHaveTextContent('Expires at')

    rerender(
      <ActionProposalCard
        proposal={cardV2({ status: 'pending', options: [{ key: 'mystery_option' }] } as never)}
        focusContext={focus}
        language="en"
        onResolve={vi.fn()}
      />
    )
    card = screen.getByTestId('action-proposal-card-prop-ui-1')
    expect(within(card).queryAllByRole('button')).toHaveLength(0)
  })

  it('A9 failed ACCOUNT_BUSY renders frozen occupant name in zh and en with no internal owner ID or stop advice', () => {
    const p = cardV2({
      status: 'failed',
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: '长线', with_positions: true },
      result: { code: 'ACCOUNT_BUSY', stage: 'failed', error: 'raw-ish legacy sentence' },
    })
    const { rerender } = render(
      <ActionProposalCard proposal={p} focusContext={focus} language="zh" onResolve={vi.fn()} />
    )
    const card = screen.getByTestId('action-proposal-card-prop-ui-1')
    expect(card).toHaveTextContent('长线')
    expect(card).toHaveTextContent('持仓')
    expect(card).not.toHaveTextContent('请先停止')
    expect(card).not.toHaveTextContent('raw-ish legacy sentence')
    expect(card.innerHTML).not.toContain('occupant_owner_user_id')
    expect(within(card).queryByRole('button', { name: /Confirm|确认|Cancel|取消/ })).toBeNull()
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    for (const b of within(card).queryAllByRole('button')) {
      expect(b).toHaveTextContent('详情')
    }
    expect(card).not.toHaveTextContent('Expires at')

    rerender(
      <ActionProposalCard proposal={p} focusContext={focus} language="en" onResolve={vi.fn()} />
    )
    expect(card).toHaveTextContent('长线')
    expect(card).toHaveTextContent('open positions')
    expect(card).not.toHaveTextContent('请先停止')
  })

  it('trade close_incomplete shows remaining 0.25 and pending_verification is not plain confirmed', () => {
    const { rerender } = render(
      <ActionProposalCard
        proposal={cardV2({
          action_kind: 'trade.execute',
          status: 'confirmed',
          stage: 'close_incomplete',
          result: {
            stage: 'close_incomplete',
            remaining_quantity: 0.25,
            remaining: { quantity_known: true, remaining_quantity: 0.25 },
            operation_id: 'op-x',
          },
        })}
        focusContext={focus}
        language="en"
        onResolve={vi.fn()}
      />
    )
    const card = screen.getByTestId('action-proposal-card-prop-ui-1')
    expect(card).toHaveTextContent('0.25')
    expect(card.textContent?.toLowerCase()).toContain('incomplete')
    expect(card).not.toHaveTextContent('op-x')
    expect(card).not.toHaveTextContent('close_incomplete')

    rerender(
      <ActionProposalCard
        proposal={cardV2({
          action_kind: 'trade.execute',
          status: 'confirmed',
          stage: 'pending_verification',
          result: { stage: 'pending_verification' },
        })}
        focusContext={focus}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    expect(card).toHaveTextContent('待核')
  })

  it('delivery_unconfirmed renders delivery failure reason rather than trade stage success', () => {
    render(
      <ActionProposalCard
        proposal={cardV2({
          channel: 'telegram',
          status: 'failed',
          code: 'delivery_unconfirmed',
          params: {},
          result: { stage: 'delivery_unconfirmed', code: 'delivery_unconfirmed' },
        })}
        focusContext={focus}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    const card = screen.getByTestId('action-proposal-card-prop-ui-1')
    expect(card).toHaveTextContent('投递未确认')
  })
})

describe('T08 ToolTraceBar v2 kind grouping, failure badges and language switch', () => {
  it('groups by kind, counts by call_id, shows failure summary, hides raw kind/call_id names', () => {
    const tools = [
      { call_id: 'call-aaa', kind: 'positions', state: 'completed' },
      { call_id: 'call-bbb', kind: 'positions', state: 'failed' },
      { call_id: 'call-ccc', kind: 'weird_unregistered_tool_xyz', state: 'unknown' },
    ] as never
    const { rerender } = render(
      <ToolTraceBar toolCalls={tools} language="zh" />
    )
    const trace = screen.getByTestId('copilot-tool-trace')
    expect(trace.textContent).toMatch(/失败|1/)
    expect(trace).not.toHaveTextContent('weird_unregistered_tool_xyz')

    fireEvent.click(trace.querySelector('button')!)
    expect(trace).not.toHaveTextContent('weird_unregistered_tool_xyz')
    expect(trace).not.toHaveTextContent('call-aaa')
    expect(trace).toHaveTextContent('×2')

    rerender(<ToolTraceBar toolCalls={tools} language="en" />)
    expect(trace).toHaveTextContent('×2')
    expect(trace.textContent?.toLowerCase()).toContain('fail')
    expect(trace).not.toHaveTextContent('weird_unregistered_tool_xyz')
  })

  it('keeps distinct UUID and 64-hex call_id items and dedups exact call_id replay without rendering call_id text', () => {
    const uuidA = '550e8400-e29b-41d4-a716-446655440000'
    const uuidB = '7c9e6679-7425-40de-944b-e07fc1f90ae7'
    const hexA = '0123456789abcdef'.repeat(4)
    const hexB = 'fedcba9876543210'.repeat(4)
    const tools = [
      { call_id: uuidA, kind: 'positions', state: 'completed' },
      { call_id: uuidB, kind: 'positions', state: 'completed' },
      { call_id: hexA, kind: 'positions', state: 'completed' },
      { call_id: hexB, kind: 'positions', state: 'completed' },
      { call_id: uuidA, kind: 'positions', state: 'completed' },
    ] as never
    render(<ToolTraceBar toolCalls={tools} language="zh" />)
    const trace = screen.getByTestId('copilot-tool-trace')
    fireEvent.click(trace.querySelector('button')!)
    expect(trace).toHaveTextContent('×4')
    expect(trace).not.toHaveTextContent(uuidA)
    expect(trace).not.toHaveTextContent(hexA)
  })
})

describe('T08 useCopilotChat language switch isolation and structured error recovery', () => {
  function renderChat(initialLanguage: 'zh' | 'en' = 'zh') {
    return renderHook(
      (props: { language: 'zh' | 'en' }) =>
        useCopilotChat({
          focusContext: focus,
          pendingAsk: null,
          onConsumePendingAsk: vi.fn(),
          onRefreshScopes: vi.fn(),
          language: props.language,
          models: [{ id: 'm1', name: 'M1', provider: 'openai', enabled: true, usable: true }],
          modelsState: 'loaded',
        }),
      { initialProps: { language: initialLanguage } }
    )
  }

  it('toggling language triggers ZERO session re-fetches and keeps target/expires/free text/draft intact', async () => {
    const { result, rerender } = renderChat('zh')
    await waitFor(() => expect(api.getAgentSession).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))

    act(() => {
      useAgentChatStore.getState().setDraftText('未发送的草稿文字')
      useAgentChatStore.getState().setMessages([
        {
          id: 'b1',
          role: 'bot',
          text: '自由回答原文 Keep free text verbatim',
          time: '12:00',
          proposals: [cardV2()],
        },
      ])
      result.current.setDraftText('未发送的草稿文字')
    })

    rerender({ language: 'en' })
    await act(async () => {
      await Promise.resolve()
    })
    expect(api.getAgentSession).toHaveBeenCalledTimes(1)
    expect(useAgentChatStore.getState().draftText).toBe('未发送的草稿文字')
    expect(useAgentChatStore.getState().messages[0].text).toBe('自由回答原文 Keep free text verbatim')
    expect(useAgentChatStore.getState().messages[0].proposals?.[0].target_name).toBe('短线Alpha')
    expect(useAgentChatStore.getState().messages[0].proposals?.[0].expires_at).toBe(
      '2099-01-01T00:05:00Z'
    )
  })

  it('bare PROPOSAL_EXECUTION_FAILED keeps status, locks with reconcileRequired, and reconcile re-check keeps lock while server pending', async () => {
    const { result } = renderChat('en')
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))
    const p = cardV2()
    act(() => {
      useAgentChatStore.setState({
        activeUserId: 'u-1',
        hydrated: true,
        messages: [{ id: 'b1', role: 'bot', text: '', time: '12:00', proposals: [p] }],
      })
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError('Request failed (500)', 500, 'PROPOSAL_EXECUTION_FAILED', undefined, {})
    )
    await act(async () => {
      await result.current.handleResolveProposal(p, p.options[0])
    })
    const first = useAgentChatStore.getState().messages[0].proposals![0]
    expect(first.status).toBe('pending')
    expect(first.errorCode).toBe('PROPOSAL_EXECUTION_FAILED')
    expect(first.reconcileRequired).toBe(true)

    // While server still reports pending, reconcile keeps reconcileRequired lock and repeated confirm is refused.
    vi.mocked(api.getAgentSession).mockResolvedValue({
      session_version: 0,
      channel: 'web',
      tasks: [],
      pending_proposals: [cardV2() as unknown as ActionProposal],
      recent_proposals: [cardV2() as unknown as ActionProposal],
    })
    await act(async () => {
      await result.current.handleResolveProposal(first, first.options[0])
    })
    expect(api.confirmAgentProposal).toHaveBeenCalledTimes(1)
  })

  it('POSITION_REF_STALE 409 is never misclassified as blanket 409 alreadyResolved', async () => {
    const { result } = renderChat('en')
    await waitFor(() => expect(useAgentChatStore.getState().hydrated).toBe(true))
    const p = cardV2()
    act(() => {
      useAgentChatStore.setState({
        activeUserId: 'u-1',
        hydrated: true,
        messages: [{ id: 'b1', role: 'bot', text: '', time: '12:00', proposals: [p] }],
      })
    })
    vi.mocked(api.confirmAgentProposal).mockRejectedValueOnce(
      new AgentApiError('Request failed (409)', 409, 'POSITION_REF_STALE', undefined, {
        lifecycle_id: 'lc-1',
        revision: 1,
        current_revision: 2,
      })
    )
    await act(async () => {
      await result.current.handleResolveProposal(p, p.options[0])
    })
    const got = useAgentChatStore.getState().messages[0].proposals![0]
    expect(got.status).toBe('pending')
    expect(got.alreadyResolved ?? false).toBe(false)
    expect(got.errorCode).toBe('POSITION_REF_STALE')
    expect(got.reasonParams?.lifecycle_id).toBe('lc-1')
  })
})

describe('T08 no-user memory isolation', () => {
  it('clears in-memory messages/draft and performs zero storage reads/writes when logged out', async () => {
    localStorage.setItem('nofxi-agent-chat-draft:u-prev', 'previous user secret draft')
    localStorage.setItem('nofxi-agent-chat:u-prev', JSON.stringify([{ id: 'm', text: 'prev' }]))
    useAgentChatStore.setState({
      activeUserId: undefined,
      messages: [{ id: 'stale', role: 'bot', text: 'stale', time: '' }],
      draftText: 'stale draft in memory',
      hydrated: true,
    })
    h.user = null
    const getSpy = vi.spyOn(Storage.prototype, 'getItem')
    const setSpy = vi.spyOn(Storage.prototype, 'setItem')
    getSpy.mockClear()
    setSpy.mockClear()

    renderHook(() =>
      useCopilotChat({
        focusContext: focus,
        pendingAsk: null,
        onConsumePendingAsk: vi.fn(),
        onRefreshScopes: vi.fn(),
        language: 'en',
        models: [],
        modelsState: 'loaded',
      })
    )

    await waitFor(() => {
      expect(useAgentChatStore.getState().messages).toEqual([])
      expect(useAgentChatStore.getState().draftText).toBe('')
    })
    const chatReads = getSpy.mock.calls.filter(([k]) => String(k).startsWith('nofxi-agent-chat'))
    const chatWrites = setSpy.mock.calls.filter(([k]) => String(k).startsWith('nofxi-agent-chat'))
    expect(chatReads).toEqual([])
    expect(chatWrites).toEqual([])
  })
})


describe('T08 N7 user-switch isolation and v2 dictionary completeness', () => {
  it('switching logged-in user A to user B never exposes A draft or messages and switching to no-user never fetches session', async () => {
    localStorage.setItem('nofxi-agent-chat-draft:u-a', 'draft-A-secret')
    localStorage.setItem('nofxi-agent-chat-draft:u-b', 'draft-B-own')
    h.user = { id: 'u-a', email: 'a@x.test' }
    const { result, rerender } = renderHook(
      (props: { lang: 'zh' | 'en' }) =>
        useCopilotChat({
          focusContext: focus,
          pendingAsk: null,
          onConsumePendingAsk: vi.fn(),
          onRefreshScopes: vi.fn(),
          language: props.lang,
          models: [{ id: 'm1', name: 'M1', provider: 'openai', enabled: true, usable: true }],
          modelsState: 'loaded',
        }),
      { initialProps: { lang: 'zh' as 'zh' | 'en' } }
    )
    await waitFor(() => expect(useAgentChatStore.getState().activeUserId).toBe('u-a'))
    expect(useAgentChatStore.getState().draftText).toBe('draft-A-secret')

    h.user = { id: 'u-b', email: 'b@x.test' }
    rerender({ lang: 'en' })
    await waitFor(() => expect(useAgentChatStore.getState().activeUserId).toBe('u-b'))
    await waitFor(() => expect(useAgentChatStore.getState().draftText).toBe('draft-B-own'))
    expect(useAgentChatStore.getState().draftText).not.toContain('draft-A-secret')

    const callsBeforeLogout = vi.mocked(api.getAgentSession).mock.calls.length
    h.user = null
    rerender({ lang: 'zh' })
    await waitFor(() => {
      expect(useAgentChatStore.getState().messages).toEqual([])
      expect(useAgentChatStore.getState().draftText).toBe('')
    })
    await act(async () => {
      await Promise.resolve()
    })
    expect(vi.mocked(api.getAgentSession).mock.calls.length).toBe(callsBeforeLogout)
    expect(result.current.focusDetached).toBe(false)
  })

  it('all proposalV2 dictionary groups resolve in both languages and formatters leave no {placeholder} braces', async () => {
    const labels = await import('./proposalV2Labels')
    const { translations } = await import('../../i18n/translations')
    for (const lang of ['zh', 'en'] as const) {
      for (const kind of labels.TOOL_KIND_KEYS) {
        const text = labels.formatToolKindLabel(kind, lang)
        expect(text).not.toContain('{')
        expect(text.length).toBeGreaterThan(0)
      }
      expect(labels.formatToolKindLabel('totally_unknown_kind', lang)).toBe(
        labels.formatToolKindLabel('other', lang)
      )
      const pv2 = (translations[lang] as unknown as { workspace: { proposalV2: Record<string, Record<string, string>> } }).workspace.proposalV2
      for (const code of Object.keys(pv2.reasons)) {
        const text = labels.formatProposalReason(code, { occupant_name: '长线' }, lang)
        expect(text).not.toMatch(/\{[a-z_]+\}/)
      }
      for (const key of Object.keys(pv2.reasonKeys)) {
        const text = labels.formatProposalReason('PROPOSAL_EXECUTION_FAILED', { reason_key: key, safe_reason: 'cap exceeded 5%' }, lang)
        expect(text).not.toMatch(/\{[a-z_]+\}/)
      }
    }
  })
})

describe('T10 copilotUi whitelist maps and template completeness', () => {
  it('every explicit whitelist map value resolves to a real zh/en string, never raw key or {placeholder}', async () => {
    const labels = await import('./proposalV2Labels')
    for (const lang of ['zh', 'en'] as const) {
      for (const actionKind of [
        'strategy.create',
        'strategy.update',
        'strategy.delete',
        'trader.create',
        'trader.update',
        'trader.start',
        'trader.stop',
        'trader.delete',
        'trade.execute',
      ]) {
        expect(
          labels.formatCardTitle(
            { action_kind: actionKind, target_name: 'Alpha' },
            true,
            lang
          )
        ).not.toContain('{')
      }
      for (const key of [
        'confirm',
        'confirm_large',
        'apply_shared',
        'fork_for_trader',
        'cancel',
      ]) {
        const opt = { key, target_trader_name: 'Alpha' }
        expect(
          labels.formatCardOptionLabel(opt, 2, 'Alpha', lang)
        ).not.toContain('{')
        expect(
          labels.formatCardOptionDescription(opt, 2, lang)
        ).not.toContain('{')
      }
      expect(
        labels.formatCardOptionLabel(
          { key: 'fork_for_trader' },
          2,
          undefined,
          lang
        )
      ).not.toContain('{')
    }
  })

  it('all backend warning codes and error codes render without raw code, key path, or placeholder residue even with empty params', async () => {
    const labels = await import('./proposalV2Labels')
    const { translations } = await import('../../i18n/translations')
    const richParams = {
      occupant_name: '长线',
      other_trader_name: '网格',
      trader_name: '短线',
      count: 2,
      notional: '25000',
      field: 'leverage',
      before: '10',
      after: '5',
      kind: 'trader',
      basis: 'observed',
      tag: 't-nofx-manual',
    }
    const warningCodes = [
      ...Object.keys(translations.en.workspace.proposalV2.warnings),
      'irreversible_delete',
      'mystery_future_warning',
    ]
    for (const lang of ['zh', 'en'] as const) {
      for (const code of warningCodes) {
        for (const params of [richParams, {}]) {
          const text = labels.formatCardWarning({ code, params }, lang)
          expect(text).not.toBe(code)
          expect(text).not.toContain('copilotUi.')
          expect(text).not.toMatch(/\{[a-zA-Z_]+\}/)
          expect(text).not.toContain('mystery_future_warning')
        }
      }
      for (const code of Object.keys(labels.ERROR_LABEL_KEYS)) {
        for (const params of [richParams, {}]) {
          const text = labels.formatCardErrorReason(
            {
              ...cardV2({ status: 'failed', errorCode: code, reasonParams: params }),
            } as never,
            lang
          )
          expect(text).not.toContain('copilotUi.')
          expect(text).not.toMatch(/\{[a-zA-Z_]+\}/)
        }
      }
    }
  })
})

describe('T10 R2 C9 stage truth under status=failed (buildCardOutcomeView)', () => {
  it('renders not_sent and non-executing prepared stages with not-sent semantics and warning tone, never success', async () => {
    const { buildCardOutcomeView } = await import('./proposalV2Labels')
    for (const lang of ['zh', 'en'] as const) {
      for (const st of ['not_sent', 'prepared']) {
        const view = buildCardOutcomeView(
          cardV2({
            action_kind: 'trade.execute',
            target_name: 'ETHUSDT',
            status: 'failed',
            stage: st,
            code: 'PROPOSAL_EXECUTION_FAILED',
            params: {},
            result: { stage: st, operation_id: 'op-stage-1' },
            resultPayload: { stage: st, operation_id: 'op-stage-1' },
          }),
          lang
        )
        expect(view.title).toBe(
          t('copilotUi.card.outcome.notSentTitle', lang)
        )
        expect(view.body).toBe(t('copilotUi.card.outcome.notSentBody', lang))
        expect(view.tone).toBe('warning')
        expect(view.tone).not.toBe('success')
        expect(view.isProtectionOrVerifyPending).toBe(false)
        expect(`${view.title}${view.body}`).not.toContain('已成交')
        expect(`${view.title}${view.body}`).not.toContain('已提交委托')
      }
    }
  })

  it('keeps generic failed stage and ACCOUNT_BUSY reasons intact under status=failed', async () => {
    const { buildCardOutcomeView } = await import('./proposalV2Labels')
    for (const lang of ['zh', 'en'] as const) {
      const view = buildCardOutcomeView(
        cardV2({
          status: 'failed',
          stage: 'failed',
          code: 'ACCOUNT_BUSY',
          params: { occupant_name: '长线' },
          resultPayload: { stage: 'failed', operation_id: 'op-busy-1' },
        }),
        lang
      )
      expect(view.tone).toBe('error')
      expect(view.role).toBe('alert')
      expect(view.body).toContain('长线')
      expect(view.isProtectionOrVerifyPending).toBe(false)
    }
  })
})

describe('T10 R2 real SSE action_proposal through parseActionProposal into WorkspaceCopilotPanel', () => {
  function sseBody(
    taskId: string,
    cards: Array<Record<string, unknown>>
  ): string {
    const lines: string[] = []
    cards.forEach((wireCard, i) => {
      const seq = i + 1
      const payload = JSON.stringify(wireCard)
      lines.push(
        `id: ${seq}\nevent: action_proposal\ndata: ${JSON.stringify({
          task_id: taskId,
          session_version: 0,
          seq,
          attempt: 1,
          source_seq: seq,
          type: 'action_proposal',
          payload,
          size_bytes: payload.length,
          created_at: '2026-12-31T00:00:00Z',
        })}\n\n`
      )
    })
    const termSeq = cards.length + 1
    lines.push(
      `id: ${termSeq}\nevent: terminal\ndata: ${JSON.stringify({
        task_id: taskId,
        session_version: 0,
        seq: termSeq,
        state: 'completed',
        terminal_committed_at: '2026-12-31T00:00:02Z',
      })}\n\n`
    )
    return lines.join('')
  }

  async function renderPanelWithSse(
    cards: Array<Record<string, unknown>>,
    initialLang: 'zh' | 'en' = 'zh'
  ) {
    const [{ WorkspaceCopilotPanel }, { MemoryRouter }, { SWRConfig }, agentMod] =
      await Promise.all([
        import('./WorkspaceCopilotPanel'),
        import('react-router-dom'),
        import('swr'),
        import('../../lib/api/agent'),
      ])
    const taskId = 'task-1'
    const sseText = sseBody(taskId, cards)
    const fetchMock = vi.fn().mockImplementation((url: unknown) => {
      const u = String(url)
      if (u.includes('/events')) {
        return Promise.resolve(
          new Response(sseText, {
            status: 200,
            headers: { 'Content-Type': 'text/event-stream' },
          })
        )
      }
      return Promise.resolve(
        new Response('{}', {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        })
      )
    })
    vi.stubGlobal('fetch', fetchMock)
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation((params) =>
      agentMod.subscribeAgentTaskEvents(params)
    )
    vi.mocked(api.getAgentTaskEvents).mockResolvedValue({
      task_id: taskId,
      events: [],
      next_after: 99,
      session_version: 0,
      state: 'completed',
    } as never)

    const props = {
      open: true,
      onOpenChange: vi.fn(),
      focusContext: { view_mode: 'overview' as const },
      hasTraders: true,
      pendingAsk: null,
      onConsumePendingAsk: vi.fn(),
      onRefreshScopes: vi.fn().mockResolvedValue(undefined),
      language: initialLang,
      models: [
        {
          id: 'm1',
          name: 'M1',
          provider: 'openai',
          enabled: true,
          usable: true,
        },
      ],
      modelsState: 'loaded' as const,
      onRetryModels: vi.fn(),
    }
    const renderTree = (lang: 'zh' | 'en') => (
      <SWRConfig value={{ provider: () => new Map() }}>
        <MemoryRouter>
          <WorkspaceCopilotPanel {...props} language={lang} />
        </MemoryRouter>
      </SWRConfig>
    )
    const view = render(renderTree(initialLang))
    const textarea = await screen.findByRole('textbox')
    fireEvent.change(textarea, { target: { value: '测试卡片详情与阶段' } })
    fireEvent.keyDown(textarea, { key: 'Enter', code: 'Enter' })
    return { ...view, fetchMock, renderTree }
  }

  it('exposes safe 详情 from wire code and result.operation_id via real SSE, expands with 0 requests, localizes with 0 requests', async () => {
    const wireCard = {
      proposal_id: 'prop-t10r2-sse-code',
      action_kind: 'trader.start',
      target_name: '短线',
      diff: [{ field: 'is_running', before: 'stopped', after: 'running' }],
      affected_traders: [],
      warnings: [],
      options: [{ key: 'confirm' }, { key: 'cancel' }],
      expires_at: new Date(Date.now() + 280_000).toISOString(),
      created_at: new Date(Date.now() - 10_000).toISOString(),
      status: 'failed',
      channel: 'web',
      session_generation: 0,
      task_id: 'task-1',
      object_type: 'trader',
      object_id: 'tr-secret-obj-123',
      object_version: 1,
      risk: 'high',
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: '长线' },
      result: { stage: 'failed', operation_id: 'op-1' },
    }
    const { rerender, fetchMock, renderTree } = await renderPanelWithSse([wireCard])
    const card = await screen.findByTestId(
      'action-proposal-card-prop-t10r2-sse-code',
      undefined,
      { timeout: 5000 }
    )
    expect(card.textContent).toContain('长线')
    expect(card.textContent).not.toContain('tr-secret-obj-123')
    expect(card.textContent).not.toContain('prop-t10r2-sse-code')
    expect(within(card).queryByRole('button', { name: '确认执行' })).toBeNull()

    const toggle = within(card).queryByRole('button', { name: '详情' })
    expect(toggle).not.toBeNull()
    const callsBeforeExpand = fetchMock.mock.calls.length
    fireEvent.click(toggle!)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    const dl = card.querySelector('dl')
    expect(dl?.textContent).toContain('ACCOUNT_BUSY')
    expect(dl?.textContent).toContain('op-1')
    expect(dl?.textContent).not.toContain('occupant_name')
    expect(dl?.textContent).not.toContain('prop-t10r2-sse-code')
    expect(fetchMock.mock.calls.length).toBe(callsBeforeExpand)
    expect(api.confirmAgentProposal).not.toHaveBeenCalled()

    rerender(renderTree('en'))
    const enDetails = within(card).getByRole('button', { name: 'Details' })
    expect(enDetails).toHaveAttribute('aria-expanded', 'true')
    expect(card.textContent).toContain('Error code')
    expect(card.textContent).toContain('ACCOUNT_BUSY')
    expect(card.textContent).toContain('op-1')
    expect(card.textContent).toContain('长线')
    expect(fetchMock.mock.calls.length).toBe(callsBeforeExpand)
  })

  it('renders real wire status=failed with result.stage not_sent as 未发出 / Not sent without buttons or countdown', async () => {
    const wireCard = {
      proposal_id: 'prop-t10r2-sse-ns',
      action_kind: 'trade.execute',
      target_name: 'ETHUSDT',
      diff: [
        { field: 'action', before: '', after: 'open_long' },
        { field: 'symbol', before: '', after: 'ETHUSDT' },
        { field: 'quantity', before: '', after: '0.5' },
      ],
      affected_traders: [],
      warnings: [],
      options: [{ key: 'confirm' }, { key: 'cancel' }],
      expires_at: new Date(Date.now() + 280_000).toISOString(),
      created_at: new Date(Date.now() - 10_000).toISOString(),
      status: 'failed',
      channel: 'web',
      session_generation: 0,
      task_id: 'task-1',
      object_type: 'trader',
      object_id: '',
      object_version: 1,
      risk: 'medium',
      code: 'PROPOSAL_EXECUTION_FAILED',
      params: {},
      result: { stage: 'not_sent', operation_id: 'op-ns-panel' },
    }
    const { rerender, renderTree } = await renderPanelWithSse([wireCard])
    const card = await screen.findByTestId(
      'action-proposal-card-prop-t10r2-sse-ns',
      undefined,
      { timeout: 5000 }
    )
    expect(card.textContent).toMatch(/未发出|未送达|未发送/)
    expect(card.textContent).not.toContain('已成交')
    expect(
      within(card).queryByRole('button', { name: '确认执行' })
    ).toBeNull()
    expect(within(card).queryByRole('button', { name: '取消' })).toBeNull()
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    expect(card.querySelector('svg.lucide-check-circle-2')).toBeNull()

    rerender(renderTree('en'))
    expect(card.textContent.toLowerCase()).toContain('not sent')
    expect(within(card).queryByRole('button', { name: 'Confirm' })).toBeNull()
    expect(within(card).queryByRole('button', { name: 'Cancel' })).toBeNull()
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
  })

  it('keeps A9 failed card 详情 strictly limited to safe code with zero onResolve and zero network writes', async () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const p = cardV2({
      status: 'failed',
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: '长线', with_positions: true },
      result: { code: 'ACCOUNT_BUSY', stage: 'failed', error: 'raw-ish legacy sentence' },
    })
    const { container } = render(
      <ActionProposalCard proposal={p} focusContext={focus} language="zh" onResolve={onResolve} />
    )
    const card = container.querySelector('[data-testid^="action-proposal-card-"]') as HTMLElement
    expect(within(card).queryByRole('button', { name: /Confirm|确认|Cancel|取消/ })).toBeNull()
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    const toggle = within(card).getByRole('button', { name: '详情' })
    fireEvent.click(toggle)
    const dl = card.querySelector('dl')
    expect(dl?.textContent).toContain('ACCOUNT_BUSY')
    expect(dl?.textContent).not.toContain('Operation ID')
    expect(dl?.textContent).not.toContain('操作号')
    expect(dl?.textContent).not.toContain('occupant_name')
    expect(dl?.textContent).not.toContain('raw-ish')
    expect(dl?.textContent).not.toContain('prop-ui-1')
    expect(dl?.textContent).not.toContain('tr-1')
    expect(card.innerHTML).not.toContain('occupant_owner_user_id')
    expect(onResolve).not.toHaveBeenCalled()
    expect(fetchSpy).not.toHaveBeenCalled()
  })
})

describe('W-03 strategy diff labels and values', () => {
  const STRATEGY_LEAF_PATHS = [
    'schema_version',
    'strategy_type',
    'language',
    'market_reference',
    'ai_config.coin_source.static_coins',
    'ai_config.coin_source.excluded_coins',
    'ai_config.indicators.klines.primary_timeframe',
    'ai_config.indicators.klines.primary_count',
    'ai_config.indicators.klines.selected_timeframes',
    'ai_config.indicators.klines.longer_timeframe',
    'ai_config.indicators.klines.longer_count',
    'ai_config.indicators.klines.enable_multi_timeframe',
    'ai_config.indicators.enable_raw_klines',
    'ai_config.indicators.enable_ema',
    'ai_config.indicators.enable_macd',
    'ai_config.indicators.enable_rsi',
    'ai_config.indicators.enable_atr',
    'ai_config.indicators.enable_boll',
    'ai_config.indicators.enable_volume',
    'ai_config.indicators.enable_oi',
    'ai_config.indicators.enable_funding_rate',
    'ai_config.indicators.ema_periods',
    'ai_config.indicators.rsi_periods',
    'ai_config.indicators.atr_periods',
    'ai_config.indicators.boll_periods',
    'ai_config.indicators.external_data_sources',
    'ai_config.custom_prompt',
    'ai_config.risk_control.max_positions',
    'ai_config.risk_control.btc_eth_max_leverage',
    'ai_config.risk_control.altcoin_max_leverage',
    'ai_config.risk_control.position_percent',
    'ai_config.risk_control.max_margin_usage',
    'ai_config.risk_control.min_risk_reward_ratio',
    'ai_config.risk_control.min_confidence',
    'ai_config.prompt_sections.role_definition',
    'ai_config.prompt_sections.trading_frequency',
    'ai_config.prompt_sections.entry_standards',
    'ai_config.prompt_sections.decision_process',
    'grid_config.symbol',
    'grid_config.grid_count',
    'grid_config.total_investment',
    'grid_config.leverage',
    'grid_config.upper_price',
    'grid_config.lower_price',
    'grid_config.use_atr_bounds',
    'grid_config.atr_multiplier',
    'grid_config.distribution',
    'grid_config.max_drawdown_pct',
    'grid_config.stop_loss_pct',
    'grid_config.daily_loss_limit_pct',
    'grid_config.use_maker_only',
    'grid_config.enable_direction_adjust',
    'grid_config.direction_bias_ratio',
  ]

  it('maps every strategy leaf path to a specific localized label with zero generic fallback', () => {
    expect(STRATEGY_LEAF_PATHS).toHaveLength(53)
    const genericZh = t('copilotUi.card.fields.generic', 'zh')
    const genericEn = t('copilotUi.card.fields.generic', 'en')
    for (const path of STRATEGY_LEAF_PATHS) {
      const stripped = path.replace(/^(ai_config|grid_config)\./, '')
      expect(
        FIELD_LABEL_KEYS[path] || FIELD_LABEL_KEYS[stripped],
        path
      ).toBeTruthy()
      const zh = formatCardDiffFieldLabel(path, 'zh')
      const en = formatCardDiffFieldLabel(path, 'en')
      expect(zh, path).not.toBe(genericZh)
      expect(en, path).not.toBe(genericEn)
      expect(zh, path).not.toBe(path)
      expect(en, path).not.toBe(path)
      expect(zh, path).not.toContain('ai_config.')
      expect(zh, path).not.toContain('grid_config.')
    }
  })

  it('localizes every strategy enum value across languages and hides unknown enum tokens', () => {
    const enums: Array<[string, string[]]> = [
      ['strategy_type', ['ai_trading', 'grid_trading']],
      ['language', ['zh', 'en']],
      ['distribution', ['uniform', 'gaussian', 'pyramid']],
    ]
    for (const [field, tokens] of enums) {
      for (const token of tokens) {
        const zh = formatCardDiffValue(field, token, undefined, 'zh')
        const en = formatCardDiffValue(field, token, undefined, 'en')
        expect(zh, `${field}:${token}`).not.toBe(token)
        expect(en, `${field}:${token}`).not.toBe(token)
        expect(zh, `${field}:${token}`).not.toBe(en)
      }
      for (const unknown of ['unknownmode', 'future_mode']) {
        for (const lang of ['zh', 'en'] as const) {
          const out = formatCardDiffValue(field, unknown, undefined, lang)
          expect(out, `${field}:${unknown}:${lang}`).toBe(
            t('copilotUi.card.values.unknownValue', lang)
          )
          expect(out).not.toBe(unknown)
        }
      }
    }
    expect(
      formatCardDiffValue(
        'grid_config.distribution',
        'uniform',
        undefined,
        'zh'
      )
    ).not.toBe('uniform')
  })

  it('keeps free-text name and description values unchanged', () => {
    expect(formatCardDiffValue('name', 'Alpha Trend', undefined, 'zh')).toBe(
      'Alpha Trend'
    )
    expect(
      formatCardDiffValue(
        'description',
        'Buy dips and hold trend',
        undefined,
        'en'
      )
    ).toBe('Buy dips and hold trend')
  })

  it('renders localized strategy labels and enum values on the card in zh and en', () => {
    const proposal = cardV2({
      action_kind: 'strategy.update',
      target_name: '网格策略',
      diff: [
        {
          field: 'grid_config.distribution',
          before: 'uniform',
          after: 'gaussian',
        },
        { field: 'language', before: 'zh', after: 'en' },
        { field: 'schema_version', before: '1', after: '2' },
      ],
    })
    const onResolve = vi.fn()
    const { container, rerender } = render(
      <ActionProposalCard
        proposal={proposal}
        focusContext={focus}
        language="zh"
        onResolve={onResolve}
      />
    )
    const card = container.querySelector(
      '[data-testid^="action-proposal-card-"]'
    ) as HTMLElement
    for (const text of [
      '网格分布方式',
      '语言',
      '配置格式版本',
      '均匀分布',
      '正态分布',
      '中文',
      '英文',
    ]) {
      expect(card.textContent).toContain(text)
    }
    for (const raw of [
      'uniform',
      'gaussian',
      'grid_config.distribution',
      'schema_version',
    ]) {
      expect(card.textContent).not.toContain(raw)
    }
    rerender(
      <ActionProposalCard
        proposal={proposal}
        focusContext={focus}
        language="en"
        onResolve={onResolve}
      />
    )
    for (const text of [
      'Grid distribution',
      'Config schema version',
      'Equal spacing',
      'Normal distribution',
      'Chinese',
      'English',
    ]) {
      expect(card.textContent).toContain(text)
    }
    expect(card.textContent).not.toContain('uniform')
    expect(card.textContent).not.toContain('gaussian')
  })
})

describe('market_reference label localization (AC-02)', () => {
  const labelCases: Array<[string, string, string]> = [
    ['gainers', '涨幅榜', 'Top gainers'],
    ['losers', '跌幅榜', 'Top losers'],
    ['turnover', '成交额', 'Turnover'],
    ['funding_positive', '正资金费率', 'Positive funding'],
    ['funding_negative', '负资金费率', 'Negative funding'],
    ['liquidations', '爆仓数据', 'Liquidations'],
    ['overview', '市场概览', 'Market overview'],
    ['fear_greed', '恐惧贪婪指数', 'Fear and greed index'],
    ['btc_social', 'BTC 社交热度', 'BTC social activity'],
    ['btc_news', 'BTC 新闻', 'BTC news'],
    ['market_announcements', '市场公告', 'Market announcements'],
    ['gate_announcements', 'Gate 平台公告', 'Gate announcements'],
  ]

  for (const [token, zhLabel, enLabel] of labelCases) {
    it(`localizes market_reference token ${token} in zh and en`, () => {
      const zh = formatCardDiffValue('market_reference', token, undefined, 'zh')
      const en = formatCardDiffValue('market_reference', token, undefined, 'en')
      expect(zh).toBe(zhLabel)
      expect(en).toBe(enLabel)
      expect(zh).not.toBe(token)
      expect(zh).not.toBe('已更新')
      expect(en).not.toBe('Updated')
    })
  }

  it('labels the market_reference field in zh and en', () => {
    expect(formatCardDiffFieldLabel('market_reference', 'zh')).toBe(
      '市场参考项'
    )
    expect(formatCardDiffFieldLabel('market_reference', 'en')).toBe(
      'Market reference items'
    )
  })

  it('formats market_reference comma multi-values in zh and en', () => {
    const zh = formatCardDiffValue(
      'market_reference',
      'turnover, funding_positive',
      undefined,
      'zh'
    )
    const en = formatCardDiffValue(
      'market_reference',
      'turnover, funding_positive',
      undefined,
      'en'
    )
    expect(zh).toBe('成交额 · 正资金费率')
    expect(en).toBe('Turnover · Positive funding')
  })

  it('formats three-token market_reference lists and hides raw tokens', () => {
    const raw = 'gainers, losers, fear_greed'
    const zh = formatCardDiffValue('market_reference', raw, undefined, 'zh')
    const en = formatCardDiffValue('market_reference', raw, undefined, 'en')
    expect(zh).toBe('涨幅榜 · 跌幅榜 · 恐惧贪婪指数')
    expect(en).toBe('Top gainers · Top losers · Fear and greed index')
    for (const out of [zh, en]) {
      expect(out).not.toContain(',')
    }
    for (const [token] of labelCases) {
      expect(zh).not.toContain(token)
    }
    expect(en).not.toContain('fear_greed')
  })

  it('keeps two-token multi output free of commas and raw tokens', () => {
    const raw = 'turnover, funding_positive'
    const zh = formatCardDiffValue('market_reference', raw, undefined, 'zh')
    const en = formatCardDiffValue('market_reference', raw, undefined, 'en')
    expect(zh).not.toContain(',')
    expect(en).not.toContain(',')
    for (const [token] of labelCases) {
      expect(zh).not.toContain(token)
    }
    expect(en).not.toContain('turnover')
    expect(en).not.toContain('funding_positive')
  })

  it('localizes single unknown market_reference tokens to unknownValue', () => {
    const zh = formatCardDiffValue(
      'market_reference',
      'mysteryindex',
      undefined,
      'zh'
    )
    const en = formatCardDiffValue(
      'market_reference',
      'mysteryindex',
      undefined,
      'en'
    )
    expect(zh).toBe('未知值')
    expect(en).toBe('Unknown value')
    expect(zh).not.toBe('已更新')
    expect(en).not.toBe('Updated')
    expect(zh).not.toBe('mysteryindex')
    expect(en).not.toBe('mysteryindex')
  })

  it('localizes snake_case unknown and mixed unknown market_reference tokens', () => {
    expect(
      formatCardDiffValue('market_reference', 'mystery_index', undefined, 'zh')
    ).toBe('未知值')
    expect(
      formatCardDiffValue('market_reference', 'mystery_index', undefined, 'en')
    ).toBe('Unknown value')
    const mixZh = formatCardDiffValue(
      'market_reference',
      'gainers, mysteryindex',
      undefined,
      'zh'
    )
    const mixEn = formatCardDiffValue(
      'market_reference',
      'gainers, mysteryindex',
      undefined,
      'en'
    )
    expect(mixZh).toBe('涨幅榜 · 未知值')
    expect(mixEn).toBe('Top gainers · Unknown value')
  })

  it('trims list tokens and falls back comma-only input to unknownValue', () => {
    const padded = formatCardDiffValue(
      'market_reference',
      ' turnover ,  funding_positive , ',
      undefined,
      'zh'
    )
    expect(padded).toBe('成交额 · 正资金费率')
    for (const raw of [',', ' , ']) {
      expect(
        formatCardDiffValue('market_reference', raw, undefined, 'zh')
      ).toBe('未知值')
      expect(
        formatCardDiffValue('market_reference', raw, undefined, 'en')
      ).toBe('Unknown value')
    }
  })

  it('keeps empty market_reference as notCaptured and other fields intact', () => {
    expect(formatCardDiffValue('market_reference', '', undefined, 'zh')).toBe(
      '未采集'
    )
    expect(formatCardDiffValue('market_reference', '', undefined, 'en')).toBe(
      'Not captured'
    )
    expect(
      formatCardDiffValue('distribution', 'uniform', undefined, 'zh')
    ).toBe('均匀分布')
    expect(
      formatCardDiffValue('distribution', 'gaussian', undefined, 'en')
    ).toBe('Normal distribution')
    expect(
      formatCardDiffValue('distribution', 'pyramid', undefined, 'zh')
    ).toBe('金字塔分布')
  })

  it('keeps numeric comma lists and free-text names unchanged', () => {
    expect(
      formatCardDiffValue(
        'ai_config.indicators.ema_periods',
        '20, 50',
        undefined,
        'zh'
      )
    ).toBe('20, 50')
    expect(
      formatCardDiffValue('name', 'Momentum Strategy', undefined, 'zh')
    ).toBe('Momentum Strategy')
  })

  it('does not leak market_reference labels into other fields', () => {
    expect(
      formatCardDiffValue('custom_field', 'overview', undefined, 'zh')
    ).toBe('overview')
    expect(
      formatCardDiffValue('custom_field', 'gainers', undefined, 'zh')
    ).toBe('gainers')
    expect(
      formatCardDiffValue('strategy_type', 'overview', undefined, 'zh')
    ).not.toBe('市场概览')
  })

  it('renders localized market_reference diff on ActionProposalCard in zh', () => {
    const proposal = cardV2({
      action_kind: 'strategy.update',
      target_name: '稳健策略',
      diff: [
        {
          field: 'market_reference',
          before: 'gainers',
          after: 'turnover, funding_positive',
        },
      ],
    })
    const { container } = render(
      <ActionProposalCard
        proposal={proposal}
        focusContext={focus}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    const card = container.querySelector(
      '[data-testid^="action-proposal-card-"]'
    ) as HTMLElement
    expect(card).not.toBeNull()
    for (const text of [
      '市场参考项',
      '涨幅榜',
      '成交额',
      '正资金费率',
      '成交额 · 正资金费率',
    ]) {
      expect(card.textContent).toContain(text)
    }
    for (const raw of ['gainers', 'turnover', 'funding_positive', '已更新']) {
      expect(card.textContent).not.toContain(raw)
    }
  })

  it('renders localized market_reference diff on ActionProposalCard in en', () => {
    const proposal = cardV2({
      action_kind: 'strategy.update',
      target_name: 'Steady Grid',
      diff: [
        {
          field: 'market_reference',
          before: 'gainers',
          after: 'turnover, funding_positive',
        },
      ],
    })
    const { container } = render(
      <ActionProposalCard
        proposal={proposal}
        focusContext={focus}
        language="en"
        onResolve={vi.fn()}
      />
    )
    const card = container.querySelector(
      '[data-testid^="action-proposal-card-"]'
    ) as HTMLElement
    expect(card).not.toBeNull()
    for (const text of [
      'Market reference items',
      'Top gainers',
      'Turnover',
      'Positive funding',
      'Turnover · Positive funding',
    ]) {
      expect(card.textContent).toContain(text)
    }
    for (const raw of ['funding_positive', 'turnover', '已更新', 'Updated']) {
      expect(card.textContent).not.toContain(raw)
    }
  })
})
