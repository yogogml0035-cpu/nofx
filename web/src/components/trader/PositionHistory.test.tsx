import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { LanguageProvider } from '../../contexts/LanguageContext'
import { api } from '../../lib/api'
import { PositionHistory } from './PositionHistory'
import type { HistoricalPosition } from '../../types'

vi.mock('../../lib/api', () => ({
  api: { getPositionHistory: vi.fn() },
}))

const position: HistoricalPosition = {
  id: 10,
  trader_id: 'trader-1',
  exchange_id: 'ex-1',
  exchange_type: 'gate',
  symbol: 'BTCUSDT',
  side: 'LONG',
  quantity: 0.0001,
  entry_quantity: 0.0001,
  entry_price: 59501.1,
  entry_order_id: '899737058',
  entry_time: '2026-11-28T16:51:44Z',
  exit_price: 59528.2,
  exit_order_id: '899750000',
  exit_time: '2026-11-28T16:55:08Z',
  realized_pnl: -0.003241465,
  gross_pnl: 0.00271,
  net_pnl: -0.003241465,
  entry_fee: 0.002975055,
  exit_fee: 0.00297641,
  funding_fee: 0,
  funding_source: 'unavailable',
  pnl_source: 'exchange_fills',
  fee_source: 'fills',
  exit_source: 'model',
  open_decision_id: 175,
  close_decision_id: 176,
  stop_order_id: '2126700339347329024',
  stop_order_source: 'investigation_evidence',
  entry_time_source: 'entry_fill',
  run_id: 'run_1795707497343',
  source: 'model',
  source_note: '',
  leverage_source: 'decision',
  fee: 0.005951465,
  leverage: 5,
  status: 'CLOSED',
  close_reason: 'model',
  created_at: '2026-11-28T16:51:51Z',
  updated_at: '2026-11-28T16:55:09Z',
}

describe('PositionHistory R5 fields', () => {
  beforeEach(() => {
    vi.mocked(api.getPositionHistory).mockResolvedValue({
      positions: [position],
      stats: {
        total_trades: 1,
        win_trades: 0,
        loss_trades: 1,
        win_rate: 0,
        profit_factor: 0,
        sharpe_ratio: 0,
        total_pnl: -0.003241465,
        total_gross: 0.00271,
        total_fee: 0.005951465,
        zero_trades: 0,
        avg_win: 0,
        avg_loss: 0.003241465,
        max_drawdown_pct: 0,
        pnl_basis: 'net',
        trader_id: 'trader-1',
        scope: 'all_closed',
        window_start_ms: 1795884704000,
        window_end_ms: 1795884995000,
        initial_balance: 107.33652649,
        funding_recorded: 0,
        funding_unavailable: 1,
        funding_basis: 'funding included only from readable ledger',
      },
      symbol_stats: [],
      direction_stats: [],
    })
  })

  it('可见来源、决策 ID、订单/成交/条件单关联与费用拆分', async () => {
    render(
      <LanguageProvider>
        <PositionHistory traderId="trader-1" />
      </LanguageProvider>
    )

    expect(await screen.findByText('Model decision')).toBeDefined()
    expect(screen.getByText('open #175 · close #176')).toBeDefined()
    expect(screen.getByText('Entry trade: 899737058')).toBeDefined()
    expect(screen.getByText('Exit order: 899750000')).toBeDefined()
    expect(
      screen.getByText(
        'Stop order: 2126700339347329024 (investigation_evidence)'
      )
    ).toBeDefined()
    expect(screen.getByText('E 0.002975')).toBeDefined()
    expect(screen.getByText('X 0.002976')).toBeDefined()
    expect(screen.getByText('F 0')).toBeDefined()
    expect(screen.getByText('gross 0.002710')).toBeDefined()
    expect(screen.getByText('entry_fill')).toBeDefined()
  })

  it('统计范围标明 trader/窗口/资金基线与资金费来源计数', async () => {
    render(
      <LanguageProvider>
        <PositionHistory traderId="trader-1" />
      </LanguageProvider>
    )

    const scope = await screen.findByTestId('stats-scope')
    expect(scope.textContent).toContain('trader-1')
    expect(scope.textContent).toContain('all runs')
    expect(scope.textContent).toContain('Baseline 107.33652649 USDT')
    expect(
      screen.getByText(/funding ledger: 0 · funding unavailable: 1/)
    ).toBeDefined()
  })
})
