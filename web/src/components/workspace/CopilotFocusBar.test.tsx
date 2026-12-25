import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { CopilotFocusBar } from './CopilotFocusBar'
import type { WorkspaceFocusContext } from '../../types'

const traderFocus: WorkspaceFocusContext = {
  view_mode: 'trader',
  trader_id: 'tr-alpha',
  trader_name: 'Alpha',
  strategy_id: 'strat-1',
  strategy_name: 'Momentum',
  active_symbol: 'BTCUSDT',
}

function renderBar(props: Partial<Parameters<typeof CopilotFocusBar>[0]> = {}) {
  const onDetachFocus = vi.fn()
  const onRestoreFocus = vi.fn()
  render(
    <CopilotFocusBar
      focusContext={traderFocus}
      focusDetached={false}
      language="en"
      onDetachFocus={onDetachFocus}
      onRestoreFocus={onRestoreFocus}
      {...props}
    />
  )
  return { onDetachFocus, onRestoreFocus }
}

describe('CopilotFocusBar', () => {
  it('renders a single fixed-height line with the full focus name and no grey container or quick prompts', () => {
    const { onDetachFocus } = renderBar()

    const bar = screen.getByTestId('copilot-focus-bar')
    expect(bar).toHaveClass('h-8')
    expect(bar).not.toHaveClass('bg-[#f8fafd]')
    expect(bar.className).not.toContain('border-t')
    expect(bar).toHaveAttribute('aria-label', 'Alpha · Momentum · BTCUSDT')

    const label = within(bar).getByTitle('Alpha · Momentum · BTCUSDT')
    expect(label).toHaveClass('truncate')
    expect(bar.textContent).toContain('Alpha · Momentum · BTCUSDT')
    expect(screen.queryByTestId('copilot-quick-prompts')).toBeNull()

    fireEvent.click(within(bar).getByRole('button', { name: 'Detach focus' }))
    expect(onDetachFocus).toHaveBeenCalledTimes(1)
  })

  it('keeps the same line height after detaching and offers a restore control', () => {
    const { onRestoreFocus } = renderBar({ focusDetached: true })

    const bar = screen.getByTestId('copilot-focus-bar')
    expect(bar).toHaveClass('h-8')
    expect(bar).toHaveTextContent('Global scope (no focus bound)')
    expect(within(bar).queryByRole('button', { name: /Detach/i })).toBeNull()

    fireEvent.click(within(bar).getByRole('button', { name: 'Restore focus' }))
    expect(onRestoreFocus).toHaveBeenCalledTimes(1)
  })

  it('names an overview focus by its active symbol, or by the overview itself', () => {
    renderBar({
      focusContext: { view_mode: 'overview', active_symbol: 'ETHUSDT' },
    })
    expect(screen.getByTestId('copilot-focus-bar')).toHaveAttribute(
      'aria-label',
      'ETHUSDT'
    )

    renderBar({ focusContext: { view_mode: 'overview' } })
    expect(screen.getAllByTestId('copilot-focus-bar')[1]).toHaveAttribute(
      'aria-label',
      'All Overview'
    )
  })
})
