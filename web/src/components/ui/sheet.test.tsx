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
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from './sheet'

afterEach(cleanup)

describe('Sheet', () => {
  it('opens a labelled drawer dialog, closes on Escape, and returns focus to trigger', async () => {
    render(
      <Sheet>
        <SheetTrigger>打开 NOFXi</SheetTrigger>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>NOFXi 助手</SheetTitle>
            <SheetDescription>围绕当前工作台焦点提问</SheetDescription>
          </SheetHeader>
          <textarea aria-label="助手输入" />
        </SheetContent>
      </Sheet>
    )

    const trigger = screen.getByRole('button', { name: '打开 NOFXi' })
    fireEvent.click(trigger)
    const sheet = await screen.findByRole('dialog', { name: 'NOFXi 助手' })
    expect(sheet).toHaveAccessibleDescription('围绕当前工作台焦点提问')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('blocks opening when trigger is disabled', () => {
    render(
      <Sheet>
        <SheetTrigger disabled>助手暂不可用</SheetTrigger>
        <SheetContent>
          <SheetTitle>NOFXi 助手</SheetTitle>
          <SheetDescription>无可用模型</SheetDescription>
        </SheetContent>
      </Sheet>
    )

    const trigger = screen.getByRole('button', { name: '助手暂不可用' })
    expect(trigger).toBeDisabled()
    fireEvent.click(trigger)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})
