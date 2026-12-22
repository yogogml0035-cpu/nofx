import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { FAQPage } from './FAQPage'

const h = vi.hoisted(() => ({ language: 'en' as 'en' | 'zh' }))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

class IntersectionObserverMock {
  observe() {}
  unobserve() {}
  disconnect() {}
}

vi.stubGlobal('IntersectionObserver', IntersectionObserverMock)

describe('FAQPage', () => {
  it('uses the Flow help header and category entry counts', () => {
    h.language = 'en'
    render(<FAQPage />)
    expect(
      screen.getByRole('heading', { level: 1, name: 'Help & guides' })
    ).toBeInTheDocument()
    expect(screen.getAllByText('6 entries').length).toBeGreaterThan(0)
  })

  it('reports an empty search in the Flow layout', () => {
    h.language = 'en'
    render(<FAQPage />)
    fireEvent.change(screen.getByPlaceholderText('Search FAQ...'), {
      target: { value: 'zzzz-no-match' },
    })
    expect(
      screen.getByText(/No matching questions for “zzzz-no-match”/)
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Clear search' })
    ).toBeInTheDocument()
  })

  it('renders the Chinese help header', () => {
    h.language = 'zh'
    render(<FAQPage />)
    expect(
      screen.getByRole('heading', { level: 1, name: '帮助与指南' })
    ).toBeInTheDocument()
  })
})
