import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { t } from '../../i18n/translations'
import { RegisterPage } from './RegisterPage'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  config: { initialized: false } as Record<string, unknown> | null,
  loading: false,
  error: null as string | null,
  register: vi.fn(),
  refresh: vi.fn(),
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
vi.mock('../../lib/insecureOrigin', () => ({
  isInsecureRemoteOrigin: () => false,
}))
vi.mock('sonner', () => ({
  toast: { error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}))

function renderRegister() {
  return render(
    <MemoryRouter>
      <RegisterPage />
    </MemoryRouter>
  )
}

function fillPasswords(password: string, confirm = password) {
  const inputs = document.querySelectorAll<HTMLInputElement>(
    'input[type="password"]'
  )
  fireEvent.change(inputs[0], { target: { value: password } })
  fireEvent.change(inputs[1], { target: { value: confirm } })
}

function submitButton() {
  return document.querySelector<HTMLButtonElement>('button[type="submit"]')!
}

describe('RegisterPage real behavior (T13 AC-01)', () => {
  beforeEach(() => {
    cleanup()
    h.language = 'en'
    h.config = { initialized: false }
    h.loading = false
    h.error = null
    h.register.mockReset()
    h.refresh.mockReset()
  })

  afterEach(() => {
    cleanup()
  })

  it.each([
    ['initial config loading', { loading: true, config: null, error: null }],
    ['initial config null without error flag', { loading: false, config: null, error: null }],
    ['config request failed', { loading: false, config: null, error: 'FETCH_FAILED' }],
    ['already initialized', { loading: false, config: { initialized: true }, error: null }],
  ])('stays closed with no form or password fields when %s', (_label, state) => {
    h.loading = state.loading
    h.config = state.config
    h.error = state.error
    renderRegister()

    expect(screen.getByTestId('registration-closed')).toBeInTheDocument()
    expect(document.querySelector('form')).toBeNull()
    expect(document.querySelectorAll('input[type="password"]')).toHaveLength(0)
    expect(screen.getByRole('button', { name: /back to login/i })).toBeInTheDocument()
    if (state.error) {
      fireEvent.click(
        screen.getByRole('button', { name: t('setupConfigRetry', 'en') })
      )
      expect(h.refresh).toHaveBeenCalledTimes(1)
    } else {
      expect(
        screen.queryByRole('button', { name: t('setupConfigRetry', 'en') })
      ).toBeNull()
    }
  })

  it('renders open form only when initialized is explicitly false', () => {
    renderRegister()
    expect(document.querySelector('form')).not.toBeNull()
    expect(document.querySelectorAll('input[type="email"]')).toHaveLength(1)
    expect(document.querySelectorAll('input[type="password"]')).toHaveLength(2)
    expect(document.querySelectorAll('button[type="submit"]')).toHaveLength(1)
  })

  it.each([
    ['only lowercase', 'abcdefgh', 'abcdefgh', false],
    ['only uppercase', 'ABCDEFGH', 'ABCDEFGH', false],
    ['missing number', 'AbcdEfgh!', 'AbcdEfgh!', false],
    ['missing special character', 'AbcdEfgh1', 'AbcdEfgh1', false],
    ['shorter than 8 characters', 'Ab1!xyz', 'Ab1!xyz', false],
    ['mismatched confirmation', 'Str0ng!Pass', 'Different1!Pass', false],
    ['strong matching password', 'Str0ng!Pass', 'Str0ng!Pass', true],
    ['exactly 8 valid characters', 'Ab1!abcd', 'Ab1!abcd', true],
    ['long strong password', 'Str0ng!Pass' + 'x9!'.repeat(20), 'Str0ng!Pass' + 'x9!'.repeat(20), true],
    ['case-sensitive mismatch', 'Str0ng!Pass', 'str0ng!pass', false],
  ])('gates submit via real checklist rules: %s', async (_label, pw, confirm, enabled) => {
    renderRegister()
    fillPasswords(pw, confirm)
    await waitFor(() => expect(submitButton().disabled).toBe(!enabled))
    if (!enabled) {
      fireEvent.submit(document.querySelector('form')!)
      expect(h.register).not.toHaveBeenCalled()
    }
  })

  it.each([
    ['special @ symbol', 'Passw0rd@123', true],
    ['special # symbol', 'Passw0rd#123', true],
    ['special $ symbol', 'Passw0rd$123', true],
    ['special % symbol', 'Passw0rd%123', true],
    ['special ^ symbol', 'Passw0rd^123', true],
    ['special & symbol', 'Passw0rd&123', true],
    ['special * symbol', 'Passw0rd*123', true],
    ['special hyphen symbol', 'Passw0rd-123', true],
    ['special underscore symbol', 'Passw0rd_123', true],
    ['space only is not special', 'Passw0rd 1234', false],
  ])('checks special character rule with real component: %s', async (_label, pw, enabled) => {
    renderRegister()
    fillPasswords(pw)
    await waitFor(() => expect(submitButton().disabled).toBe(!enabled))
  })

  it('maps second registration Permission denied to closed copy, refreshes, never whitelist page', async () => {
    h.register.mockResolvedValueOnce({
      success: false,
      message: 'Permission denied',
    })
    renderRegister()
    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'second@example.com' },
    })
    fillPasswords('Str0ng!Pass')
    await waitFor(() => expect(submitButton().disabled).toBe(false))
    fireEvent.click(submitButton())

    await waitFor(() => expect(h.register).toHaveBeenCalledTimes(1))
    expect(h.refresh).toHaveBeenCalledTimes(1)
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(t('registrationClosed', 'en'))
    expect(document.body.textContent).not.toContain(
      'NOT ON THE ACTIVE WHITELIST'
    )
  })

  it('converges to closed notice when refresh reveals deployment is now initialized', async () => {
    h.register.mockImplementationOnce(async () => {
      h.config = { initialized: true }
      return { success: false, message: 'Permission denied' }
    })
    renderRegister()
    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'owner@example.com' },
    })
    fillPasswords('Str0ng!Pass')
    await waitFor(() => expect(submitButton().disabled).toBe(false))
    fireEvent.click(submitButton())

    await waitFor(() =>
      expect(screen.getByTestId('registration-closed')).toBeInTheDocument()
    )
    expect(document.querySelector('form')).toBeNull()
    expect(document.body.textContent).not.toContain(
      'NOT ON THE ACTIVE WHITELIST'
    )
  })

  it('shows whitelist notice only for explicit whitelist failure messages', async () => {
    h.register.mockResolvedValueOnce({
      success: false,
      message: 'whitelist capacity full',
    })
    renderRegister()
    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'owner@example.com' },
    })
    fillPasswords('Str0ng!Pass')
    await waitFor(() => expect(submitButton().disabled).toBe(false))
    fireEvent.click(submitButton())

    expect(
      await screen.findByText(/NOT ON THE ACTIVE WHITELIST/i)
    ).toBeInTheDocument()
  })

  it('shows ordinary business failure message without whitelist page and refreshes', async () => {
    h.register.mockResolvedValueOnce({
      success: false,
      message: 'Email already registered',
    })
    renderRegister()
    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'owner@example.com' },
    })
    fillPasswords('Str0ng!Pass')
    await waitFor(() => expect(submitButton().disabled).toBe(false))
    fireEvent.click(submitButton())

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Email already registered')
    expect(h.refresh).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).not.toContain(
      'NOT ON THE ACTIVE WHITELIST'
    )
  })

  it('blocks direct form submit on short password without calling register', async () => {
    renderRegister()
    fillPasswords('short1!')
    const form = document.querySelector('form')!
    fireEvent.submit(form)
    expect(h.register).not.toHaveBeenCalled()
    expect(await screen.findByRole('alert')).toBeInTheDocument()
  })

  it('requires beta code in beta mode before enabling submit', async () => {
    h.config = { initialized: false, beta_mode: true }
    renderRegister()
    fillPasswords('Str0ng!Pass')
    await waitFor(() => expect(submitButton().disabled).toBe(true))

    const betaInput = document.querySelector<HTMLInputElement>(
      'input[placeholder="XXXXXX"]'
    )!
    fireEvent.change(betaInput, { target: { value: 'ab12' } })
    await waitFor(() => expect(submitButton().disabled).toBe(false))
  })

  it('submits valid credentials once with expected register arguments', async () => {
    h.register.mockResolvedValueOnce({ success: true })
    renderRegister()
    fireEvent.change(document.querySelector('input[type="email"]')!, {
      target: { value: 'owner@example.com' },
    })
    fillPasswords('Str0ng!Pass')
    await waitFor(() => expect(submitButton().disabled).toBe(false))
    fireEvent.click(submitButton())

    await waitFor(() => expect(h.register).toHaveBeenCalledTimes(1))
    expect(h.register).toHaveBeenCalledWith(
      'owner@example.com',
      'Str0ng!Pass',
      undefined,
      undefined
    )
  })
})
