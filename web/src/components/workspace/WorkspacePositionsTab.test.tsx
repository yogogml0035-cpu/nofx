import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { SWRConfig } from 'swr'
import { ConfirmDialogProvider } from '../common/ConfirmDialog'
import { WorkspacePositionsTab } from './WorkspacePositionsTab'
import { api } from '../../lib/api'
import { ApiError } from '../../lib/httpClient'
import type { Position, StartContextResponse } from '../../types'

const h = vi.hoisted(() => ({
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
}))

vi.mock('../../lib/notify', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/notify')>()
  return {
    ...actual,
    notify: {
      success: (...args: unknown[]) => h.toastSuccess(...args),
      error: (...args: unknown[]) => h.toastError(...args),
      warning: vi.fn(),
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
    expect(screen.getByText(/待补止损/)).toBeInTheDocument()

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

    fireEvent.click(screen.getByRole('button', { name: '补保护' }))
    expect(onRequestAddProtection).toHaveBeenCalledWith('lc-btc')

    // Click manual_only on BTC row, then cancel -> zero requests.
    const manualButtons = screen.getAllByRole('button', { name: '仅人工' })
    fireEvent.click(manualButtons[0])
    expect(await screen.findByText('确认转为永久仅人工？')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByText('确认转为永久仅人工？')).toBeNull()
    )
    expect(api.updatePositionManagement).not.toHaveBeenCalled()

    // Confirm manual_only -> sends request.
    fireEvent.click(manualButtons[0])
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
    const liftButtons = screen.getAllByRole('button', { name: '解除限制' })
    fireEvent.click(liftButtons[0])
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

    const noTouchButtons = screen.getAllByRole('button', { name: '限时禁动' })
    fireEvent.click(noTouchButtons[0])
    expect(await screen.findByText(/设置 BTCUSDT LONG 限时禁动/)).toBeInTheDocument()

    const cancelBtns = screen.getAllByRole('button', { name: '取消' })
    fireEvent.click(cancelBtns[cancelBtns.length - 1])
    expect(api.updatePositionManagement).not.toHaveBeenCalled()

    fireEvent.click(noTouchButtons[0])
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

    const noTouchButtons = screen.getAllByRole('button', { name: '限时禁动' })
    fireEvent.click(noTouchButtons[0])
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

  it('passes exact 3-key positionRef with account traderId and upper symbol on ETH short prefill with zero network calls', () => {
    const onAskNofxi = vi.fn()
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)

    renderTab({
      positions: [ethShortPos],
      startContext: { ...startContext, positions: [ethLifecycle] },
      onAskNofxi,
    })

    fireEvent.click(screen.getByRole('button', { name: '问 NOFXi' }))

    expect(onAskNofxi).toHaveBeenCalledTimes(1)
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

  it('omits target instead of fabricating lifecycle identity when lifecyclePos or revision is missing', () => {
    const onAskNofxi = vi.fn()
    const { rerender } = renderTab({
      positions: [ethShortPos],
      startContext: { ...startContext, positions: [] },
      onAskNofxi,
    })

    fireEvent.click(screen.getByRole('button', { name: '问 NOFXi' }))
    expect(onAskNofxi).toHaveBeenCalledTimes(1)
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
    fireEvent.click(screen.getByRole('button', { name: '问 NOFXi' }))
    expect(onAskNofxi).toHaveBeenCalledTimes(1)
    expect('target' in onAskNofxi.mock.calls[0][0]).toBe(false)
  })
})
