import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { GridConfigEditor, defaultGridConfig } from './GridConfigEditor'

describe('GridConfigEditor', () => {
  it('emits an update when the investment amount changes', () => {
    const onChange = vi.fn()
    render(
      <GridConfigEditor
        config={defaultGridConfig}
        onChange={onChange}
        language="en"
      />
    )

    const investment = screen
      .getAllByRole('spinbutton')
      .find((input) => (input as HTMLInputElement).value === '1000')
    fireEvent.change(investment!, { target: { value: '2000' } })

    expect(onChange).toHaveBeenCalledWith({
      ...defaultGridConfig,
      total_investment: 2000,
    })
  })

  it('emits an update when the ATR bounds toggle changes', () => {
    const onChange = vi.fn()
    render(
      <GridConfigEditor
        config={defaultGridConfig}
        onChange={onChange}
        language="en"
      />
    )

    fireEvent.click(screen.getByLabelText(/Auto-calculate Bounds \(ATR\)/))

    expect(onChange).toHaveBeenCalledWith({
      ...defaultGridConfig,
      use_atr_bounds: false,
    })
  })
})
