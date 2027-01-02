import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { LoginPage } from './LoginPage'

const h = vi.hoisted(() => ({
  language: 'zh' as 'en' | 'zh',
  login: vi.fn(),
  insecureOrigin: false,
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ login: h.login }),
}))

vi.mock('../../lib/insecureOrigin', () => ({
  isInsecureRemoteOrigin: () => h.insecureOrigin,
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

vi.mock('sonner', () => ({
  toast: {
    error: vi.fn(),
    success: vi.fn(),
    warning: vi.fn(),
    dismiss: vi.fn(),
  },
}))

describe('LoginPage', () => {
  beforeEach(() => {
    h.insecureOrigin = false
  })

  it('renders the local Chinese sign-in copy and keeps the language switcher', () => {
    h.language = 'zh'
    render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>
    )
    expect(screen.getByText('您的交易工作区')).toBeInTheDocument()
    expect(screen.getByText(/9 家交易所/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '中文' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'EN' })).toBeInTheDocument()
  })

  it('warns before signing in when the page is served over plain HTTP to a remote host', () => {
    h.insecureOrigin = true
    render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>
    )
    expect(screen.getByRole('alert')).toHaveTextContent('当前连接未加密。')
  })
})

describe('LoginPage failed sign-in alert (T13 AC-01)', () => {
  it('renders failed login message in role=alert and re-enables submit button', async () => {
    h.language = 'en'
    h.insecureOrigin = false
    h.login.mockReset()
    h.login.mockResolvedValueOnce({
      success: false,
      message: 'Invalid email or password',
    })
    const { container } = render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>
    )
    const email = container.querySelector<HTMLInputElement>('input[type="email"]')!
    const password = container.querySelector<HTMLInputElement>(
      'input[type="password"]'
    )!
    const submit = container.querySelector<HTMLButtonElement>(
      'button[type="submit"]'
    )!
    fireEvent.change(email, { target: { value: 'trader@example.com' } })
    fireEvent.change(password, { target: { value: 'WrongPass1!' } })
    fireEvent.click(submit)

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Invalid email or password')
    await waitFor(() => expect(submit).not.toBeDisabled())
    expect(h.login).toHaveBeenCalledWith('trader@example.com', 'WrongPass1!')
  })
})
