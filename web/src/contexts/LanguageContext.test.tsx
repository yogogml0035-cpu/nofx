import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { LanguageProvider, useLanguage } from './LanguageContext'

function LanguageProbe() {
  const { language } = useLanguage()
  return <div>{language}</div>
}

describe('language fallback', () => {
  it('renders English when the stored language is the removed Indonesian value', () => {
    localStorage.setItem('language', 'id')

    render(
      <LanguageProvider>
        <LanguageProbe />
      </LanguageProvider>
    )

    expect(screen.getByText('en')).toBeInTheDocument()
    expect(localStorage.getItem('language')).toBe('en')
    expect(document.documentElement.lang).toBe('en')
  })

  it('keeps Chinese and marks the document as Chinese', () => {
    localStorage.setItem('language', 'zh')

    render(
      <LanguageProvider>
        <LanguageProbe />
      </LanguageProvider>
    )

    expect(screen.getByText('zh')).toBeInTheDocument()
    expect(document.documentElement.lang).toBe('zh-CN')
  })
})
