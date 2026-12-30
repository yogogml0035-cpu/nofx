import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { PageNotFound } from './PageNotFound'

const h = vi.hoisted(() => ({ language: 'en' as 'en' | 'zh' }))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

describe('PageNotFound', () => {
  it('renders localized English and Chinese copy', () => {
    h.language = 'en'
    const { rerender } = render(<PageNotFound />)
    expect(screen.getByText('SIGNAL_LOST')).toBeInTheDocument()
    expect(screen.getByText('RETURN_BASE')).toBeInTheDocument()

    h.language = 'zh'
    rerender(<PageNotFound />)
    expect(screen.getByText('信号中断')).toBeInTheDocument()
    expect(screen.getByText('返回首页')).toBeInTheDocument()
    expect(screen.queryByText('SIGNAL_LOST')).toBeNull()
    expect(screen.queryByText('RETURN_BASE')).toBeNull()
  })
})
