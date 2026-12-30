import './test-dom'
import { afterEach, describe, expect, it } from 'vitest'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from './tooltip'

afterEach(cleanup)

describe('Tooltip', () => {
  it('opens on keyboard focus without stealing focus and dismisses on Escape', async () => {
    render(
      <TooltipProvider delayDuration={0}>
        <Tooltip>
          <TooltipTrigger>保护状态</TooltipTrigger>
          <TooltipContent>双边止损止盈均有效</TooltipContent>
        </Tooltip>
      </TooltipProvider>
    )

    const trigger = screen.getByRole('button', { name: '保护状态' })
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()

    trigger.focus()
    fireEvent.focusIn(trigger)
    const tip = await screen.findByRole('tooltip')
    expect(tip).toHaveTextContent('双边止损止盈均有效')
    expect(trigger).toHaveFocus()

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
    )
    expect(trigger).toHaveFocus()
  })
})
