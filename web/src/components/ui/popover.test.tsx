import './test-dom'
import { afterEach, describe, expect, it } from 'vitest'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { Popover, PopoverContent, PopoverTrigger } from './popover'

afterEach(cleanup)

describe('Popover', () => {
  it('opens content from trigger, closes on Escape, and returns focus to trigger', async () => {
    render(
      <Popover>
        <PopoverTrigger>查看保护口径</PopoverTrigger>
        <PopoverContent aria-label="保护口径说明">
          有效保护快照来自最近一次交易所回读
        </PopoverContent>
      </Popover>
    )

    const trigger = screen.getByRole('button', { name: '查看保护口径' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(trigger)

    const popover = await screen.findByRole('dialog', {
      name: '保护口径说明',
    })
    expect(popover).toHaveTextContent('有效保护快照来自最近一次交易所回读')
    expect(trigger).toHaveAttribute('aria-expanded', 'true')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('blocks opening when trigger is disabled', () => {
    render(
      <Popover>
        <PopoverTrigger disabled>说明不可用</PopoverTrigger>
        <PopoverContent aria-label="说明">不应打开的内容</PopoverContent>
      </Popover>
    )

    const trigger = screen.getByRole('button', { name: '说明不可用' })
    expect(trigger).toBeDisabled()
    fireEvent.click(trigger)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})
