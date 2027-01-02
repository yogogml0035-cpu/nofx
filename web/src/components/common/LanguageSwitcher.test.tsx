import '../ui/test-dom'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { LanguageSwitcher } from './LanguageSwitcher'
import { LanguageProvider } from '../../contexts/LanguageContext'

afterEach(() => {
  localStorage.clear()
})

describe('LanguageSwitcher', () => {
  it('offers only Chinese and English', () => {
    render(
      <LanguageProvider>
        <LanguageSwitcher />
      </LanguageProvider>
    )

    expect(screen.getByRole('button', { name: '中文' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'EN' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'ID' })).toBeNull()
    expect(screen.queryByText(/bahasa/i)).toBeNull()
  })

  it('exposes localized group name, aria-pressed state, and switches language instantly', () => {
    localStorage.setItem('language', 'en')
    render(
      <LanguageProvider>
        <LanguageSwitcher />
      </LanguageProvider>
    )

    const group = screen.getByRole('group', { name: 'Language' })
    const zhBtn = within(group).getByRole('button', { name: '中文' })
    const enBtn = within(group).getByRole('button', { name: 'EN' })
    expect(enBtn).toHaveAttribute('aria-pressed', 'true')
    expect(zhBtn).toHaveAttribute('aria-pressed', 'false')
    expect(enBtn.className).toMatch(/underline/)

    fireEvent.click(zhBtn)
    const zhGroup = screen.getByRole('group', { name: '切换语言' })
    expect(
      within(zhGroup).getByRole('button', { name: '中文' })
    ).toHaveAttribute('aria-pressed', 'true')
    expect(within(zhGroup).getByRole('button', { name: 'EN' })).toHaveAttribute(
      'aria-pressed',
      'false'
    )
    expect(localStorage.getItem('language')).toBe('zh')
    expect(document.documentElement.lang).toBe('zh-CN')
  })
})
