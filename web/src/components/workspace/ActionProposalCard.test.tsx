import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import {
  AccountClarificationCard,
  ActionProposalCard,
  type ActionProposalCardProps,
} from './ActionProposalCard'
import { api } from '../../lib/api'
import type {
  ManualAccountClarification,
  MessageActionProposal,
  WorkspaceFocusContext,
} from '../../types'

vi.mock('../../lib/api', () => ({
  api: {
    getStopContext: vi.fn(),
  },
}))

const focusAlpha: WorkspaceFocusContext = {
  view_mode: 'trader',
  trader_id: 'tr-alpha',
  trader_name: 'Alpha',
  strategy_id: 'strat-1',
  strategy_name: 'Momentum',
  active_symbol: 'BTCUSDT',
}

const focusBeta: WorkspaceFocusContext = {
  view_mode: 'trader',
  trader_id: 'tr-beta',
  trader_name: 'Beta',
  strategy_id: 'strat-2',
  strategy_name: 'Grid',
  active_symbol: 'ETHUSDT',
}

function makeProposal(
  overrides: Partial<MessageActionProposal> = {}
): MessageActionProposal {
  return {
    proposal_id: 'prop-a1',
    action_kind: 'strategy.update',
    target_name: 'Momentum',
    diff: [
      {
        field: 'risk_control.btc_eth_max_leverage',
        before: '5',
        after: '10',
      },
    ],
    affected_traders: [
      { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
      { trader_id: 'tr-beta', trader_name: 'Beta', is_running: false },
    ],
    warnings: [{ code: 'strategy_shared_scope', params: { count: 2 } }],
    options: [
      { key: 'confirm', style: 'primary' },
      { key: 'cancel', style: 'secondary' },
    ],
    expires_at: '2099-01-01T12:05:00Z',
    status: 'pending',
    risk: 'high',
    params: {},
    ...overrides,
  }
}

function renderCard(props: Partial<ActionProposalCardProps> = {}) {
  const onResolve = props.onResolve ?? vi.fn().mockResolvedValue(undefined)
  const result = render(
    <ActionProposalCard
      proposal={makeProposal()}
      focusContext={focusAlpha}
      language="en"
      onResolve={onResolve}
      {...props}
    />
  )
  return { ...result, onResolve }
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.getStopContext).mockRejectedValue(new Error('not mocked'))
})

describe('ActionProposalCard', () => {
  it('renders diff, affected traders with runtime state, risk, structured warnings, options, expiry, and status (AC-01)', () => {
    renderCard({
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: [
          { field: 'action', before: '', after: 'open_long' },
          { field: 'notional', before: '', after: '25000', unit: 'USDT' },
          {
            field: 'risk_control.btc_eth_max_leverage',
            before: '5',
            after: '10',
          },
        ],
        warnings: [
          { code: 'large_order_review', params: { notional: '25000' } },
        ],
        options: [
          {
            key: 'confirm_large',
            style: 'danger',
          },
          { key: 'cancel', style: 'secondary' },
        ],
      }),
    })

    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('Pending confirmation')
    expect(card).toHaveTextContent('High')
    expect(card).toHaveTextContent('Confirm large trade: BTCUSDT')
    expect(card).toHaveTextContent('BTC/ETH Max Leverage')
    expect(card).toHaveTextContent('5')
    expect(card).toHaveTextContent('10')
    expect(card).toHaveTextContent('Alpha')
    expect(card).toHaveTextContent(/RUNNING/i)
    expect(card).toHaveTextContent('Beta')
    expect(card).toHaveTextContent(/STOPPED/i)
    expect(card).toHaveTextContent('estimated notional 25000 USDT')
    expect(card).toHaveTextContent('Large order review')
    expect(card).toHaveTextContent('Confirm large trade')
    expect(card).toHaveTextContent('Expires in')
    expect(within(card).getByTestId('proposal-countdown')).toBeInTheDocument()
  })

  it('renders superseded, failed, invalidated, and already-processed states explicitly without showing Pending (AC-01, AC-07)', () => {
    const { rerender } = renderCard({
      proposal: makeProposal({ status: 'superseded', stale: true }),
    })
    let card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('Superseded')
    expect(card).not.toHaveTextContent('Pending confirmation')
    expect(within(card).queryByRole('button', { name: 'Confirm' })).toBeNull()

    rerender(
      <ActionProposalCard
        proposal={makeProposal({ status: 'executing' })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('Executing')
    expect(card).not.toHaveTextContent('Pending confirmation')
    expect(within(card).queryByRole('button', { name: 'Confirm' })).toBeNull()
    expect(within(card).queryByRole('button', { name: 'Cancel' })).toBeNull()
    expect(card).toHaveTextContent(
      'This action is currently executing. Wait for the result before retrying.'
    )

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          status: 'failed',
          code: 'PROPOSAL_EXECUTION_FAILED',
          params: { reason_key: 'start_failed' },
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('Failed')
    expect(card).not.toHaveTextContent('Pending confirmation')
    expect(card).toHaveTextContent('Starting the trader failed')
    expect(
      within(card).queryByRole('button', { name: /Confirm|Cancel/ })
    ).toBeNull()
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    for (const b of within(card).queryAllByRole('button')) {
      expect(b).toHaveTextContent('Details')
    }

    rerender(
      <ActionProposalCard
        proposal={makeProposal({ invalidated: true })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('Invalidated')
    expect(within(card).queryByRole('button', { name: 'Confirm' })).toBeNull()

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          status: 'confirmed',
          alreadyProcessed: true,
          operationId: 'op-trade-7',
          stage: 'pending_verification',
          resultPayload: {
            order_id: 'ord-99',
            protection: {
              status: 'verified',
              known: true,
              coverage_valid: true,
            },
            verification: { checked: true, resent: false },
            remaining: { quantity_known: true, remaining_quantity: 0.25 },
            emergency_close: { stage: 'not_needed_no_position' },
          },
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('Confirmed')
    expect(card).toHaveTextContent('Original result returned')
    expect(card).not.toHaveTextContent('op-trade-7')
    expect(card).not.toHaveTextContent('ord-99')
    expect(card).not.toHaveTextContent('pending_verification')
    expect(card).toHaveTextContent('Outcome pending verification')
    expect(card).toHaveTextContent('Protection verified')
    expect(card).toHaveTextContent('Filled quantity unverified')
    expect(card).toHaveTextContent('No remaining position for emergency close')
    expect(card).not.toHaveTextContent('not_needed_no_position')
    expect(card.querySelector('svg.lucide-check-circle-2')).toBeNull()
    expect(within(card).getByTestId('proposal-outcome-banner')).toHaveAttribute(
      'data-tone',
      'warning'
    )
  })

  it('pins the fork target across focus switches and never transfers an old card to the new trader (AC-06)', async () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const proposal = makeProposal({
      affected_traders: [
        { trader_id: 'tr-beta', trader_name: 'Beta', is_running: false },
        { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
      ],
      options: [
        { key: 'apply_shared', style: 'danger' },
        {
          key: 'fork_for_trader',
          style: 'primary',
        },
        { key: 'cancel', style: 'secondary' },
      ],
    })

    const { rerender } = renderCard({
      proposal,
      focusContext: focusAlpha,
      onResolve,
    })

    const selectTrigger = screen.getByTestId('proposal-fork-target-prop-a1')
    expect(selectTrigger).toHaveTextContent('Alpha')

    // Switch workspace focus to Beta and refresh affected_traders while old card stays open.
    rerender(
      <ActionProposalCard
        proposal={{
          ...proposal,
          affected_traders: [
            { trader_id: 'tr-beta', trader_name: 'Beta', is_running: true },
            { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
          ],
        }}
        focusContext={focusBeta}
        language="en"
        onResolve={onResolve}
      />
    )

    expect(selectTrigger).toHaveTextContent('Alpha')
    expect(
      within(screen.getByTestId('action-proposal-card-prop-a1')).queryByText(
        /Bound target/
      )
    ).toBeNull()
    fireEvent.click(
      screen.getByRole('button', { name: /Fork independent strategy/i })
    )
    await waitFor(() =>
      expect(onResolve).toHaveBeenCalledWith(
        expect.objectContaining({ proposal_id: 'prop-a1' }),
        expect.objectContaining({ key: 'fork_for_trader' }),
        'tr-alpha'
      )
    )
  })

  it('shows the same pre-stop notice and grid scope wording as StopTraderDialog using object_id, not focus (AC-05)', async () => {
    vi.mocked(api.getStopContext).mockResolvedValueOnce({
      trader_id: 'tr-grid-1',
      operation_id: 'op-pre-1',
      desired_state: 'running',
      runtime_status: 'running',
      reason: '',
      run_id: 4,
      is_running: true,
      in_flight_may_fill: true,
      in_flight_warning:
        '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。',
      emergency_actions: [
        {
          kind: 'emergency_close_on_lost_stop',
          authorized: true,
          description: '若持仓丢失有效止损，可能触发紧急平仓。',
        },
      ],
      positions_retained: true,
      protection_retained: true,
      grid_cancel_scope: null,
      cancel_changes_nothing: true,
      run_strategy_version: 2,
    })

    renderCard({
      language: 'zh',
      focusContext: focusBeta,
      proposal: makeProposal({
        proposal_id: 'prop-stop-grid',
        action_kind: 'trader.stop',
        object_id: 'tr-grid-1',
        target_name: '网格交易员',
        affected_traders: [
          {
            trader_id: 'tr-grid-1',
            trader_name: '网格交易员',
            is_running: true,
          },
        ],
        warnings: [{ code: 'in_flight_order_stop', params: {} }],
      }),
    })

    const card = screen.getByTestId('action-proposal-card-prop-stop-grid')
    await waitFor(() =>
      expect(api.getStopContext).toHaveBeenCalledWith('tr-grid-1', true)
    )
    expect(card).toHaveTextContent('若已有请求送达交易所')
    expect(card).toHaveTextContent('仍可能成交')
    expect(card).toHaveTextContent('若持仓丢失有效止损，可能触发紧急平仓。')
    expect(card).toHaveTextContent('不会撤销人工挂单')
    expect(card).not.toHaveTextContent('当前无可撤销')
    expect(card).toHaveTextContent('不会自动平仓')
    expect(card).toHaveTextContent('取消操作不会改变运行状态')
    // In-flight warning must not be repeated twice inside the same card.
    const matches = card.textContent?.match(/无法撤回/g) ?? []
    expect(matches).toHaveLength(1)
  })

  it('never duplicates the in-flight stop warning after transitioning from preview to pending-cancel or resolved state (AC-04)', () => {
    const inFlightW = { code: 'in_flight_order_stop', params: {} }
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({
        proposal_id: 'prop-stop-dedupe',
        action_kind: 'trader.stop',
        object_id: 'tr-grid-1',
        status: 'confirmed',
        warnings: [inFlightW],
        resolutionWarnings: [inFlightW],
        stopOutcomeKind: 'warning',
        stopPolling: true,
        operationId: 'op-1',
        stage: 'succeeded',
        resultPayload: {
          status: 'succeeded',
          cancel_items: [{ order_id: 'g1', status: 'pending' }],
          in_flight_cancel_risk: true,
        },
      }),
    })

    let card = screen.getByTestId('action-proposal-card-prop-stop-dedupe')
    expect(card.textContent?.match(/无法撤回/g) ?? []).toHaveLength(1)

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          proposal_id: 'prop-stop-dedupe',
          action_kind: 'trader.stop',
          object_id: 'tr-grid-1',
          status: 'confirmed',
          warnings: [inFlightW],
          resolutionWarnings: [],
          stopOutcomeKind: 'success',
          stopPolling: false,
          operationId: 'op-1',
          stage: 'succeeded',
          resultPayload: {
            status: 'succeeded',
            cancel_items: [
              { order_id: 'g1', status: 'cancelled' },
              { order_id: 'g2', status: 'filled' },
            ],
            in_flight_cancel_risk: true,
          },
        })}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    card = screen.getByTestId('action-proposal-card-prop-stop-dedupe')
    expect(card.textContent?.match(/无法撤回/g) ?? []).toHaveLength(1)
  })

  it('prevents clipping/overflow on long names and provides visible keyboard focus rings (AC-08, AC-09)', () => {
    const longName =
      'ExtremelyLongTraderNameWithoutSpaces_1234567890_ABCDEFGHIJKLMN'
    renderCard({
      proposal: makeProposal({
        target_name: longName,
        affected_traders: [
          { trader_id: 'tr-long', trader_name: longName, is_running: true },
        ],
      }),
    })

    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.className).toContain('overflow-hidden')
    const traderLabel = within(card).getByText(longName)
    expect(traderLabel.className).toContain('break-all')

    const confirmBtn = within(card).getByRole('button', { name: 'Confirm' })
    expect(confirmBtn.className).toContain('focus-visible:ring-2')
  })

  it('renders structured account clarification payload without guessing an account (AC-01)', () => {
    const clarification: ManualAccountClarification = {
      status: 'account_clarification_required',
      requires_account_selection: true,
      message: 'Multiple usable accounts found. Specify exchange_id.',
      accounts: [
        {
          exchange_id: 'gate-live-1',
          exchange: 'gate',
          name: 'Main Gate',
          account_name: 'Sub A',
          testnet: false,
        },
        {
          exchange_id: 'gate-test-2',
          exchange: 'gate',
          name: 'Test Gate',
          account_name: 'Paper',
          testnet: true,
        },
      ],
    }

    const { rerender } = render(
      <AccountClarificationCard clarification={clarification} language="en" />
    )
    const box = screen.getByTestId('account-clarification-card')
    expect(box).toHaveTextContent(
      'Multiple trading accounts are available. Specify the account name in your reply.'
    )
    expect(box).toHaveTextContent('Sub A')
    expect(box).toHaveTextContent('Live')
    expect(box).toHaveTextContent('Testnet')
    expect(box.textContent).not.toContain('exchange_id')
    expect(box.textContent).not.toContain('gate-live-1')
    expect(box.textContent).not.toContain('gate-test-2')
    expect(box).toHaveTextContent('Paper')

    rerender(
      <AccountClarificationCard clarification={clarification} language="zh" />
    )
    expect(box).toHaveTextContent('找到多个可用交易账户')
    expect(box).toHaveTextContent('Paper')
    expect(box.textContent).not.toContain('exchange_id')
    expect(box.textContent).not.toContain('gate-live-1')
  })

  it('disambiguates duplicate trader names with localized runtime state and zero trader_id text', () => {
    renderCard({
      focusContext: {
        ...focusAlpha,
        trader_id: 'uhta35-alpha',
        trader_name: 'DupAlpha',
      },
      proposal: makeProposal({
        affected_traders: [
          {
            trader_id: 'uhta35-alpha',
            trader_name: 'DupAlpha',
            is_running: false,
          },
          {
            trader_id: 'uhta35-beta',
            trader_name: 'DupAlpha',
            is_running: true,
          },
          {
            trader_id: 'uhta35-gamma',
            trader_name: 'UniqueGamma',
            is_running: false,
          },
        ],
        options: [
          { key: 'apply_shared', style: 'danger' },
          {
            key: 'fork_for_trader',
            style: 'primary',
          },
          { key: 'cancel', style: 'secondary' },
        ],
      }),
    })

    const trigger = screen.getByTestId('proposal-fork-target-prop-a1')
    expect(trigger).toHaveTextContent('DupAlpha · Stopped')
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).not.toContain('uhta35-alpha')
    expect(card.textContent).not.toContain('uhta35-beta')
    expect(card.textContent).not.toContain('uhta35-gamma')

    fireEvent.click(trigger)
    const listbox = screen.getByRole('listbox')
    expect(within(listbox).getByText('DupAlpha · Stopped')).toBeInTheDocument()
    expect(within(listbox).getByText('DupAlpha · Running')).toBeInTheDocument()
    expect(within(listbox).getByText('UniqueGamma')).toBeInTheDocument()
    expect(listbox.textContent).not.toContain('uhta35-')
  })

  it('shows runtime_status label when present on affected traders even when is_running is false', () => {
    renderCard({
      proposal: makeProposal({
        affected_traders: [
          {
            trader_id: 'tr-res',
            trader_name: 'RestrictedAlpha',
            is_running: false,
            desired_state: 'running',
            runtime_status: 'restricted',
          },
        ],
      }),
    })

    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('RestrictedAlpha')
    expect(card).toHaveTextContent('(Restricted)')
    expect(card).not.toHaveTextContent('(STOPPED)')
  })
})

describe('T10 AC-02 card business structure', () => {
  const nineKinds = [
    ['strategy.create', '创建策略', 'creating strategy'],
    ['strategy.update', '修改策略', 'updating strategy'],
    ['strategy.delete', '删除策略', 'deleting strategy'],
    ['trader.create', '创建交易员', 'creating trader'],
    ['trader.update', '修改交易员', 'updating trader'],
    ['trader.start', '启动交易员', 'starting trader'],
    ['trader.stop', '停止交易员', 'stopping trader'],
    ['trader.delete', '删除交易员', 'deleting trader'],
    ['trade.execute', '交易', 'trade'],
  ] as const

  it.each(nineKinds)(
    'localizes title for %s once with target_name and never raw action_kind or legacy title/summary',
    (kind, zhFragment, enFragment) => {
      const target = '业务对象Alpha'
      const uuidProposal = '550e8400-e29b-41d4-a716-446655440000'
      const uuidObject = '7c9e6679-7425-40de-944b-e07fc1f90ae7'
      const p = makeProposal({
        proposal_id: uuidProposal,
        object_id: uuidObject,
        action_kind: kind,
        target_name: target,
        affected_traders: [
          { trader_id: 'tr-focus', trader_name: target, is_running: false },
        ],
        warnings: [],
      })
      const legacy = p as unknown as Record<string, unknown>
      legacy.title = 'STALE_STORED_TITLE'
      legacy.summary = 'STALE_STORED_SUMMARY'

      const { rerender } = render(
        <ActionProposalCard
          proposal={p}
          focusContext={{ view_mode: 'trader', trader_id: 'tr-focus' }}
          language="zh"
          onResolve={vi.fn()}
        />
      )
      const card = screen.getByTestId(`action-proposal-card-${uuidProposal}`)
      expect(card).toHaveTextContent(zhFragment)
      expect(card).toHaveTextContent(target)
      expect(
        (card.textContent?.match(new RegExp(target, 'g')) ?? []).length
      ).toBe(1)
      expect(card.textContent).not.toContain('STALE_STORED_TITLE')
      expect(card.textContent).not.toContain('STALE_STORED_SUMMARY')
      expect(card.textContent?.toLowerCase()).not.toContain(kind.toLowerCase())
      expect(card.textContent).not.toContain(uuidProposal)
      expect(card.textContent).not.toContain(uuidObject)

      rerender(
        <ActionProposalCard
          proposal={p}
          focusContext={{ view_mode: 'trader', trader_id: 'tr-focus' }}
          language="en"
          onResolve={vi.fn()}
        />
      )
      expect(card).toHaveTextContent(enFragment)
      expect(card).toHaveTextContent(target)
      expect(card.textContent?.toLowerCase()).not.toContain(kind.toLowerCase())
    }
  )

  it('uses localized generic title for unknown action_kind and forbids confirmation', () => {
    const { onResolve } = renderCard({
      language: 'zh',
      proposal: makeProposal({
        action_kind: 'future.unknown_action',
        target_name: 'Alpha',
        options: [{ key: 'confirm' }, { key: 'cancel' }],
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).toContain('确认操作')
    expect(card.textContent).not.toContain('future.unknown_action')
    expect(card.textContent).not.toContain('FUTURE.UNKNOWN_ACTION')
    expect(within(card).queryByRole('button', { name: /确认执行/ })).toBeNull()
    expect(card.textContent).toContain('信息不足')
    expect(onResolve).not.toHaveBeenCalled()
  })

  it.each(['low', '', 'unexpected_risk_level', undefined] as Array<
    string | undefined
  >)('renders no risk badge or raw risk for risk=%s', (risk) => {
    renderCard({ proposal: makeProposal({ risk: risk as string | undefined }) })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(within(card).queryByTestId('proposal-risk-badge')).toBeNull()
    expect(card.textContent).not.toContain('unexpected_risk_level')
    expect(card.textContent).not.toContain('低风险')
    expect(card.textContent).not.toContain('Low risk')
  })

  it('shows localized medium and high risk badges with foreground text', () => {
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({ risk: 'medium' }),
    })
    let badge = screen.getByTestId('proposal-risk-badge')
    expect(badge).toHaveTextContent('中风险')
    expect(badge.className).toContain('text-foreground')

    rerender(
      <ActionProposalCard
        proposal={makeProposal({ risk: 'high' })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    badge = screen.getByTestId('proposal-risk-badge')
    expect(badge).toHaveTextContent('High risk')
    expect(badge.className).not.toContain('text-destructive ')
  })

  it('maps dotted fields, localizes enums, preserves numeric precision and shows Not captured for empty values', () => {
    const diff = [
      {
        field: 'risk_control.max_margin_usage',
        before: '0.5',
        after: '0.8',
        unit: '%',
      },
      { field: 'is_cross_margin', before: 'cross', after: 'isolated' },
      { field: 'is_running', before: 'true', after: 'false' },
      { field: 'position_side', before: 'long', after: 'short' },
      { field: 'stop_loss', before: '', after: '3010.125' },
      {
        field: 'custom_unknown_tech_field',
        before: '',
        after: 'mystery_internal_enum',
      },
      {
        field: 'totally_unknown_field_xyz',
        before: 'Momentum',
        after: 'Momentum v2',
      },
    ]
    const p = makeProposal({
      diff: diff.map((d) => ({
        ...d,
        label: 'OLD_LOCALIZED_LABEL',
      })) as never,
      warnings: [],
      options: [{ key: 'confirm' }, { key: 'cancel' }],
    })
    const { rerender } = render(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).toContain('最大保证金使用率')
    expect(card.textContent).not.toContain('risk_control.')
    expect(card.textContent).toContain('全仓')
    expect(card.textContent).toContain('逐仓')
    expect(card.textContent).toContain('运行中')
    expect(card.textContent).toContain('已停止')
    expect(card.textContent).toContain('多头')
    expect(card.textContent).toContain('空头')
    expect(card.textContent).toContain('3010.125')
    expect(card.textContent).toContain('未采集')
    expect(card.textContent).not.toContain('无')
    expect(card.textContent).not.toContain('None')
    expect(card.textContent).not.toContain('mystery_internal_enum')
    expect(card.textContent).not.toContain('custom_unknown_tech_field')
    expect(card.textContent).not.toContain('totally_unknown_field_xyz')
    expect(card.textContent).not.toContain('OLD_LOCALIZED_LABEL')

    rerender(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(card.textContent).toContain('Max Margin Usage')
    expect(card.textContent).toContain('Cross')
    expect(card.textContent).toContain('Isolated')
    expect(card.textContent).toContain('Running')
    expect(card.textContent).toContain('Stopped')
    expect(card.textContent).toContain('Long')
    expect(card.textContent).toContain('Short')
    expect(card.textContent).toContain('Not captured')
    expect(card.textContent).not.toContain('未采集')
    expect(card.textContent).not.toContain('mystery_internal_enum')
  })

  it('renders partial take-profit 0.64 / 1.285 facts and new prices with replacement warning exactly once', () => {
    renderCard({
      language: 'zh',
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'ETHUSDT',
        diff: [
          { field: 'symbol', before: '', after: 'ETHUSDT' },
          { field: 'position_side', before: '', after: 'short' },
          { field: 'position_quantity', before: '', after: '1.285' },
          { field: 'observed_take_profit_quantity', before: '', after: '0.64' },
          { field: 'observed_take_profit_price', before: '', after: '3012.5' },
          { field: 'target_price', before: '', after: '3128.4' },
          {
            field: 'protection_impact',
            before: '',
            after: 'cancel_all_partial_and_replace_full',
          },
        ],
        warnings: [
          { code: 'protection_replace_full', params: { symbol: 'ETHUSDT' } },
          { code: 'protection_replace_full', params: { symbol: 'ETHUSDT' } },
        ],
        options: [
          { key: 'confirm_large', style: 'primary' },
          { key: 'cancel' },
        ],
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    for (const value of ['0.64', '1.285', '3012.5', '3128.4', 'ETHUSDT']) {
      expect(card.textContent).toContain(value)
    }
    expect(card.textContent).toContain('空头')
    const boxes = within(card).queryAllByTestId('proposal-warnings')
    expect(boxes).toHaveLength(1)
    expect(within(boxes[0]).getAllByRole('listitem')).toHaveLength(1)
    expect(card.textContent?.match(/先撤销/g)?.length ?? 0).toBe(1)
    expect(card.textContent).not.toContain(
      'cancel_all_partial_and_replace_full'
    )
    expect(card.textContent).not.toContain('protection_impact')

    renderCard({
      language: 'en',
      proposal: makeProposal({
        proposal_id: 'prop-en-tp',
        action_kind: 'trade.execute',
        target_name: 'ETHUSDT',
        diff: [
          { field: 'observed_take_profit_quantity', before: '', after: '0.64' },
          { field: 'position_quantity', before: '', after: '1.285' },
          { field: 'target_price', before: '', after: '3128.4' },
          {
            field: 'protection_impact',
            before: '',
            after: 'cancel_all_partial_and_replace_full',
          },
        ],
        warnings: [{ code: 'protection_replace_full', params: {} }],
        options: [
          { key: 'confirm_large', style: 'primary' },
          { key: 'cancel' },
        ],
      }),
    })
    const enCard = screen.getByTestId('action-proposal-card-prop-en-tp')
    expect(enCard.textContent).toContain('0.64')
    expect(enCard.textContent).toContain('1.285')
    expect(enCard.textContent).toContain('3128.4')
    expect(enCard.textContent?.match(/cancelled first/gi)?.length ?? 0).toBe(1)
  })

  it('shows affected traders only for multi-object or non-focus scope and never renders trader IDs', () => {
    const oneAlpha = [
      { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: true },
    ]
    const { rerender } = renderCard({
      language: 'en',
      focusContext: focusAlpha,
      proposal: makeProposal({ affected_traders: oneAlpha }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(within(card).queryByTestId('proposal-affected-traders')).toBeNull()

    rerender(
      <ActionProposalCard
        proposal={makeProposal({ affected_traders: oneAlpha })}
        focusContext={focusBeta}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(
      within(card).getByTestId('proposal-affected-traders')
    ).toHaveTextContent('Alpha')

    rerender(
      <ActionProposalCard
        proposal={makeProposal({ affected_traders: oneAlpha })}
        focusContext={{ view_mode: 'overview' }}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(
      within(card).getByTestId('proposal-affected-traders')
    ).toBeInTheDocument()

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          affected_traders: [
            ...oneAlpha,
            {
              trader_id: 'tr-alpha',
              trader_name: 'Alpha duplicate id',
              is_running: true,
            },
          ],
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(within(card).queryByTestId('proposal-affected-traders')).toBeNull()

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          affected_traders: [
            {
              trader_id: 'uuid-1111-alpha',
              trader_name: 'SameName',
              is_running: true,
              runtime_status: 'running',
            },
            {
              trader_id: 'uuid-2222-beta',
              trader_name: 'SameName',
              is_running: false,
              runtime_status: 'stopped',
            },
          ],
        })}
        focusContext={{ view_mode: 'overview' }}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    const scope = within(card).getByTestId('proposal-affected-traders')
    expect(scope.textContent).toContain('SameName')
    expect(scope.textContent).toContain('运行中')
    expect(scope.textContent).toContain('已停止')
    expect(card.textContent).not.toContain('uuid-1111-alpha')
    expect(card.textContent).not.toContain('uuid-2222-beta')
    expect(scope.textContent).not.toContain('running')
  })

  it('deduplicates warnings by code plus sorted params and never merges different targets or duplicates error code', () => {
    const warnBoxCount = (card: HTMLElement) =>
      within(card).queryAllByTestId('proposal-warnings')
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({
        warnings: [
          {
            code: 'strategy_clamp_field',
            params: { field: 'leverage', before: '5', after: '3' },
          },
          {
            code: 'strategy_clamp_field',
            params: { after: '3', field: 'leverage', before: '5' },
          },
          {
            code: 'strategy_running_version_hold',
            params: { trader_name: '交易员甲' },
          },
          {
            code: 'strategy_running_version_hold',
            params: { trader_name: '交易员乙' },
          },
          {
            code: 'mystery_warning_code_xyz',
            params: { raw: 'secret-param-value' },
          },
        ],
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    let boxes = warnBoxCount(card)
    expect(boxes).toHaveLength(1)
    expect(within(boxes[0]).getAllByRole('listitem')).toHaveLength(4)
    expect(card.textContent).toContain('交易员甲')
    expect(card.textContent).toContain('交易员乙')
    expect(card.textContent).not.toContain('mystery_warning_code_xyz')
    expect(card.textContent).not.toContain('secret-param-value')
    expect(card.textContent).not.toMatch(/\{[a-z_]+\}/)

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          status: 'confirmed',
          errorCode: 'PROPOSAL_STALE',
          reasonParams: {},
          warnings: [
            { code: 'initial_balance_reset', params: {} },
            { code: 'PROPOSAL_STALE', params: {} },
          ],
          resolutionWarnings: [{ code: 'initial_balance_reset', params: {} }],
        })}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    boxes = warnBoxCount(card)
    expect(boxes).toHaveLength(1)
    expect(within(boxes[0]).getAllByRole('listitem')).toHaveLength(1)
    expect(card.textContent).not.toContain('PROPOSAL_STALE')
  })

  it('uses localized option labels, ignores option.label, and keeps button variants clean', () => {
    const p = makeProposal({
      options: [
        { key: 'apply_shared', style: 'secondary' },
        { key: 'confirm', style: 'danger' },
        { key: 'mystery_future_option', style: 'danger' },
        { key: 'cancel', style: 'danger' },
      ],
    })
    for (const [i, opt] of p.options.entries()) {
      ;(opt as unknown as Record<string, unknown>).label = `WRONG_LABEL_${i}`
    }
    const { rerender } = render(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    const confirm = within(card).getByRole('button', { name: '确认执行' })
    const cancel = within(card).getByRole('button', { name: '取消' })
    expect(confirm).toHaveAttribute('type', 'button')
    expect(cancel.getAttribute('data-variant')).toBe('outline')
    expect(confirm.getAttribute('data-variant')).toBe('destructive')
    expect(confirm.className).toContain('bg-destructive')
    expect(confirm.className).not.toContain('text-white')
    expect(cancel.className).not.toContain('bg-destructive')
    for (const btn of within(card).getAllByRole('button')) {
      expect(btn.className).toContain('whitespace-normal')
      expect(btn.className).toContain('break-words')
    }
    const buttonsText = within(card)
      .getAllByRole('button')
      .map((b) => b.textContent)
      .join('|')
    expect(buttonsText).not.toContain('WRONG_LABEL')
    expect(buttonsText).not.toContain('mystery_future_option')

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          options: [
            { key: 'apply_shared', style: 'primary' },
            {
              key: 'fork_for_trader',
              style: 'primary',
              target_trader_id: 'tr-alpha',
            },
            { key: 'confirm', style: 'primary' },
            { key: 'cancel' },
          ],
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    const buttons = within(card).getAllByRole('button')
    expect(
      buttons.filter((b) => b.getAttribute('data-variant') === 'default')
    ).toHaveLength(1)
    expect(
      buttons.filter((b) => b.getAttribute('data-variant') === 'outline')
    ).toHaveLength(1)
  })

  it('does not preselect first fork target without focus match, disables fork until selected, and pins selection across language/focus', async () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const affected = [
      { trader_id: 'tr-first-111', trader_name: 'AlphaOne', is_running: false },
      { trader_id: 'tr-second-222', trader_name: 'BetaTwo', is_running: true },
    ]
    const base = makeProposal({
      target_name: 'SharedStrategy',
      affected_traders: affected,
      options: [
        { key: 'apply_shared', style: 'primary' },
        { key: 'fork_for_trader', style: 'primary' },
        { key: 'cancel', style: 'secondary' },
      ],
    })
    const { rerender } = render(
      <ActionProposalCard
        proposal={base}
        focusContext={{ view_mode: 'overview' }}
        language="zh"
        onResolve={onResolve}
      />
    )
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    const trigger = within(card).getByTestId('proposal-fork-target-prop-a1')
    expect(trigger).toHaveTextContent('请选择交易员')
    expect(trigger).not.toHaveTextContent('AlphaOne')
    const forkButton = within(card).getByRole('button', {
      name: /复制独立策略/,
    })
    expect(forkButton).toBeDisabled()
    fireEvent.click(forkButton)
    expect(onResolve).not.toHaveBeenCalled()

    fireEvent.click(trigger)
    fireEvent.click(await screen.findByRole('option', { name: /BetaTwo/ }))
    expect(trigger).toHaveTextContent('BetaTwo')
    expect(forkButton).not.toBeDisabled()

    rerender(
      <ActionProposalCard
        proposal={{ ...base, affected_traders: [...affected] }}
        focusContext={{ view_mode: 'trader', trader_id: 'tr-first-111' }}
        language="en"
        onResolve={onResolve}
      />
    )
    expect(trigger).toHaveTextContent('BetaTwo')
    expect(trigger).not.toHaveTextContent('AlphaOne')
    expect(card.textContent).not.toContain('tr-first-111')
    expect(card.textContent).not.toContain('tr-second-222')

    fireEvent.click(
      within(card).getByRole('button', { name: /Fork independent strategy/ })
    )
    await waitFor(() =>
      expect(onResolve).toHaveBeenCalledWith(
        expect.objectContaining({ proposal_id: 'prop-a1' }),
        expect.objectContaining({ key: 'fork_for_trader' }),
        'tr-second-222'
      )
    )
  })

  it('blocks confirmation for missing target_name, missing trade price, unknown status, and expiry while positive trade passes', () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const cases: Array<{
      name: string
      overrides: Partial<Parameters<typeof makeProposal>[0]>
    }> = [
      {
        name: 'blank target_name',
        overrides: {
          target_name: '   ',
          diff: [{ field: 'leverage', before: '3', after: '5' }],
        },
      },
      {
        name: 'trade update_take_profit without target price',
        overrides: {
          action_kind: 'trade.execute',
          target_name: 'ETHUSDT',
          diff: [
            { field: 'action', before: '', after: 'update_take_profit' },
            { field: 'symbol', before: '', after: 'ETHUSDT' },
            { field: 'target_price', before: '', after: '' },
          ],
          options: [{ key: 'confirm' }, { key: 'cancel' }],
        },
      },
      {
        name: 'unknown status',
        overrides: { status: 'archived_future' as never },
      },
      {
        name: 'expired expires_at',
        overrides: { expires_at: '2020-01-01T00:00:00Z' },
      },
    ]
    for (const [idx, item] of cases.entries()) {
      const pid = `prop-negative-${idx}`
      const { unmount } = render(
        <ActionProposalCard
          proposal={makeProposal({ ...item.overrides, proposal_id: pid })}
          focusContext={focusAlpha}
          language="zh"
          onResolve={onResolve}
        />
      )
      const card = screen.getByTestId(`action-proposal-card-${pid}`)
      expect(
        within(card).queryByRole('button', {
          name: /确认执行|全部修改|复制独立策略/,
        }),
        item.name
      ).toBeNull()
      expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
      unmount()
    }
    expect(onResolve).not.toHaveBeenCalled()

    renderCard({
      language: 'zh',
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'ETHUSDT',
        diff: [
          { field: 'action', before: '', after: 'update_take_profit' },
          { field: 'symbol', before: '', after: 'ETHUSDT' },
          { field: 'target_price', before: '', after: '3128.4' },
          { field: 'notional', before: '', after: '1500.00', unit: 'USDT' },
        ],
        options: [{ key: 'confirm' }, { key: 'cancel' }],
      }),
    })
    expect(screen.getByRole('button', { name: '确认执行' })).toBeEnabled()
  })

  it('never renders raw type codes, UUIDs, 数据依据, or normal success stage/operation/order ids', () => {
    const uuidObject = '123e4567-e89b-42d3-a456-426614174000'
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({
        action_kind: 'trader.stop',
        object_id: uuidObject,
        target_name: '网格 Alpha',
        warnings: [{ code: 'positions_protection_retained', params: {} }],
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    for (const forbidden of [
      'TRADER.STOP',
      'trader.stop',
      'get_backend_logs',
      uuidObject,
      'stage: saved',
      'stage: sent',
      '数据依据',
      'Data basis',
    ]) {
      expect(card.textContent).not.toContain(forbidden)
    }

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          status: 'confirmed',
          operationId: 'op_internal_999',
          stage: 'saved',
          resultPayload: {
            stage: 'saved',
            operation_id: 'op_internal_999',
            order_id: 'ord_12345',
            account_key: 'secret-account-key',
          },
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    for (const forbidden of [
      'op_internal_999',
      'ord_12345',
      'secret-account-key',
      'account_key',
      'order_id',
      'saved',
      'Saved',
    ]) {
      expect(card.textContent).not.toContain(forbidden)
    }
    expect(
      within(card).queryByRole('button', { name: /Details|详情/ })
    ).toBeNull()
  })
})

describe('T10 AC-03 countdown, controlled details, and C9 outcome views', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  function readCountdown(): string {
    return screen.getByTestId('proposal-countdown').textContent || ''
  }

  it('fixed expires_at countdown ticks without resetting on language switch, new object ref, or remount and hides on failed', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-30T12:00:00Z'))
    const p = makeProposal({
      expires_at: '2026-12-30T12:05:00Z',
      options: [{ key: 'confirm' }, { key: 'cancel' }],
    })
    const { rerender, unmount } = render(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    expect(readCountdown()).toBe('确认有效期剩余 5 分 0 秒')
    expect(screen.getByTestId('proposal-countdown')).not.toHaveAttribute(
      'aria-live'
    )

    act(() => {
      vi.advanceTimersByTime(30_000)
    })
    expect(readCountdown()).toBe('确认有效期剩余 4 分 30 秒')

    rerender(
      <ActionProposalCard
        proposal={{ ...p }}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(readCountdown()).toBe('Expires in 4 min 30 s')

    act(() => {
      vi.advanceTimersByTime(60_000)
    })
    expect(readCountdown()).toBe('Expires in 3 min 30 s')

    unmount()
    act(() => {
      vi.advanceTimersByTime(10_000)
    })
    const second = render(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    expect(readCountdown()).toBe('确认有效期剩余 3 分 20 秒')
    second.rerender(
      <ActionProposalCard
        proposal={{ ...p, status: 'failed' }}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    expect(screen.queryByTestId('proposal-countdown')).toBeNull()
    expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
    expect(screen.queryByRole('button', { name: '取消' })).toBeNull()
  })

  it('countdown reaching zero hides confirm buttons and countdown with local Expired and zero writes', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-30T12:00:00Z'))
    const onResolve = vi.fn()
    render(
      <ActionProposalCard
        proposal={makeProposal({
          expires_at: '2026-12-30T12:00:05Z',
          options: [{ key: 'confirm' }, { key: 'cancel' }],
        })}
        focusContext={focusAlpha}
        language="zh"
        onResolve={onResolve}
      />
    )
    expect(readCountdown()).toBe('确认有效期剩余 0 分 5 秒')
    act(() => {
      vi.advanceTimersByTime(5_000)
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(screen.queryByTestId('proposal-countdown')).toBeNull()
    expect(within(card).queryByRole('button', { name: '确认执行' })).toBeNull()
    expect(within(card).queryByRole('button', { name: '取消' })).toBeNull()
    expect(card.textContent).toContain('已过期')
    expect(onResolve).not.toHaveBeenCalled()
  })

  it('failed or reconcileRequired hides confirm/cancel buttons and countdown', () => {
    for (const overrides of [
      { status: 'failed' as const, errorCode: 'PROPOSAL_STALE' },
      {
        status: 'pending' as const,
        reconcileRequired: true,
        errorCode: 'PROPOSAL_EXECUTION_FAILED',
      },
    ]) {
      const { unmount } = renderCard({
        language: 'zh',
        onRecheckProposal: vi.fn(),
        proposal: makeProposal({
          ...overrides,
          options: [{ key: 'confirm' }, { key: 'cancel' }],
        }),
      })
      expect(screen.queryByTestId('proposal-countdown')).toBeNull()
      expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
      expect(screen.queryByRole('button', { name: '取消' })).toBeNull()
      unmount()
    }
  })

  it('details Collapsible only shows present safe rows and keeps expansion across language switch with zero requests', () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    const p = makeProposal({
      proposal_id: 'prop-secret-id-999',
      object_id: 'obj-secret-id-888',
      status: 'failed',
      errorCode: 'ACCOUNT_BUSY',
      reasonParams: { occupant_name: '长线' },
      operationId: 'op-safe_123',
      options: [{ key: 'confirm' }, { key: 'cancel' }],
    })
    const { rerender } = render(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    const card = screen.getByTestId('action-proposal-card-prop-secret-id-999')
    expect(card.textContent).toContain('失败')
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    expect(
      within(card).queryByRole('button', { name: /确认执行|取消/ })
    ).toBeNull()

    const toggle = within(card).getByRole('button', { name: '详情' })
    expect(toggle).toHaveAttribute('type', 'button')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle.className).toContain('text-muted-foreground')
    expect(card.textContent).not.toContain('ACCOUNT_BUSY')

    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    const dts = Array.from(card.querySelectorAll('dt')).map(
      (el) => el.textContent
    )
    const dds = Array.from(card.querySelectorAll('dd')).map(
      (el) => el.textContent
    )
    expect(dts).toEqual(['错误码', '操作号'])
    expect(dds).toEqual(['ACCOUNT_BUSY', 'op-safe_123'])
    expect(card.textContent).not.toContain('prop-secret-id-999')
    expect(card.textContent).not.toContain('obj-secret-id-888')
    expect(card.textContent).not.toContain('{')

    rerender(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    const enToggle = within(card).getByRole('button', { name: 'Details' })
    expect(enToggle).toHaveAttribute('aria-expanded', 'true')
    expect(
      Array.from(card.querySelectorAll('dt')).map((el) => el.textContent)
    ).toEqual(['Error code', 'Operation ID'])
    expect(
      Array.from(card.querySelectorAll('dd')).map((el) => el.textContent)
    ).toEqual(['ACCOUNT_BUSY', 'op-safe_123'])

    fireEvent.click(enToggle)
    expect(enToggle).toHaveAttribute('aria-expanded', 'false')
    expect(fetchSpy).not.toHaveBeenCalled()
    expect(api.getStopContext).not.toHaveBeenCalled()
  })

  it.each([
    [
      'normal pending with operationId',
      { status: 'pending', operationId: 'op-hide-1' },
    ],
    [
      'normal confirmed with operationId',
      { status: 'confirmed', stage: 'saved', operationId: 'op-hide-2' },
    ],
    [
      'pending_verification without errorCode',
      {
        status: 'confirmed',
        stage: 'pending_verification',
        operationId: 'op-hide-3',
        resultPayload: { stage: 'pending_verification' },
      },
    ],
    ['failed without code or operationId', { status: 'failed' }],
    [
      'local network error flag without code',
      { status: 'failed', hasLocalError: true },
    ],
    [
      'dirty lowercase/spaced/path code and bad op id',
      {
        status: 'failed',
        errorCode: 'start failed: gate refused',
        operationId: 'op with spaces',
      },
    ],
    [
      'lowercase snake code rejected for details',
      { status: 'failed', errorCode: 'lowercase_code' },
    ],
    [
      'proposal_id and object_id never act as operationId',
      {
        status: 'failed',
        proposal_id: 'prop-only-id',
        object_id: 'obj-only-id',
      },
    ],
  ])('renders no Details button for %s', (_name, overrides) => {
    const pid = (overrides as { proposal_id?: string }).proposal_id ?? 'prop-a1'
    renderCard({
      proposal: makeProposal({
        ...overrides,
        options: [{ key: 'confirm' }, { key: 'cancel' }],
      } as never),
    })
    expect(
      screen.queryByRole('button', { name: /^(详情|Details)$/ })
    ).toBeNull()
    expect(
      screen.getByTestId(`action-proposal-card-${pid}`).textContent
    ).not.toContain('start failed: gate refused')
  })

  it('details renders only operationId row when code absent and never leaks dirty strings in body', () => {
    const { rerender } = renderCard({
      language: 'en',
      proposal: makeProposal({
        status: 'failed',
        operationId: 'op_only_1',
        errorCode: undefined,
      }),
    })
    let card = screen.getByTestId('action-proposal-card-prop-a1')
    fireEvent.click(within(card).getByRole('button', { name: 'Details' }))
    expect(
      Array.from(card.querySelectorAll('dt')).map((el) => el.textContent)
    ).toEqual(['Operation ID'])
    expect(
      Array.from(card.querySelectorAll('dd')).map((el) => el.textContent)
    ).toEqual(['op_only_1'])
    fireEvent.click(within(card).getByRole('button', { name: 'Details' }))
    expect(
      within(card).getByRole('button', { name: 'Details' })
    ).toHaveAttribute('aria-expanded', 'false')

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          status: 'failed',
          errorCode: 'MODEL_RATE_LIMITED',
        })}
        focusContext={focusAlpha}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).not.toContain('MODEL_RATE_LIMITED')
    fireEvent.click(within(card).getByRole('button', { name: '详情' }))
    expect(
      Array.from(card.querySelectorAll('dt')).map((el) => el.textContent)
    ).toEqual(['错误码'])
    expect(
      Array.from(card.querySelectorAll('dd')).map((el) => el.textContent)
    ).toEqual(['MODEL_RATE_LIMITED'])
    expect(card.textContent).toContain('请求受限')
  })

  it('model error codes use describeModelErrorCode localized text without raw code outside details', () => {
    renderCard({
      language: 'en',
      proposal: makeProposal({
        status: 'failed',
        errorCode: 'REASONING_EFFORT_UNSUPPORTED',
        operationId: undefined,
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).not.toContain('REASONING_EFFORT_UNSUPPORTED')
    expect(card.textContent).toContain('thinking effort')
  })

  it('confirmed badge says 已确认 / Confirmed and never 已执行 or 已成交 as status badge', () => {
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({ status: 'confirmed' }),
    })
    expect(screen.getByTestId('proposal-status-badge')).toHaveTextContent(
      '已确认'
    )
    expect(screen.getByTestId('proposal-status-badge').textContent).not.toBe(
      '已执行'
    )
    expect(screen.getByTestId('proposal-status-badge').textContent).not.toBe(
      '已成交'
    )

    rerender(
      <ActionProposalCard
        proposal={makeProposal({ status: 'confirmed' })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(screen.getByTestId('proposal-status-badge')).toHaveTextContent(
      'Confirmed'
    )
  })

  it('pending_verification outcome banner has no success check, unknown filled quantity is never 0, shows verified filled and protection', () => {
    const p = makeProposal({
      action_kind: 'trade.execute',
      status: 'confirmed',
      stage: 'pending_verification',
      operationId: 'op-pv-secret',
      resultPayload: {
        stage: 'pending_verification',
        operation_id: 'op-pv-secret',
        verification: { checked: true, resent: false },
      },
    })
    const { rerender } = renderCard({ language: 'zh', proposal: p })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    const banner = within(card).getByTestId('proposal-outcome-banner')
    expect(banner).toHaveAttribute('role', 'status')
    expect(banner).toHaveAttribute('data-tone', 'warning')
    expect(banner.textContent).toContain('结果待核实')
    expect(banner.textContent).toMatch(/未.*重发/)
    expect(banner.textContent).toContain('成交量待核实')
    expect(banner.textContent).not.toContain('0')
    expect(card.querySelector('svg.lucide-check-circle-2')).toBeNull()
    for (const bad of [
      'op-pv-secret',
      'pending_verification',
      'stage:',
      'operation_id',
      'resent=false',
      'unproven',
    ]) {
      expect(card.textContent).not.toContain(bad)
    }

    rerender(
      <ActionProposalCard
        proposal={{
          ...p,
          resultPayload: {
            ...p.resultPayload,
            filled_quantity: 0.5,
            protection: { status: 'verified', coverage_valid: true },
          },
        }}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    const enBanner = within(card).getByTestId('proposal-outcome-banner')
    expect(enBanner.textContent).toContain('Outcome pending verification')
    expect(enBanner.textContent).toContain('Confirmed filled quantity')
    expect(enBanner.textContent).toContain('0.5')
    expect(enBanner.textContent).toContain('Protection verified')
    expect(card.querySelector('svg.lucide-check-circle-2')).toBeNull()
  })

  it('close_incomplete distinguishes known remaining 0.25 from quantity_known false without showing 0', () => {
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({
        action_kind: 'trade.execute',
        status: 'confirmed',
        stage: 'close_incomplete',
        operationId: 'op-ci-secret',
        resultPayload: {
          stage: 'close_incomplete',
          operation_id: 'op-ci-secret',
          symbol: 'SOLUSDT',
          remaining: {
            quantity_known: true,
            remaining_quantity: 0.25,
            filled_quantity: 1.035,
          },
        },
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    let banner = within(card).getByTestId('proposal-outcome-banner')
    expect(banner).toHaveAttribute('role', 'alert')
    expect(banner.textContent).toContain('平仓未完成')
    expect(banner.textContent).toContain('已成交')
    expect(banner.textContent).toContain('剩余数量')
    expect(banner.textContent).toContain('0.25')
    expect(banner.textContent).toContain('1.035')
    expect(banner.textContent).toContain('SOLUSDT')
    expect(banner.textContent).not.toContain('close_incomplete')
    expect(banner.textContent).not.toContain('operation_id')
    expect(banner.textContent).not.toContain('account_key')
    expect(card.textContent).not.toContain('op-ci-secret')
    expect(card.querySelector('svg.lucide-check-circle-2')).toBeNull()

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          action_kind: 'trade.execute',
          status: 'confirmed',
          stage: 'close_incomplete',
          resultPayload: {
            stage: 'close_incomplete',
            symbol: 'SOLUSDT',
            remaining: { quantity_known: false, remaining_quantity: 0 },
          },
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    banner = within(card).getByTestId('proposal-outcome-banner')
    expect(banner.textContent).toContain('Position close incomplete')
    expect(banner.textContent).toContain('Remaining quantity')
    expect(banner.textContent).toContain('Unknown')
    const remainingRow = within(banner)
      .getByText('Remaining quantity')
      .closest('div')
    expect(remainingRow?.textContent).not.toBe('Remaining quantity0')
    expect(remainingRow?.textContent).not.toBe('Remaining quantity 0')
  })

  it.each([
    'protection_unverified',
    'protection_unprotected',
    'protection_failed_closed',
  ])(
    'protection stage %s renders localized warning and mapped emergency stage without raw codes',
    (stage) => {
      const { rerender } = renderCard({
        language: 'zh',
        proposal: makeProposal({
          action_kind: 'trade.execute',
          status: 'confirmed',
          stage,
          resultPayload: {
            stage,
            symbol: 'BTCUSDT',
            operation_id: 'op-prot-1',
            order_id: 'ord-prot-1',
            protection: { status: 'unverified' },
            emergency_close: {
              stage: 'not_needed_no_position',
              order_id: 'em-ord-1',
            },
          },
        }),
      })
      const card = screen.getByTestId('action-proposal-card-prop-a1')
      let banner = within(card).getByTestId('proposal-outcome-banner')
      expect(banner).toHaveAttribute('role', 'alert')
      expect(banner.textContent).toContain('保护')
      expect(banner.textContent).toContain('无剩余持仓需应急平仓')
      expect(banner.textContent).not.toContain('not_needed_no_position')
      expect(banner.textContent).not.toContain(stage)
      expect(card.textContent).not.toContain('op-prot-1')
      expect(card.textContent).not.toContain('ord-prot-1')
      expect(card.textContent).not.toContain('em-ord-1')
      expect(card.querySelector('svg.lucide-check-circle-2')).toBeNull()

      rerender(
        <ActionProposalCard
          proposal={makeProposal({
            action_kind: 'trade.execute',
            status: 'confirmed',
            stage,
            resultPayload: {
              stage,
              emergency_close: { stage: 'not_needed_no_position' },
            },
          })}
          focusContext={focusAlpha}
          language="en"
          onResolve={vi.fn()}
        />
      )
      banner = within(card).getByTestId('proposal-outcome-banner')
      expect(banner.textContent).toContain(
        'No remaining position for emergency close'
      )
      expect(banner.textContent.toLowerCase()).toContain('protection')
      expect(banner.textContent).not.toContain('not_needed_no_position')
    }
  )

  it('not_sent and non-executing prepared show not sent; executing or dispatching show progress without op id', () => {
    for (const [status, stage] of [
      ['confirmed', 'not_sent'],
      ['confirmed', 'prepared'],
    ] as const) {
      const { unmount } = renderCard({
        language: 'zh',
        proposal: makeProposal({
          action_kind: 'trade.execute',
          status,
          stage,
          resultPayload: { stage, operation_id: 'op-ns-1' },
        }),
      })
      const banner = screen.getByTestId('proposal-outcome-banner')
      expect(banner.textContent).toContain('未发出')
      expect(banner.textContent).toContain('未送达')
      expect(banner.textContent).not.toContain('已提交委托')
      expect(banner.textContent).not.toContain('已成交')
      expect(banner.textContent).not.toContain('op-ns-1')
      unmount()
    }

    for (const [status, stage] of [
      ['executing', undefined],
      ['confirmed', 'dispatching'],
    ] as const) {
      const { unmount } = renderCard({
        language: 'en',
        proposal: makeProposal({
          action_kind: 'trade.execute',
          status,
          stage,
          operationId: 'op-exec-1',
          resultPayload: {
            ...(stage ? { stage } : {}),
            operation_id: 'op-exec-1',
          },
        }),
      })
      const banner = screen.getByTestId('proposal-outcome-banner')
      expect(banner.textContent).toMatch(/Executing|Submitting|In progress/i)
      expect(banner.textContent).not.toContain('Filled')
      expect(banner.textContent).not.toContain('op-exec-1')
      unmount()
    }
  })

  it('normal confirmed trade separates Filled with verifiable quantity from Order submitted', () => {
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'ETHUSDT',
        status: 'confirmed',
        stage: 'sent',
        operationId: 'op-tr-1',
        resultPayload: {
          stage: 'sent',
          symbol: 'ETHUSDT',
          filled_quantity: 0.5,
          requested_quantity: 0.5,
          fill_price: 3010.25,
          operation_id: 'op-tr-1',
          order_id: 'order-xyz',
        },
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    let banner = within(card).getByTestId('proposal-outcome-banner')
    expect(banner.textContent).toContain('已成交')
    expect(banner.textContent).toContain('0.5')
    expect(banner.textContent).toContain('3010.25')
    expect(banner.textContent).not.toContain('order-xyz')
    expect(card.textContent).not.toContain('op-tr-1')

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          action_kind: 'trade.execute',
          target_name: 'ETHUSDT',
          status: 'confirmed',
          stage: 'confirmed',
          resultPayload: { stage: 'confirmed', symbol: 'ETHUSDT' },
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    banner = within(card).getByTestId('proposal-outcome-banner')
    expect(banner.textContent).toContain('Order submitted')
    expect(banner.textContent).not.toContain('Filled')
  })

  it('bare PROPOSAL_EXECUTION_FAILED locked card shows original status badge, business reason, Recheck and Details and calls onRecheckProposal', () => {
    const onRecheckProposal = vi.fn()
    const p = makeProposal({
      status: 'pending',
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
      reasonParams: {},
      options: [{ key: 'confirm' }, { key: 'cancel' }],
      expires_at: '2099-01-01T12:05:00Z',
    })
    const { rerender } = renderCard({
      language: 'zh',
      onRecheckProposal,
      proposal: p,
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(within(card).getByTestId('proposal-status-badge')).toHaveTextContent(
      '待确认'
    )
    expect(card.textContent).not.toContain('start failed: gate refused')
    expect(card.textContent).toContain('勿重复提交')
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    expect(within(card).queryByRole('button', { name: '确认执行' })).toBeNull()
    expect(within(card).queryByRole('button', { name: '取消' })).toBeNull()

    fireEvent.click(within(card).getByRole('button', { name: '详情' }))
    expect(card.textContent).toContain('PROPOSAL_EXECUTION_FAILED')

    fireEvent.click(within(card).getByRole('button', { name: '重新核对' }))
    expect(onRecheckProposal).toHaveBeenCalledTimes(1)
    expect(onRecheckProposal).toHaveBeenCalledWith(p)

    rerender(
      <ActionProposalCard
        proposal={{ ...p, rechecking: true }}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
        onRecheckProposal={onRecheckProposal}
      />
    )
    const busyButton = within(card).getByRole('button', {
      name: /Checking|Re-check/,
    })
    expect(busyButton).toBeDisabled()
    expect(busyButton).toHaveAttribute('aria-busy', 'true')

    rerender(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(
      within(card).queryByRole('button', { name: /Re-check|Recheck/ })
    ).toBeNull()
    expect(within(card).queryByRole('button', { name: 'Confirm' })).toBeNull()
  })

  it('recheck notice failed and not_found show localized hints while keeping lock', () => {
    const p = makeProposal({
      status: 'pending',
      reconcileRequired: true,
      errorCode: 'PROPOSAL_EXECUTION_FAILED',
      recheckNotice: 'not_found',
    })
    const { rerender } = renderCard({
      language: 'zh',
      onRecheckProposal: vi.fn(),
      proposal: p,
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).toContain('暂未核实到原卡状态')
    expect(within(card).getByRole('button', { name: '重新核对' })).toBeEnabled()
    expect(within(card).queryByRole('button', { name: '确认执行' })).toBeNull()

    rerender(
      <ActionProposalCard
        proposal={{ ...p, recheckNotice: 'failed' }}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
        onRecheckProposal={vi.fn()}
      />
    )
    expect(card.textContent).toMatch(/Re-check failed|Could not re-check/i)
    expect(within(card).getByRole('button', { name: 'Re-check' })).toBeEnabled()
  })

  it('confirmed trade with failed/rejected stage never reports order submitted or filled', () => {
    for (const stage of ['failed', 'rejected']) {
      const { unmount } = renderCard({
        language: 'zh',
        proposal: makeProposal({
          action_kind: 'trade.execute',
          status: 'confirmed',
          stage,
          code: 'PROPOSAL_EXECUTION_FAILED',
          reasonParams: { reason_key: 'not_sent' },
          resultPayload: { stage },
        }),
      })
      const banner = screen.getByTestId('proposal-outcome-banner')
      expect(banner).toHaveAttribute('data-tone', 'error')
      expect(banner.textContent).toContain('未发送')
      expect(banner.textContent).not.toContain('已提交委托')
      expect(banner.textContent).not.toContain('已成交')
      unmount()
    }
  })

  it('ACCOUNT_BUSY without occupant_name renders generic localized busy text with zero identity or ID leak', () => {
    const { rerender } = renderCard({
      language: 'zh',
      proposal: makeProposal({
        status: 'failed',
        errorCode: 'ACCOUNT_BUSY',
        reasonParams: { with_positions: true },
        code: 'ACCOUNT_BUSY',
        params: { with_positions: true },
        warnings: [],
      }),
    })
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).toContain('占用')
    expect(card.textContent).not.toContain('occupant_name')
    expect(card.textContent).not.toContain('ACCOUNT_BUSY')
    expect(card.textContent).not.toMatch(/[0-9a-f]{8}-[0-9a-f]{4}-/i)

    rerender(
      <ActionProposalCard
        proposal={makeProposal({
          status: 'failed',
          errorCode: 'ACCOUNT_BUSY',
          reasonParams: {},
          warnings: [],
        })}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(card.textContent).toContain('in use by another occupant')
    expect(card.textContent).toContain('Only one trader')
    expect(card.textContent).not.toContain('occupant_name')
    expect(card.textContent).not.toContain('ACCOUNT_BUSY')
  })
})

describe('T10 R2 AC-02 trade size guard and same-name account disambiguation', () => {
  function renderCardWithEl(props: Partial<ActionProposalCardProps> = {}) {
    const r = renderCard(props)
    const card = r.container.querySelector(
      '[data-testid^="action-proposal-card-"]'
    ) as HTMLElement
    return { ...r, card }
  }

  function tradeDiff(
    extra: Array<{
      field: string
      before: string
      after: string
      unit?: string
    }>
  ) {
    return [
      { field: 'account', before: '', after: '账户甲 · gate · live' },
      { field: 'symbol', before: '', after: 'BTCUSDT' },
      ...extra,
    ]
  }

  it('blocks open trade confirm when quantity and notional are both missing or non-positive despite positive leverage/equity', () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const { card } = renderCardWithEl({
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: tradeDiff([
          { field: 'action', before: '', after: 'open_long' },
          { field: 'notional', before: '', after: '0.00', unit: 'USDT' },
          { field: 'leverage', before: '', after: '5', unit: 'x' },
          { field: 'equity', before: '', after: '8000.00', unit: 'USDT' },
          { field: 'stop_loss', before: '', after: '28000' },
        ]),
      }),
      onResolve,
    })
    expect(within(card).queryByRole('button', { name: '确认执行' })).toBeNull()
    expect(within(card).queryByRole('button', { name: 'Confirm' })).toBeNull()
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    expect(onResolve).not.toHaveBeenCalled()
  })

  it('blocks open trade confirm when quantity is 0 and notional is 0', () => {
    const { card } = renderCardWithEl({
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: tradeDiff([
          { field: 'action', before: '', after: 'open_short' },
          { field: 'quantity', before: '', after: '0' },
          { field: 'notional', before: '', after: '0.00', unit: 'USDT' },
          { field: 'leverage', before: '', after: '5', unit: 'x' },
        ]),
      }),
      language: 'zh',
    })
    expect(within(card).queryByRole('button', { name: '确认执行' })).toBeNull()
  })

  it('allows real-shaped open trade with positive quantity and notional, or positive notional alone', async () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const realOpen = renderCardWithEl({
      proposal: makeProposal({
        proposal_id: 'prop-open-real-q',
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: tradeDiff([
          { field: 'action', before: '', after: 'open_long' },
          { field: 'notional', before: '', after: '6000.00', unit: 'USDT' },
          { field: 'quantity', before: '', after: '0.2' },
          { field: 'leverage', before: '', after: '5', unit: 'x' },
          { field: 'equity', before: '', after: '8000.00', unit: 'USDT' },
        ]),
      }),
      language: 'zh',
      onResolve,
    })
    const confirmBtn = within(realOpen.card).getByRole('button', {
      name: '确认执行',
    })
    fireEvent.click(confirmBtn)
    await waitFor(() => expect(onResolve).toHaveBeenCalledTimes(1))

    const notionalOnly = renderCardWithEl({
      proposal: makeProposal({
        proposal_id: 'prop-open-notional-only',
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: tradeDiff([
          { field: 'action', before: '', after: 'open_long' },
          { field: 'notional', before: '', after: '250.00', unit: 'USDT' },
          { field: 'leverage', before: '', after: '5', unit: 'x' },
        ]),
      }),
      language: 'zh',
    })
    expect(
      within(notionalOnly.card).getByRole('button', { name: '确认执行' })
    ).toHaveProperty('disabled', false)
  })

  it('does not apply open-size guard to close trades with position_quantity', () => {
    const { card } = renderCardWithEl({
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'ETHUSDT',
        diff: [
          { field: 'action', before: '', after: 'close_long' },
          { field: 'position_quantity', before: '', after: '1.285' },
          { field: 'notional', before: '', after: '0.00', unit: 'USDT' },
        ],
      }),
      language: 'zh',
    })
    expect(
      within(card).getByRole('button', { name: '确认执行' })
    ).toHaveProperty('disabled', false)
  })

  it('blocks trade.execute when diff omits action row even with positive size', () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const { card } = renderCardWithEl({
      proposal: makeProposal({
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: tradeDiff([
          { field: 'quantity', before: '', after: '0.1' },
          { field: 'notional', before: '', after: '500.00', unit: 'USDT' },
        ]),
        options: [{ key: 'confirm' }, { key: 'cancel' }],
      }),
      language: 'zh',
      onResolve,
    })
    const confirm = within(card).queryByRole('button', { name: '确认执行' })
    expect(confirm === null || confirm.hasAttribute('disabled')).toBe(true)
    expect(within(card).getByText('信息不足，无法确认')).toBeInTheDocument()
    expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
    expect(onResolve).not.toHaveBeenCalled()
  })

  it('blocks trade.execute when action is unknown or update_stop_loss lacks positive target_price', () => {
    for (const diff of [
      tradeDiff([
        { field: 'action', before: '', after: 'teleport_position' },
        { field: 'quantity', before: '', after: '1' },
      ]),
      tradeDiff([
        { field: 'action', before: '', after: 'update_stop_loss' },
        { field: 'target_price', before: '3000', after: '0' },
      ]),
    ]) {
      const { card, unmount } = renderCardWithEl({
        proposal: makeProposal({
          action_kind: 'trade.execute',
          target_name: 'BTCUSDT',
          diff,
          options: [{ key: 'confirm' }, { key: 'cancel' }],
        }),
        language: 'zh',
      })
      const confirm = within(card).queryByRole('button', { name: '确认执行' })
      expect(confirm === null || confirm.hasAttribute('disabled')).toBe(true)
      expect(within(card).getByText('信息不足，无法确认')).toBeInTheDocument()
      unmount()
    }
  })

  it('allows open_long with notional and update_stop_loss with positive target_price', async () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const openCard = renderCardWithEl({
      proposal: makeProposal({
        proposal_id: 'prop-w03-open',
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: tradeDiff([
          { field: 'action', before: '', after: 'open_long' },
          { field: 'notional', before: '', after: '500.00', unit: 'USDT' },
        ]),
        options: [{ key: 'confirm' }, { key: 'cancel' }],
      }),
      language: 'zh',
      onResolve,
    })
    const openBtn = within(openCard.card).getByRole('button', {
      name: '确认执行',
    })
    expect(openBtn).toHaveProperty('disabled', false)
    fireEvent.click(openBtn)
    await waitFor(() => expect(onResolve).toHaveBeenCalledTimes(1))

    const slCard = renderCardWithEl({
      proposal: makeProposal({
        proposal_id: 'prop-w03-sl',
        action_kind: 'trade.execute',
        target_name: 'BTCUSDT',
        diff: tradeDiff([
          { field: 'action', before: '', after: 'update_stop_loss' },
          { field: 'target_price', before: '3000', after: '3128.4' },
        ]),
        options: [{ key: 'confirm' }, { key: 'cancel' }],
      }),
      language: 'zh',
    })
    expect(
      within(slCard.card).getByRole('button', { name: '确认执行' })
    ).toHaveProperty('disabled', false)
  })

  // Fixture fields below mirror real Go manualTradeCard / proposeTraderStart / proposeStrategyUpdate
  // and ProjectProposalWire account_contexts (DisplayName = "Name（AccountName）").
  function wireStartCard(
    proposalId: string,
    traderId: string,
    accountLabel: string,
    testnet?: boolean
  ) {
    return {
      proposal_id: proposalId,
      action_kind: 'trader.start',
      target_name: '同名交易员',
      diff: [
        { field: 'is_running', before: 'stopped', after: 'running' },
        { field: 'strategy_version', before: '', after: '1' },
      ],
      affected_traders: [
        {
          trader_id: traderId,
          trader_name: '同名交易员',
          is_running: false,
          desired_state: 'stopped',
          runtime_status: 'stopped',
        },
      ],
      warnings: [],
      options: [
        { key: 'confirm', style: 'primary' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: new Date(Date.now() + 290_000).toISOString(),
      created_at: new Date(Date.now() - 5_000).toISOString(),
      status: 'pending',
      channel: 'web',
      session_generation: 0,
      object_type: 'trader',
      object_id: traderId,
      object_version: 2,
      risk: 'high',
      params: {},
      account_contexts: {
        [traderId]: {
          account_label: accountLabel,
          ...(testnet !== undefined ? { testnet } : {}),
        },
      },
    }
  }

  it('renders distinct account context on same-name start cards even when showAffected is false and leaks no IDs', async () => {
    const { parseActionProposal } = await import('../../lib/api/agent')
    const p1 = parseActionProposal(
      wireStartCard('prop-t10r2-s1', 'tr-dup-alpha-1', 'Gate Sub A（账户甲）')
    )! as MessageActionProposal
    const p2 = parseActionProposal(
      wireStartCard('prop-t10r2-s2', 'tr-dup-beta-2', 'Gate Sub B（账户乙）')
    )! as MessageActionProposal

    const a = render(
      <ActionProposalCard
        proposal={p1}
        focusContext={{ view_mode: 'trader', trader_id: 'tr-dup-alpha-1' }}
        language="zh"
        onResolve={vi.fn().mockResolvedValue(undefined)}
      />
    )
    const b = render(
      <ActionProposalCard
        proposal={p2}
        focusContext={{ view_mode: 'trader', trader_id: 'tr-dup-beta-2' }}
        language="zh"
        onResolve={vi.fn().mockResolvedValue(undefined)}
      />
    )
    const ca = a.getByTestId('action-proposal-card-prop-t10r2-s1')
    const cb = b.getByTestId('action-proposal-card-prop-t10r2-s2')
    expect(within(ca).queryByTestId('proposal-affected-traders')).toBeNull()
    expect(within(cb).queryByTestId('proposal-affected-traders')).toBeNull()
    expect(ca.textContent).toContain('Gate Sub A（账户甲）')
    expect(cb.textContent).toContain('Gate Sub B（账户乙）')
    expect(ca.textContent).toContain('账户')
    expect(ca.textContent).not.toContain('账户乙')
    expect(cb.textContent).not.toContain('账户甲')
    expect(ca.textContent).not.toContain('tr-dup-alpha-1')
    expect(cb.textContent).not.toContain('tr-dup-beta-2')
    expect((ca.textContent || '').split('同名交易员').length - 1).toBe(1)
    expect(ca.textContent).not.toBe(cb.textContent)
  })

  it('localizes testnet badge in account context and renders nothing extra without account_contexts', () => {
    const p = {
      ...makeProposal({
        action_kind: 'trader.start',
        target_name: 'Alpha',
        affected_traders: [
          { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: false },
        ],
      }),
      account_contexts: {
        'tr-alpha': { account_label: 'Gate（模拟甲）', testnet: true },
      },
    } as MessageActionProposal
    const view = render(
      <ActionProposalCard
        proposal={p}
        focusContext={{ view_mode: 'trader', trader_id: 'tr-alpha' }}
        language="zh"
        onResolve={vi.fn()}
      />
    )
    const card = view.getByTestId('action-proposal-card-prop-a1')
    expect(card.textContent).toContain('Gate（模拟甲）')
    expect(card.textContent).toContain('测试网')
    view.rerender(
      <ActionProposalCard
        proposal={p}
        focusContext={{ view_mode: 'trader', trader_id: 'tr-alpha' }}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(card.textContent).toContain('Testnet')
    expect(card.textContent).toContain('Account')
    expect(card.textContent).not.toContain('测试网')
    view.unmount()

    const legacy = renderCardWithEl({
      proposal: makeProposal({
        action_kind: 'trader.start',
        target_name: 'Alpha',
        affected_traders: [
          { trader_id: 'tr-alpha', trader_name: 'Alpha', is_running: false },
        ],
      }),
    })
    expect(
      within(legacy.card).queryByTestId('proposal-account-context')
    ).toBeNull()
  })

  function sharedForkCard(
    withAccountContexts: boolean,
    identicalAccountLabel = false
  ) {
    const ac: Record<string, { account_label: string }> = identicalAccountLabel
      ? {
          'tr-dup-alpha-1': { account_label: '同名账户（同名）' },
          'tr-dup-beta-2': { account_label: '同名账户（同名）' },
        }
      : {
          'tr-dup-alpha-1': { account_label: 'Gate Sub A（账户甲）' },
          'tr-dup-beta-2': { account_label: 'Gate Sub B（账户乙）' },
        }
    return makeProposal({
      proposal_id: 'prop-shared-fork-r2',
      action_kind: 'strategy.update',
      target_name: '同名共用策略',
      diff: [
        {
          field: 'ai_config.risk_control.btc_eth_max_leverage',
          before: '5',
          after: '7',
        },
      ],
      affected_traders: [
        {
          trader_id: 'tr-dup-alpha-1',
          trader_name: '同名交易员',
          is_running: false,
          desired_state: 'stopped',
          runtime_status: 'stopped',
        },
        {
          trader_id: 'tr-dup-beta-2',
          trader_name: '同名交易员',
          is_running: false,
          runtime_status: 'stopped',
        },
      ],
      warnings: [],
      options: [
        { key: 'apply_shared', style: 'danger' },
        { key: 'fork_for_trader', style: 'primary' },
        { key: 'cancel', style: 'secondary' },
      ],
      risk: 'medium',
      ...(withAccountContexts ? { account_contexts: ac } : {}),
    })
  }

  it('fork dropdown options and selected trigger/button distinguish same-name traders by account and enable explicit fork', async () => {
    const onResolve = vi.fn().mockResolvedValue(undefined)
    const p = sharedForkCard(true)
    const { card } = renderCardWithEl({
      proposal: p,
      focusContext: { view_mode: 'overview' },
      language: 'zh',
      onResolve,
    })
    expect(card.textContent).not.toContain('tr-dup-alpha-1')
    expect(card.textContent).not.toContain('tr-dup-beta-2')
    const trigger = within(card).getByTestId(
      'proposal-fork-target-prop-shared-fork-r2'
    )
    expect(trigger.textContent).toContain('请选择交易员')
    const forkBtn = within(card).getByRole('button', { name: /复制独立策略/ })
    expect(forkBtn).toHaveProperty('disabled', true)
    fireEvent.click(forkBtn)
    expect(onResolve).not.toHaveBeenCalled()

    fireEvent.click(trigger)
    const options = await screen.findAllByRole('option')
    expect(options).toHaveLength(2)
    const labels = options.map((o) => o.textContent || '')
    expect(new Set(labels).size).toBe(2)
    expect(labels[0]).toContain('Gate Sub A（账户甲）')
    expect(labels[1]).toContain('Gate Sub B（账户乙）')
    for (const l of labels) {
      expect(l).not.toContain('tr-dup-alpha-1')
      expect(l).not.toContain('tr-dup-beta-2')
    }
    fireEvent.click(options[1])
    expect(trigger.textContent).toContain('Gate Sub B（账户乙）')
    expect(trigger.textContent).not.toContain('Gate Sub A（账户甲）')
    expect(forkBtn).toHaveProperty('disabled', false)
    expect(forkBtn.textContent).toContain('账户乙')
    fireEvent.click(forkBtn)
    await waitFor(() =>
      expect(onResolve).toHaveBeenCalledWith(
        expect.objectContaining({ proposal_id: 'prop-shared-fork-r2' }),
        expect.objectContaining({ key: 'fork_for_trader' }),
        'tr-dup-beta-2'
      )
    )
  })

  it('keeps fork disabled after selection and shows sameNameHint when labels still collide, never calling onResolve', () => {
    for (const mode of ['absent', 'colliding-account'] as const) {
      const onResolve = vi.fn().mockResolvedValue(undefined)
      const p =
        mode === 'absent' ? sharedForkCard(false) : sharedForkCard(true, true)
      const { card, unmount } = renderCardWithEl({
        proposal: p,
        focusContext: { view_mode: 'overview' },
        language: 'zh',
        onResolve,
      })
      const trigger = within(card).getByTestId(
        'proposal-fork-target-prop-shared-fork-r2'
      )
      expect(trigger.textContent).toContain('请选择交易员')
      const forkBtn = within(card).getByRole('button', { name: /复制独立策略/ })
      expect(forkBtn).toHaveProperty('disabled', true)
      expect(card.textContent).toContain('同名')

      fireEvent.click(trigger)
      const options = screen.getAllByRole('option')
      expect(options).toHaveLength(2)
      fireEvent.click(options[1])
      expect(forkBtn).toHaveProperty('disabled', true)
      expect(card.textContent).toContain('同名')
      fireEvent.click(forkBtn)
      expect(onResolve).not.toHaveBeenCalled()
      expect(card.textContent).not.toContain('tr-dup-alpha-1')
      expect(card.textContent).not.toContain('tr-dup-beta-2')
      unmount()
    }
  })
})

describe('T10 R2 AC-03 wire code and result.operation_id 详情 guard', () => {
  function renderCardWithEl(props: Partial<ActionProposalCardProps> = {}) {
    const r = renderCard(props)
    const card = r.container.querySelector(
      '[data-testid^="action-proposal-card-"]'
    ) as HTMLElement
    return { ...r, card }
  }

  function parseFailed(overrides: Record<string, unknown>) {
    return import('../../lib/api/agent').then(
      ({ parseActionProposal }) =>
        parseActionProposal({
          proposal_id: 'prop-wire-details-r2',
          action_kind: 'trader.start',
          target_name: '短线',
          diff: [{ field: 'is_running', before: 'stopped', after: 'running' }],
          affected_traders: [],
          warnings: [],
          options: [{ key: 'confirm' }, { key: 'cancel' }],
          expires_at: new Date(Date.now() + 290_000).toISOString(),
          created_at: new Date(Date.now() - 10_000).toISOString(),
          status: 'failed',
          channel: 'web',
          session_generation: 0,
          object_type: 'trader',
          object_id: 'tr-secret-999',
          object_version: 1,
          risk: 'high',
          params: {},
          ...overrides,
        })! as MessageActionProposal
    )
  }

  it('shows 详情 from wire code + result.operation_id, expands safely with 0 fetch, localizes with 0 fetch', async () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    const p = await parseFailed({
      code: 'ACCOUNT_BUSY',
      params: { occupant_name: '长线' },
      result: { stage: 'failed', operation_id: 'op-1' },
    })
    expect(p.code).toBe('ACCOUNT_BUSY')
    expect(p.errorCode).toBeUndefined()
    const { card, rerender } = renderCardWithEl({ proposal: p, language: 'zh' })
    expect(card.textContent).toContain('长线')
    const toggle = within(card).queryByRole('button', { name: '详情' })
    expect(toggle).not.toBeNull()
    fireEvent.click(toggle!)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    const dl = card.querySelector('dl')
    expect(dl?.textContent).toContain('ACCOUNT_BUSY')
    expect(dl?.textContent).toContain('op-1')
    expect(dl?.textContent).not.toContain('occupant_name')
    expect(dl?.textContent).not.toContain('tr-secret-999')
    expect(dl?.textContent).not.toContain('prop-wire-details-r2')
    expect(fetchSpy).not.toHaveBeenCalled()

    rerender(
      <ActionProposalCard
        proposal={p}
        focusContext={focusAlpha}
        language="en"
        onResolve={vi.fn()}
      />
    )
    expect(
      within(card).getByRole('button', { name: 'Details' })
    ).toHaveAttribute('aria-expanded', 'true')
    expect(card.textContent).toContain('Error code')
    expect(card.textContent).toContain('ACCOUNT_BUSY')
    expect(card.textContent).toContain('op-1')
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('shows 详情 when only wire result.operation_id is present and shows only operation row', async () => {
    const p = await parseFailed({
      code: undefined,
      result: { stage: 'failed', operation_id: 'op_only_wire_9' },
    })
    const { card } = renderCardWithEl({ proposal: p, language: 'en' })
    const toggle = within(card).queryByRole('button', { name: 'Details' })
    expect(toggle).not.toBeNull()
    fireEvent.click(toggle!)
    const dl = card.querySelector('dl')
    expect(dl?.textContent).toContain('op_only_wire_9')
    expect(dl?.textContent).not.toContain('Error code')
  })

  it('hides 详情 for unsafe wire code/operation_id and for normal confirmed success with operation_id', async () => {
    for (const badCode of ['raw sql error', 'lower_case', 'A'.repeat(65)]) {
      const p = await parseFailed({
        code: badCode,
        result: { stage: 'failed', operation_id: '../etc/passwd' },
      })
      const { card, unmount } = renderCardWithEl({
        proposal: p,
        language: 'zh',
      })
      expect(
        within(card).queryByRole('button', { name: /详情|Details/ })
      ).toBeNull()
      unmount()
    }
    const ok = await parseFailed({
      status: 'confirmed',
      code: undefined,
      result: { stage: 'saved', operation_id: 'op-ok-1' },
    })
    const { card } = renderCardWithEl({ proposal: ok, language: 'zh' })
    expect(
      within(card).queryByRole('button', { name: /详情|Details/ })
    ).toBeNull()
    expect(card.textContent).not.toContain('op-ok-1')
  })

  it('renders failed+not_sent and failed+prepared cards without confirm/cancel/countdown or green check in zh and en', () => {
    for (const st of ['not_sent', 'prepared']) {
      for (const lang of ['zh', 'en'] as const) {
        const { card, unmount } = renderCardWithEl({
          proposal: makeProposal({
            action_kind: 'trade.execute',
            target_name: 'ETHUSDT',
            status: 'failed',
            stage: st,
            code: 'PROPOSAL_EXECUTION_FAILED',
            params: {},
            result: { stage: st, operation_id: 'op-ns-real' },
            resultPayload: { stage: st, operation_id: 'op-ns-real' },
          }),
          language: lang,
        })
        if (lang === 'zh') {
          expect(card.textContent).toMatch(/未发出|未送达|未发送/)
        } else {
          expect((card.textContent || '').toLowerCase()).toContain('not sent')
        }
        expect(card.textContent).not.toContain('已成交')
        expect(card.textContent).not.toContain('已提交委托')
        expect(
          within(card).queryByRole('button', { name: /确认|Confirm/ })
        ).toBeNull()
        expect(
          within(card).queryByRole('button', { name: /取消|Cancel/ })
        ).toBeNull()
        expect(within(card).queryByTestId('proposal-countdown')).toBeNull()
        expect(card.querySelector('svg.lucide-check-circle-2')).toBeNull()
        unmount()
      }
    }
  })
})
