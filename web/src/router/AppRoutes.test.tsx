import { render, screen } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AppRoutes } from './AppRoutes'

const h = vi.hoisted(() => ({
  user: null as null | { id: string; email: string },
  token: null as null | string,
  systemConfig: { initialized: true } as { initialized: boolean } | null,
  configLoading: false,
  configError: null as string | null,
  configRefresh: vi.fn(),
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
  useSystemConfig: () => ({
    config: h.systemConfig,
    loading: h.configLoading,
    error: h.configError,
    refresh: h.configRefresh,
  }),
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
    h.systemConfig = { initialized: true }
    h.configLoading = false
    h.configError = null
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

  it('renders 404 at unchanged URL for deleted paths and never maps old hashes', () => {
    for (const auth of [false, true]) {
      h.user = auth ? { id: 'u1', email: 'u@example.com' } : null
      h.token = auth ? 'jwt-token' : null
      for (const path of ['/dashboard?trader=alpha-1234', '/competition', '/agent', '/data']) {
        const { unmount } = renderAt(path)
        expect(screen.getByRole('heading', { name: '404' })).toBeInTheDocument()
        expect(screen.getByTestId('route-location').textContent).toBe(path)
        expect(screen.queryByTestId('workspace-page')).toBeNull()
        unmount()
      }
    }

    h.user = null
    h.token = null
    const { unmount } = renderAt('/#competition')
    expect(screen.getByText('Landing page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location').textContent).toBe('/')
    unmount()

    h.user = { id: 'u1', email: 'u@example.com' }
    h.token = 'jwt-token'
    renderAt('/#competition')
    expect(screen.getByTestId('route-location').textContent).toBe(
      '/workspace?view=overview'
    )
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

describe('AppRoutes T13 initialization and auth guards', () => {
  beforeEach(() => {
    h.user = null
    h.token = null
    h.systemConfig = { initialized: true }
    h.configLoading = false
    h.configError = null
  })

  it('redirects signed-in root, login, and setup to overview', () => {
    h.user = { id: 'u1', email: 'u@example.com' }
    h.token = 'jwt-token'
    for (const path of ['/', '/login', '/setup']) {
      const { unmount } = renderAt(path)
      expect(screen.getByTestId('route-location').textContent).toBe(
        '/workspace?view=overview'
      )
      expect(screen.queryByText('Login page')).toBeNull()
      unmount()
    }
  })

  it('redirects initialized guest setup to login and keeps register at /register', () => {
    const { unmount } = renderAt('/setup')
    expect(screen.getByTestId('route-location').textContent).toBe('/login')
    expect(screen.getByText('Login page')).toBeInTheDocument()
    unmount()

    renderAt('/register')
    expect(screen.getByTestId('route-location').textContent).toBe('/register')
    expect(screen.getByText('Register page')).toBeInTheDocument()
  })

  it('renders public FAQ but setup form at /setup and /register when uninitialized', () => {
    h.systemConfig = { initialized: false }
    const { unmount: u1 } = renderAt('/faq')
    expect(screen.getByText('FAQ page')).toBeInTheDocument()
    expect(screen.queryByText('Setup page')).toBeNull()
    u1()

    const { unmount: u2 } = renderAt('/faq#about')
    expect(screen.getByText('FAQ page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location').textContent).toBe('/faq')
    u2()

    const { unmount: u3 } = renderAt('/setup')
    expect(screen.getByText('Setup page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location').textContent).toBe('/setup')
    u3()

    renderAt('/register')
    expect(screen.getByText('Setup page')).toBeInTheDocument()
    expect(screen.getByTestId('route-location').textContent).toBe('/register')
  })

  it('never opens setup or hijacks login when system config is unknown or failed', () => {
    h.systemConfig = null
    h.configError = 'FETCH_FAILED'
    const { unmount: u1 } = renderAt('/login')
    expect(screen.getByText('Login page')).toBeInTheDocument()
    expect(screen.queryByText('Setup page')).toBeNull()
    u1()

    const { unmount: u2 } = renderAt('/faq')
    expect(screen.getByText('FAQ page')).toBeInTheDocument()
    expect(screen.queryByText('Setup page')).toBeNull()
    u2()

    renderAt('/settings?tab=models')
    expect(screen.getByTestId('route-location').textContent).toBe('/login')
  })
})
