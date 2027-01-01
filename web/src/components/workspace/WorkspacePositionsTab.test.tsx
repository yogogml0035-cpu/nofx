import '@/components/ui/test-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { SWRConfig } from 'swr'
import { ConfirmDialogProvider } from '../common/ConfirmDialog'
import { WorkspacePositionsTab } from './WorkspacePositionsTab'
import { api } from '../../lib/api'
import { ApiError } from '../../lib/httpClient'
import type { Position, StartContextResponse } from '../../types'

const h = vi.hoisted(() => ({
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  toastWarning: vi.fn(),
}))

vi.mock('../../lib/notify', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/notify')>()
  return {
    ...actual,
    notify: {
      success: (...args: unknown[]) => h.toastSuccess(...args),
      error: (...args: unknown[]) => h.toastError(...args),
      warning: (...args: unknown[]) => h.toastWarning(...args),
      info: vi.fn(),
    },
  }
})

vi.mock('../../lib/api', () => ({
  api: {
    closePosition: vi.fn(),
    updatePositionManagement: vi.fn(),
  },
}))

const FUTURE_NO_TOUCH = Date.now() + 3_600_000

const positions: Position[] = [
  {
    symbol: 'BTCUSDT',
    side: 'long',
    entry_price: 90000,
    mark_price: 90500,
    quantity: 0.25,
    leverage: 10,
    unrealized_pnl: 125,
    unrealized_pnl_pct: 5,
    liquidation_price: 81000,
    margin_used: 2250,
    protection_status: 'tp_only',
    protection_coverage_valid: false,
    protection_reason: 'stop loss missing',
    protection_captured_at_ms: Date.now() - 1_000,
    position_quantity: 0.25,
    stop_loss_covered_quantity: 0,
    take_profit_covered_quantity: 0.25,
    observed_stop_loss_price: 0,
    observed_take_profit_price: 98000,
    observed_stop_loss_quantity: 0,
    observed_take_profit_quantity: 0.25,
    issues: [{ code: 'missing', params: { kind: 'stop_loss' } }],
  },
  {
    symbol: 'SOLUSDT',
    side: 'long',
    entry_price: 180,
    mark_price: 182,
    quantity: 10,
    leverage: 5,
    unrealized_pnl: 20,
    unrealized_pnl_pct: 4,
    liquidation_price: 145,
    margin_used: 360,
    protection_status: 'sl_only',
    stop_loss: 170,
    protection_coverage_valid: true,
    protection_captured_at_ms: Date.now() - 1_000,
    position_quantity: 10,
    stop_loss_covered_quantity: 10,
    take_profit_covered_quantity: 10,
    observed_stop_loss_price: 170,
    observed_take_profit_price: 200,
    observed_stop_loss_quantity: 10,
    observed_take_profit_quantity: 10,
    issues: [],
  },
  {
    symbol: 'AVAXUSDT',
    side: 'long',
    entry_price: 40,
    mark_price: 41,
    quantity: 5,
    leverage: 5,
    unrealized_pnl: 5,
    unrealized_pnl_pct: 2.5,
    liquidation_price: 32,
    margin_used: 40,
    protection_status: 'sl_only',
    stop_loss: 36,
    protection_coverage_valid: true,
    protection_captured_at_ms: Date.now() - 1_000,
    position_quantity: 5,
    stop_loss_covered_quantity: 5,
    take_profit_covered_quantity: 5,
    observed_stop_loss_price: 36,
    observed_take_profit_price: 45,
    observed_stop_loss_quantity: 5,
    observed_take_profit_quantity: 5,
    issues: [],
  },
]

const startContext: StartContextResponse = {
  trader_id: 'tr-1',
  context_id: 'ctx-pos-1',
  request_id: 'req-pos-1',
  created_at: Date.now() - 5_000,
  expires_at: Date.now() + 55_000,
  valid_for_seconds: 60,
  strategy: { id: 'strat-1', version: 2 },
  positions: [
    {
      lifecycle_id: 'lc-btc',
      revision: 1,
      symbol: 'BTCUSDT',
      contract: 'BTCUSDT',
      side: 'long',
      quantity: 0.25,
      entry_price: 90000,
      mark_price: 90500,
      mark_time: Date.now() - 2_000,
      origin: 'external',
      protection: {
        status: 'tp_only',
        stop_loss: 0,
        take_profit: 98000,
        coverage_valid: false,
        readable: true,
        reason: 'stop loss missing',
        position_quantity: 0.25,
        stop_loss_covered_quantity: 0,
        take_profit_covered_quantity: 0.25,
        observed_stop_loss_price: 0,
        observed_take_profit_price: 98000,
        observed_stop_loss_quantity: 0,
        observed_take_profit_quantity: 0.25,
        issues: [{ code: 'missing', params: { kind: 'stop_loss' } }],
      },
      pending_orders: [
        {
          order_id: 'ord-1',
          side: 'BUY',
          type: 'LIMIT',
          price: 89000,
          stop_price: 0,
          quantity: 0.1,
          reduce_only: false,
          worst_case_exposure: 8900,
        },
      ],
      permissions: { visible: true, manage: false, add_risk: false },
      restriction: { type: '', until: 0, active: false },
      handover: {
        candidate: true,
        default: '',
        choices: ['add_protection', 'close', 'manual_only'],
      },
      exposure_known: true,
      conflict_pending: true,
      worst_case_exposure: 31525,
    },
    {
      lifecycle_id: 'lc-sol',
      revision: 2,
      symbol: 'SOLUSDT',
      contract: 'SOLUSDT',
      side: 'long',
      quantity: 10,
      entry_price: 180,
      mark_price: 182,
      mark_time: Date.now() - 2_000,
      origin: 'external',
      protection: {
        status: 'sl_only',
        stop_loss: 170,
        take_profit: 0,
        coverage_valid: true,
        readable: true,
        position_quantity: 10,
        stop_loss_covered_quantity: 10,
        take_profit_covered_quantity: 10,
        observed_stop_loss_price: 170,
        observed_take_profit_price: 200,
        observed_stop_loss_quantity: 10,
        observed_take_profit_quantity: 10,
        issues: [],
      },
      pending_orders: [],
      permissions: { visible: true, manage: false, add_risk: true },
      restriction: { type: 'no_touch', until: FUTURE_NO_TOUCH, active: true },
      handover: {
        candidate: false,
        default: 'manual_only',
        choices: ['manual_only'],
      },
      exposure_known: true,
      conflict_pending: false,
      worst_case_exposure: 1820,
    },
    {
      lifecycle_id: 'lc-avax',
      revision: 1,
      symbol: 'AVAXUSDT',
      contract: 'AVAXUSDT',
      side: 'long',
      quantity: 5,
      entry_price: 40,
      mark_price: 41,
      mark_time: Date.now() - 2_000,
      origin: 'predecessor',
      predecessor_trader_id: 'prev-trader-99',
      protection: {
        status: 'sl_only',
        stop_loss: 36,
        take_profit: 0,
        coverage_valid: true,
        readable: true,
        position_quantity: 5,
        stop_loss_covered_quantity: 5,
        take_profit_covered_quantity: 5,
        observed_stop_loss_price: 36,
        observed_take_profit_price: 45,
        observed_stop_loss_quantity: 5,
        observed_take_profit_quantity: 5,
        issues: [],
      },
      pending_orders: [],
      permissions: { visible: true, manage: false, add_risk: true },
      restriction: { type: 'manual_only', until: 0, active: true },
      handover: {
        candidate: false,
        default: 'manual_only',
        choices: ['manual_only'],
      },
      exposure_known: true,
      conflict_pending: false,
      worst_case_exposure: 205,
    },
  ],
  risk: {
    exposure_known: true,
    add_risk_allowed: true,
    position_notional: 24645,
    pending_worst_case_notional: 8900,
    total_notional: 33545,
    by_symbol: { BTCUSDT: 22625, SOLUSDT: 1820, AVAXUSDT: 205 },
  },
  decisions_required: true,
  account: {
    account_key: 'gate:9001',
    exposure_known: true,
    position_notional: 24645,
    pending_worst_case_notional: 8900,
    total_notional: 33545,
    by_symbol: { BTCUSDT: 22625, SOLUSDT: 1820, AVAXUSDT: 205 },
  },
  position_snapshot_known: true,
  position_count: 3,
  pending_intents: 0,
  pending_stop_ops: 0,
  active_protection_replacements: 0,
  quiet_stopped: false,
  alert_reasons: [],
}

async function openRowMenu(rowIndex = 0, label = '更多操作') {
  const triggers = screen.getAllByRole('button', { name: label })
  const trigger = triggers[rowIndex]
  fireEvent(
    trigger,
    new MouseEvent('pointerdown', {
      bubbles: true,
      cancelable: true,
      button: 0,
      ctrlKey: false,
    })
  )
  fireEvent.click(trigger)
  await screen.findByRole('menu')
  return trigger
}

async function clickMenuItem(name: string | RegExp) {
  const item = await screen.findByRole('menuitem', { name })
  fireEvent.click(item)
}

function renderTab(props: Partial<Parameters<typeof WorkspacePositionsTab>[0]> = {}) {
  return render(
    <SWRConfig value={{ provider: () => new Map() }}>
      <ConfirmDialogProvider>
        <WorkspacePositionsTab
          traderId="tr-1"
          positions={positions}
          startContext={startContext}
          language="zh"
          onSelectSymbol={vi.fn()}
          onAskNofxi={vi.fn()}
          onRefreshStartContext={vi.fn().mockResolvedValue(startContext)}
          onRequestAddProtection={vi.fn()}
          {...props}
        />
      </ConfirmDialogProvider>
    </SWRConfig>
  )
}

describe('WorkspacePositionsTab lifecycle badges and actions', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('AC-04/AC-07: distinguishes timed no_touch from permanent manual_only and keeps badges across trader rotation/remount', () => {
    const { rerender } = renderTab()

    expect(screen.getByTestId('badge-notouch-lc-sol')).toHaveTextContent(/禁动至/)
    expect(screen.getByTestId('badge-manual-lc-avax')).toHaveTextContent('仅人工')
    expect(screen.getByText(/未决冲突（1）/)).toBeInTheDocument()
    expect(screen.getByText('不可增险')).toBeInTheDocument()
    expect(screen.getAllByText(/待补止损/).length).toBeGreaterThanOrEqual(1)

    // Rotate away and back with refreshed startContext.
    rerender(
      <SWRConfig value={{ provider: () => new Map() }}>
        <ConfirmDialogProvider>
          <WorkspacePositionsTab
            traderId="tr-2"
            positions={[]}
            startContext={null}
            language="zh"
            onSelectSymbol={vi.fn()}
            onAskNofxi={vi.fn()}
          />
        </ConfirmDialogProvider>
      </SWRConfig>
    )
    rerender(
      <SWRConfig value={{ provider: () => new Map() }}>
        <ConfirmDialogProvider>
          <WorkspacePositionsTab
            traderId="tr-1"
            positions={positions}
            startContext={startContext}
            language="zh"
            onSelectSymbol={vi.fn()}
            onAskNofxi={vi.fn()}
          />
        </ConfirmDialogProvider>
      </SWRConfig>
    )

    expect(screen.getByTestId('badge-notouch-lc-sol')).toHaveTextContent(/禁动至/)
    expect(screen.getByTestId('badge-manual-lc-avax')).toHaveTextContent('仅人工')
  })

  it('AC-05: opens add_protection handover callback, sets manual_only with cancel sending zero requests, and lifts restriction', async () => {
    const onRequestAddProtection = vi.fn()
    vi.mocked(api.updatePositionManagement).mockResolvedValue({
      lifecycle_id: 'lc-btc',
      trader_id: 'tr-1',
      restriction: 'manual_only',
      restriction_until: 0,
      revision: 2,
      active: true,
    })

    renderTab({ onRequestAddProtection })

    fireEvent.click(screen.getByRole('button', { name: '补止损并接管' }))
    expect(onRequestAddProtection).toHaveBeenCalledWith('lc-btc')

    // Click manual_only on BTC row, then cancel -> zero requests.
    await openRowMenu(0)
    await clickMenuItem('仅人工')
    expect(await screen.findByText('确认转为永久仅人工？')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByText('确认转为永久仅人工？')).toBeNull()
    )
    await waitFor(() =>
      expect(screen.getAllByRole('button', { name: '更多操作' })[0]).toHaveFocus()
    )
    expect(api.updatePositionManagement).not.toHaveBeenCalled()

    // Confirm manual_only -> sends request.
    await openRowMenu(0)
    await clickMenuItem('仅人工')
    fireEvent.click(await screen.findByRole('button', { name: '确认' }))
    await waitFor(() =>
      expect(api.updatePositionManagement).toHaveBeenCalledTimes(1)
    )
    expect(api.updatePositionManagement).toHaveBeenCalledWith(
      'tr-1',
      'lc-btc',
      expect.objectContaining({ restriction: 'manual_only' })
    )

    // Lift restriction on SOL timed no_touch row.
    await openRowMenu(1)
    await clickMenuItem('解除限制')
    fireEvent.click(await screen.findByRole('button', { name: '确认' }))
    await waitFor(() =>
      expect(api.updatePositionManagement).toHaveBeenCalledTimes(2)
    )
    expect(api.updatePositionManagement).toHaveBeenLastCalledWith(
      'tr-1',
      'lc-sol',
      expect.objectContaining({ restriction: 'none' })
    )
  })

  it('AC-05/AC-08: timed no_touch dialog supports cancel (zero requests), IME guard, and submits chosen duration', async () => {
    vi.mocked(api.updatePositionManagement).mockResolvedValue({
      lifecycle_id: 'lc-btc',
      trader_id: 'tr-1',
      restriction: 'no_touch',
      restriction_until: FUTURE_NO_TOUCH,
      revision: 3,
      active: true,
    })

    renderTab()

    await openRowMenu(0)
    await clickMenuItem('限时禁动')
    expect(await screen.findByText(/设置 BTCUSDT LONG 限时禁动/)).toBeInTheDocument()

    fireEvent.click(
      within(screen.getByTestId('notouch-dialog')).getByRole('button', {
        name: '取消',
      })
    )
    await waitFor(() =>
      expect(screen.queryByTestId('notouch-dialog')).toBeNull()
    )
    expect(api.updatePositionManagement).not.toHaveBeenCalled()

    await openRowMenu(0)
    await clickMenuItem('限时禁动')
    const input = await screen.findByLabelText('自定义分钟数')
    fireEvent.change(input, { target: { value: '90' } })
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
    expect(api.updatePositionManagement).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: '确认设置禁动' }))
    await waitFor(() =>
      expect(api.updatePositionManagement).toHaveBeenCalledTimes(1)
    )
    const call = vi.mocked(api.updatePositionManagement).mock.calls[0]
    expect(call[0]).toBe('tr-1')
    expect(call[1]).toBe('lc-btc')
    expect(call[2].restriction).toBe('no_touch')
    expect(call[2].until).toBeGreaterThan(Date.now() + 80 * 60_000)
  })

  it('AC-03/AC-06: refreshes on 409 STATE_CHANGED and blocks double-submit on no_touch dialog', async () => {
    const onRefreshStartContext = vi.fn().mockResolvedValue(startContext)
    let rejectFirst: ((err: unknown) => void) | undefined
    vi.mocked(api.updatePositionManagement).mockReturnValueOnce(
      new Promise((_, reject) => {
        rejectFirst = reject
      })
    )

    renderTab({ onRefreshStartContext })

    await openRowMenu(0)
    await clickMenuItem('限时禁动')
    const submitBtn = await screen.findByRole('button', { name: '确认设置禁动' })
    fireEvent.click(submitBtn)
    fireEvent.click(submitBtn)

    expect(api.updatePositionManagement).toHaveBeenCalledTimes(1)

    rejectFirst?.(
      new ApiError('changed', 'STATE_CHANGED', undefined, 409, {
        code: 'STATE_CHANGED',
        reason: 'revision_changed',
      })
    )
    await waitFor(() => expect(onRefreshStartContext).toHaveBeenCalledTimes(1))
    expect(h.toastError).toHaveBeenCalled()
  })

  it('AC-10: closes through the reviewed account, lifecycle, revision, quantity and request id', async () => {
    vi.mocked(api.closePosition).mockResolvedValue({ message: 'closed' })

    renderTab()

    fireEvent.click(screen.getAllByRole('button', { name: '平仓' })[0])
    fireEvent.click(await screen.findByRole('button', { name: '确认' }))

    await waitFor(() => expect(api.closePosition).toHaveBeenCalledTimes(1))
    expect(api.closePosition).toHaveBeenCalledWith('tr-1', {
      account_key: 'gate:9001',
      lifecycle_id: 'lc-btc',
      lifecycle_revision: 1,
      quantity: 0.25,
      request_id: expect.stringMatching(/^close-/),
      symbol: 'BTCUSDT',
      side: 'LONG',
    })
  })

  it('AC-10: a position without a reviewed lifecycle sends nothing and asks for a refresh', async () => {
    renderTab({ startContext: { ...startContext, positions: [] } })

    fireEvent.click(screen.getAllByRole('button', { name: '平仓' })[0])

    await waitFor(() =>
      expect(h.toastError).toHaveBeenCalledWith('仓位已变化，请刷新持仓后重试')
    )
    expect(screen.queryByText('确认平仓')).toBeNull()
    expect(api.closePosition).not.toHaveBeenCalled()
  })
})

describe('WorkspacePositionsTab Ask NOFXi draft target payload', () => {
  const ethShortPos: Position = {
    ...positions[0],
    symbol: 'ETHUSDT',
    side: 'short',
    entry_price: 3200,
    mark_price: 3180,
    quantity: 1.285,
    leverage: 5,
    unrealized_pnl: 25.7,
    unrealized_pnl_pct: 0.62,
    liquidation_price: 3600,
    margin_used: 640,
    protection_status: 'both_active',
    protection_coverage_valid: true,
  }

  const ethLifecycle: StartContextResponse['positions'][number] = {
    ...startContext.positions[0],
    lifecycle_id: 'lc-eth-short-42',
    revision: 4,
    symbol: 'ETHUSDT',
    contract: 'ETHUSDT',
    side: 'short',
    quantity: 1.285,
  }

  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('passes exact 3-key positionRef with account traderId and upper symbol on ETH short prefill with zero network calls', async () => {
    const onAskNofxi = vi.fn()
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)

    renderTab({
      positions: [ethShortPos],
      startContext: { ...startContext, positions: [ethLifecycle] },
      onAskNofxi,
    })

    await openRowMenu(0)
    await clickMenuItem('问 NOFXi')

    await waitFor(() => expect(onAskNofxi).toHaveBeenCalledTimes(1))
    const payload = onAskNofxi.mock.calls[0][0]
    expect(payload.prompt).toContain('ETHUSDT')
    expect(payload.focus).toEqual({ active_symbol: 'ETHUSDT' })
    expect(payload.target).toMatchObject({
      traderId: 'tr-1',
      symbol: 'ETHUSDT',
      side: 'short',
    })
    expect(payload.target?.positionRef).toEqual({
      position_side: 'short',
      lifecycle_id: 'lc-eth-short-42',
      revision: 4,
    })
    expect(Object.keys(payload.target!.positionRef).sort()).toEqual([
      'lifecycle_id',
      'position_side',
      'revision',
    ])
    expect(fetchSpy).not.toHaveBeenCalled()
    expect(api.closePosition).not.toHaveBeenCalled()
    expect(api.updatePositionManagement).not.toHaveBeenCalled()
  })

  it('omits target instead of fabricating lifecycle identity when lifecyclePos or revision is missing', async () => {
    const onAskNofxi = vi.fn()
    const { rerender } = renderTab({
      positions: [ethShortPos],
      startContext: { ...startContext, positions: [] },
      onAskNofxi,
    })

    await openRowMenu(0)
    await clickMenuItem('问 NOFXi')
    await waitFor(() => expect(onAskNofxi).toHaveBeenCalledTimes(1))
    expect('target' in onAskNofxi.mock.calls[0][0]).toBe(false)
    expect(onAskNofxi.mock.calls[0][0].focus).toEqual({
      active_symbol: 'ETHUSDT',
    })

    onAskNofxi.mockClear()
    rerender(
      <SWRConfig value={{ provider: () => new Map() }}>
        <ConfirmDialogProvider>
          <WorkspacePositionsTab
            traderId="tr-1"
            positions={[ethShortPos]}
            startContext={{
              ...startContext,
              positions: [{ ...ethLifecycle, revision: 0 }],
            }}
            language="zh"
            onSelectSymbol={vi.fn()}
            onAskNofxi={onAskNofxi}
          />
        </ConfirmDialogProvider>
      </SWRConfig>
    )
    await openRowMenu(0)
    await clickMenuItem('问 NOFXi')
    await waitFor(() => expect(onAskNofxi).toHaveBeenCalledTimes(1))
    expect('target' in onAskNofxi.mock.calls[0][0]).toBe(false)
  })
})

describe('WorkspacePositionsTab T11 AC-03 per-side coverage, DropdownMenu, permissions and Dialog', () => {
  const ethPartialPos: Position = {
    ...positions[0],
    symbol: 'ETHUSDT',
    side: 'short',
    entry_price: 3100,
    mark_price: 3050,
    quantity: 1.285,
    protection_status: 'sl_only',
    protection_coverage_valid: false,
    protection_reason: undefined,
    protection_captured_at_ms: Date.now() - 2_000,
    stop_loss: 3300,
    take_profit: 0,
    position_quantity: 1.285,
    stop_loss_covered_quantity: 1.285,
    take_profit_covered_quantity: 0.64,
    observed_stop_loss_price: 3300,
    observed_take_profit_price: 2900,
    observed_stop_loss_quantity: 1.285,
    observed_take_profit_quantity: 0.64,
    issues: [{ code: 'coverage_short', params: { kind: 'take_profit' } }],
  }

  const ethPartialLp: StartContextResponse['positions'][number] = {
    ...startContext.positions[0],
    lifecycle_id: 'lc-eth-partial',
    revision: 2,
    symbol: 'ETHUSDT',
    contract: 'ETHUSDT',
    side: 'short',
    quantity: 1.285,
    protection: {
      status: 'sl_only',
      stop_loss: 3300,
      take_profit: 0,
      coverage_valid: false,
      readable: true,
      position_quantity: 1.285,
      stop_loss_covered_quantity: 1.285,
      take_profit_covered_quantity: 0.64,
      observed_stop_loss_price: 3300,
      observed_take_profit_price: 2900,
      observed_stop_loss_quantity: 1.285,
      observed_take_profit_quantity: 0.64,
      issues: [{ code: 'coverage_short', params: { kind: 'take_profit' } }],
    },
    permissions: { visible: true, manage: false, add_risk: false },
    restriction: { type: '', until: 0, active: false },
    handover: {
      candidate: true,
      default: 'take_over',
      choices: ['take_over', 'manual_only', 'close'],
    },
    conflict_pending: false,
  }

  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('P4 zh: ETH 0.64 / 1.285 partial TP shows unit and partial price, never 待补止损 or add-protection entry', async () => {
    renderTab({
      positions: [ethPartialPos],
      startContext: { ...startContext, positions: [ethPartialLp] },
    })

    expect(screen.getAllByText(/止盈覆盖不足 0\.64 \/ 1\.285 ETH/).length).toBeGreaterThanOrEqual(1)
    expect(screen.getAllByText(/2900/).length).toBeGreaterThanOrEqual(1)
    expect(screen.queryByText(/待补止损/)).toBeNull()
    expect(screen.queryByRole('button', { name: '补止损并接管' })).toBeNull()
    expect(screen.getByRole('button', { name: '平仓' })).toBeInTheDocument()

    await openRowMenu(0)
    expect(screen.queryByRole('menuitem', { name: /补止损|止盈/ })).toBeNull()
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('P4 en: renders TP coverage shortfall 0.64 / 1.285 ETH and never Missing stop-loss or add-protection', () => {
    renderTab({
      language: 'en',
      positions: [ethPartialPos],
      startContext: { ...startContext, positions: [ethPartialLp] },
    })
    expect(
      screen.getAllByText(/TP coverage shortfall 0\.64 \/ 1\.285 ETH/).length
    ).toBeGreaterThanOrEqual(1)
    expect(screen.queryByText(/Missing stop-loss|Needs stop-loss/)).toBeNull()
    expect(
      screen.queryByRole('button', { name: 'Add stop-loss & handover' })
    ).toBeNull()
    expect(screen.getByRole('button', { name: 'Close' })).toBeInTheDocument()
  })

  it('P5/P7: permissions.manage=false and add_risk=false on open position still show close and menu management items', async () => {
    const unreadableLp: StartContextResponse['positions'][number] = {
      ...ethPartialLp,
      lifecycle_id: 'lc-unreadable',
      protection: {
        ...ethPartialLp.protection,
        readable: false,
        status: 'unreadable',
      },
      handover: {
        candidate: true,
        default: '',
        choices: ['add_protection', 'close', 'manual_only'],
      },
    }
    const unreadablePos: Position = {
      ...ethPartialPos,
      protection_status: 'unreadable',
      issues: [{ code: 'unreadable_quantity', params: { kind: 'stop_loss' } }],
    }
    renderTab({
      positions: [unreadablePos],
      startContext: { ...startContext, positions: [unreadableLp] },
    })
    expect(screen.queryByRole('button', { name: '补止损并接管' })).toBeNull()
    expect(screen.getByRole('button', { name: '平仓' })).toBeInTheDocument()

    await openRowMenu(0)
    expect(await screen.findByRole('menuitem', { name: '限时禁动' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: '仅人工' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: '补止损并接管' })).toBeNull()
  })

  it('P7 DropdownMenu: mouse and keyboard open/select/Escape never bubble to row onSelectSymbol', async () => {
    const onSelectSymbol = vi.fn()
    const onAskNofxi = vi.fn()
    renderTab({
      positions: [ethPartialPos],
      startContext: { ...startContext, positions: [ethPartialLp] },
      onSelectSymbol,
      onAskNofxi,
    })

    // Mouse click trigger + mouse click item.
    const trigger = await openRowMenu(0)
    expect(onSelectSymbol).not.toHaveBeenCalled()
    await clickMenuItem('问 NOFXi')
    await waitFor(() => expect(onAskNofxi).toHaveBeenCalledTimes(1))
    expect(onSelectSymbol).not.toHaveBeenCalled()

    // Keyboard ArrowDown opens menu, Escape closes and restores focus to trigger.
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    await screen.findByRole('menu')
    fireEvent.keyDown(document, { key: 'ArrowDown', code: 'ArrowDown' })
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())

    // Keyboard ArrowDown open + Enter selects menuitem without row bubble.
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    const item = await screen.findByRole('menuitem', { name: '问 NOFXi' })
    item.focus()
    fireEvent.keyDown(item, { key: 'Enter', code: 'Enter' })
    await waitFor(() => expect(onAskNofxi).toHaveBeenCalledTimes(2))
    expect(onSelectSymbol).not.toHaveBeenCalled()
  })

  it('P7 noTouch shadcn Dialog closes on Escape with zero management requests and validates minutes', async () => {
    renderTab({ positions: [positions[0]], startContext })
    const trigger = await openRowMenu(0)
    await clickMenuItem('限时禁动')
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveAttribute('data-testid', 'notouch-dialog')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByTestId('notouch-dialog')).toBeNull()
    )
    expect(api.updatePositionManagement).not.toHaveBeenCalled()
    await waitFor(() => expect(trigger).toHaveFocus())

    // Reopen via keyboard, enter invalid custom minutes.
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    await screen.findByRole('menu')
    await clickMenuItem('限时禁动')
    const input = await screen.findByLabelText('自定义分钟数')
    fireEvent.change(input, { target: { value: '0' } })
    fireEvent.click(screen.getByRole('button', { name: '确认设置禁动' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '请输入 1 到 10080 之间的分钟数。'
    )
    expect(api.updatePositionManagement).not.toHaveBeenCalled()
  })

  it('P7 close_incomplete reports localized remaining quantity and never auto-resends full close', async () => {
    vi.mocked(api.closePosition).mockResolvedValueOnce({
      message: 'partial',
      stage: 'close_incomplete',
      remaining_quantity: 0.25,
      remaining: { remaining_quantity: 0.25, quantity_known: true },
    } as unknown as Awaited<ReturnType<typeof api.closePosition>>)

    renderTab()
    fireEvent.click(screen.getAllByRole('button', { name: '平仓' })[0])
    fireEvent.click(await screen.findByRole('button', { name: '确认' }))

    await waitFor(() => expect(api.closePosition).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(h.toastWarning).toHaveBeenCalledWith('剩余 0.25 BTC')
    )
    expect(h.toastSuccess).not.toHaveBeenCalled()
  })

  it('uses localized failure toast instead of raw err.message on management error', async () => {
    vi.mocked(api.updatePositionManagement).mockRejectedValueOnce(
      new Error('sql: connection refused 10.0.0.4:5432 internal')
    )
    renderTab()
    await openRowMenu(0)
    await clickMenuItem('仅人工')
    fireEvent.click(await screen.findByRole('button', { name: '确认' }))
    await waitFor(() => expect(h.toastError).toHaveBeenCalledWith('操作失败'))
    for (const call of h.toastError.mock.calls) {
      expect(String(call[0])).not.toContain('sql:')
      expect(String(call[0])).not.toContain('10.0.0.4')
    }
  })
})

describe('WorkspacePositionsTab R2 SL/TP layout and shortfall dedup contract', () => {
  const partialPos: Position = {
    ...positions[0],
    symbol: 'ETHUSDT',
    side: 'short',
    entry_price: 3100,
    mark_price: 3050,
    quantity: 1.285,
    stop_loss: 3300,
    take_profit: 0,
    position_quantity: 1.285,
    stop_loss_covered_quantity: 1.285,
    take_profit_covered_quantity: 0.64,
    observed_stop_loss_price: 3300,
    observed_take_profit_price: 2900,
    protection_status: 'sl_only',
    protection_coverage_valid: false,
    issues: [{ code: 'coverage_short', params: { kind: 'take_profit' } }],
  }
  const partialLp: StartContextResponse['positions'][number] = {
    ...startContext.positions[0],
    lifecycle_id: 'lc-eth-r2',
    symbol: 'ETHUSDT',
    contract: 'ETHUSDT',
    side: 'short',
    quantity: 1.285,
    handover: {
      candidate: true,
      default: 'take_over',
      choices: ['take_over', 'manual_only'],
    },
  }
  const partialCtx: StartContextResponse = {
    ...startContext,
    positions: [partialLp],
  }
  const visTokens = (el: Element) =>
    (el.getAttribute('class') || '')
      .split(/\s+/)
      .filter((c) =>
        /(^|:)(hidden|table-cell|block|inline-block|inline)$/.test(c)
      )
      .sort()
  const getProtTd = (badge: HTMLElement) => badge.closest('td') as HTMLElement

  it('P4 zh: single visible shortfall per tier via exact complementary classes with partial price in both', () => {
    renderTab({ positions: [partialPos], startContext: partialCtx })
    expect(screen.getAllByTestId('tp-shortfall-badge')).toHaveLength(1)
    const badge = screen.getByTestId('tp-shortfall-badge')
    expect(badge.textContent).toBe('止盈覆盖不足 0.64 / 1.285 ETH')
    expect(badge.classList.contains('whitespace-nowrap')).toBe(true)
    const protTd = getProtTd(badge)
    const row = protTd.closest('tr') as HTMLElement
    const symbolTd = row.querySelector('td') as HTMLElement
    expect(protTd).not.toBe(symbolTd)
    expect(visTokens(protTd)).toEqual(['@[510px]:table-cell', 'hidden'])
    const mobileBox = screen.getByTestId('mobile-shortfall-box')
    expect(mobileBox.closest('td')).toBe(symbolTd)
    expect(visTokens(mobileBox)).toEqual(['@[510px]:hidden'])
    expect(mobileBox.textContent).toContain('止盈覆盖不足 0.64 / 1.285 ETH')
    expect(mobileBox.textContent).toContain('部分止盈价 2900.00')
    const priceDiv = Array.from(protTd.querySelectorAll('div')).find(
      (d) => d.textContent === '部分止盈价 2900.00'
    )
    expect(priceDiv).toBeTruthy()
    expect(priceDiv!.children.length).toBe(0)
    expect(priceDiv!.classList.contains('hidden')).toBe(false)
    expect(priceDiv!.classList.contains('whitespace-nowrap')).toBe(true)
    expect(row.textContent).not.toContain('待补止损')
    expect(screen.queryByRole('button', { name: '补止损并接管' })).toBeNull()
  })

  it('P4 en: exact complementary shortfall blocks carry ETH unit and 2900.00 partial price', () => {
    renderTab({
      language: 'en',
      positions: [partialPos],
      startContext: partialCtx,
    })
    expect(screen.getAllByTestId('tp-shortfall-badge')).toHaveLength(1)
    const badge = screen.getByTestId('tp-shortfall-badge')
    expect(badge.textContent).toBe('TP coverage shortfall 0.64 / 1.285 ETH')
    const protTd = getProtTd(badge)
    expect(visTokens(protTd)).toEqual(['@[510px]:table-cell', 'hidden'])
    const mobileBox = screen.getByTestId('mobile-shortfall-box')
    expect(visTokens(mobileBox)).toEqual(['@[510px]:hidden'])
    expect(mobileBox.textContent).toContain(
      'TP coverage shortfall 0.64 / 1.285 ETH'
    )
    expect(mobileBox.textContent).toContain('Partial TP price 2900.00')
    const priceDiv = Array.from(protTd.querySelectorAll('div')).find(
      (d) => d.textContent === 'Partial TP price 2900.00'
    )
    expect(priceDiv).toBeTruthy()
    expect(priceDiv!.classList.contains('hidden')).toBe(false)
    expect(priceDiv!.classList.contains('whitespace-nowrap')).toBe(true)
    expect(screen.queryByText(/Missing stop-loss/)).toBeNull()
  })

  it('keeps th/td visibility tokens equal per column and SL/TP on @[510px] container breakpoint in outer @container', () => {
    renderTab({
      positions: [positions[0], partialPos],
      startContext: partialCtx,
    })
    const closeBtn = screen.getAllByRole('button', { name: '平仓' })[0]
    const table = closeBtn.closest('table') as HTMLTableElement
    const scrollWrap = table.parentElement as HTMLElement
    expect(scrollWrap.className).toContain('overflow-x-auto')
    const outerWrap = scrollWrap.parentElement as HTMLElement
    expect(outerWrap.classList.contains('@container')).toBe(true)
    expect(scrollWrap.classList.contains('@container')).toBe(false)
    const ths = Array.from(table.querySelectorAll('thead th'))
    expect(ths).toHaveLength(15)
    for (const tr of Array.from(table.querySelectorAll('tbody tr'))) {
      const tds = Array.from(tr.children).filter((el) => el.tagName === 'TD')
      expect(tds).toHaveLength(ths.length)
      for (let i = 0; i < ths.length; i++) {
        expect(visTokens(tds[i]), `row cell ${i} visibility`).toEqual(
          visTokens(ths[i])
        )
      }
      expect(visTokens(tds[10])).toEqual(['@[510px]:table-cell', 'hidden'])
    }
    expect(visTokens(ths[10])).toEqual(['@[510px]:table-cell', 'hidden'])
    expect(visTokens(ths[0])).toEqual([])
    expect(visTokens(ths[2])).toEqual([])
  })

  it('keeps close, add-protection and menu trigger in one flex-nowrap row and SL label on one nowrap line', () => {
    renderTab({ positions: [positions[0]], startContext })
    const closeBtn = screen.getByRole('button', { name: '平仓' })
    const addBtn = screen.getByRole('button', { name: '补止损并接管' })
    const moreBtn = screen.getByRole('button', { name: '更多操作' })
    const actionRow = closeBtn.parentElement as HTMLElement
    expect(addBtn.parentElement).toBe(actionRow)
    expect(moreBtn.parentElement).toBe(actionRow)
    expect(actionRow.classList.contains('flex-nowrap')).toBe(true)
    expect(actionRow.classList.contains('flex-wrap')).toBe(false)
    const actionTd = closeBtn.closest('td') as HTMLElement
    const symbolTd = actionTd.parentElement!.children[0] as HTMLElement
    expect(actionTd.className).not.toMatch(/min-w-\[\d+px\]/)
    expect(symbolTd.className).not.toMatch(/min-w-\[\d+px\]/)
    const protTd = symbolTd.parentElement!.children[10] as HTMLElement
    const slBadge = Array.from(protTd.querySelectorAll('span')).find(
      (s) => s.textContent === '待补止损'
    ) as HTMLElement
    expect(slBadge).toBeTruthy()
    expect(slBadge.classList.contains('whitespace-nowrap')).toBe(true)
    const slRow = slBadge.parentElement as HTMLElement
    expect(slRow.classList.contains('flex-nowrap')).toBe(true)
    expect(slRow.classList.contains('flex-wrap')).toBe(false)
  })

  it('P5 SL shortfall has complementary single-visible blocks and partial SL price in both tiers', () => {
    const slShortPos: Position = {
      ...positions[0],
      stop_loss: 0,
      stop_loss_covered_quantity: 0.1,
      observed_stop_loss_price: 3150,
      protection_coverage_valid: false,
      issues: [{ code: 'coverage_short', params: { kind: 'stop_loss' } }],
    }
    renderTab({ positions: [slShortPos], startContext })
    expect(screen.getAllByTestId('sl-gap-mobile')).toHaveLength(1)
    const mobileBox = screen.getByTestId('mobile-shortfall-box')
    expect(visTokens(mobileBox)).toEqual(['@[510px]:hidden'])
    expect(mobileBox.textContent).toContain('止损覆盖不足 0.10 / 0.25 BTC')
    expect(mobileBox.textContent).toContain('部分止损价 3150.00')
    const protTd = (mobileBox.closest('tr') as HTMLElement)
      .children[10] as HTMLElement
    expect(visTokens(protTd)).toEqual(['@[510px]:table-cell', 'hidden'])
    const priceDiv = Array.from(protTd.querySelectorAll('div')).find(
      (d) => d.textContent === '部分止损价 3150.00'
    )
    expect(priceDiv).toBeTruthy()
    expect(priceDiv!.classList.contains('hidden')).toBe(false)
  })
})

describe('R2B mobile non-full protection summary', () => {
  type NonFull = 'short' | 'missing' | 'wrong_side' | 'unreadable' | 'not_captured' | 'stale'
  type Lang = 'zh' | 'en'
  const NON_FULL: NonFull[] = ['short', 'missing', 'wrong_side', 'unreadable', 'not_captured', 'stale']
  const visTokens = (el: Element) =>
    (el.getAttribute('class') || '')
      .split(/\s+/)
      .filter((c) => /(^|:)(hidden|table-cell|block|inline-block|inline)$/.test(c))
      .sort()

  const loadHelpers = async () => {
    const [{ t }, { buildPositionCoverageDisplay }] = await Promise.all([
      import('../../i18n/translations'),
      import('./positionCoverageDisplay'),
    ])
    return { t, buildPositionCoverageDisplay }
  }

  const healthyPos = (): Position => ({
    ...positions[1],
    symbol: 'ETHUSDT',
    side: 'short',
    entry_price: 3100,
    mark_price: 3050,
    quantity: 1.285,
    position_quantity: 1.285,
    stop_loss: 3200,
    take_profit: 2900,
    stop_loss_covered_quantity: 1.285,
    take_profit_covered_quantity: 1.285,
    observed_stop_loss_price: 3200,
    observed_take_profit_price: 2900,
    observed_stop_loss_quantity: 1.285,
    observed_take_profit_quantity: 1.285,
    protection_status: 'both_active',
    protection_coverage_valid: true,
    protection_captured_at_ms: Date.now() - 5000,
    protection_stale_after_ms: 90_000,
    issues: [],
  })

  const ctxFor = (
    pos: Position,
    patchLp: Partial<StartContextResponse['positions'][number]> = {}
  ): StartContextResponse => {
    const base = startContext.positions[0]
    const lp: StartContextResponse['positions'][number] = {
      ...base,
      lifecycle_id: 'lc-r2b-' + pos.symbol,
      symbol: pos.symbol,
      contract: pos.symbol,
      side: pos.side,
      quantity: pos.quantity,
      protection: {
        ...base.protection,
        status: pos.protection_status || 'both_active',
        stop_loss: pos.stop_loss ?? 0,
        take_profit: pos.take_profit ?? 0,
        coverage_valid: pos.protection_coverage_valid !== false,
        readable: true,
        position_quantity: pos.position_quantity,
        stop_loss_covered_quantity: pos.stop_loss_covered_quantity,
        take_profit_covered_quantity: pos.take_profit_covered_quantity,
        observed_stop_loss_price: pos.observed_stop_loss_price,
        observed_take_profit_price: pos.observed_take_profit_price,
        issues: pos.issues,
      },
      handover: { candidate: true, default: 'take_over', choices: ['take_over', 'add_protection', 'close'] },
      ...patchLp,
    }
    return { ...startContext, positions: [lp] }
  }

  const fixture = (side: 'sl' | 'tp', state: NonFull) => {
    const kind = side === 'sl' ? 'stop_loss' : 'take_profit'
    let pos = healthyPos()
    if (state === 'short') {
      pos = side === 'sl'
        ? { ...pos, stop_loss_covered_quantity: 0.64, observed_stop_loss_price: 3150, protection_coverage_valid: false }
        : { ...pos, take_profit_covered_quantity: 0.64, observed_take_profit_price: 2900, protection_coverage_valid: false }
      pos.issues = [{ code: 'coverage_short', params: { kind } }]
    } else if (state === 'stale') {
      pos = { ...pos, protection_captured_at_ms: Date.now() - 600_000, protection_stale_after_ms: 90_000 }
    } else {
      const code = state === 'unreadable' ? 'unreadable_quantity' : state
      pos = { ...pos, protection_coverage_valid: false, issues: [{ code, params: { kind } }] }
    }
    return { pos, ctx: ctxFor(pos) }
  }

  const slExpected = (t: Awaited<ReturnType<typeof loadHelpers>>['t'], state: NonFull, lang: Lang) => {
    if (state === 'short') return t('workspace.positions.coverage.slShort', lang, { covered: '0.64', qty: '1.285', unit: 'ETH' })
    if (state === 'missing') return t('workspace.positions.coverage.slMissing', lang)
    if (state === 'wrong_side') return t('workspace.positions.coverage.slWrongSide', lang)
    if (state === 'unreadable') return t('workspace.positions.coverage.slUnreadable', lang)
    if (state === 'stale') return t('currentPositionFields.stale', lang)
    return t('currentPositionFields.notCaptured', lang)
  }

  const tpExpected = (t: Awaited<ReturnType<typeof loadHelpers>>['t'], state: NonFull, lang: Lang) => {
    if (state === 'short') return t('workspace.positions.coverage.tpShort', lang, { covered: '0.64', qty: '1.285', unit: 'ETH' })
    if (state === 'missing') return t('workspace.positions.coverage.tpMissing', lang)
    if (state === 'wrong_side') return t('workspace.positions.coverage.tpWrongSide', lang)
    if (state === 'unreadable') return t('workspace.positions.coverage.tpUnreadable', lang)
    if (state === 'stale') return t('currentPositionFields.stale', lang)
    return t('currentPositionFields.notCaptured', lang)
  }

  const assertBadge = (badge: HTMLElement, text: string) => {
    expect(badge.textContent).toBe(text)
    expect(badge.classList.contains('max-w-full')).toBe(true)
    expect(badge.classList.contains('whitespace-normal')).toBe(true)
    expect(badge.classList.contains('whitespace-nowrap')).toBe(false)
  }

  const assertBoxShell = (box: HTMLElement) => {
    const row = box.closest('tr') as HTMLElement
    expect(row).toBeTruthy()
    expect(box.closest('td')).toBe(row.querySelector('td'))
    expect(visTokens(box)).toEqual(['@[510px]:hidden'])
    expect(visTokens(row.children[10] as HTMLElement)).toEqual(['@[510px]:table-cell', 'hidden'])
  }

  const hasExactSpan = (root: HTMLElement, text: string) =>
    Array.from(root.querySelectorAll('span')).some((s) => s.textContent === text)

  for (const lang of ['zh', 'en'] as const) {
    for (const state of NON_FULL) {
      it(`SL ${lang} ${state} shows exact label and partial evidence in mobile symbol cell`, async () => {
        const { t, buildPositionCoverageDisplay } = await loadHelpers()
        const { pos, ctx } = fixture('sl', state)
        const view = buildPositionCoverageDisplay(pos, { language: lang, lp: ctx.positions[0] })
        expect(view.sl.state).toBe(state)
        expect(view.tp.state).toBe(state === 'stale' ? 'stale' : 'full')
        renderTab({ positions: [pos], startContext: ctx, language: lang })
        const box = screen.getByTestId('mobile-shortfall-box')
        assertBoxShell(box)
        assertBadge(within(box).getByTestId('sl-gap-mobile'), slExpected(t, state, lang))
        if (state === 'stale') {
          assertBadge(within(box).getByTestId('tp-shortfall-mobile'), tpExpected(t, state, lang))
        } else {
          expect(within(box).queryByTestId('tp-shortfall-mobile')).toBeNull()
        }
        if (state === 'short') {
          expect(hasExactSpan(box, t('workspace.positions.coverage.partialSlPrice', lang, { price: '3150.00' }))).toBe(true)
        }
        if (state === 'unreadable' || state === 'not_captured' || state === 'stale') {
          expect(screen.queryByRole('button', { name: t('workspace.positions.actionAddProtection', lang) })).toBeNull()
        }
      })
    }
  }

  for (const lang of ['zh', 'en'] as const) {
    for (const state of NON_FULL) {
      it(`TP ${lang} ${state} shows exact label and partial price in mobile symbol cell`, async () => {
        const { t, buildPositionCoverageDisplay } = await loadHelpers()
        const { pos, ctx } = fixture('tp', state)
        const view = buildPositionCoverageDisplay(pos, { language: lang, lp: ctx.positions[0] })
        expect(view.tp.state).toBe(state)
        expect(view.sl.state).toBe(state === 'stale' ? 'stale' : 'full')
        renderTab({ positions: [pos], startContext: ctx, language: lang })
        const box = screen.getByTestId('mobile-shortfall-box')
        assertBoxShell(box)
        const expected = tpExpected(t, state, lang)
        assertBadge(within(box).getByTestId('tp-shortfall-mobile'), expected)
        if (state === 'stale') {
          assertBadge(within(box).getByTestId('sl-gap-mobile'), slExpected(t, state, lang))
        } else {
          expect(within(box).queryByTestId('sl-gap-mobile')).toBeNull()
        }
        if (state === 'short') {
          expect(expected).toContain('0.64 / 1.285')
          expect(expected).toContain('ETH')
          expect(hasExactSpan(box, t('workspace.positions.coverage.partialTpPrice', lang, { price: '2900.00' }))).toBe(true)
        }
      })
    }
  }

  for (const lang of ['zh', 'en'] as const) {
    it(`healthy double-full ${lang} keeps mobile summary absent and row clean`, async () => {
      const { t, buildPositionCoverageDisplay } = await loadHelpers()
      const pos = healthyPos()
      const ctx = ctxFor(pos)
      const view = buildPositionCoverageDisplay(pos, { language: lang, lp: ctx.positions[0] })
      expect(view.sl.state).toBe('full')
      expect(view.tp.state).toBe('full')
      expect(view.sl.priceText).toBeNull()
      expect(view.tp.priceText).toBeNull()
      renderTab({ positions: [pos], startContext: ctx, language: lang })
      expect(screen.queryByTestId('mobile-shortfall-box')).toBeNull()
      expect(screen.queryByTestId('sl-gap-mobile')).toBeNull()
      expect(screen.queryByTestId('tp-shortfall-mobile')).toBeNull()
      expect(screen.getByRole('button', { name: t('traderDashboard.close', lang) })).toBeTruthy()
      expect(screen.queryByRole('button', { name: t('workspace.positions.actionAddProtection', lang) })).toBeNull()
    })

    it(`partial TP ${lang} renders mobile TP evidence without SL noise or add-protection`, async () => {
      const { t, buildPositionCoverageDisplay } = await loadHelpers()
      const { pos, ctx } = fixture('tp', 'short')
      const view = buildPositionCoverageDisplay(pos, { language: lang, lp: ctx.positions[0] })
      expect(view.sl.state).toBe('full')
      expect(view.tp.state).toBe('short')
      renderTab({ positions: [pos], startContext: ctx, language: lang })
      const box = screen.getByTestId('mobile-shortfall-box')
      assertBoxShell(box)
      assertBadge(within(box).getByTestId('tp-shortfall-mobile'), tpExpected(t, 'short', lang))
      expect(within(box).queryByTestId('sl-gap-mobile')).toBeNull()
      expect(hasExactSpan(box, t('workspace.positions.coverage.partialTpPrice', lang, { price: '2900.00' }))).toBe(true)
      expect(rowHasText(box, t('workspace.positions.coverage.slMissing', lang))).toBe(false)
      expect(screen.queryByRole('button', { name: t('workspace.positions.actionAddProtection', lang) })).toBeNull()
      expect(screen.queryByText(/待补止损|Missing stop-loss/)).toBeNull()
    })
  }

  const rowHasText = (box: HTMLElement, text: string) =>
    ((box.closest('tr') as HTMLElement).textContent || '').includes(text)

  for (const lang of ['zh', 'en'] as const) {
    it(`SL ${lang} unreadable, stale and not_captured render distinct exact labels`, async () => {
      const { t } = await loadHelpers()
      const states: NonFull[] = ['unreadable', 'stale', 'not_captured']
      const expected = states.map((s) => slExpected(t, s, lang))
      expect(expected.every((x) => x.trim().length > 0)).toBe(true)
      expect(new Set(expected).size).toBe(3)
      const actual: string[] = []
      for (const s of states) {
        const { pos, ctx } = fixture('sl', s)
        const { unmount } = renderTab({ positions: [pos], startContext: ctx, language: lang })
        const box = screen.getByTestId('mobile-shortfall-box')
        const badge = within(box).getByTestId('sl-gap-mobile')
        expect(badge.textContent).toBe(slExpected(t, s, lang))
        actual.push(badge.textContent || '')
        unmount()
      }
      expect(actual).toEqual(expected)
      expect(new Set(actual).size).toBe(3)
    })

    it(`TP ${lang} unreadable, stale and not_captured render distinct exact labels`, async () => {
      const { t } = await loadHelpers()
      const states: NonFull[] = ['unreadable', 'stale', 'not_captured']
      const expected = states.map((s) => tpExpected(t, s, lang))
      expect(expected.every((x) => x.trim().length > 0)).toBe(true)
      expect(new Set(expected).size).toBe(3)
      const actual: string[] = []
      for (const s of states) {
        const { pos, ctx } = fixture('tp', s)
        const { unmount } = renderTab({ positions: [pos], startContext: ctx, language: lang })
        const badge = within(screen.getByTestId('mobile-shortfall-box')).getByTestId('tp-shortfall-mobile')
        expect(badge.textContent).toBe(tpExpected(t, s, lang))
        actual.push(badge.textContent || '')
        unmount()
      }
      expect(actual).toEqual(expected)
      expect(new Set(actual).size).toBe(3)
    })

    it(`both non-full ${lang} shows SL missing and TP wrong_side together`, async () => {
      const { t, buildPositionCoverageDisplay } = await loadHelpers()
      const { pos } = fixture('sl', 'missing')
      pos.issues = [
        { code: 'missing', params: { kind: 'stop_loss' } },
        { code: 'wrong_side', params: { kind: 'take_profit' } },
      ]
      const ctx = ctxFor(pos)
      const view = buildPositionCoverageDisplay(pos, { language: lang, lp: ctx.positions[0] })
      expect(view.sl.state).toBe('missing')
      expect(view.tp.state).toBe('wrong_side')
      renderTab({ positions: [pos], startContext: ctx, language: lang })
      const box = screen.getByTestId('mobile-shortfall-box')
      assertBadge(within(box).getByTestId('sl-gap-mobile'), slExpected(t, 'missing', lang))
      assertBadge(within(box).getByTestId('tp-shortfall-mobile'), tpExpected(t, 'wrong_side', lang))
    })
  }

  for (const lang of ['zh', 'en'] as const) {
    it(`global and lifecycle unreadable sources ${lang} both render in mobile summary`, async () => {
      const { t, buildPositionCoverageDisplay } = await loadHelpers()
      const pos = { ...healthyPos(), stop_loss: 3500, protection_status: 'unreadable' as const, protection_coverage_valid: false }
      const ctx = ctxFor(pos)
      const fullView = buildPositionCoverageDisplay(pos, { language: lang, lp: ctx.positions[0] })
      expect(fullView.sl.state).toBe('full')
      expect(fullView.tp.state).toBe('full')
      expect(fullView.sl.state).not.toBe('unreadable')
      expect(fullView.tp.state).not.toBe('unreadable')
      const { unmount } = renderTab({ positions: [pos], startContext: ctx, language: lang })
      expect(screen.queryByTestId('sl-gap-mobile')).toBeNull()
      expect(screen.queryByTestId('mobile-shortfall-box')).toBeNull()
      expect(screen.queryByText(t('workspace.positions.coverage.slUnreadable', lang))).toBeNull()
      expect(screen.queryByText(t('workspace.positions.coverage.slFull', lang))).not.toBeNull()
      expect(screen.queryByText(t('workspace.positions.coverage.tpFull', lang))).not.toBeNull()
      unmount()
      const noProofPos = {
        ...healthyPos(), stop_loss: 0, take_profit: 0,
        stop_loss_covered_quantity: 0, take_profit_covered_quantity: 0,
        observed_stop_loss_price: 0, observed_take_profit_price: 0,
        protection_status: 'unreadable' as const, protection_coverage_valid: false, issues: [],
      }
      const noProofCtx = ctxFor(noProofPos)
      const noProofView = buildPositionCoverageDisplay(noProofPos, { language: lang, lp: noProofCtx.positions[0] })
      expect(noProofView.sl.state).toBe('unreadable')
      expect(noProofView.tp.state).toBe('unreadable')
      const noProofRender = renderTab({ positions: [noProofPos], startContext: noProofCtx, language: lang })
      let box = screen.queryByTestId('mobile-shortfall-box') as HTMLElement
      expect(box).not.toBeNull()
      expect(within(box).queryByTestId('sl-gap-mobile')?.textContent).toBe(t('workspace.positions.coverage.slUnreadable', lang))
      expect(within(box).queryByTestId('tp-shortfall-mobile')?.textContent).toBe(t('workspace.positions.coverage.tpUnreadable', lang))
      noProofRender.unmount()
      const lpBase = healthyPos()
      const ctx2 = ctxFor(lpBase)
      const lp0 = ctx2.positions[0]
      ctx2.positions = [{ ...lp0, protection: { ...lp0.protection, readable: false, status: 'unreadable' } }]
      expect(buildPositionCoverageDisplay(lpBase, { language: lang, lp: ctx2.positions[0] }).sl.state).toBe('unreadable')
      renderTab({ positions: [lpBase], startContext: ctx2, language: lang })
      box = screen.getByTestId('mobile-shortfall-box')
      assertBadge(within(box).getByTestId('sl-gap-mobile'), t('workspace.positions.coverage.slUnreadable', lang))
      assertBadge(within(box).getByTestId('tp-shortfall-mobile'), t('workspace.positions.coverage.tpUnreadable', lang))
    })
  }
})

it('T11 R2 DOM zh: untyped global unreadable renders full SL without sl-gap-mobile', () => {
  const pos: Position = {
    ...positions[1], symbol: 'ETHUSDT', side: 'short', quantity: 1.285, position_quantity: 1.285,
    stop_loss: 3500, stop_loss_covered_quantity: 1.285, observed_stop_loss_price: 3500,
    take_profit: 0, take_profit_covered_quantity: 0, observed_take_profit_price: 0,
    protection_status: 'unreadable', protection_coverage_valid: false,
    protection_captured_at_ms: Date.now() - 5000, protection_stale_after_ms: 90_000, issues: [],
  }
  const baseLp = startContext.positions[0]
  const ctx: StartContextResponse = {
    ...startContext,
    positions: [{
      ...baseLp, symbol: pos.symbol, side: pos.side, quantity: pos.quantity,
      protection: { ...baseLp.protection, status: 'unreadable', readable: true, issues: [] },
    }],
  }
  const r = renderTab({ positions: [pos], startContext: ctx, language: 'zh' })
  expect(screen.queryByText('止损足额')).not.toBeNull()
  expect(screen.queryAllByText('止盈不可读').length).toBeGreaterThan(0)
  expect(screen.queryAllByText('止损不可读').length).toBe(0)
  expect(screen.queryAllByTestId('sl-gap-mobile').length).toBe(0)
  const box = screen.queryByTestId('mobile-shortfall-box') as HTMLElement
  expect(within(box).queryByTestId('tp-shortfall-mobile')?.textContent).toBe('止盈不可读')
  r.unmount()
})

it('T11 R2 DOM en: untyped global unreadable renders full SL without sl-gap-mobile', () => {
  const pos: Position = {
    ...positions[1], symbol: 'ETHUSDT', side: 'short', quantity: 1.285, position_quantity: 1.285,
    stop_loss: 3500, stop_loss_covered_quantity: 1.285, observed_stop_loss_price: 3500,
    take_profit: 0, take_profit_covered_quantity: 0, observed_take_profit_price: 0,
    protection_status: 'unreadable', protection_coverage_valid: false,
    protection_captured_at_ms: Date.now() - 5000, protection_stale_after_ms: 90_000, issues: [],
  }
  const baseLp = startContext.positions[0]
  const ctx: StartContextResponse = {
    ...startContext,
    positions: [{
      ...baseLp, symbol: pos.symbol, side: pos.side, quantity: pos.quantity,
      protection: { ...baseLp.protection, status: 'unreadable', readable: true, issues: [] },
    }],
  }
  const r = renderTab({ positions: [pos], startContext: ctx, language: 'en' })
  expect(screen.queryByText('SL covered')).not.toBeNull()
  expect(screen.queryAllByText('TP unreadable').length).toBeGreaterThan(0)
  expect(screen.queryAllByText('SL unreadable').length).toBe(0)
  expect(screen.queryAllByTestId('sl-gap-mobile').length).toBe(0)
  const box = screen.queryByTestId('mobile-shortfall-box') as HTMLElement
  expect(within(box).queryByTestId('tp-shortfall-mobile')?.textContent).toBe('TP unreadable')
  r.unmount()
})
