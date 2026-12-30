import './test-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from './dropdown-menu'

afterEach(cleanup)

function renderMenu(options?: {
  onClosePosition?: () => void
  onEdit?: () => void
}) {
  return render(
    <DropdownMenu>
      <DropdownMenuTrigger>持仓操作</DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem onSelect={options?.onEdit}>修改备注</DropdownMenuItem>
        <DropdownMenuItem disabled>补止损并接管</DropdownMenuItem>
        <DropdownMenuItem onSelect={options?.onClosePosition}>
          平仓
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

describe('DropdownMenu', () => {
  it('opens via keyboard, closes on Escape, and returns focus to trigger', async () => {
    renderMenu()
    const trigger = screen.getByRole('button', { name: '持仓操作' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')

    trigger.focus()
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    const menu = await screen.findByRole('menu')
    expect(menu).toBeInTheDocument()
    expect(screen.getAllByRole('menuitem')).toHaveLength(3)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    )
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('fires enabled item select and ignores disabled item selection', async () => {
    const onEdit = vi.fn()
    const onClosePosition = vi.fn()
    renderMenu({ onEdit, onClosePosition })

    fireEvent.keyDown(screen.getByRole('button', { name: '持仓操作' }), {
      key: 'ArrowDown',
    })
    await screen.findByRole('menu')

    const disabledItem = screen.getByRole('menuitem', {
      name: '补止损并接管',
    })
    expect(disabledItem).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(disabledItem)
    expect(onClosePosition).not.toHaveBeenCalled()
    expect(screen.getByRole('menu')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('menuitem', { name: '平仓' }))
    expect(onClosePosition).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    )
  })
})
