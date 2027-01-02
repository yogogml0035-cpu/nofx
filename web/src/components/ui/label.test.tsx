import './test-dom'
import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { Label } from './label'

afterEach(cleanup)

describe('Label', () => {
  it('provides an accessible name for its associated control', () => {
    render(
      <>
        <Label htmlFor="symbol-input">交易对</Label>
        <input id="symbol-input" defaultValue="BTCUSDT" />
      </>
    )

    const field = screen.getByRole('textbox', { name: '交易对' })
    expect(field).toHaveValue('BTCUSDT')
    expect(screen.getByText('交易对')).toHaveAttribute('for', 'symbol-input')
  })
})
