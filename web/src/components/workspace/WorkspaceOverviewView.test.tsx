import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { WorkspaceOverviewView } from './WorkspaceOverviewView'
import type { WorkspaceSummary } from '../../types'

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
          total_equity: 10000,
          total_pnl: 250,
          total_pnl_pct: 2.5,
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

    // Row 0: fresh + valid coverage -> green both active
    const freshBadge = within(rows[0]).getByText('both active')
    expect(freshBadge.className).toContain('text-nofx-success')

    // Row 1: stale snapshot -> NOT both active, rendered as stale warning
    expect(within(rows[1]).queryByText('both active')).toBeNull()
    const staleBadge = within(rows[1]).getByText('stale snapshot')
    expect(staleBadge.className).toContain('text-amber-700')
    expect(staleBadge.className).not.toContain('text-nofx-success')

    // Row 2: protection_coverage_valid === false -> NOT both active, rendered as unreadable danger
    expect(within(rows[2]).queryByText('both active')).toBeNull()
    const invalidBadge = within(rows[2]).getByText(/unreadable/i)
    expect(invalidBadge.className).toContain('text-nofx-danger')
    expect(invalidBadge.className).not.toContain('text-nofx-success')

    // Row 3: missing protection_captured_at_ms -> NOT both active, rendered as not captured
    expect(within(rows[3]).queryByText('both active')).toBeNull()
    expect(within(rows[3]).getByText('not captured yet')).toBeInTheDocument()
  })
})
