import '@/components/ui/test-dom'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { formatStopError, formatStopResult } from './stopResult'
import { StopTraderDialog } from './StopTraderDialog'
import { ApiError } from '../../lib/httpClient'
import type { StopContextResponse, StopTraderResponse } from '../../types'

describe('stopResult formatter (AC-09, AC-10)', () => {
  it('merges InFlightOrderStopWarning into a single localized success message without duplicating Stopped', () => {
    const zhWarning =
      '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。'
    const zhResult = formatStopResult(
      {
        operation_id: 'op-1',
        trader_id: 'tr-1',
        status: 'succeeded',
        reason: 'manual',
        run_id: 2,
        intent_written: true,
        authority_revoked: true,
        mark_written: false,
        cancel_items: [],
        created_at: 1,
        updated_at: 1,
        desired_state: 'stopped',
        runtime_status: 'stopped',
        is_running: false,
        message: 'Trader stopped',
        warning: zhWarning,
        run_strategy_version: 1,
      } satisfies StopTraderResponse,
      'zh'
    )
    expect(zhResult.kind).toBe('success')
    expect(zhResult.isConfirmedStopped).toBe(true)
    expect(zhResult.needsPolling).toBe(false)
    expect(zhResult.message).toBe(zhWarning)
    expect(zhResult.message.match(/已停止/g)).toHaveLength(1)
  })

  it('distinguishes decisions stopped from pending grid cancels and marks polling required', () => {
    const res = formatStopResult(
      {
        operation_id: 'op-grid-9',
        trader_id: 'tr-grid',
        status: 'succeeded',
        reason: 'manual',
        run_id: 3,
        intent_written: true,
        authority_revoked: true,
        mark_written: false,
        cancel_items: [
          { order_id: 'ord-1', status: 'cancelled' },
          { order_id: 'ord-2', status: 'pending' },
          { order_id: 'ord-3', status: 'failed' },
        ],
        created_at: 1,
        updated_at: 1,
      },
      'zh'
    )
    expect(res.kind).toBe('warning')
    expect(res.needsPolling).toBe(true)
    expect(res.operationId).toBe('op-grid-9')
    expect(res.message).toContain('已停止新增决策')
    expect(res.message).toContain('1 笔网格撤单未决')
    expect(res.message).toContain('1 笔失败')
    expect(res.message).toContain('op-grid-9')
  })

  it('never reports pending/unconfirmed, severe, or failed stops as succeeded', () => {
    const unconfirmed = formatStopError(
      new ApiError('db timeout', 'STOP_UNCONFIRMED', undefined, 503, {
        code: 'STOP_UNCONFIRMED',
        status: 'pending',
        operation_id: 'op-pending-1',
        intent_written: false,
        authority_revoked: false,
      }),
      'zh'
    )
    expect(unconfirmed.kind).toBe('warning')
    expect(unconfirmed.isConfirmedStopped).toBe(false)
    expect(unconfirmed.needsPolling).toBe(true)
    expect(unconfirmed.message).toContain('op-pending-1')
    expect(unconfirmed.message).not.toMatch(/^已停止/)

    const severe = formatStopError(
      new ApiError('mark+db failed', 'STOP_SEVERE', undefined, 503, {
        code: 'STOP_SEVERE',
        status: 'severe',
        operation_id: 'op-sev-2',
        intent_written: false,
        authority_revoked: false,
      }),
      'en'
    )
    expect(severe.kind).toBe('error')
    expect(severe.isConfirmedStopped).toBe(false)
    expect(severe.message).toContain('op-sev-2')

    const failed = formatStopResult(
      {
        operation_id: 'op-fail',
        trader_id: 'tr-1',
        status: 'failed',
        reason: 'batch changed',
        run_id: 2,
        intent_written: false,
        authority_revoked: false,
        mark_written: false,
        cancel_items: [],
        created_at: 1,
        updated_at: 1,
      },
      'en'
    )
    expect(failed.kind).toBe('error')
    expect(failed.isConfirmedStopped).toBe(false)
    expect(failed.message).toContain('batch changed')
  })

  it('merges grid cancelled and race-filled counts inside the same single message', () => {
    const res = formatStopResult(
      {
        operation_id: 'op-grid-done',
        trader_id: 'tr-grid',
        status: 'succeeded',
        reason: 'manual',
        run_id: 4,
        intent_written: true,
        authority_revoked: true,
        mark_written: false,
        cancel_items: [
          { order_id: 'ord-1', status: 'cancelled' },
          { order_id: 'ord-2', status: 'filled' },
        ],
        created_at: 1,
        updated_at: 2,
        desired_state: 'stopped',
        runtime_status: 'stopped',
        is_running: false,
        message: 'Trader stopped',
        warning:
          'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.',
        run_strategy_version: 2,
      },
      'en'
    )
    expect(res.kind).toBe('success')
    expect(res.needsPolling).toBe(false)
    expect(res.message).toContain('1 cancelled')
    expect(res.message).toContain('1 filled during race')
    expect(res.message).toContain('may still fill')
  })
})

describe('StopTraderDialog (AC-08)', () => {
  const gridContext: StopContextResponse = {
    trader_id: 'tr-grid',
    operation_id: 'op-preview-1',
    desired_state: 'running',
    runtime_status: 'running',
    reason: '',
    run_id: 5,
    is_running: true,
    in_flight_may_fill: true,
    in_flight_warning:
      '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。',
    emergency_actions: [
      {
        kind: 'emergency_close_on_lost_stop',
        authorized: true,
        description: '若持仓丢失有效止损，保护监控可能触发紧急平仓。',
      },
    ],
    positions_retained: true,
    protection_retained: true,
    grid_cancel_scope: {
      trader_id: 'tr-grid',
      run_id: 5,
      cancel_own_unfilled_risk_increasing_order_ids: ['g-ord-101', 'g-ord-102'],
      cancel_items: [],
      keeps_positions: true,
      keeps_protection: true,
      in_flight_may_still_fill: true,
    },
    cancel_changes_nothing: true,
    run_strategy_version: 3,
  }

  it('shows all required pre-stop notices without claiming in-flight orders exist or that trader already stopped', () => {
    const onConfirm = vi.fn()
    const onCancel = vi.fn()
    render(
      <StopTraderDialog
        isOpen={true}
        traderName="Grid Alpha"
        context={gridContext}
        language="zh"
        isSubmitting={false}
        onConfirm={onConfirm}
        onCancel={onCancel}
      />
    )

    const dialog = screen.getByTestId('stop-trader-dialog')
    expect(dialog).toHaveTextContent('若已有请求送达交易所')
    expect(dialog).toHaveTextContent('仍可能成交')
    expect(dialog).not.toHaveTextContent('已停止。')
    expect(dialog).toHaveTextContent('保护监控可能触发紧急平仓')
    expect(dialog).toHaveTextContent('2 笔未成交增险挂单')
    expect(dialog).toHaveTextContent('g-ord-101')
    expect(dialog).toHaveTextContent('g-ord-102')
    expect(dialog).toHaveTextContent('人工挂单')
    expect(dialog).toHaveTextContent('不会自动平仓')
    expect(dialog).toHaveTextContent('保护单保持原状')
    expect(dialog).toHaveTextContent('不会发送停止或撤单请求')

    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('disables confirm while submitting to prevent duplicate stop calls', () => {
    const onConfirm = vi.fn()
    render(
      <StopTraderDialog
        isOpen={true}
        traderName="Alpha"
        context={null}
        language="en"
        isSubmitting={true}
        onConfirm={onConfirm}
        onCancel={vi.fn()}
      />
    )

    const confirmBtn = screen.getByRole('button', { name: /Stopping/i })
    expect(confirmBtn).toBeDisabled()
    fireEvent.click(confirmBtn)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('does not claim zero orders when grid_cancel_scope is analysis_only with an empty order list', () => {
    render(
      <StopTraderDialog
        isOpen={true}
        traderName="Grid Alpha"
        context={{
          ...gridContext,
          grid_cancel_scope: {
            trader_id: 'tr-grid',
            run_id: 5,
            cancel_own_unfilled_risk_increasing_order_ids: [],
            cancel_items: [],
            keeps_positions: true,
            keeps_protection: true,
            in_flight_may_still_fill: true,
            analysis_only: true,
          },
        }}
        language="zh"
        isSubmitting={false}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />
    )

    const dialog = screen.getByTestId('stop-trader-dialog')
    expect(dialog).toHaveTextContent('仅可读分析')
    expect(dialog).not.toHaveTextContent('当前无可撤销')
  })

  it('does not crash or claim zero orders when cancel_own_unfilled_risk_increasing_order_ids is not an array', () => {
    for (const malformed of [null, 'ord-1', { id: 'ord-1' }]) {
      const { unmount } = render(
        <StopTraderDialog
          isOpen={true}
          traderName="Grid Alpha"
          context={{
            ...gridContext,
            grid_cancel_scope: {
              trader_id: 'tr-grid',
              run_id: 5,
              cancel_own_unfilled_risk_increasing_order_ids:
                malformed as unknown as string[],
              cancel_items: [],
              keeps_positions: true,
              keeps_protection: true,
              in_flight_may_still_fill: true,
            },
          }}
          language="zh"
          isSubmitting={false}
          onConfirm={vi.fn()}
          onCancel={vi.fn()}
        />
      )

      const dialog = screen.getByTestId('stop-trader-dialog')
      expect(dialog).toHaveTextContent('若为网格交易员')
      expect(dialog).not.toHaveTextContent('当前无可撤销')
      unmount()
    }
  })

  it('C10: confirm button calls onConfirm once and never triggers onCancel; stays open while submitting', async () => {
    const onConfirm = vi.fn()
    const onCancel = vi.fn()
    const { rerender } = render(
      <StopTraderDialog
        isOpen={true}
        traderName="Alpha"
        context={gridContext}
        language="zh"
        isSubmitting={false}
        onConfirm={onConfirm}
        onCancel={onCancel}
      />
    )

    const confirmBtn = screen.getByRole('button', { name: '确认停止' })
    fireEvent.click(confirmBtn)
    expect(onConfirm).toHaveBeenCalledTimes(1)
    expect(onCancel).toHaveBeenCalledTimes(0)
    expect(screen.getByTestId('stop-trader-dialog')).toBeInTheDocument()

    rerender(
      <StopTraderDialog
        isOpen={true}
        traderName="Alpha"
        context={gridContext}
        language="zh"
        isSubmitting={true}
        onConfirm={onConfirm}
        onCancel={onCancel}
      />
    )
    const busyBtn = screen.getByRole('button', { name: /Stopping|正在停止|提交中/ })
    expect(busyBtn).toBeDisabled()
    expect(busyBtn).toHaveAttribute('aria-busy', 'true')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    expect(screen.getByTestId('stop-trader-dialog')).toBeInTheDocument()
    expect(onCancel).toHaveBeenCalledTimes(0)
  })

  it('U1: Escape when idle calls onCancel exactly once and returns focus to the opener button', async () => {
    function Harness() {
      const [open, setOpen] = useState(false)
      const [cancelCount, setCancelCount] = useState(0)
      return (
        <div>
          <button type="button" onClick={() => setOpen(true)}>
            打开停止弹窗
          </button>
          <output data-testid="cancel-count">{cancelCount}</output>
          {open && (
            <StopTraderDialog
              isOpen={open}
              traderName="Alpha"
              context={null}
              language="zh"
              isSubmitting={false}
              onConfirm={vi.fn()}
              onCancel={() => {
                setCancelCount((c) => c + 1)
                setOpen(false)
              }}
            />
          )}
        </div>
      )
    }
    render(<Harness />)
    const opener = screen.getByRole('button', { name: '打开停止弹窗' })
    opener.focus()
    fireEvent.click(opener)

    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveAttribute('data-testid', 'stop-trader-dialog')
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true)
    )

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    expect(screen.getByTestId('cancel-count')).toHaveTextContent('1')
    await waitFor(() => expect(opener).toHaveFocus())
  })

  it('U1: cancel button click calls onCancel once when dialog unmounts on close', async () => {
    const onCancel = vi.fn()
    function Harness() {
      const [open, setOpen] = useState(true)
      return open ? (
        <StopTraderDialog
          isOpen={open}
          traderName="Alpha"
          context={null}
          language="zh"
          isSubmitting={false}
          onConfirm={vi.fn()}
          onCancel={() => {
            onCancel()
            setOpen(false)
          }}
        />
      ) : null
    }
    render(<Harness />)
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    expect(onCancel).toHaveBeenCalledTimes(1)
  })
})

describe('StopTraderDialog R2 persistent-mount focus return', () => {
  it('persistent isOpen returns focus to opener A on Escape and opener B on second-open Cancel with exact callback counts', async () => {
    const onCancel = vi.fn()
    const onConfirm = vi.fn()
    function Host() {
      const [open, setOpen] = useState(false)
      return (
        <div>
          <button type="button" onClick={() => setOpen(true)}>
            入口A
          </button>
          <button type="button" onClick={() => setOpen(true)}>
            入口B
          </button>
          <StopTraderDialog
            isOpen={open}
            traderName="Alpha"
            context={null}
            language="zh"
            isSubmitting={false}
            onConfirm={onConfirm}
            onCancel={() => {
              onCancel()
              setOpen(false)
            }}
          />
        </div>
      )
    }
    render(<Host />)
    expect(document.activeElement).toBe(document.body)
    const btnA = screen.getByRole('button', { name: '入口A' })
    const btnB = screen.getByRole('button', { name: '入口B' })
    btnA.focus()
    fireEvent.click(btnA)
    const dialog1 = await screen.findByTestId('stop-trader-dialog')
    await waitFor(() =>
      expect(dialog1.contains(document.activeElement)).toBe(true)
    )
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement).toBe(btnA))
    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(onConfirm).not.toHaveBeenCalled()

    btnB.focus()
    fireEvent.click(btnB)
    const dialog2 = await screen.findByTestId('stop-trader-dialog')
    await waitFor(() =>
      expect(dialog2.contains(document.activeElement)).toBe(true)
    )
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement).toBe(btnB))
    expect(onCancel).toHaveBeenCalledTimes(2)

    fireEvent.click(btnA)
    await screen.findByTestId('stop-trader-dialog')
    fireEvent.click(screen.getByRole('button', { name: '确认停止' }))
    expect(onConfirm).toHaveBeenCalledTimes(1)
    expect(onCancel).toHaveBeenCalledTimes(2)
  })

  it('programmatic isOpen false->true->false rerender without unmount or onCancel returns focus to pre-open button', async () => {
    const onCancel = vi.fn()
    const view = (open: boolean) => (
      <div>
        <button type="button" data-testid="r2-stop-pre">
          pre
        </button>
        <StopTraderDialog
          isOpen={open}
          traderName="Alpha"
          context={null}
          language="zh"
          isSubmitting={false}
          onConfirm={vi.fn()}
          onCancel={onCancel}
        />
      </div>
    )
    const { rerender } = render(view(false))
    const pre = screen.getByTestId('r2-stop-pre')
    pre.focus()
    rerender(view(true))
    const dialog = await screen.findByTestId('stop-trader-dialog')
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true)
    )
    rerender(view(false))
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement).toBe(pre))
    expect(onCancel).not.toHaveBeenCalled()
  })

  it('open with body focus or disconnected opener never throws or leaves focus on a detached node', async () => {
    const view = (open: boolean) => (
      <div>
        <StopTraderDialog
          isOpen={open}
          traderName="Alpha"
          context={null}
          language="zh"
          isSubmitting={false}
          onConfirm={vi.fn()}
          onCancel={vi.fn()}
        />
      </div>
    )
    const { rerender } = render(view(false))
    if (document.activeElement instanceof HTMLElement)
      document.activeElement.blur()
    expect(document.activeElement).toBe(document.body)
    rerender(view(true))
    await screen.findByTestId('stop-trader-dialog')
    rerender(view(false))
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement?.isConnected).toBe(true))
    expect(document.activeElement?.closest('[role="alertdialog"]')).toBeNull()

    const btn = document.createElement('button')
    btn.textContent = 'temporary opener'
    document.body.appendChild(btn)
    btn.focus()
    rerender(view(true))
    await screen.findByTestId('stop-trader-dialog')
    btn.remove()
    rerender(view(false))
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    await waitFor(() => expect(document.activeElement?.isConnected).toBe(true))
    expect(document.activeElement).not.toBe(btn)
  })
})
