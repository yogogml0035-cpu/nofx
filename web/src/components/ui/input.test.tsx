import './test-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { Input } from './input'

afterEach(cleanup)

describe('Input', () => {
  it('associates with a label and emits value changes', () => {
    const onChange = vi.fn()
    render(
      <>
        <label htmlFor="limit-price">限价价格</label>
        <Input
          id="limit-price"
          defaultValue="29500"
          onChange={(event) => onChange(event.target.value)}
        />
      </>
    )

    const input = screen.getByRole('textbox', { name: '限价价格' })
    expect(input).toHaveValue('29500')
    fireEvent.change(input, { target: { value: '31000' } })
    expect(onChange).toHaveBeenLastCalledWith('31000')
    expect(input).toHaveValue('31000')
  })

  it('exposes disabled and invalid states to assistive technology', () => {
    render(
      <>
        <label htmlFor="disabled-qty">禁用数量</label>
        <Input id="disabled-qty" disabled />
        <label htmlFor="invalid-price">错误价格</label>
        <Input id="invalid-price" aria-invalid={true} defaultValue="-1" />
      </>
    )

    expect(screen.getByRole('textbox', { name: '禁用数量' })).toBeDisabled()
    expect(screen.getByRole('textbox', { name: '错误价格' })).toBeInvalid()
  })

  it('keeps credential values masked with type password', () => {
    render(
      <Input type="password" aria-label="API 密钥" defaultValue="sk-secret" />
    )
    const input = screen.getByLabelText('API 密钥')
    expect(input).toHaveAttribute('type', 'password')
  })
})
