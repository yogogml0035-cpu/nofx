import { render, screen } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AppRoutes } from './AppRoutes'

const h = vi.hoisted(() => ({
  user: null as null | { id: string; email: string },
  token: null as null | string,
}))

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    user: h.user,
    token: h.token,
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
vi.mock('../pages/SettingsPage', () => ({
  SettingsPage: () => <div>Settings page</div>,
}))
vi.mock('../pages/StrategyStudioPage', () => ({
  StrategyStudioPage: () => <div>Strategy page</div>,
}))
vi.mock('../pages/WorkspacePage', () => ({
  WorkspacePage: () => {
    const location = useLocation()
    return (
      <div data-testid="workspace-page">
        Workspace page {location.pathname}
        {location.search}
      </div>
    )
  },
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
vi.mock('../components/trader/AITradersPage', () => ({
  AITradersPage: () => <div>Traders page</div>,
}))

function LocationProbe() {
  const location = useLocation()
  return (
    <div data-testid="route-location">
      {location.pathname}
      {location.search}
    </div>
  )
}

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <AppRoutes />
      <LocationProbe />
    </MemoryRouter>
  )
}

describe('AppRoutes shell and unified workspace route behavior', () => {
  beforeEach(() => {
    h.user = null
    h.token = null
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('renders LandingPage on unauthenticated / and gates /workspace and /traders', () => {
    const { unmount } = renderAt('/')
    expect(screen.getByText('Landing page')).toBeInTheDocument()
    unmount()

    const { unmount: unmountWorkspace } = renderAt('/workspace')
    expect(screen.getByText('Landing page')).toBeInTheDocument()
    expect(screen.queryByTestId('workspace-page')).toBeNull()
    unmountWorkspace()

    renderAt('/traders')
    expect(screen.getByText('Landing page')).toBeInTheDocument()
    expect(screen.queryByText('Traders page')).toBeNull()
  })

  it('redirects authenticated / and /setup directly to /workspace', () => {
    h.user = { id: 'u1', email: 'u@example.com' }
    h.token = 'jwt-token'

    const { unmount } = renderAt('/')
    expect(screen.getByTestId('workspace-page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location')).toHaveTextContent('/workspace')
    unmount()

    renderAt('/setup')
    expect(screen.getByTestId('workspace-page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location')).toHaveTextContent('/workspace')
  })

  it('preserves semantics across /dashboard?trader=..., /competition, and #competition redirects', () => {
    h.user = { id: 'u1', email: 'u@example.com' }
    h.token = 'jwt-token'

    const cases: Array<[string, string]> = [
      ['/dashboard?trader=alpha-1234', '/workspace?trader=alpha-1234'],
      ['/competition', '/workspace?view=overview'],
      ['/#competition', '/workspace?view=overview'],
    ]

    for (const [from, expected] of cases) {
      const { unmount } = renderAt(from)
      expect(screen.getByTestId('workspace-page')).toBeInTheDocument()
      expect(screen.getByTestId('route-location')).toHaveTextContent(expected)
      unmount()
    }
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

  it('retires /agent and #agent without redirecting to /workspace', () => {
    h.user = { id: 'u1', email: 'u@example.com' }
    h.token = 'jwt-token'

    const { unmount } = renderAt('/agent')
    expect(screen.getByText('404')).toBeInTheDocument()
    expect(screen.queryByTestId('workspace-page')).toBeNull()
    unmount()

    h.user = null
    h.token = null
    renderAt('/#agent')
    expect(screen.getByText('Landing page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location')).toHaveTextContent('/')
    expect(screen.queryByTestId('workspace-page')).toBeNull()
  })

  it('retires /data and #data without a dedicated redirect or market polling', () => {
    const fetchMock = vi.fn(
      async () => new Response('{}', { status: 404 })
    )
    vi.stubGlobal('fetch', fetchMock)

    const { unmount } = renderAt('/data')
    expect(screen.getByText('404')).toBeInTheDocument()
    expect(screen.queryByText('Data page')).toBeNull()
    expect(screen.queryByTestId('workspace-page')).toBeNull()
    unmount()

    renderAt('/#data')
    expect(screen.getByText('Landing page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location')).toHaveTextContent('/')
    expect(screen.queryByTestId('workspace-page')).toBeNull()
    expect(
      fetchMock.mock.calls.some(([url]) =>
        String(url).includes('/api/market')
      )
    ).toBe(false)
  })
})
