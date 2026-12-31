import { describe, expect, it, vi } from 'vitest'
import '../ui/test-dom'
import { fireEvent, render, screen } from '@testing-library/react'
import { WorkspaceTraderView } from './WorkspaceTraderView'
import type { TraderRuntimeStatus, WorkspaceTraderSummary } from '../../types'

vi.mock('../charts/ChartTabs', () => ({
  ChartTabs: () => <div data-testid="mock-chart-tabs" />,
}))

vi.mock('./WorkspacePositionsTab', () => ({
  WorkspacePositionsTab: () => <div data-testid="mock-positions-tab" />,
}))

vi.mock('../strategy/GridRiskPanel', () => ({
  GridRiskPanel: () => null,
}))

vi.mock('../trader/PositionHistory', () => ({
  PositionHistory: () => null,
}))

vi.mock('../trader/DecisionCard', () => ({
  DecisionCard: () => null,
}))

function makeTraderSummary(
  overrides: Partial<WorkspaceTraderSummary> = {}
): WorkspaceTraderSummary {
  return {
    trader_id: 'tr-12345678',
    trader_name: 'Alpha',
    is_running: false,
    runtime_status: 'stopped',
    ai_model: 'deepseek',
    exchange_id: 'ex-1',
    exchange_name: 'Gate',
    shared_account: false,
    strategy_id: 's-1',
    strategy_name: 'Momentum',
    present: true,
    amount_known: true,
    state: 'known',
    net: '0',
    known_subtotal: '0',
    complete: true,
    pending_review: false,
    gaps: [],
    position_count: 0,
    safe_mode: false,
    protection_monitor_state: 'running',
    open_blocked: false,
    ...overrides,
  }
}

describe('WorkspaceTraderView avatar status dot', () => {
  const cases: Array<{
    name: string
    runtime_status?: TraderRuntimeStatus
    is_running: boolean
    expectedClass: string
  }> = [
    {
      name: 'running',
      runtime_status: 'running',
      is_running: true,
      expectedClass: 'bg-nofx-success',
    },
    {
      name: 'recovering (even when is_running is false)',
      runtime_status: 'recovering',
      is_running: false,
      expectedClass: 'bg-sky-600',
    },
    {
      name: 'restricted (even when is_running is true)',
      runtime_status: 'restricted',
      is_running: true,
      expectedClass: 'bg-amber-600',
    },
    {
      name: 'failed',
      runtime_status: 'failed',
      is_running: false,
      expectedClass: 'bg-nofx-danger',
    },
    {
      name: 'stopped',
      runtime_status: 'stopped',
      is_running: false,
      expectedClass: 'bg-nofx-text-muted/60',
    },
    {
      name: 'fallback running when runtime_status missing',
      runtime_status: undefined,
      is_running: true,
      expectedClass: 'bg-nofx-success',
    },
    {
      name: 'fallback stopped when runtime_status missing',
      runtime_status: undefined,
      is_running: false,
      expectedClass: 'bg-nofx-text-muted/60',
    },
  ]

  for (const tc of cases) {
    it(`renders ${tc.expectedClass} for ${tc.name}`, () => {
      render(
        <WorkspaceTraderView
          traderId="tr-12345678"
          traderSummary={makeTraderSummary({
            runtime_status: tc.runtime_status,
            is_running: tc.is_running,
          })}
          decisionsLimit={10}
          onDecisionsLimitChange={vi.fn()}
          lastUpdate=""
          language="en"
          isToggling={false}
          onToggleTrader={vi.fn()}
          onEditTrader={vi.fn()}
          onActiveSymbolChange={vi.fn()}
          onAskNofxi={vi.fn()}
        />
      )

      const dot = screen.getByTestId('trader-avatar-status-dot')
      expect(dot).toHaveClass(tc.expectedClass)
    })
  }

  it('renders restricted desired-running trader as non-editable and stoppable even when is_running is false', () => {
    render(
      <WorkspaceTraderView
        traderId="tr-12345678"
        traderSummary={makeTraderSummary({
          desired_state: 'running',
          runtime_status: 'restricted',
          is_running: false,
        })}
        decisionsLimit={10}
        onDecisionsLimitChange={vi.fn()}
        lastUpdate=""
        language="en"
        isToggling={false}
        onToggleTrader={vi.fn()}
        onEditTrader={vi.fn()}
        onActiveSymbolChange={vi.fn()}
        onAskNofxi={vi.fn()}
      />
    )

    expect(screen.getByRole('button', { name: 'View Config' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Stop' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
  })

  it('renders trader name and PunkAvatar status dot without the 8-char short ID', () => {
    render(
      <WorkspaceTraderView
        traderId="tr-12345678"
        traderSummary={makeTraderSummary()}
        decisionsLimit={10}
        onDecisionsLimitChange={vi.fn()}
        lastUpdate=""
        language="en"
        isToggling={false}
        onToggleTrader={vi.fn()}
        onEditTrader={vi.fn()}
        onActiveSymbolChange={vi.fn()}
        onAskNofxi={vi.fn()}
      />
    )

    expect(screen.getByRole('heading', { name: 'Alpha' })).toBeInTheDocument()
    expect(screen.getByTestId('trader-avatar-status-dot')).toBeInTheDocument()
    expect(screen.queryByText('tr-12345')).toBeNull()
    expect(screen.queryByText('tr-12345678')).toBeNull()
  })
})

describe('WorkspaceTraderView decisions limit accessible name', () => {
  for (const tc of [
    {
      language: 'zh' as const,
      tabName: '最近决策',
      expectedName: '最近 10 个交易周期',
      wrongName: '每页',
    },
    {
      language: 'en' as const,
      tabName: 'Recent Decisions',
      expectedName: 'Last 10 trading cycles',
      wrongName: 'Per page',
    },
  ]) {
    it(`uses cycles meaning (${tc.language}) rather than generic per-page label`, async () => {
      const onDecisionsLimitChange = vi.fn()
      render(
        <WorkspaceTraderView
          traderId="tr-12345678"
          traderSummary={makeTraderSummary()}
          decisionsLimit={10}
          onDecisionsLimitChange={onDecisionsLimitChange}
          lastUpdate=""
          language={tc.language}
          isToggling={false}
          onToggleTrader={vi.fn()}
          onEditTrader={vi.fn()}
          onActiveSymbolChange={vi.fn()}
          onAskNofxi={vi.fn()}
        />
      )

      fireEvent.click(screen.getByRole('tab', { name: tc.tabName }))
      const controls = screen.getAllByRole('combobox')
      expect(controls).toHaveLength(1)
      const limitControl = controls[0]
      expect(limitControl).toHaveAccessibleName(tc.expectedName)
      expect(limitControl).not.toHaveAccessibleName(tc.wrongName)
      expect(limitControl.getAttribute('aria-label')).not.toContain('{count}')

      fireEvent.click(limitControl)
      fireEvent.click(await screen.findByRole('option', { name: '50' }))
      expect(onDecisionsLimitChange).toHaveBeenCalledWith(50)
      expect(onDecisionsLimitChange).toHaveBeenCalledTimes(1)
    })
  }
})
