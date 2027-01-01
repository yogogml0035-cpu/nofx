import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { t } from '../../i18n/translations'
import { ResetPasswordPage } from './ResetPasswordPage'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  writeText: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  setLanguage: vi.fn(),
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({
    language: h.language,
    setLanguage: h.setLanguage,
  }),
}))
vi.mock('sonner', () => ({
  toast: { success: h.toastSuccess, error: h.toastError },
}))

const COMMAND = 'nofx reset-password --email you@example.com'

function LocationProbe() {
  const location = useLocation()
  return <div data-testid="loc">{location.pathname}</div>
}

describe('ResetPasswordPage host recovery guide (T13 U4)', () => {
  beforeEach(() => {
    cleanup()
    h.language = 'en'
    h.writeText.mockReset()
    h.writeText.mockResolvedValue(undefined)
    h.toastSuccess.mockReset()
    h.toastError.mockReset()
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: h.writeText },
      configurable: true,
    })
  })

  afterEach(() => {
    cleanup()
  })

  it('shows exact CLI command and semantic button classes without inline hex styles', () => {
    const { container } = render(
      <MemoryRouter initialEntries={['/reset-password']}>
        <ResetPasswordPage />
      </MemoryRouter>
    )
    expect(screen.getByText(COMMAND)).toBeInTheDocument()
    expect(screen.getByText(t('resetPasswordCliSecurityNote', 'en'))).toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('copy', 'en') }).className).toContain('text-muted-foreground')
    expect(container.querySelector('button')?.getAttribute('style')).toBeNull()
  })

  it('copies exact command to clipboard when copy button clicked', async () => {
    render(
      <MemoryRouter initialEntries={['/reset-password']}>
        <ResetPasswordPage />
      </MemoryRouter>
    )
    fireEvent.click(screen.getByRole('button', { name: t('copy', 'en') }))
    await waitFor(() => expect(h.writeText).toHaveBeenCalledTimes(1))
    expect(h.writeText).toHaveBeenCalledWith(COMMAND)
  })

  it('back to login button navigates to /login and zh copy label is localized', () => {
    render(
      <MemoryRouter initialEntries={['/reset-password']}>
        <ResetPasswordPage />
        <LocationProbe />
      </MemoryRouter>
    )
    fireEvent.click(screen.getByRole('button', { name: /back to login/i }))
    expect(screen.getByTestId('loc')).toHaveTextContent('/login')
    cleanup()

    h.language = 'zh'
    render(
      <MemoryRouter initialEntries={['/reset-password']}>
        <ResetPasswordPage />
      </MemoryRouter>
    )
    expect(
      screen.getByRole('button', { name: t('copy', 'zh') })
    ).toBeInTheDocument()
    expect(screen.getByText(COMMAND)).toBeInTheDocument()
  })
})
