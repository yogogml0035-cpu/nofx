import './test-dom'
import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { Badge } from './badge'

afterEach(cleanup)

describe('Badge', () => {
  it('renders status text and variant', () => {
    render(<Badge variant="secondary">仅止损保护</Badge>)
    expect(screen.getByText('仅止损保护')).toBeInTheDocument()
  })

  it('merges caller className through cn without duplicate background utility', () => {
    render(<Badge className="bg-success">保护足额</Badge>)
    const badge = screen.getByText('保护足额')
    expect(badge).toHaveClass('bg-success')
    expect(badge).not.toHaveClass('bg-primary')
  })
})
