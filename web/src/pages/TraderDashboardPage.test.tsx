import { describe, expect, it, vi } from 'vitest'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { TraderDashboardPage } from './TraderDashboardPage'
import type {
  AccountInfo,
  DecisionRecord,
  Exchange,
  Position,
  SystemStatus,
  TraderInfo,
} from '../types'

// ChartTabs / PositionHistory / ModelUsagePanel / GridRiskPanel own their data
// fetching and are covered elsewhere; stand them in with a visible label so the
// page test asserts what the dashboard mounts, not their internals.
vi.mock('../components/charts/ChartTabs', () => ({
  ChartTabs: () => <div>chart tabs</div>,
}))
vi.mock('../components/trader/PositionHistory', () => ({
  PositionHistory: () => <div>position history</div>,
}))
vi.mock('../components/trader/ModelUsagePanel', () => ({
  ModelUsagePanel: () => <div>model usage</div>,
}))
vi.mock('../components/strategy/GridRiskPanel', () => ({
  GridRiskPanel: () => <div>grid risk</div>,
}))

const trader: TraderInfo = {
  trader_id: 't1',
  trader_name: 'Alpha',
  ai_model: 'binance_qwen',
  exchange_id: 'ex-1',
  is_running: false,
  strategy_id: 's-1',
  strategy_name: 'Momentum',
}
const otherTrader: TraderInfo = {
  ...trader,
  trader_id: 't2',
  trader_name: 'Beta',
}

const status: SystemStatus = {
  trader_id: 't1',
  trader_name: 'Alpha',
  ai_model: 'x',
  is_running: false,
  start_time: '',
  runtime_minutes: 12,
  call_count: 7,
  initial_balance: 10000,
  scan_interval: '15m',
  stop_until: '',
  last_reset_time: '',
  ai_provider: '',
  strategy_type: 'grid_trading',
  grid_symbol: 'BTCUSDT',
}

const account: AccountInfo = {
  total_equity: 10000,
  wallet_balance: 10000,
  unrealized_profit: 0,
  available_balance: 9000,
  total_pnl: 50,
  total_pnl_pct: 0.5,
  initial_balance: 10000,
  daily_pnl: 0,
  position_count: 2,
  margin_used: 98,
  margin_used_pct: 0.98,
}

const position: Position = {
  symbol: 'BTCUSDT',
  side: 'long',
  entry_price: 98000,
  mark_price: 98500,
  quantity: 0.01,
  leverage: 10,
  unrealized_pnl: 5,
  unrealized_pnl_pct: 0.5,
  liquidation_price: 88200,
  margin_used: 98,
  entry_time_ms: 1760000000000,
  holding_seconds: 600,
  entry_time_source: 'db_position',
}
const pendingEntry: Position = {
  ...position,
  symbol: 'ETHUSDT',
  entry_time_ms: undefined,
  holding_seconds: undefined,
}

const decision: DecisionRecord = {
  timestamp: '2026-12-20T00:00:00Z',
  cycle_number: 1,
  system_prompt: '',
  input_prompt: '',
  cot_trace: '',
  decision_json: '',
  account_state: {
    total_balance: 10000,
    available_balance: 9000,
    total_unrealized_profit: 0,
    position_count: 2,
    margin_used_pct: 0.98,
  },
  positions: [],
  candidate_coins: [],
  decisions: [],
  execution_log: [],
  success: true,
}

const exchange: Exchange = {
  id: 'ex-1',
  name: 'Binance',
  exchange_type: 'binance',
  account_name: 'main',
} as Exchange

function renderPage(
  overrides: Partial<Parameters<typeof TraderDashboardPage>[0]> = {}
) {
  const onTraderSelect = vi.fn()
  const utils = render(
    <TraderDashboardPage
      selectedTrader={trader}
      traders={[trader, otherTrader]}
      selectedTraderId="t1"
      onTraderSelect={onTraderSelect}
      onNavigateToTraders={vi.fn()}
      status={status}
      account={account}
      positions={[position, pendingEntry]}
      decisions={[decision]}
      decisionsLimit={5}
      onDecisionsLimitChange={vi.fn()}
      lastUpdate="12:00:00"
      language="en"
      exchanges={[exchange]}
      {...overrides}
    />
  )
  return { ...utils, onTraderSelect }
}

describe('TraderDashboardPage', () => {
  it('puts the trader switcher and run status in the shell header slot', async () => {
    const slot = document.createElement('div')
    slot.id = 'dash-header-slot'
    document.body.appendChild(slot)
    try {
      const { onTraderSelect } = renderPage()

      await waitFor(() => expect(slot.textContent).toContain('stopped'))
      const switcher = within(slot).getByRole('group', {
        name: 'Switch trader',
      })
      fireEvent.click(within(switcher).getByText('Alpha'))
      fireEvent.click(await screen.findByText('Beta'))

      expect(onTraderSelect).toHaveBeenCalledWith('t2')
    } finally {
      slot.remove()
    }
  })

  it('keeps the trader switcher on the page when the shell has no header slot', async () => {
    const { onTraderSelect } = renderPage()

    const switcher = screen.getByRole('group', { name: 'Switch trader' })
    fireEvent.click(within(switcher).getByText('Alpha'))
    fireEvent.click(await screen.findByText('Beta'))

    expect(onTraderSelect).toHaveBeenCalledWith('t2')
  })

  it('keeps the local panels and the four account metrics', () => {
    renderPage()

    for (const label of [
      'Total Equity',
      'Available Balance',
      'Total P&L',
      'Positions',
      'Current Positions',
      'Recent Decisions',
      'chart tabs',
      'grid risk',
      'position history',
      'model usage',
    ]) {
      expect(screen.getByText(label)).toBeDefined()
    }
    expect(screen.getByText('BTCUSDT')).toBeDefined()
    expect(screen.getByText('ETHUSDT')).toBeDefined()
  })

  it('tells an English reader a position entry time is still pending', () => {
    renderPage()

    expect(screen.getByText('Entry time pending')).toBeDefined()
  })
})
