import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it, vi } from 'vitest'
import { AppRoutes } from './AppRoutes'

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    user: null,
    token: null,
    isLoading: false,
    logout: vi.fn(),
  }),
}))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: 'en', setLanguage: vi.fn() }),
}))

vi.mock('../hooks/useSystemConfig', () => ({
  useSystemConfig: () => ({ config: { initialized: true }, loading: false }),
}))

vi.mock('../lib/api', () => ({ api: {} }))

vi.mock('../pages/LandingPage', () => ({
  LandingPage: () => <div>Landing page</div>,
}))
vi.mock('../pages/FAQPage', () => ({ FAQPage: () => <div>FAQ page</div> }))
vi.mock('../pages/DataPage', () => ({ DataPage: () => <div>Data page</div> }))
vi.mock('../pages/AgentChatPage', () => ({
  AgentChatPage: () => <div>Agent page</div>,
}))
vi.mock('../pages/SettingsPage', () => ({
  SettingsPage: () => <div>Settings page</div>,
}))
vi.mock('../pages/StrategyStudioPage', () => ({
  StrategyStudioPage: () => <div>Strategy page</div>,
}))
vi.mock('../pages/TraderDashboardPage', () => ({
  TraderDashboardPage: () => <div>Dashboard page</div>,
}))
vi.mock('../components/auth/LoginPage', () => ({
  LoginPage: () => <div>Login page</div>,
}))
vi.mock('../components/auth/RegisterPage', () => ({
  RegisterPage: () => <div>Register page</div>,
}))
vi.mock('../components/auth/ResetPasswordPage', () => ({
  ResetPasswordPage: () => <div>Reset password page</div>,
}))
vi.mock('../components/modals/SetupPage', () => ({
  SetupPage: () => <div>Setup page</div>,
}))
vi.mock('../components/trader/CompetitionPage', () => ({
  CompetitionPage: () => <div>Competition page</div>,
}))
vi.mock('../components/trader/AITradersPage', () => ({
  AITradersPage: () => <div>Traders page</div>,
}))

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <AppRoutes />
    </MemoryRouter>
  )
}

describe('AppRoutes shell and local route behavior', () => {
  it('sends an unauthenticated /traders visit to the landing page', () => {
    renderAt('/traders')
    expect(screen.getByText('Landing page')).toBeInTheDocument()
    expect(screen.queryByText('Traders page')).toBeNull()
  })

  it('keeps the local 404 page inside the new shell', () => {
    renderAt('/not-a-real-page')
    expect(screen.getByText('404')).toBeInTheDocument()
    expect(screen.getByText('SIGNAL_LOST')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /RETURN_BASE/i })).toHaveAttribute(
      'href',
      '/'
    )
    expect(
      screen.getByRole('button', { name: 'NOFX home' })
    ).toBeInTheDocument()
    expect(screen.queryByText('Landing page')).toBeNull()
  })
})
