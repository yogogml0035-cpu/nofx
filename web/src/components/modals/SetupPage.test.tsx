import { beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { t } from '../../i18n/translations'
import { SetupPage } from './SetupPage'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  config: { initialized: false } as Record<string, unknown> | null,
  loading: false,
  error: null as string | null,
  register: vi.fn(),
  refresh: vi.fn(),
  invalidateSystemConfig: vi.fn(),
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ register: h.register }),
}))
vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))
vi.mock('../../hooks/useSystemConfig', () => ({
  useSystemConfig: () => ({
    config: h.config,
    loading: h.loading,
    error: h.error,
    refresh: h.refresh,
  }),
}))
vi.mock('../../lib/config', () => ({
  getSystemConfig: vi.fn(),
  invalidateSystemConfig: h.invalidateSystemConfig,
}))
vi.mock('sonner', () => ({
  toast: { error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}))

function renderSetup() {
  return render(
    <MemoryRouter>
      <SetupPage />
    </MemoryRouter>
  )
}

describe('SetupPage', () => {
  beforeEach(() => {
    cleanup()
    h.language = 'en'
    h.config = { initialized: false }
    h.loading = false
    h.error = null
    h.register.mockReset()
    h.refresh.mockReset()
    h.invalidateSystemConfig.mockReset()
  })

  it('hides the setup token field when the server does not require one', async () => {
    h.config = { initialized: false }
    renderSetup()
    await waitFor(() =>
      expect(screen.queryByLabelText(/setup token/i)).toBeNull()
    )
    expect(screen.getByText('Welcome to NOFX')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '中文' })).toBeInTheDocument()
  })

  it('shows the setup token field when the server requires one', async () => {
    h.config = { initialized: false, setup_token_required: true }
    renderSetup()
    expect(await screen.findByLabelText(/setup token/i)).toBeInTheDocument()
  })

  it('shows loading state with no form or password input while config loads', () => {
    h.loading = true
    h.config = null
    renderSetup()
    expect(screen.getByTestId('setup-config-loading')).toBeInTheDocument()
    expect(document.querySelector('form')).toBeNull()
    expect(document.querySelector('input[type="password"]')).toBeNull()
  })

  it('shows registration closed instead of form when already initialized', () => {
    h.config = { initialized: true }
    renderSetup()
    expect(screen.getByTestId('registration-closed')).toBeInTheDocument()
    expect(document.querySelector('form')).toBeNull()
  })

  it('shows localized retry card on config failure without form and retries via refresh', () => {
    h.config = null
    h.error = 'FETCH_FAILED'
    renderSetup()
    expect(screen.getByTestId('setup-config-retry')).toBeInTheDocument()
    expect(screen.getByText(t('setupConfigUnavailable', 'en'))).toBeInTheDocument()
    expect(document.querySelector('form')).toBeNull()

    fireEvent.click(
      screen.getByRole('button', { name: t('setupConfigRetry', 'en') })
    )
    expect(h.refresh).toHaveBeenCalledTimes(1)
    expect(h.register).not.toHaveBeenCalled()
  })

  it('rejects short password with localized alert and zero register calls', async () => {
    renderSetup()
    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'first@example.com' },
    })
    fireEvent.change(document.querySelector('input[type="password"]')!, {
      target: { value: 'short' },
    })
    fireEvent.submit(document.querySelector('form')!)

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(h.register).not.toHaveBeenCalled()
  })

  it('submits valid setup credentials and invalidates config cache on success', async () => {
    h.register.mockResolvedValueOnce({ success: true, message: 'ok' })
    renderSetup()
    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'first@example.com' },
    })
    fireEvent.change(document.querySelector('input[type="password"]')!, {
      target: { value: 'Str0ng!Pass' },
    })
    fireEvent.click(document.querySelector('button[type="submit"]')!)

    await waitFor(() => expect(h.register).toHaveBeenCalledTimes(1))
    expect(h.register).toHaveBeenCalledWith(
      'first@example.com',
      'Str0ng!Pass',
      undefined,
      undefined
    )
    await waitFor(() =>
      expect(h.invalidateSystemConfig).toHaveBeenCalledTimes(1)
    )
  })
})
