import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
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
