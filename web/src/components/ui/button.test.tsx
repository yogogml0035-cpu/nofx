import './test-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { Button } from './button'

afterEach(cleanup)

describe('Button', () => {
  it('renders a named button and fires click once', () => {
    const onClick = vi.fn()
    render(
      <Button type="button" onClick={onClick}>
        启动交易员
      </Button>
    )

    const button = screen.getByRole('button', { name: '启动交易员' })
    expect(button).toHaveAttribute('type', 'button')
    fireEvent.click(button)
    expect(onClick).toHaveBeenCalledTimes(1)
  })

  it('exposes disabled state and blocks clicks while disabled', () => {
    const onClick = vi.fn()
    render(
      <Button disabled onClick={onClick}>
        启动交易员
      </Button>
    )

    const button = screen.getByRole('button', { name: '启动交易员' })
    expect(button).toBeDisabled()
    fireEvent.click(button)
    expect(onClick).not.toHaveBeenCalled()
  })

  it('exposes busy state during loading and prevents duplicate submit', () => {
    const onClick = vi.fn()
    render(
      <Button disabled aria-busy="true" onClick={onClick}>
        提交中
      </Button>
    )

    const button = screen.getByRole('button', { name: '提交中' })
    expect(button).toHaveAttribute('aria-busy', 'true')
    expect(button).toBeDisabled()
    fireEvent.click(button)
    expect(onClick).not.toHaveBeenCalled()
  })

  it('renders child element as link when asChild is set', () => {
    render(
      <Button asChild>
        <a href="/settings">账户设置</a>
      </Button>
    )

    const link = screen.getByRole('link', { name: '账户设置' })
    expect(link).toHaveAttribute('href', '/settings')
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })
})
