import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { LanguageSwitcher } from './LanguageSwitcher'
import { LanguageProvider } from '../../contexts/LanguageContext'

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
})
