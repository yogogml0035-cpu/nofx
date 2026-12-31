import '@/components/ui/test-dom'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { DecisionCard } from './DecisionCard'
import type { DecisionRecord } from '../../types'

const baseDecision: DecisionRecord = {
  timestamp: '2026-11-25T08:00:00Z',
  cycle_number: 7,
  system_prompt: '',
  input_prompt: '',
  cot_trace: '',
  decision_json: '',
  account_state: {
    total_balance: 100,
    available_balance: 90,
    total_unrealized_profit: 0,
    position_count: 1,
    margin_used_pct: 10,
  },
  positions: [],
  candidate_coins: [],
  decisions: [],
  execution_log: [],
  success: true,
}

describe('DecisionCard partial close', () => {
  it('识别分批平仓动作并显示比例，不落入 wait', () => {
    render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          decisions: [
            {
              action: 'close_long_partial',
              symbol: 'DOGEUSDT',
              quantity: 80,
              leverage: 0,
              price: 0.05438,
              close_percent: 50,
              order_id: 56013526826240752,
              timestamp: '2026-11-25T08:00:00Z',
              success: true,
            },
          ],
        }}
      />
    )

    expect(screen.getByText('PARTIAL')).toBeDefined()
    expect(screen.getByText('50%')).toBeDefined()
    expect(screen.queryByText('WAIT')).toBeNull()
  })

  it('全平动作不显示比例', () => {
    render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          decisions: [
            {
              action: 'close_short',
              symbol: 'DOGEUSDT',
              quantity: 90,
              leverage: 0,
              price: 0.0544,
              order_id: 56013526826240880,
              timestamp: '2026-11-25T08:00:00Z',
              success: true,
            },
          ],
        }}
      />
    )

    expect(screen.getByText('CLOSE')).toBeDefined()
    expect(screen.queryByText('50%')).toBeNull()
  })
})
describe('DecisionCard protection updates', () => {
  it('识别修改止损动作并显示新价格', () => {
    render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          decisions: [
            {
              action: 'update_stop_loss',
              symbol: 'DOGEUSDT',
              quantity: 0,
              leverage: 0,
              price: 0,
              stop_loss: 0.052,
              order_id: 700001,
              timestamp: '2026-11-25T08:00:00Z',
              success: true,
            },
          ],
        }}
      />
    )

    expect(screen.getByText('UPDATE SL')).toBeDefined()
    expect(screen.getByText('0.052000')).toBeDefined()
    expect(screen.queryByText('WAIT')).toBeNull()
  })

  it('识别修改止盈动作并显示新价格', () => {
    render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          decisions: [
            {
              action: 'update_take_profit',
              symbol: 'DOGEUSDT',
              quantity: 0,
              leverage: 0,
              price: 0,
              take_profit: 0.065,
              order_id: 700002,
              timestamp: '2026-11-25T08:00:00Z',
              success: true,
            },
          ],
        }}
      />
    )

    expect(screen.getByText('UPDATE TP')).toBeDefined()
    expect(screen.getByText('0.065000')).toBeDefined()
    expect(screen.queryByText('WAIT')).toBeNull()
  })
})

describe('DecisionCard local fields', () => {
  it('保留大整数单号与保护结果，重绘后不丢本地字段', () => {
    render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          decisions: [
            {
              action: 'update_stop_loss',
              symbol: 'DOGEUSDT',
              quantity: 0,
              leverage: 0,
              price: 0,
              stop_loss: 0.052,
              order_id: 700003,
              order_id_string: '56013526826240752',
              protection_result: 'applied',
              protection_status: 'applied',
              protection_old_price: 0.05,
              protection_new_price: 0.052,
              timestamp: '2026-11-25T08:00:00Z',
              success: true,
            },
          ],
        }}
      />
    )

    expect(screen.getByText(/56013526826240752/)).toBeDefined()
    expect(screen.getByText('Applied (read back)')).toBeDefined()
  })
})

describe('DecisionCard semantic status and details drawer', () => {
  it('distinguishes wait, executed, partial_failed, and failed cycles', () => {
    const { rerender } = render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          decisions: [
            {
              action: 'wait',
              symbol: 'BTCUSDT',
              quantity: 0,
              leverage: 0,
              price: 0,
              order_id: 0,
              timestamp: '2026-11-25T08:00:00Z',
              success: true,
            },
          ],
        }}
      />
    )
    expect(screen.getByText('Wait')).toBeDefined()
    expect(screen.queryByText('Executed')).toBeNull()

    rerender(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          decisions: [
            {
              action: 'open_long',
              symbol: 'BTCUSDT',
              quantity: 0.01,
              leverage: 5,
              price: 95000,
              stop_loss: 93000,
              take_profit: 99000,
              order_id: 1,
              timestamp: '2026-11-25T08:00:00Z',
              success: true,
            },
            {
              action: 'open_short',
              symbol: 'ETHUSDT',
              quantity: 0.1,
              leverage: 5,
              price: 3500,
              order_id: 2,
              timestamp: '2026-11-25T08:00:00Z',
              success: false,
              error: 'rejected',
            },
          ],
        }}
      />
    )
    expect(screen.getByText('Partial failure')).toBeDefined()

    rerender(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          success: false,
          error_message: 'timeout',
        }}
      />
    )
    expect(screen.getByText('Failed')).toBeDefined()
  })

  it('keeps long prompts and tool traces inside the on-demand drawer', () => {
    render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          system_prompt: 'LONG_SYSTEM_PROMPT_BODY',
          input_prompt: 'COMPACT_INPUT_BODY',
          cot_trace: 'THINKING_BODY',
          raw_response: 'RAW_RESPONSE_BODY',
          tool_trace: [
            {
              tool_call_id: 'tc1',
              round: 1,
              tool_name: 'get_closed_klines_slice',
              arguments: '{"symbol":"BTCUSDT","timeframe":"15m"}',
              result_summary: '{"returned_count":10}',
              duration_ms: 12,
              timestamp: '2026-12-23T09:00:00Z',
            },
          ],
          harness_summary: {
            rounds: 2,
            tool_calls: 1,
            prompt_tokens: 1200,
            completion_tokens: 180,
            total_tokens: 1380,
            cached_tokens: 400,
            reasoning_tokens: 50,
            compact_input_chars: 5100,
            duration_ms: 2100,
            decision_kind: 'wait',
          },
        }}
      />
    )

    expect(screen.queryByText('LONG_SYSTEM_PROMPT_BODY')).toBeNull()
    expect(screen.queryByText('get_closed_klines_slice')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    expect(screen.getByRole('dialog')).toBeDefined()
    expect(screen.getByText('LONG_SYSTEM_PROMPT_BODY')).toBeDefined()
    expect(screen.getByText('COMPACT_INPUT_BODY')).toBeDefined()
    expect(screen.getByText('THINKING_BODY')).toBeDefined()
    expect(screen.getByText('RAW_RESPONSE_BODY')).toBeDefined()
    expect(screen.getByText(/get_closed_klines_slice/)).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'Close details' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('invokes onAskNofxi when provided and omits the button otherwise', () => {
    const { rerender } = render(
      <DecisionCard language="en" decision={baseDecision} />
    )
    expect(screen.queryByRole('button', { name: /Ask NOFXi/i })).toBeNull()

    const onAskNofxi = vi.fn()
    rerender(
      <DecisionCard
        language="en"
        decision={baseDecision}
        onAskNofxi={onAskNofxi}
      />
    )
    fireEvent.click(screen.getByRole('button', { name: /Ask NOFXi/i }))
    expect(onAskNofxi).toHaveBeenCalledWith(baseDecision)
  })

  it('shadcn Dialog keeps one dialog, returns focus to Details on Escape, and closes via Close details', async () => {
    render(
      <DecisionCard
        language="en"
        decision={{
          ...baseDecision,
          system_prompt: 'PROMPT_BODY_FOR_DIALOG',
          input_prompt: 'COMPACT_INPUT_BODY',
        }}
      />
    )
    expect(screen.queryByRole('dialog')).toBeNull()
    const detailsBtn = screen.getByRole('button', { name: 'Details' })
    detailsBtn.focus()
    fireEvent.click(detailsBtn)

    const dialog = await screen.findByRole('dialog')
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Close details' })).toHaveLength(1)
    expect(screen.getByText('PROMPT_BODY_FOR_DIALOG')).toBeInTheDocument()
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true)
    )

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(detailsBtn).toHaveFocus())

    fireEvent.click(detailsBtn)
    await screen.findByRole('dialog')
    fireEvent.click(screen.getByRole('button', { name: 'Close details' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(detailsBtn).toHaveFocus())
  })
})
