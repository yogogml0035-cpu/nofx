import './test-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { Textarea } from './textarea'

afterEach(cleanup)

describe('Textarea', () => {
  it('associates with a label and emits edited text', () => {
    const onChange = vi.fn()
    render(
      <>
        <label htmlFor="strategy-note">策略说明</label>
        <Textarea
          id="strategy-note"
          defaultValue="初始说明"
          onChange={(event) => onChange(event.target.value)}
        />
      </>
    )

    const field = screen.getByRole('textbox', { name: '策略说明' })
    fireEvent.change(field, { target: { value: '多周期趋势策略' } })
    expect(onChange).toHaveBeenLastCalledWith('多周期趋势策略')
    expect(field).toHaveValue('多周期趋势策略')
  })

  it('exposes disabled and invalid states and placeholder', () => {
    render(
      <>
        <Textarea aria-label="备注" placeholder="输入策略备注" disabled />
        <label htmlFor="invalid-note">风险说明</label>
        <Textarea id="invalid-note" aria-invalid={true} />
      </>
    )

    const disabledField = screen.getByPlaceholderText('输入策略备注')
    expect(disabledField).toBeDisabled()
    expect(screen.getByRole('textbox', { name: '风险说明' })).toBeInvalid()
  })
})
