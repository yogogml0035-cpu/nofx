import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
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
        warnings: [{ code: 'large_order_review', params: { notional: '25000' } }],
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
    expect(card).toHaveTextContent('Expires at')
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
    expect(within(card).queryAllByRole('button')).toHaveLength(0)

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
            remaining: { remaining_quantity: 0.25 },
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
    expect(card).toHaveTextContent('Returned original result')
    expect(card).not.toHaveTextContent('op-trade-7')
    expect(card).not.toHaveTextContent('ord-99')
    expect(card).not.toHaveTextContent('pending_verification')
    expect(card).toHaveTextContent('Pending verification (not resent)')
    expect(card).toHaveTextContent('Protection verified')
    expect(card).toHaveTextContent('0.25')
    expect(card).toHaveTextContent('Not needed (no position)')
    expect(card).not.toHaveTextContent('not_needed_no_position')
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
      screen.getByTestId('action-proposal-card-prop-a1')
    ).toHaveTextContent('Bound target')
    fireEvent.click(screen.getByRole('button', { name: /Fork independent strategy/i }))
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

    render(
      <AccountClarificationCard clarification={clarification} language="en" />
    )
    const box = screen.getByTestId('account-clarification-card')
    expect(box).toHaveTextContent(
      'Multiple usable accounts found. Specify exchange_id.'
    )
    expect(box).toHaveTextContent('gate-live-1')
    expect(box).toHaveTextContent('Sub A')
    expect(box).toHaveTextContent('Live')
    expect(box).toHaveTextContent('gate-test-2')
    expect(box).toHaveTextContent('Testnet')
  })

  it('disambiguates duplicate trader names with trader_id in the fork target dropdown and bound label', () => {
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
    expect(trigger).toHaveTextContent('DupAlpha · uhta35-alpha')
    const card = screen.getByTestId('action-proposal-card-prop-a1')
    expect(card).toHaveTextContent('DupAlpha · uhta35-alpha')
    expect(card).toHaveTextContent('DupAlpha · uhta35-beta')

    fireEvent.click(trigger)
    const listbox = screen.getByRole('listbox')
    expect(
      within(listbox).getByText('DupAlpha · uhta35-alpha')
    ).toBeInTheDocument()
    expect(
      within(listbox).getByText('DupAlpha · uhta35-beta')
    ).toBeInTheDocument()
    expect(within(listbox).getByText('UniqueGamma')).toBeInTheDocument()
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
