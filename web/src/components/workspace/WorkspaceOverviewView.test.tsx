import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { WorkspaceOverviewView } from './WorkspaceOverviewView'
import { WorkspaceOverviewStrip } from './WorkspaceOverviewStrip'
import type {
  WorkspaceAccountCoverage,
  WorkspaceContributionAmount,
  WorkspaceSummary,
  WorkspaceTraderSummary,
} from '../../types'

vi.mock('../charts/ComparisonChart', () => ({
  ComparisonChart: () => <div data-testid="comparison-chart" />,
}))

function zeroAmount(): WorkspaceContributionAmount {
  return {
    present: false,
    complete: true,
    amount_known: true,
    state: 'known_zero',
    net: '0',
    known_subtotal: '0',
    gaps: [],
  }
}

function overviewTrader(
  overrides: Partial<WorkspaceTraderSummary> = {}
): WorkspaceTraderSummary {
  return {
    trader_id: 'tr-1',
    trader_name: 'Alpha',
    is_running: false,
    runtime_status: 'stopped',
    ai_model: 'deepseek',
    exchange_id: 'ex-shared',
    exchange_name: 'Gate（sub）',
    shared_account: true,
    strategy_id: 's-1',
    strategy_name: 'Momentum',
    present: true,
    amount_known: true,
    state: 'known',
    net: '200',
    known_subtotal: '200',
    complete: true,
    pending_review: false,
    gaps: [],
    return: 0.2,
    total_equity: 1200,
    position_count: 0,
    margin_used_pct: 10,
    safe_mode: false,
    protection_monitor_state: 'running',
    open_blocked: false,
    snapshot_available: true,
    last_updated_at: null,
    ...overrides,
  }
}

function overviewSummary(
  traders: WorkspaceTraderSummary[],
  overrides: Partial<WorkspaceSummary> = {}
): WorkspaceSummary {
  const uniqueAccounts = new Set(
    traders.map((tr) => tr.exchange_id || tr.trader_id)
  )
  const coveredAccounts = new Set(
    traders
      .filter((tr) => tr.snapshot_available)
      .map((tr) => tr.exchange_id || tr.trader_id)
  )
  const covered = coveredAccounts.size
  const total = uniqueAccounts.size
  const coverage: WorkspaceAccountCoverage = overrides.account_coverage ?? {
    covered,
    total,
    account_count: covered > 0 ? covered : total,
    coverage: `${covered}/${total}`,
    cold_start_fallback: covered === 0 && total > 0,
    unverified: 0,
  }
  const totalNet = traders.reduce(
    (sum, trader) => sum + (trader.net === null ? 0 : Number(trader.net)),
    0
  )
  const netStr = String(Number(totalNet.toFixed(2)))
  const traderContribution: WorkspaceContributionAmount =
    overrides.trader_contribution ?? {
      present: traders.length > 0,
      complete: traders.every((tr) => tr.complete),
      amount_known: traders.every((tr) => tr.amount_known && tr.net !== null),
      state: traders.every((tr) => tr.amount_known && tr.net !== null)
        ? totalNet === 0
          ? 'known_zero'
          : 'known'
        : 'unknown',
      net: traders.every((tr) => tr.amount_known && tr.net !== null)
        ? netStr
        : null,
      known_subtotal: netStr,
      gaps: [],
    }
  const positions = overrides.positions ?? []

  return {
    from: '2026-12-22T10:00:00Z',
    to: '2026-12-29T10:00:00Z',
    hours: 168,
    revision: 7,
    account_coverage: coverage,
    trader_contribution: traderContribution,
    known_unattributed: zeroAmount(),
    manual_only: zeroAmount(),
    manual_independent: zeroAmount(),
    completeness: {
      complete: traderContribution.complete,
      known_subtotal: traderContribution.known_subtotal,
      pending_review: false,
      gaps: [],
    },
    conservation: [],
    traders,
    total_equity: traders.reduce(
      (sum, trader) => sum + (trader.total_equity ?? 0),
      0
    ),
    total_pnl: totalNet,
    equity_available: covered > 0,
    account_count: coverage.account_count,
    running_count: traders.filter(
      (trader) => (trader.runtime_status ?? (trader.is_running ? 'running' : 'stopped')) === 'running'
    ).length,
    total_positions: positions.length,
    managed_position_count: positions.filter((p) => !p.manual && !p.pending)
      .length,
    manual_position_count: positions.filter((p) => Boolean(p.manual)).length,
    pending_position_count: positions.filter((p) => Boolean(p.pending)).length,
    alert_count: traders.filter(
      (trader) =>
        trader.safe_mode ||
        trader.open_blocked ||
        Boolean(trader.protection_alert_level)
    ).length,
    positions,
    ...overrides,
  }
}

function requireElement(node: Element | null): asserts node is HTMLElement {
  if (!node) throw new Error('expected an element')
}

describe('WorkspaceOverviewView aggregated position protection & management', () => {
  it('never renders stale, invalid-coverage, or uncaptured snapshots as fully protected', () => {
    const now = Date.now()
    const summary = overviewSummary(
      [overviewTrader({ is_running: true, runtime_status: 'running', position_count: 4 })],
      {
        total_equity: 10000,
        total_positions: 4,
        positions: [
          {
            lifecycle_id: 'lc-1',
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            management_status: 'trader',
            symbol: 'BTCUSDT',
            side: 'long',
            quantity: 0.1,
            entry_price: 95000,
            leverage: 10,
            entry_time: now - 60_000,
            protection_status: 'both_active',
            protection_coverage_valid: true,
            protection_captured_at_ms: now - 5_000,
            protection_stale_after_ms: 90_000,
            stop_loss: 93000,
            take_profit: 100000,
          },
          {
            lifecycle_id: 'lc-2',
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            management_status: 'trader',
            symbol: 'ETHUSDT',
            side: 'long',
            quantity: 1,
            entry_price: 3400,
            leverage: 5,
            entry_time: now - 120_000,
            protection_status: 'both_active',
            protection_coverage_valid: true,
            protection_captured_at_ms: now - 180_000,
            protection_stale_after_ms: 90_000,
            stop_loss: 3200,
            take_profit: 3800,
          },
          {
            lifecycle_id: 'lc-3',
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            management_status: 'trader',
            symbol: 'SOLUSDT',
            side: 'short',
            quantity: 10,
            entry_price: 200,
            leverage: 5,
            entry_time: now - 60_000,
            protection_status: 'both_active',
            protection_coverage_valid: false,
            protection_captured_at_ms: now - 5_000,
            protection_stale_after_ms: 90_000,
            protection_reason: 'qty mismatch',
            stop_loss: 210,
            take_profit: 180,
          },
          {
            lifecycle_id: 'lc-4',
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            management_status: 'trader',
            symbol: 'DOGEUSDT',
            side: 'long',
            quantity: 1000,
            entry_price: 0.3,
            leverage: 3,
            entry_time: now - 60_000,
            protection_status: 'both_active',
            protection_coverage_valid: true,
            stop_loss: 0.25,
            take_profit: 0.4,
          },
        ],
      }
    )

    render(
      <WorkspaceOverviewView
        summary={summary}
        language="en"
        onSelectTrader={vi.fn()}
      />
    )

    const table = screen.getByTestId('overview-positions-table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(4)

    const freshBadge = within(rows[0]).getByText('both active')
    expect(freshBadge.className).toContain('text-nofx-success')

    expect(within(rows[1]).queryByText('both active')).toBeNull()
    const staleBadge = within(rows[1]).getByText('stale snapshot')
    expect(staleBadge.className).toContain('text-amber-700')
    expect(staleBadge.className).not.toContain('text-nofx-success')

    expect(within(rows[2]).queryByText('both active')).toBeNull()
    const invalidBadge = within(rows[2]).getByText(/unreadable/i)
    expect(invalidBadge.className).toContain('text-nofx-danger')
    expect(invalidBadge.className).not.toContain('text-nofx-success')

    expect(within(rows[3]).queryByText('both active')).toBeNull()
    expect(within(rows[3]).getByText('not captured yet')).toBeInTheDocument()
  })

  it('keeps hedged long/short distinct, shows management relations, counts manual once, and skips navigation for unattributed manual positions', () => {
    const onSelectTrader = vi.fn()
    const now = Date.now()
    const summary = overviewSummary(
      [overviewTrader({ trader_id: 'tr-1', trader_name: 'Alpha' })],
      {
        total_positions: 3,
        managed_position_count: 2,
        manual_position_count: 1,
        pending_position_count: 0,
        positions: [
          {
            lifecycle_id: 'lc-btc-long',
            account_key: 'acct-a',
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            exchange_name: 'Gate（sub）',
            shared_account: true,
            management_status: 'trader',
            manual: false,
            pending: false,
            symbol: 'BTCUSDT',
            side: 'long',
            quantity: 0.2,
            entry_price: 95000,
            leverage: 10,
            entry_time: now - 10_000,
            protection_status: 'missing',
            stop_loss: 0,
            take_profit: 0,
          },
          {
            lifecycle_id: 'lc-btc-short',
            account_key: 'acct-a',
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            exchange_name: 'Gate（sub）',
            shared_account: true,
            management_status: 'trader',
            manual: false,
            pending: false,
            symbol: 'BTCUSDT',
            side: 'short',
            quantity: 0.1,
            entry_price: 96000,
            leverage: 10,
            entry_time: now - 8_000,
            protection_status: 'missing',
            stop_loss: 0,
            take_profit: 0,
          },
          {
            lifecycle_id: 'lc-eth-manual',
            account_key: 'acct-a',
            trader_id: '',
            trader_name: '',
            exchange_name: 'Gate（sub）',
            shared_account: true,
            management_status: 'manual',
            manual: true,
            pending: false,
            symbol: 'ETHUSDT',
            side: 'long',
            quantity: 1.0,
            entry_price: 3500,
            leverage: 5,
            entry_time: now - 5_000,
            protection_status: 'not_captured',
            stop_loss: 0,
            take_profit: 0,
          },
        ],
      }
    )

    render(
      <WorkspaceOverviewView
        summary={summary}
        language="zh"
        onSelectTrader={onSelectTrader}
      />
    )

    const positionsCard = screen
      .getByText('实际持仓数')
      .closest('.nofx-workspace-card')
    requireElement(positionsCard)
    expect(within(positionsCard).getByText('3')).toBeInTheDocument()
    expect(positionsCard).toHaveTextContent('托管 2')
    expect(positionsCard).toHaveTextContent('人工 1')

    const table = screen.getByTestId('overview-positions-table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('BTCUSDT')
    expect(rows[0]).toHaveTextContent('多头')
    expect(rows[0]).toHaveTextContent('交易员托管')
    expect(rows[1]).toHaveTextContent('BTCUSDT')
    expect(rows[1]).toHaveTextContent('空头')
    expect(rows[2]).toHaveTextContent('ETHUSDT')
    expect(rows[2]).toHaveTextContent('人工仓')

    fireEvent.click(rows[2])
    expect(onSelectTrader).not.toHaveBeenCalled()

    fireEvent.click(rows[0])
    expect(onSelectTrader).toHaveBeenCalledWith('tr-1')
  })
})

describe('WorkspaceOverviewView cards, coverage, columns, and personal metric boundary', () => {
  it('displays shared cutoff/revision across four cards and excludes unattributed/manual from trader net P&L', () => {
    const summary = overviewSummary(
      [
        overviewTrader({
          trader_id: 'tr-1',
          trader_name: 'Alpha',
          net: '5.88',
          known_subtotal: '5.88',
          return: undefined,
        }),
        overviewTrader({
          trader_id: 'tr-2',
          trader_name: 'Bravo',
          net: '-3.06',
          known_subtotal: '-3.06',
          return: undefined,
        }),
      ],
      {
        revision: 12,
        to: '2026-12-29T08:00:00Z',
        total_equity: 1000,
        account_count: 1,
        trader_contribution: {
          present: true,
          complete: false,
          amount_known: true,
          state: 'known',
          net: '2.82',
          known_subtotal: '2.82',
          gaps: [{ code: 'late_fee', evidence_id: 'ev-1' }],
        },
        known_unattributed: {
          present: true,
          complete: true,
          amount_known: true,
          state: 'known_unattributed',
          net: '2',
          known_subtotal: '2',
          gaps: [],
        },
        manual_independent: {
          present: true,
          complete: true,
          amount_known: true,
          state: 'known',
          net: '10',
          known_subtotal: '10',
          gaps: [],
        },
      }
    )

    render(
      <WorkspaceOverviewView
        summary={summary}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )

    const meta = screen.getByTestId('overview-cutoff-meta')
    expect(meta).toHaveAttribute('data-revision', '12')
    expect(meta).toHaveAttribute('data-to', '2026-12-29T08:00:00Z')
    expect(meta).toHaveTextContent('#12')

    const pnlCard = screen
      .getByText('区间交易员净盈亏')
      .closest('.nofx-workspace-card')
    requireElement(pnlCard)
    expect(pnlCard).toHaveTextContent('+2.82')
    expect(pnlCard).toHaveTextContent('不完整')
    expect(pnlCard).toHaveTextContent('已知未归属 2')
    expect(pnlCard).toHaveTextContent('独立人工 10')

    const equityCard = screen
      .getByText('总净值')
      .closest('.nofx-workspace-card')
    requireElement(equityCard)
    expect(equityCard).toHaveTextContent('基于 1 个账户与 2 个交易员')
  })

  it('shows coverage 1/2 for partial snapshots and bound count without faking data on full cold start', () => {
    const partial = overviewSummary(
      [
        overviewTrader({ trader_id: 'tr-1', exchange_id: 'ex-a', snapshot_available: true }),
        overviewTrader({
          trader_id: 'tr-2',
          trader_name: 'Cold',
          exchange_id: 'ex-b',
          exchange_name: 'Bybit',
          shared_account: false,
          total_equity: null,
          net: null,
          amount_known: false,
          state: 'unknown',
          return: undefined,
          snapshot_available: false,
        }),
      ],
      {
        account_count: 1,
        account_coverage: {
          covered: 1,
          total: 2,
          account_count: 1,
          coverage: '1/2',
          cold_start_fallback: false,
          unverified: 1,
        },
      }
    )

    const { unmount } = render(
      <WorkspaceOverviewView
        summary={partial}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )
    expect(screen.getByText(/覆盖 1\/2/)).toBeInTheDocument()
    expect(screen.getByText(/1 个身份待核/)).toBeInTheDocument()
    unmount()

    const coldStart = overviewSummary(
      [
        overviewTrader({
          trader_id: 'tr-1',
          exchange_id: 'ex-a',
          total_equity: null,
          net: null,
          amount_known: false,
          state: 'unknown',
          return: undefined,
          snapshot_available: false,
        }),
        overviewTrader({
          trader_id: 'tr-2',
          exchange_id: 'ex-b',
          shared_account: false,
          total_equity: null,
          net: null,
          amount_known: false,
          state: 'unknown',
          return: undefined,
          snapshot_available: false,
        }),
      ],
      {
        total_equity: 0,
        equity_available: false,
        account_count: 2,
        account_coverage: {
          covered: 0,
          total: 2,
          account_count: 2,
          coverage: '0/2',
          cold_start_fallback: true,
          unverified: 0,
        },
      }
    )

    render(
      <WorkspaceOverviewView
        summary={coldStart}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )
    const equityCard = screen
      .getByText('总净值')
      .closest('.nofx-workspace-card')
    requireElement(equityCard)
    expect(within(equityCard).getByText('--')).toBeInTheDocument()
    expect(within(equityCard).queryByText('USDT')).toBeNull()
    expect(equityCard).toHaveTextContent('2 个绑定账户')
    expect(equityCard).toHaveTextContent('暂无快照')
    expect(equityCard).toHaveTextContent('覆盖 0/2')
  })

  it('orders columns as trader+account first, runtime status second, risk reminders last, with no recent-decision, equity, or margin columns', () => {
    render(
      <WorkspaceOverviewView
        summary={overviewSummary([
          overviewTrader({
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            exchange_name: 'Gate（sub）',
            shared_account: true,
            total_equity: 98765.43,
            margin_used_pct: 42.7,
            net: '12.34',
            known_subtotal: '12.34',
            return: undefined,
          }),
        ])}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )

    const table = screen.getByTestId('overview-traders-table')
    const headers = within(table)
      .getAllByRole('columnheader')
      .map((th) => th.textContent?.trim())
    expect(headers[0]).toBe('交易员与账户')
    expect(headers[1]).toBe('运行状态')
    expect(headers[headers.length - 1]).toBe('风控提醒')
    expect(headers.join('|')).not.toMatch(/最近决策|净值|保证金|本金/)

    const row = within(table).getAllByRole('row')[1]
    expect(row).toHaveTextContent('Gate（sub）')
    expect(row).toHaveTextContent('共用账户')
    expect(row).toHaveTextContent('+12.34 USDT')
    expect(row).not.toHaveTextContent('98765.43')
    expect(row).not.toHaveTextContent('42.7%')
  })
})

describe('WorkspaceOverviewView risk reminders, runtime states, and zero green normal', () => {
  it('shows all concrete risk reasons per trader, keeps stopped trader alerts visible, and counts attention per trader', () => {
    const summary = overviewSummary(
      [
        overviewTrader({
          trader_id: 'tr-running',
          trader_name: 'BothRisks',
          is_running: true,
          runtime_status: 'running',
          safe_mode: true,
          safe_mode_reason: 'exchange read timeout',
          open_blocked: true,
          open_block_reason: 'SL coverage broken',
        }),
        overviewTrader({
          trader_id: 'tr-stopped',
          trader_name: 'StoppedAlert',
          is_running: false,
          runtime_status: 'stopped',
          protection_alert_level: 'critical',
          protection_alert_message: 'stop order disappeared',
        }),
      ],
      { alert_count: 2 }
    )

    render(
      <WorkspaceOverviewView
        summary={summary}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )

    const alertCard = screen
      .getByText('需关注')
      .closest('.nofx-workspace-card')
    requireElement(alertCard)
    expect(within(alertCard).getByText('2')).toBeInTheDocument()

    const table = screen.getByTestId('overview-traders-table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('安全模式')
    expect(rows[0]).toHaveTextContent('exchange read timeout')
    expect(rows[0]).toHaveTextContent('禁开仓')
    expect(rows[0]).toHaveTextContent('SL coverage broken')

    expect(rows[1]).toHaveTextContent('已停止')
    expect(rows[1]).toHaveTextContent('stop order disappeared')
  })

  it('distinguishes no reminders, unmonitored, and unknown without ever rendering green 正常/Normal/OK', () => {
    const summary = overviewSummary(
      [
        overviewTrader({
          trader_id: 'tr-clean',
          trader_name: 'Clean',
          protection_monitor_state: 'running',
        }),
        overviewTrader({
          trader_id: 'tr-unmon',
          trader_name: 'Unmon',
          protection_monitor_state: 'unmonitored',
        }),
        overviewTrader({
          trader_id: 'tr-unk',
          trader_name: 'Unk',
          protection_monitor_state: 'unknown',
        }),
      ],
      { alert_count: 0 }
    )

    const { unmount } = render(
      <WorkspaceOverviewView
        summary={summary}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )

    const alertCard = screen
      .getByText('需关注')
      .closest('.nofx-workspace-card')
    requireElement(alertCard)
    expect(alertCard.innerHTML).not.toContain('text-nofx-success')
    expect(alertCard).not.toHaveTextContent('正常')
    expect(alertCard).toHaveTextContent('无提醒')

    const table = screen.getByTestId('overview-traders-table')
    expect(table).not.toHaveTextContent('正常')
    expect(table).not.toHaveTextContent(/\bOK\b/)
    const rows = within(table).getAllByRole('row').slice(1)

    const cleanCell = within(rows[0]).getByTestId('trader-risk-cell')
    expect(cleanCell).toHaveTextContent('无提醒')
    expect(cleanCell.innerHTML).not.toContain('nofx-success')

    const unmonCell = within(rows[1]).getByTestId('trader-risk-cell')
    expect(unmonCell).toHaveTextContent('未监测')
    expect(unmonCell.innerHTML).not.toContain('nofx-success')

    const unkCell = within(rows[2]).getByTestId('trader-risk-cell')
    expect(unkCell).toHaveTextContent('状态未知')
    expect(unkCell.innerHTML).not.toContain('nofx-success')
    unmount()

    render(
      <WorkspaceOverviewView
        summary={summary}
        language="en"
        onSelectTrader={vi.fn()}
      />
    )
    const enTable = screen.getByTestId('overview-traders-table')
    expect(enTable).not.toHaveTextContent(/\bNormal\b|\bOK\b|All healthy/i)
    expect(within(enTable).getByText('No reminders')).toBeInTheDocument()
    expect(within(enTable).getByText('Unmonitored')).toBeInTheDocument()
    expect(within(enTable).getByText('Status unknown')).toBeInTheDocument()
  })

  it('displays recovering, restricted with impacted object, and failed statuses with concrete reasons', () => {
    const summary = overviewSummary([
      overviewTrader({
        trader_id: 'tr-rec',
        trader_name: 'RecoveringBot',
        is_running: true,
        runtime_status: 'recovering',
        reason: 'reconciling_fills',
      }),
      overviewTrader({
        trader_id: 'tr-res',
        trader_name: 'RestrictedBot',
        is_running: false,
        runtime_status: 'restricted',
        reason: 'multiple_desired_running',
        restricted_impact: 'acct-a:new_risk',
      }),
      overviewTrader({
        trader_id: 'tr-fail',
        trader_name: 'FailedBot',
        is_running: false,
        runtime_status: 'failed',
        reason: 'identity_unverified',
      }),
    ])

    render(
      <WorkspaceOverviewView
        summary={summary}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )

    const table = screen.getByTestId('overview-traders-table')
    const rows = within(table).getAllByRole('row').slice(1)

    expect(rows[0]).toHaveTextContent('恢复中')
    expect(rows[0]).not.toHaveTextContent('运行中')
    expect(rows[0]).toHaveTextContent('reconciling_fills')

    expect(rows[1]).toHaveTextContent('受限')
    expect(rows[1]).toHaveTextContent('multiple_desired_running')
    expect(rows[1]).toHaveTextContent('acct-a:new_risk')

    expect(rows[2]).toHaveTextContent('异常失败')
    expect(rows[2]).toHaveTextContent('identity_unverified')
  })

  it('uses singular and plural account/trader wording in English coverage subtitles', () => {
    const cases = [
      {
        summary: overviewSummary([overviewTrader({ trader_id: 'tr-1' })]),
        expected: 'Based on 1 account and 1 trader',
      },
      {
        summary: overviewSummary([
          overviewTrader({ trader_id: 'tr-1', exchange_id: 'ex-1' }),
          overviewTrader({ trader_id: 'tr-2', exchange_id: 'ex-1' }),
        ]),
        expected: 'Based on 1 account and 2 traders',
      },
      {
        summary: overviewSummary([
          overviewTrader({
            trader_id: 'tr-1',
            exchange_id: 'ex-1',
            snapshot_available: true,
          }),
          overviewTrader({
            trader_id: 'tr-2',
            exchange_id: 'ex-2',
            snapshot_available: false,
          }),
        ]),
        expected: 'Based on 1 account with data (coverage 1/2) · 2 traders',
      },
      {
        summary: overviewSummary([
          overviewTrader({
            trader_id: 'tr-1',
            exchange_id: 'ex-1',
            snapshot_available: false,
          }),
        ]),
        expected:
          'Based on 1 bound account (no snapshots) · coverage 0/1 · 1 trader',
      },
    ]

    for (const item of cases) {
      const { unmount } = render(
        <WorkspaceOverviewView
          summary={item.summary}
          language="en"
          onSelectTrader={vi.fn()}
        />
      )
      expect(screen.getAllByText(item.expected).length).toBeGreaterThan(0)
      unmount()
    }
  })

  it('shows period net contribution in USDT on top strip capsules without account balance', () => {
    render(
      <WorkspaceOverviewStrip
        traders={[
          overviewTrader({
            trader_id: 'tr-1',
            trader_name: 'Alpha',
            is_running: true,
            runtime_status: 'running',
            net: '5.88',
            known_subtotal: '5.88',
            total_equity: 99999,
            return: undefined,
          }),
          overviewTrader({
            trader_id: 'tr-2',
            trader_name: 'Bravo',
            is_running: true,
            runtime_status: 'recovering',
            net: null,
            amount_known: false,
            state: 'unknown',
            total_equity: 88888,
            return: undefined,
          }),
        ]}
        runningCount={1}
        viewMode="overview"
        copilotOpen={false}
        language="en"
        onSelectOverview={vi.fn()}
        onSelectTrader={vi.fn()}
        onQuickCreateTrader={vi.fn()}
        onToggleCopilot={vi.fn()}
      />
    )

    const capsules = screen.getAllByTestId('workspace-trader-capsule')
    expect(capsules[0]).toHaveTextContent('+5.88')
    expect(capsules[0]).not.toHaveTextContent('99.9k')
    expect(capsules[0]).not.toHaveTextContent('$')
    expect(screen.queryByTestId('capsule-equity')).toBeNull()

    expect(capsules[1]).toHaveTextContent('--')
    expect(capsules[1]).not.toHaveTextContent('88.8k')
    expect(
      within(capsules[1]).getByTestId('capsule-status-dot').className
    ).not.toContain('bg-nofx-success')
  })

  it('constrains a 64-char sha256 restricted_impact badge and exposes the full value via title', () => {
    const accountKey = 'a'.repeat(64)
    const impact = `${accountKey}:new_risk`
    render(
      <WorkspaceOverviewView
        summary={overviewSummary([
          overviewTrader({
            trader_id: 'tr-sha',
            trader_name: 'RestrictedSha',
            runtime_status: 'restricted',
            reason: 'version_unverified',
            restricted_impact: impact,
          }),
        ])}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )

    const table = screen.getByTestId('overview-traders-table')
    const badge = within(table).getByText(`受限影响：${impact}`)
    expect(badge).toHaveAttribute('title', `受限影响：${impact}`)
    expect(badge.className).toContain('max-w-[14rem]')
    expect(badge.className).toContain('truncate')
  })
})
