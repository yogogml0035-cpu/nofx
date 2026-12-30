import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Container } from './Container'

describe('Container', () => {
  it('renders requested semantic landmark with default layout classes', () => {
    render(<Container as="main">Body</Container>)
    const main = screen.getByRole('main')
    expect(main).toHaveClass('mx-auto', 'px-6', 'max-w-[1920px]')
    expect(main).toHaveTextContent('Body')
  })

  it('merges caller className overrides without duplicate conflicting utility classes', () => {
    render(<Container className="px-4">Body</Container>)
    const root = screen.getByText('Body')
    expect(root).toHaveClass('px-4')
    expect(root.className.split(/\s+/)).not.toContain('px-6')
  })

  it('respects fluid and noPadding flags', () => {
    render(
      <Container fluid noPadding as="section" aria-label="fluid box">
        Fluid
      </Container>
    )
    const section = screen.getByRole('region', { name: 'fluid box' })
    expect(section).toHaveClass('w-full', 'px-0')
    expect(section.className.split(/\s+/)).not.toContain('max-w-[1920px]')
  })
})
