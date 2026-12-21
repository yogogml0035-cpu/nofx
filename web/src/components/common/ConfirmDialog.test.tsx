import { useState } from 'react'
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ConfirmDialogProvider, useConfirmDialog } from './ConfirmDialog'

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
      <span>{result}</span>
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
})
