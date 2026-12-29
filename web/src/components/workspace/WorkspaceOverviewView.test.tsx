import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { WorkspaceOverviewView } from './WorkspaceOverviewView'
import type { WorkspaceSummary, WorkspaceTraderSummary } from '../../types'

vi.mock('../charts/ComparisonChart', () => ({
  ComparisonChart: () => <div data-testid="comparison-chart" />,
}))

describe('WorkspaceOverviewView aggregated position protection status', () => {
  it('never renders stale, invalid-coverage, or uncaptured snapshots as fully protected', () => {
    const now = Date.now()
    const summary: WorkspaceSummary = {
      traders: [
        {
          trader_id: 'tr-1',
          trader_name: 'Alpha',
          is_running: true,
          ai_model: 'deepseek',
          exchange_id: 'ex-1',
          strategy_id: 's-1',
          strategy_name: 'Momentum',
          present: true,
          amount_known: true,
          state: 'known',
          net: '250',
          known_subtotal: '250',
          complete: true,
          pending_review: false,
          gaps: [],
          return: 0.025,
          total_equity: 10000,
          position_count: 4,
          margin_used_pct: 20,
          safe_mode: false,
          open_blocked: false,
          snapshot_available: true,
          last_updated_at: new Date(now).toISOString(),
        },
      ],
      total_equity: 10000,
      total_pnl: 250,
      running_count: 1,
      total_positions: 4,
      alert_count: 0,
      positions: [
        {
          trader_id: 'tr-1',
          trader_name: 'Alpha',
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
          trader_id: 'tr-1',
          trader_name: 'Alpha',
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
          trader_id: 'tr-1',
          trader_name: 'Alpha',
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
          trader_id: 'tr-1',
          trader_name: 'Alpha',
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
})

function overviewTrader(
  overrides: Partial<WorkspaceTraderSummary> = {}
): WorkspaceTraderSummary {
  return {
    trader_id: 'tr-1',
    trader_name: 'Alpha',
    is_running: false,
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
  return {
    traders,
    total_equity: traders.reduce(
      (sum, trader) => sum + (trader.total_equity ?? 0),
      0
    ),
    total_pnl: traders.reduce(
      (sum, trader) => sum + (trader.net === null ? 0 : Number(trader.net)),
      0
    ),
    account_count: 2,
    equity_available: true,
    running_count: traders.filter((trader) => trader.is_running).length,
    total_positions: traders.reduce(
      (sum, trader) => sum + trader.position_count,
      0
    ),
    alert_count: 0,
    positions: [],
    ...overrides,
  }
}

describe('WorkspaceOverviewView account scope', () => {
  it('labels both equity cards with the accounts that have data when some bound accounts are cold', () => {
    render(
      <WorkspaceOverviewView
        summary={overviewSummary(
          [
            overviewTrader(),
            overviewTrader({
              trader_id: 'tr-2',
              trader_name: 'Beta',
              exchange_id: 'ex-shared',
            }),
            overviewTrader({
              trader_id: 'tr-3',
              trader_name: 'Cold',
              exchange_id: 'ex-cold',
              exchange_name: 'Bybit',
              shared_account: false,
              total_equity: null,
              net: null,
              return: undefined,
              snapshot_available: false,
            }),
          ],
          { account_count: 1 }
        )}
        language="en"
        onSelectTrader={vi.fn()}
      />
    )

    expect(
      screen.getAllByText('Based on 1 accounts with data (2 total) · 3 traders')
    ).toHaveLength(2)
  })

  it('uses the short subtitle when every bound account has data', () => {
    render(
      <WorkspaceOverviewView
        summary={overviewSummary(
          [
            overviewTrader(),
            overviewTrader({
              trader_id: 'tr-2',
              trader_name: 'Solo',
              exchange_id: 'ex-solo',
              exchange_name: 'Bybit',
              shared_account: false,
            }),
          ],
          { account_count: 2 }
        )}
        language="zh"
        onSelectTrader={vi.fn()}
      />
    )

    expect(screen.getAllByText('基于 2 个账户 · 2 个交易员')).toHaveLength(2)
    expect(screen.queryByText(/有数据账户/)).toBeNull()
  })

  it('shows the account name and shared marker under the trader name without adding a column', () => {
    render(
      <WorkspaceOverviewView
        summary={overviewSummary([
          overviewTrader(),
          overviewTrader({
            trader_id: 'tr-2',
            trader_name: 'Solo',
            exchange_id: 'ex-solo',
            exchange_name: 'Bybit',
            shared_account: false,
            net: '-50',
            return: -0.05,
          }),
        ])}
        language="en"
        onSelectTrader={vi.fn()}
      />
    )

    const table = screen.getByTestId('overview-traders-table')
    expect(within(table).getAllByRole('columnheader')).toHaveLength(8)

    const sharedRow = within(table).getByText('Alpha').closest('tr')
    requireElement(sharedRow)
    const accountLine = within(sharedRow).getByText(
      'Gate（sub） · Shared account'
    )
    expect(accountLine.className).toContain('truncate')
    expect(accountLine).toHaveAttribute('title', 'Gate（sub） · Shared account')
    expect(within(sharedRow).getByText('+200.00 (+20.00%)')).toBeInTheDocument()

    const soloRow = within(table).getByText('Solo').closest('tr')
    requireElement(soloRow)
    expect(within(soloRow).getByText('Bybit')).not.toHaveTextContent(
      'Shared account'
    )
    expect(within(soloRow).getByText('-50.00 (-5.00%)')).toBeInTheDocument()
  })

  it('renders -- without sign colour when no account has a snapshot', () => {
    render(
      <WorkspaceOverviewView
        summary={overviewSummary(
          [
            overviewTrader({
              total_equity: null,
              net: null,
              return: undefined,
              snapshot_available: false,
            }),
            overviewTrader({ trader_id: 'tr-2', trader_name: 'Beta' }),
          ],
          {
            total_equity: 0,
            total_pnl: 0,
            account_count: 1,
            equity_available: false,
          }
        )}
        language="en"
        onSelectTrader={vi.fn()}
      />
    )

    const equityCard = screen
      .getByText('Total Equity')
      .closest('.nofx-workspace-card')
    requireElement(equityCard)
    expect(within(equityCard).getByText('--')).toBeInTheDocument()
    expect(within(equityCard).queryByText('USDT')).toBeNull()

    const pnlCard = screen
      .getByText('Total P&L')
      .closest('.nofx-workspace-card')
    requireElement(pnlCard)
    const placeholder = within(pnlCard).getByText('--')
    expect(placeholder.className).not.toContain('text-nofx-success')
    expect(placeholder.className).not.toContain('text-nofx-danger')

    expect(
      screen.getAllByText('Based on 0 accounts with data (1 total) · 2 traders')
    ).toHaveLength(2)
  })
})

function requireElement(node: Element | null): asserts node is HTMLElement {
  if (!node) throw new Error('expected an element')
}
