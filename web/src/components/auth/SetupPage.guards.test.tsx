import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { invalidateSystemConfig } from '../../lib/config'
import { t } from '../../i18n/translations'
import { SetupPage } from '../modals/SetupPage'

const h = vi.hoisted(() => ({
  register: vi.fn(),
  language: 'en' as 'en' | 'zh',
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ register: h.register }),
}))
vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

function res(body: unknown, ok = true, status = 200): Response {
  return { ok, status, json: async () => body } as Response
}

function renderSetup() {
  return render(
    <MemoryRouter>
      <SetupPage />
    </MemoryRouter>
  )
}

describe('SetupPage fail-closed guards with real config hook (T13 AC-01)', () => {
  beforeEach(() => {
    cleanup()
    invalidateSystemConfig()
    h.register.mockReset()
  })

  afterEach(() => {
    cleanup()
    invalidateSystemConfig()
    vi.unstubAllGlobals()
  })

  it('renders setup form only after uninitialized config is confirmed', async () => {
    const fetchMock = vi.fn(async () => res({ initialized: false }))
    vi.stubGlobal('fetch', fetchMock)

    renderSetup()
    const form = await screen.findByTestId('setup-form')
    expect(form.querySelectorAll('input[type="email"]')).toHaveLength(1)
    expect(form.querySelectorAll('input[type="password"]')).toHaveLength(1)
    expect(form.querySelectorAll('button[type="submit"]')).toHaveLength(1)
    expect(screen.queryByLabelText(/setup token/i)).toBeNull()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('shows retry on HTTP 500 and recovers to form after one retry fetch', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(res({ error: 'db down' }, false, 500))
      .mockResolvedValueOnce(res({ initialized: false }))
    vi.stubGlobal('fetch', fetchMock)

    renderSetup()
    await screen.findByTestId('setup-config-retry')
    expect(document.querySelector('form')).toBeNull()

    fireEvent.click(
      screen.getByRole('button', { name: t('setupConfigRetry', 'en') })
    )
    await screen.findByTestId('setup-form')
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('rejects non-boolean initialized shape and never opens setup form', async () => {
    const fetchMock = vi.fn(async () => res({ initialized: 'false' }))
    vi.stubGlobal('fetch', fetchMock)

    renderSetup()
    await screen.findByTestId('setup-config-retry')
    expect(document.querySelector('form')).toBeNull()
    expect(screen.getByText(t('setupConfigUnavailable', 'en'))).toBeInTheDocument()
  })

  it('renders closed notice with no form when initialized is true', async () => {
    const fetchMock = vi.fn(async () => res({ initialized: true }))
    vi.stubGlobal('fetch', fetchMock)

    renderSetup()
    await screen.findByTestId('registration-closed')
    expect(document.querySelector('form')).toBeNull()
    expect(document.querySelector('input[type="password"]')).toBeNull()
  })

  it('shows localized validation alert and zero register calls for short password', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => res({ initialized: false })))
    renderSetup()
    await screen.findByTestId('setup-form')

    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'owner@example.com' },
    })
    fireEvent.change(document.querySelector('input[type="password"]')!, {
      target: { value: '1234567' },
    })
    fireEvent.submit(document.querySelector('form')!)

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(h.register).not.toHaveBeenCalled()
  })

  it('calls register at most once on rapid repeated form submits', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => res({ initialized: false })))
    let resolveReg!: (value: { success: boolean }) => void
    h.register.mockReturnValue(
      new Promise((res) => {
        resolveReg = res
      })
    )
    renderSetup()
    await screen.findByTestId('setup-form')

    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'owner@example.com' },
    })
    fireEvent.change(document.querySelector('input[type="password"]')!, {
      target: { value: 'Str0ng!Pass' },
    })
    const form = document.querySelector('form')!
    fireEvent.submit(form)
    fireEvent.submit(form)
    expect(h.register).toHaveBeenCalledTimes(1)

    resolveReg({ success: true })
    await waitFor(() =>
      expect(document.querySelector('button[type="submit"]')).not.toBeDisabled()
    )
  })

  it('passes trimmed setup token as fourth register argument when required', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        res({ initialized: false, setup_token_required: true })
      )
    )
    h.register.mockResolvedValueOnce({ success: true })
    renderSetup()
    await screen.findByLabelText(/setup token/i)

    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'owner@example.com' },
    })
    fireEvent.change(document.querySelector('input[type="password"]')!, {
      target: { value: 'Str0ng!Pass' },
    })
    fireEvent.change(document.getElementById('setup-token')!, {
      target: { value: '  tok-123  ' },
    })
    fireEvent.click(document.querySelector('button[type="submit"]')!)

    await waitFor(() => expect(h.register).toHaveBeenCalledTimes(1))
    expect(h.register).toHaveBeenCalledWith(
      'owner@example.com',
      'Str0ng!Pass',
      undefined,
      'tok-123'
    )
  })
})
