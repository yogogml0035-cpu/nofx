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
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from './alert-dialog'

afterEach(cleanup)

function renderAlertDialog(options?: {
  actionDisabled?: boolean
  onConfirm?: () => void
}) {
  return render(
    <AlertDialog>
      <AlertDialogTrigger>停止 Alpha</AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>停止交易员 Alpha？</AlertDialogTitle>
          <AlertDialogDescription>
            停止不会平掉已有持仓，已提交委托仍可能成交
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>取消</AlertDialogCancel>
          <AlertDialogAction
            disabled={options?.actionDisabled}
            onClick={options?.onConfirm}
          >
            确认停止
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

describe('AlertDialog', () => {
  it('opens alertdialog role, closes on Escape without confirming, and returns focus to trigger', async () => {
    const onConfirm = vi.fn()
    renderAlertDialog({ onConfirm })

    const trigger = screen.getByRole('button', { name: '停止 Alpha' })
    fireEvent.click(trigger)
    const dialog = await screen.findByRole('alertdialog', {
      name: '停止交易员 Alpha？',
    })
    expect(
      screen.getByText('停止不会平掉已有持仓，已提交委托仍可能成交')
    ).toBeInTheDocument()
    expect(dialog).toHaveAttribute('role', 'alertdialog')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(onConfirm).not.toHaveBeenCalled()
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('cancel closes without firing confirm and returns focus to trigger', async () => {
    const onConfirm = vi.fn()
    renderAlertDialog({ onConfirm })

    const trigger = screen.getByRole('button', { name: '停止 Alpha' })
    fireEvent.click(trigger)
    await screen.findByRole('alertdialog')

    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(onConfirm).not.toHaveBeenCalled()
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('blocks disabled action from confirming while enabled action confirms', async () => {
    const onConfirm = vi.fn()
    const { unmount } = renderAlertDialog({ actionDisabled: true, onConfirm })

    fireEvent.click(screen.getByRole('button', { name: '停止 Alpha' }))
    await screen.findByRole('alertdialog')
    const disabledAction = screen.getByRole('button', { name: '确认停止' })
    expect(disabledAction).toBeDisabled()
    fireEvent.click(disabledAction)
    expect(onConfirm).not.toHaveBeenCalled()
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    unmount()

    renderAlertDialog({ actionDisabled: false, onConfirm })
    fireEvent.click(screen.getByRole('button', { name: '停止 Alpha' }))
    await screen.findByRole('alertdialog')
    fireEvent.click(screen.getByRole('button', { name: '确认停止' }))
    expect(onConfirm).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
  })
})
