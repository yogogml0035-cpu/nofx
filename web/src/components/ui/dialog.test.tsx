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
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from './dialog'

afterEach(cleanup)

describe('Dialog', () => {
  it('opens with accessible name and description, closes on Escape, and restores focus to trigger', async () => {
    render(
      <Dialog>
        <DialogTrigger>打开风控设置</DialogTrigger>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>风控设置</DialogTitle>
            <DialogDescription>调整单笔风险限额</DialogDescription>
          </DialogHeader>
          <DialogClose>保存并关闭</DialogClose>
        </DialogContent>
      </Dialog>
    )

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    const trigger = screen.getByRole('button', { name: '打开风控设置' })
    fireEvent.click(trigger)

    const dialog = await screen.findByRole('dialog', { name: '风控设置' })
    expect(dialog).toHaveAccessibleDescription('调整单笔风险限额')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('closes from explicit close action and restores focus to trigger', async () => {
    render(
      <Dialog>
        <DialogTrigger>查看持仓保护</DialogTrigger>
        <DialogContent>
          <DialogTitle>持仓保护</DialogTitle>
          <DialogDescription>保护快照来自交易所回读</DialogDescription>
          <DialogClose>关闭</DialogClose>
        </DialogContent>
      </Dialog>
    )

    const trigger = screen.getByRole('button', { name: '查看持仓保护' })
    fireEvent.click(trigger)
    await screen.findByRole('dialog', { name: '持仓保护' })

    fireEvent.click(screen.getByRole('button', { name: '关闭' }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('does not open when trigger is disabled', () => {
    render(
      <Dialog>
        <DialogTrigger disabled>不可用弹窗</DialogTrigger>
        <DialogContent>
          <DialogTitle>不应出现</DialogTitle>
          <DialogDescription>禁用态不应打开</DialogDescription>
        </DialogContent>
      </Dialog>
    )

    const trigger = screen.getByRole('button', { name: '不可用弹窗' })
    expect(trigger).toBeDisabled()
    fireEvent.click(trigger)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})
