import '@/components/ui/test-dom'
import { useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StartHandoverModal } from './StartHandoverModal'
import { summarizeHandoverOutcome } from './handoverDisplay'
import type { StartContextResponse } from '../../types'
import { ApiError } from '../../lib/httpClient'

const FUTURE_EXPIRY = Date.now() + 55_000
const FUTURE_NO_TOUCH = Date.now() + 3_600_000

function buildContext(
  overrides: Partial<StartContextResponse> = {}
): StartContextResponse {
  return {
    trader_id: 'tr-1',
    context_id: 'ctx-old-111',
    request_id: 'req-init-1',
    created_at: Date.now() - 5_000,
    expires_at: FUTURE_EXPIRY,
    valid_for_seconds: 60,
    strategy: { id: 'strat-momentum', version: 3 },
    positions: [
      {
        lifecycle_id: 'lc-btc-pending',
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
            order_id: 'ord-101',
            side: 'BUY',
            type: 'LIMIT',
            price: 89000,
            stop_price: 0,
            quantity: 0.1,
            reduce_only: false,
            worst_case_exposure: 8900,
          },
        ],
        permissions: { visible: true, manage: false, add_risk: true },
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
        lifecycle_id: 'lc-eth-pred',
        symbol: 'ETHUSDT',
        contract: 'ETHUSDT',
        side: 'short',
        quantity: 2,
        entry_price: 3200,
        mark_price: 3150,
        mark_time: Date.now() - 2_000,
        origin: 'predecessor',
        predecessor_trader_id: 'trader-prev-abcdef',
        protection: {
          status: 'both_active',
          stop_loss: 3350,
          take_profit: 2900,
          coverage_valid: true,
          stop_loss_order_id: 'sl-2',
          take_profit_order_id: 'tp-2',
          readable: true,
        },
        pending_orders: [],
        permissions: { visible: true, manage: true, add_risk: false },
        restriction: { type: '', until: 0, active: false },
        handover: {
          candidate: true,
          default: 'take_over',
          choices: ['take_over', 'manual_only', 'close'],
        },
        exposure_known: true,
        conflict_pending: false,
        worst_case_exposure: 6300,
      },
      {
        lifecycle_id: 'lc-sol-notouch',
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
        restriction: {
          type: 'no_touch',
          until: FUTURE_NO_TOUCH,
          active: true,
        },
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
        lifecycle_id: 'lc-avax-manual',
        symbol: 'AVAXUSDT',
        contract: 'AVAXUSDT',
        side: 'long',
        quantity: 5,
        entry_price: 40,
        mark_price: 41,
        mark_time: Date.now() - 2_000,
        origin: 'external',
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
      position_notional: 30950,
      pending_worst_case_notional: 8900,
      total_notional: 39850,
      by_symbol: { BTCUSDT: 22625, ETHUSDT: 6300, SOLUSDT: 1820, AVAXUSDT: 205 },
    },
    decisions_required: true,
    account: {
      account_key: 'gate:9001',
      exposure_known: true,
      position_notional: 30950,
      pending_worst_case_notional: 8900,
      total_notional: 39850,
      by_symbol: { BTCUSDT: 22625, ETHUSDT: 6300, SOLUSDT: 1820, AVAXUSDT: 205 },
    },
    ...overrides,
  }
}

describe('StartHandoverModal', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('AC-01/AC-04: displays all positions, origin, protection reason, pending orders, risk, strategy version, expiry, and distinguishes no_touch from manual_only', () => {
    const context = buildContext()
    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={context}
        language="zh"
        onConfirm={vi.fn()}
        onRefreshContext={vi.fn()}
        onClose={vi.fn()}
      />
    )

    expect(screen.getByText('BTCUSDT')).toBeInTheDocument()
    expect(screen.getByText('ETHUSDT')).toBeInTheDocument()
    expect(screen.getByText('SOLUSDT')).toBeInTheDocument()
    expect(screen.getByText('AVAXUSDT')).toBeInTheDocument()
    expect(screen.getByText(/v3/)).toBeInTheDocument()
    expect(screen.getByText(/stop loss missing/)).toBeInTheDocument()
    expect(screen.getByText(/ord-101/)).toBeInTheDocument()
    expect(screen.getByText(/39850/)).toBeInTheDocument()
    expect(screen.getByText(/trader-p/)).toBeInTheDocument()
    expect(screen.getByText(/不可增险/)).toBeInTheDocument()
    // Timed no_touch must never be rendered purely as permanent manual-only.
    expect(screen.getAllByText(/限时禁动（至/).length).toBeGreaterThanOrEqual(1)
    expect(screen.getAllByText(/仅人工（永久）/).length).toBeGreaterThanOrEqual(1)
    expect(screen.getByText(/有效期至/)).toBeInTheDocument()
  })

  it('AC-02: requires three-way choice and positive stop_loss for pending position, preserves timed no_touch by omitting it from decisions[]', async () => {
    const onConfirm = vi.fn().mockResolvedValue(undefined)
    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={buildContext()}
        language="zh"
        onConfirm={onConfirm}
        onRefreshContext={vi.fn()}
        onClose={vi.fn()}
      />
    )

    const confirmBtn = screen.getByRole('button', { name: '确认并启动' })
    expect(confirmBtn).toBeDisabled()

    fireEvent.click(
      screen.getByLabelText('补保护并接管', { selector: 'input[name="choice-lc-btc-pending"]' })
    )
    expect(confirmBtn).toBeDisabled()

    const stopInput = screen.getByLabelText('止损价格')
    fireEvent.change(stopInput, { target: { value: '88000' } })
    expect(confirmBtn).not.toBeDisabled()

    fireEvent.click(confirmBtn)
    await waitFor(() => expect(onConfirm).toHaveBeenCalledTimes(1))

    const [submittedReq] = onConfirm.mock.calls[0]
    expect(submittedReq.context_id).toBe('ctx-old-111')
    expect(submittedReq.request_id).toBeTruthy()
    expect(submittedReq.decisions).toContainEqual({
      lifecycle_id: 'lc-btc-pending',
      choice: 'add_protection',
      stop_loss: 88000,
    })
    expect(submittedReq.decisions).toContainEqual({
      lifecycle_id: 'lc-eth-pred',
      choice: 'take_over',
    })
    expect(submittedReq.decisions).toContainEqual({
      lifecycle_id: 'lc-avax-manual',
      choice: 'manual_only',
    })
    // Timed no_touch stays omitted when user keeps timed restriction.
    expect(
      submittedReq.decisions.some(
        (d: { lifecycle_id: string }) => d.lifecycle_id === 'lc-sol-notouch'
      )
    ).toBe(false)
  })

  it('AC-02: sends manual_only explicitly when user switches timed no_touch to permanent manual_only', async () => {
    const onConfirm = vi.fn().mockResolvedValue(undefined)
    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={buildContext({
          positions: [buildContext().positions[2]],
        })}
        language="zh"
        onConfirm={onConfirm}
        onRefreshContext={vi.fn()}
        onClose={vi.fn()}
      />
    )

    fireEvent.click(
      screen.getByLabelText('仅人工（永久）', {
        selector: 'input[name="choice-lc-sol-notouch"]',
      })
    )
    fireEvent.click(screen.getByRole('button', { name: '确认并启动' }))

    await waitFor(() => expect(onConfirm).toHaveBeenCalledTimes(1))
    expect(onConfirm.mock.calls[0][0].decisions).toEqual([
      { lifecycle_id: 'lc-sol-notouch', choice: 'manual_only' },
    ])
  })

  it('AC-03: on 409 STATE_CHANGED alerts drift reason, refetches snapshot, and never reuses stale context_id', async () => {
    const refreshed = buildContext({
      context_id: 'ctx-new-222',
      positions: [buildContext().positions[1]],
    })
    const onRefreshContext = vi.fn().mockResolvedValue(refreshed)
    const onConfirm = vi
      .fn()
      .mockRejectedValueOnce(
        new ApiError('changed', 'STATE_CHANGED', undefined, 409, {
          code: 'STATE_CHANGED',
          error_key: 'STATE_CHANGED',
          reason: 'protection_changed',
          context_id: 'ctx-old-111',
        })
      )
      .mockResolvedValueOnce(undefined)

    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={buildContext({ positions: [buildContext().positions[1]] })}
        language="zh"
        onConfirm={onConfirm}
        onRefreshContext={onRefreshContext}
        onClose={vi.fn()}
      />
    )

    fireEvent.click(screen.getByRole('button', { name: '确认并启动' }))

    await waitFor(() => expect(onRefreshContext).toHaveBeenCalledTimes(1))
    expect(await screen.findByText(/保护单状态已发生变化/)).toBeInTheDocument()
    expect(screen.getByText(/ctx-new-/)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '确认并启动' }))
    await waitFor(() => expect(onConfirm).toHaveBeenCalledTimes(2))
    expect(onConfirm.mock.calls[0][0].context_id).toBe('ctx-old-111')
    expect(onConfirm.mock.calls[1][0].context_id).toBe('ctx-new-222')
  })

  it('AC-05: cancel and Escape send zero requests', () => {
    const onConfirm = vi.fn()
    const onRefreshContext = vi.fn()
    const onClose = vi.fn()
    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={buildContext({ positions: [buildContext().positions[1]] })}
        language="zh"
        onConfirm={onConfirm}
        onRefreshContext={onRefreshContext}
        onClose={onClose}
      />
    )

    const cancelButtons = screen.getAllByRole('button', { name: '取消' })
    fireEvent.click(cancelButtons[cancelButtons.length - 1])
    expect(onClose).toHaveBeenCalledTimes(1)
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(2)
    expect(onConfirm).not.toHaveBeenCalled()
    expect(onRefreshContext).not.toHaveBeenCalled()
  })

  it('AC-06: rapid double-click submits only once', async () => {
    let resolveConfirm: (() => void) | undefined
    const onConfirm = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveConfirm = resolve
        })
    )
    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={buildContext({ positions: [buildContext().positions[1]] })}
        language="zh"
        onConfirm={onConfirm}
        onRefreshContext={vi.fn()}
        onClose={vi.fn()}
      />
    )

    const btn = screen.getByRole('button', { name: '确认并启动' })
    // Dispatch two clicks synchronously in one tick so the ref lock itself
    // (not just the post-render disabled attribute) is proven to block reentry.
    btn.click()
    btn.click()
    expect(onConfirm).toHaveBeenCalledTimes(1)

    resolveConfirm?.()
    await waitFor(() => expect(btn).not.toBeDisabled())
  })

  it('AC-08: IME composition Enter in stop_loss input does not submit and en renders cleanly', () => {
    const onConfirm = vi.fn()
    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={buildContext({ positions: [buildContext().positions[0]] })}
        language="en"
        initialChoiceByLifecycle={{ 'lc-btc-pending': 'add_protection' }}
        onConfirm={onConfirm}
        onRefreshContext={vi.fn()}
        onClose={vi.fn()}
      />
    )

    const stopInput = screen.getByLabelText('Stop-loss price')
    fireEvent.change(stopInput, { target: { value: '88000' } })
    fireEvent.keyDown(stopInput, { key: 'Enter', isComposing: true })
    fireEvent.keyDown(stopInput, { key: 'Enter', keyCode: 229 })
    expect(onConfirm).not.toHaveBeenCalled()
    expect(screen.getByText('Confirm Position Handover Before Start')).toBeInTheDocument()
  })

  it('distinguishes preserved timed no_touch from permanent manual_only in handover.manual_only outcome', () => {
    const context = buildContext()
    const res = summarizeHandoverOutcome(
      context,
      [{ lifecycle_id: 'lc-avax-manual', choice: 'manual_only' }],
      {
        taken_over: ['lc-eth-pred'],
        manual_only: ['lc-sol-notouch', 'lc-avax-manual'],
      },
      'zh'
    )
    expect(res.summary).toContain('已接管：1')
    expect(res.summary).toContain('已保留限时禁动：1')
    expect(res.summary).toContain('已设为仅人工：1')
  })

  it('AC-04: Escape during submitting keeps dialog open and never calls onClose', async () => {
    let resolveConfirm: (() => void) | undefined
    const onConfirm = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveConfirm = resolve
        })
    )
    const onClose = vi.fn()
    render(
      <StartHandoverModal
        isOpen={true}
        traderName="Alpha"
        context={buildContext({ positions: [buildContext().positions[1]] })}
        language="zh"
        onConfirm={onConfirm}
        onRefreshContext={vi.fn()}
        onClose={onClose}
      />
    )

    const btn = screen.getByRole('button', { name: '确认并启动' })
    fireEvent.click(btn)
    await waitFor(() => expect(onConfirm).toHaveBeenCalledTimes(1))
    expect(btn).toBeDisabled()

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    expect(screen.getByTestId('start-handover-modal')).toBeInTheDocument()
    expect(onClose).not.toHaveBeenCalled()

    resolveConfirm?.()
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: '确认并启动' })
      ).not.toBeDisabled()
    )
  })

  it('U2: moves focus into dialog on open and returns focus to opener on Escape close', async () => {
    function Harness() {
      const [open, setOpen] = useState(false)
      const onClose = vi.fn(() => setOpen(false))
      return (
        <div>
          <button type="button" onClick={() => setOpen(true)}>
            打开交接弹窗
          </button>
          {open && (
            <StartHandoverModal
              isOpen={open}
              traderName="Alpha"
              context={buildContext({
                positions: [buildContext().positions[1]],
              })}
              language="zh"
              onConfirm={vi.fn()}
              onRefreshContext={vi.fn()}
              onClose={onClose}
            />
          )}
        </div>
      )
    }
    render(<Harness />)
    const opener = screen.getByRole('button', { name: '打开交接弹窗' })
    opener.focus()
    fireEvent.click(opener)

    const dialog = await screen.findByRole('dialog')
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true)
    )
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByTestId('start-handover-modal')).toBeNull()
    )
    await waitFor(() => expect(opener).toHaveFocus())
  })
})

describe('StartHandoverModal R2 persistent-mount focus return', () => {
  it('persistent isOpen returns focus to opener A on Escape and opener B on second-open Cancel with exact close counts', async () => {
    const onClose = vi.fn()
    const onConfirm = vi.fn()
    const ctx = buildContext({ positions: [] })
    function Host() {
      const [open, setOpen] = useState(false)
      return (
        <div>
          <button type="button" onClick={() => setOpen(true)}>
            交接入口A
          </button>
          <button type="button" onClick={() => setOpen(true)}>
            交接入口B
          </button>
          <StartHandoverModal
            isOpen={open}
            traderName="Alpha"
            context={ctx}
            language="zh"
            onConfirm={onConfirm}
            onRefreshContext={vi.fn()}
            onClose={() => {
              onClose()
              setOpen(false)
            }}
          />
        </div>
      )
    }
    render(<Host />)
    expect(document.activeElement).toBe(document.body)
    const btnA = screen.getByRole('button', { name: '交接入口A' })
    const btnB = screen.getByRole('button', { name: '交接入口B' })
    btnA.focus()
    fireEvent.click(btnA)
    const dialog1 = await screen.findByTestId('start-handover-modal')
    await waitFor(() =>
      expect(dialog1.contains(document.activeElement)).toBe(true)
    )
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByTestId('start-handover-modal')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement).toBe(btnA))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onConfirm).not.toHaveBeenCalled()

    btnB.focus()
    fireEvent.click(btnB)
    const dialog2 = await screen.findByTestId('start-handover-modal')
    await waitFor(() =>
      expect(dialog2.contains(document.activeElement)).toBe(true)
    )
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByTestId('start-handover-modal')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement).toBe(btnB))
    expect(onClose).toHaveBeenCalledTimes(2)

    fireEvent.click(btnA)
    await screen.findByTestId('start-handover-modal')
    fireEvent.click(screen.getByRole('button', { name: '确认并启动' }))
    await waitFor(() => expect(onConfirm).toHaveBeenCalledTimes(1))
    expect(onClose).toHaveBeenCalledTimes(2)
  })

  it('programmatic isOpen false->true->false rerender without unmount or onClose returns focus to pre-open button', async () => {
    const onClose = vi.fn()
    const ctx = buildContext({ positions: [] })
    const view = (open: boolean) => (
      <div>
        <button type="button" data-testid="r2-handover-pre">
          pre
        </button>
        <StartHandoverModal
          isOpen={open}
          traderName="Alpha"
          context={ctx}
          language="zh"
          onConfirm={vi.fn()}
          onRefreshContext={vi.fn()}
          onClose={onClose}
        />
      </div>
    )
    const { rerender } = render(view(false))
    const pre = screen.getByTestId('r2-handover-pre')
    pre.focus()
    rerender(view(true))
    const dialog = await screen.findByTestId('start-handover-modal')
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true)
    )
    rerender(view(false))
    await waitFor(() =>
      expect(screen.queryByTestId('start-handover-modal')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement).toBe(pre))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('open with body focus or disconnected opener never throws or leaves focus on a detached node', async () => {
    const ctx = buildContext({ positions: [] })
    const view = (open: boolean) => (
      <div>
        <StartHandoverModal
          isOpen={open}
          traderName="Alpha"
          context={ctx}
          language="zh"
          onConfirm={vi.fn()}
          onRefreshContext={vi.fn()}
          onClose={vi.fn()}
        />
      </div>
    )
    const { rerender } = render(view(false))
    if (document.activeElement instanceof HTMLElement)
      document.activeElement.blur()
    expect(document.activeElement).toBe(document.body)
    rerender(view(true))
    await screen.findByTestId('start-handover-modal')
    rerender(view(false))
    await waitFor(() =>
      expect(screen.queryByTestId('start-handover-modal')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement?.isConnected).toBe(true))
    expect(document.activeElement?.closest('[role="dialog"]')).toBeNull()

    const btn = document.createElement('button')
    btn.textContent = 'temporary handover opener'
    document.body.appendChild(btn)
    btn.focus()
    rerender(view(true))
    await screen.findByTestId('start-handover-modal')
    btn.remove()
    rerender(view(false))
    await waitFor(() =>
      expect(screen.queryByTestId('start-handover-modal')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement?.isConnected).toBe(true))
    expect(document.activeElement).not.toBe(btn)
  })
})
