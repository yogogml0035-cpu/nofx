import '../ui/test-dom'
import { useState } from 'react'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, expectTypeOf, it } from 'vitest'
import { ConfirmDialogProvider, useConfirmDialog } from './ConfirmDialog'
import { confirmToast, type ConfirmOptions } from '../../lib/notify'

afterEach(() => {
  localStorage.clear()
})

function ConfirmHost() {
  const { confirm } = useConfirmDialog()
  const [result, setResult] = useState<string>('')
  return (
    <>
      <button
        onClick={async () => {
          const ok = await confirm({ message: 'Delete this trader?' })
          setResult(ok ? 'confirmed' : 'cancelled')
        }}
      >
        Delete
      </button>
      <span data-testid="result">{result}</span>
    </>
  )
}

function OptionsHost({ options }: { options: Record<string, unknown> }) {
  const { confirm } = useConfirmDialog()
  const [result, setResult] = useState('idle')
  return (
    <>
      <button
        type="button"
        onClick={async () => {
          const ok = await confirm({
            message: '删除策略 Alpha？',
            ...options,
          })
          setResult(ok ? 'confirmed' : 'cancelled')
        }}
      >
        打开确认
      </button>
      <output data-testid="confirm-result">{result}</output>
    </>
  )
}

describe('ConfirmDialog', () => {
  it('opens from the global provider and resolves the chosen action', async () => {
    render(
      <ConfirmDialogProvider>
        <ConfirmHost />
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    expect(screen.getByText('Delete this trader?')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    expect(await screen.findByText('confirmed')).toBeInTheDocument()
  })

  it('shows non-color danger cue with icon and explicit destructive wording while keeping action accessible name clean', async () => {
    localStorage.setItem('language', 'zh')
    render(
      <ConfirmDialogProvider>
        <OptionsHost
          options={{
            title: '删除策略',
            okText: '删除',
            cancelText: '取消',
            danger: true,
          }}
        />
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: '打开确认' }))

    const dialog = await screen.findByRole('alertdialog', { name: '删除策略' })
    expect(screen.getByText('危险操作')).toBeInTheDocument()
    expect(screen.getByText('删除策略 Alpha？')).toBeInTheDocument()
    expect(dialog.querySelector('[data-danger-cue] svg')).not.toBeNull()

    const confirmBtn = screen.getByRole('button', { name: '删除' })
    fireEvent.click(confirmBtn)
    await waitFor(() =>
      expect(screen.getByTestId('confirm-result')).toHaveTextContent(
        'confirmed'
      )
    )
  })

  it('uses localized default confirm and cancel labels in Chinese', async () => {
    localStorage.setItem('language', 'zh')
    render(
      <ConfirmDialogProvider>
        <OptionsHost options={{}} />
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: '打开确认' }))
    await screen.findByRole('alertdialog')
    expect(screen.getByRole('button', { name: '确认' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '取消' })).toBeInTheDocument()
  })

  it('blocks confirmation via native disabled state and aria-busy when busy (no double submit)', async () => {
    render(
      <ConfirmDialogProvider>
        <OptionsHost
          options={{ okText: '确认提交', cancelText: '取消', busy: true }}
        />
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: '打开确认' }))

    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveAttribute('aria-busy', 'true')
    const confirmBtn = screen.getByRole('button', { name: '确认提交' })
    const cancelBtn = screen.getByRole('button', { name: '取消' })
    expect(confirmBtn).toBeDisabled()
    expect(cancelBtn).toBeDisabled()

    fireEvent.click(confirmBtn)
    fireEvent.click(confirmBtn)
    expect(screen.getByTestId('confirm-result')).toHaveTextContent('idle')
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    expect(screen.getByTestId('confirm-result')).toHaveTextContent('idle')
  })

  it('blocks confirm button only when confirmDisabled is set and still allows cancel', async () => {
    render(
      <ConfirmDialogProvider>
        <OptionsHost
          options={{
            okText: '确认提交',
            cancelText: '取消',
            confirmDisabled: true,
          }}
        />
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: '打开确认' }))

    await screen.findByRole('alertdialog')
    expect(screen.getByRole('button', { name: '确认提交' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: '确认提交' }))
    expect(screen.getByTestId('confirm-result')).toHaveTextContent('idle')

    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.getByTestId('confirm-result')).toHaveTextContent(
        'cancelled'
      )
    )
  })

  it('returns focus to the entry trigger after cancel click and after Escape', async () => {
    render(
      <ConfirmDialogProvider>
        <OptionsHost options={{ okText: '确认', cancelText: '取消' }} />
      </ConfirmDialogProvider>
    )
    const entry = screen.getByRole('button', { name: '打开确认' })

    entry.focus()
    fireEvent.click(entry)
    await screen.findByRole('alertdialog')
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    await waitFor(() => expect(entry).toHaveFocus())
    expect(screen.getByTestId('confirm-result')).toHaveTextContent('cancelled')

    fireEvent.click(entry)
    await screen.findByRole('alertdialog')
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    await waitFor(() => expect(entry).toHaveFocus())
  })

  it('shares a single ConfirmOptions type with required message', () => {
    type DialogConfirmOptions = Parameters<
      ReturnType<typeof useConfirmDialog>['confirm']
    >[0]
    expectTypeOf<ConfirmOptions['message']>().toEqualTypeOf<string>()
    expectTypeOf<DialogConfirmOptions>().toEqualTypeOf<ConfirmOptions>()
    expectTypeOf<Parameters<typeof confirmToast>[1]>().toEqualTypeOf<
      Omit<ConfirmOptions, 'message'> | undefined
    >()
  })

  it('forwards canonical options unchanged through the confirmToast bridge', async () => {
    function BridgeHost() {
      const [result, setResult] = useState('pending')
      return (
        <>
          <button
            type="button"
            onClick={() => {
              void confirmToast('删除策略 Alpha？', {
                title: '删除策略',
                okText: '确认删除',
                cancelText: '保留策略',
                danger: true,
                confirmDisabled: false,
                busy: false,
              }).then((ok) => setResult(ok ? 'yes' : 'no'))
            }}
          >
            打开桥接确认
          </button>
          <span data-testid="bridge-result">{result}</span>
        </>
      )
    }

    render(
      <ConfirmDialogProvider>
        <BridgeHost />
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: '打开桥接确认' }))

    const dialog = await screen.findByRole('alertdialog', { name: '删除策略' })
    expect(dialog).toHaveTextContent('删除策略 Alpha？')
    expect(dialog.querySelector('[data-danger-cue]')).not.toBeNull()
    expect(screen.getByRole('button', { name: '确认删除' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: '保留策略' }))
    await waitFor(() =>
      expect(screen.getByTestId('bridge-result')).toHaveTextContent('no')
    )
  })
})
