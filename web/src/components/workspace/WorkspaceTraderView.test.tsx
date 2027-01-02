import { describe, expect, it, vi } from 'vitest'
import '../ui/test-dom'
import { fireEvent, render, screen } from '@testing-library/react'
import { WorkspaceTraderView } from './WorkspaceTraderView'
import type {
  SystemStatus,
  TraderRuntimeStatus,
  WorkspaceTraderSummary,
} from '../../types'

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
      expectedClass: 'bg-success',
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
      expectedClass: 'bg-destructive',
    },
    {
      name: 'stopped',
      runtime_status: 'stopped',
      is_running: false,
      expectedClass: 'bg-muted-foreground/60',
    },
    {
      name: 'fallback running when runtime_status missing',
      runtime_status: undefined,
      is_running: true,
      expectedClass: 'bg-success',
    },
    {
      name: 'fallback stopped when runtime_status missing',
      runtime_status: undefined,
      is_running: false,
      expectedClass: 'bg-muted-foreground/60',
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

  it('renders trader name and status dot without pixel avatar or the 8-char short ID', () => {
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

function makeStatus(overrides: Partial<SystemStatus> = {}): SystemStatus {
  return {
    trader_id: 'tr-12345678',
    trader_name: 'Alpha',
    ai_model: 'deepseek',
    is_running: false,
    start_time: '2026-12-30T00:00:00Z',
    runtime_minutes: 10,
    call_count: 3,
    initial_balance: 10000,
    scan_interval: '5m',
    stop_until: '',
    last_reset_time: '',
    ai_provider: 'deepseek',
    position_snapshot_known: true,
    position_count: 0,
    pending_intents: 0,
    pending_stop_ops: 0,
    active_protection_replacements: 0,
    quiet_stopped: true,
    protection_monitor_state: 'stopped',
    alert_reasons: [],
    ...overrides,
  }
}

function renderTrader(props: Partial<Parameters<typeof WorkspaceTraderView>[0]> = {}) {
  const view = render(
    <WorkspaceTraderView
      traderId="tr-12345678"
      traderSummary={makeTraderSummary()}
      decisionsLimit={10}
      onDecisionsLimitChange={vi.fn()}
      lastUpdate=""
      language="zh"
      isToggling={false}
      onToggleTrader={vi.fn()}
      onEditTrader={vi.fn()}
      onActiveSymbolChange={vi.fn()}
      onAskNofxi={vi.fn()}
      {...props}
    />
  )
  const bar = screen.getByTestId('workspace-status-bar')
  return { ...view, bar }
}

describe('WorkspaceTraderView P1-P3 keeper display and clean header (T11)', () => {
  it('quiet-stopped header shows 已停止 with dot and no keeper/WS/raw reason noise and zero extra fetch', () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    try {
      const { container, bar } = renderTrader({
        status: makeStatus({
          quiet_stopped: true,
          protection_monitor_state: 'stopped',
          protection_alert_message: 'position_count_nonzero; keeper_unknown',
          protection_monitor: {
            state: 'stopped',
            ws_state: 'disconnected',
            reconcile_interval_ms: 20000,
            last_reconcile_at_ms: Date.now() - 60_000,
            consecutive_read_errors: 0,
            open_blocked: false,
          },
        }),
        traderSummary: makeTraderSummary({
          reason: 'agent_stop',
          quiet_stopped: true,
          keeper_state: 'active',
          protection_alert_message: 'position_count_nonzero; keeper_unknown',
        } as Partial<WorkspaceTraderSummary>),
      })
      expect(bar).toHaveTextContent('已停止')
      expect(bar).not.toHaveTextContent(/守护|WS:|disconnected|对账|agent_stop/)
      expect(bar.textContent).not.toContain('position_count_nonzero')
      expect(bar.textContent).not.toContain('keeper_unknown')
      expect(container.querySelectorAll('svg')).not.toHaveLength(0)
      const pixelSvgs = Array.from(container.querySelectorAll('svg')).filter(
        (s) => s.style.imageRendering === 'pixelated'
      )
      expect(pixelSvgs).toHaveLength(0)
      expect(fetchSpy).not.toHaveBeenCalled()
      for (const el of Array.from(container.querySelectorAll('[title]'))) {
        expect(el.getAttribute('title')).not.toContain('WS:')
        expect(el.getAttribute('title')).not.toContain('; ')
      }
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('stopped with open positions shows 已停止 together with 守护中 and risk count without raw codes', () => {
    const { bar } = renderTrader({
      status: makeStatus({
        quiet_stopped: false,
        position_count: 2,
        keeper_state: 'active',
        protection_monitor_state: 'degraded',
        protection_alert_message: 'position_count_nonzero; keeper_unknown',
        alert_reasons: [{ code: 'position_count_nonzero', params: { count: '2' } }],
      }),
      traderSummary: makeTraderSummary({
        position_count: 2,
        reason: 'agent_stop',
        keeper_state: 'active',
      } as Partial<WorkspaceTraderSummary>),
    })
    expect(bar).toHaveTextContent('已停止')
    expect(bar).toHaveTextContent('守护中')
    expect(bar).toHaveTextContent('持仓未平 2')
    expect(bar.textContent).not.toContain('agent_stop')
    expect(bar.textContent).not.toContain('keeper_unknown')
    expect(bar.textContent).not.toContain('WS:')
  })

  it('stopped keeper interrupted and unknown render distinct prominent labels', () => {
    const { bar, rerender } = renderTrader({
      status: makeStatus({
        quiet_stopped: false,
        position_count: 1,
        keeper_state: 'interrupted',
      }),
    })
    expect(bar).toHaveTextContent('已停止')
    expect(bar).toHaveTextContent('守护中断')

    rerender(
      <WorkspaceTraderView
        traderId="tr-12345678"
        traderSummary={makeTraderSummary({ keeper_state: 'unknown' } as Partial<WorkspaceTraderSummary>)}
        status={makeStatus({
          quiet_stopped: false,
          position_count: 1,
          keeper_state: 'unknown',
        })}
        decisionsLimit={10}
        onDecisionsLimitChange={vi.fn()}
        lastUpdate=""
        language="zh"
        isToggling={false}
        onToggleTrader={vi.fn()}
        onEditTrader={vi.fn()}
        onActiveSymbolChange={vi.fn()}
        onAskNofxi={vi.fn()}
      />
    )
    expect(screen.getByTestId('workspace-status-bar')).toHaveTextContent('守护状态未知')
  })

  it('non-quiet stopped with positionSnapshotKnown false never hides behind keeper active', () => {
    const { bar } = renderTrader({
      status: makeStatus({
        quiet_stopped: false,
        position_snapshot_known: false,
        position_count: 0,
        keeper_state: 'active',
        alert_reasons: [{ code: 'position_snapshot_unknown', params: {} }],
      }),
    })
    expect(bar).not.toHaveTextContent('守护状态未知')
    expect(bar).not.toHaveTextContent('守护中')
    expect(bar).toHaveTextContent('持仓快照状态未知')
    expect(screen.queryByTestId('keeper-state-badge')).toBeNull()
  })

  it('running healthy omits connection noise; degraded push shows 监控降级 without WS; read failure shows 保护读取失败', () => {
    const { bar, unmount } = renderTrader({
      traderSummary: makeTraderSummary({
        is_running: true,
        runtime_status: 'running',
      }),
      status: makeStatus({
        is_running: true,
        quiet_stopped: false,
        protection_monitor_state: 'running',
        protection_monitor: {
          state: 'running',
          ws_state: 'connected',
          reconcile_interval_ms: 20000,
          last_reconcile_at_ms: Date.now() - 1000,
          consecutive_read_errors: 0,
          open_blocked: false,
        },
      }),
    })
    expect(bar).toHaveTextContent('运行中')
    expect(bar.textContent).not.toMatch(/WS:|对账|监控降级|RECONCILE/)
    unmount()

    const { bar: degradedBar, unmount: unmountDegraded } = renderTrader({
      traderSummary: makeTraderSummary({
        is_running: true,
        runtime_status: 'running',
      }),
      status: makeStatus({
        is_running: true,
        quiet_stopped: false,
        protection_monitor_state: 'degraded',
        alert_reasons: [{ code: 'push_disconnected', params: {} }],
        protection_monitor: {
          state: 'degraded',
          ws_state: 'disconnected',
          reconcile_interval_ms: 20000,
          last_reconcile_at_ms: Date.now() - 1000,
          last_reconcile_error: 'dial tcp 10.0.0.1:9000 i/o timeout',
          consecutive_read_errors: 0,
          open_blocked: false,
        },
      }),
    })
    expect(degradedBar).toHaveTextContent('运行中')
    expect(degradedBar).toHaveTextContent('监控降级')
    expect(degradedBar.textContent).not.toContain('WS:')
    expect(degradedBar.textContent).not.toContain('disconnected')
    expect(degradedBar.textContent).not.toContain('dial tcp')
    unmountDegraded()

    const { bar: readFailBar, unmount: unmountReadFail } = renderTrader({
      traderSummary: makeTraderSummary({
        is_running: true,
        runtime_status: 'running',
      }),
      status: makeStatus({
        is_running: true,
        quiet_stopped: false,
        protection_monitor_state: 'unknown',
        alert_reasons: [{ code: 'protection_read_failed', params: {} }],
      }),
    })
    expect(readFailBar).toHaveTextContent('保护读取失败')
    expect(readFailBar).not.toHaveTextContent('监控降级')
    unmountReadFail()
  })

  it('decision failed shows 运行异常 without extra protection risk; openBlock/safeMode raw reasons never leak', () => {
    const { bar, unmount } = renderTrader({
      traderSummary: makeTraderSummary({
        desired_state: 'running',
        runtime_status: 'failed',
        is_running: false,
      }),
      status: makeStatus({
        is_running: true,
        quiet_stopped: false,
        protection_monitor_state: 'running',
        safe_mode: true,
        safe_mode_reason: 'internal safe mode raw detail',
      }),
    })
    expect(bar).toHaveTextContent('运行异常')
    expect(bar).toHaveTextContent('安全模式')
    expect(bar.textContent).not.toContain('internal safe mode raw detail')
    expect(bar).not.toHaveTextContent('待核风险')
    unmount()

    const { bar: blockedBar } = renderTrader({
      status: makeStatus({
        is_running: true,
        quiet_stopped: false,
        protection_monitor_state: 'running',
        protection_monitor: {
          state: 'running',
          ws_state: 'connected',
          reconcile_interval_ms: 20000,
          last_reconcile_at_ms: Date.now() - 1000,
          consecutive_read_errors: 0,
          open_blocked: true,
          open_block_reason: 'SL coverage broken raw',
        },
      }),
    })
    expect(blockedBar).toHaveTextContent('禁开仓')
    expect(blockedBar.textContent).not.toContain('SL coverage broken raw')
    expect(blockedBar.textContent).not.toContain('OPENS BLOCKED')
  })
})
