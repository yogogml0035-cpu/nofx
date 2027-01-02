import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import axios, {
  AxiosError,
  AxiosHeaders,
  type AxiosResponse,
  type InternalAxiosRequestConfig,
} from 'axios'
import { AppRoutes } from './AppRoutes'
import { RegisterPage } from '../components/auth/RegisterPage'
import { AuthProvider } from '../contexts/AuthContext'
import { LanguageProvider } from '../contexts/LanguageContext'
import { ConfirmDialogProvider } from '../components/common/ConfirmDialog'
import { TooltipProvider } from '../components/ui/tooltip'
import { useSystemConfig } from '../hooks/useSystemConfig'
import { invalidateSystemConfig } from '../lib/config'
import { httpClient } from '../lib/httpClient'

vi.mock('../pages/LandingPage', () => ({
  LandingPage: () => <div data-testid="landing-stub">Landing</div>,
}))
vi.mock('../pages/FAQPage', () => ({
  FAQPage: () => <div data-testid="faq-stub">FAQ</div>,
}))
vi.mock('../pages/SettingsPage', () => ({
  SettingsPage: () => <div>Settings</div>,
}))
vi.mock('../pages/StrategyStudioPage', () => ({
  StrategyStudioPage: () => <div>Strategy</div>,
}))
vi.mock('../pages/WorkspacePage', () => ({
  WorkspacePage: () => <div data-testid="workspace-stub">Workspace</div>,
}))
vi.mock('../components/auth/LoginPage', () => ({
  LoginPage: () => <div data-testid="login-stub">Login</div>,
}))
vi.mock('../components/auth/ResetPasswordPage', () => ({
  ResetPasswordPage: () => <div data-testid="reset-stub">Reset</div>,
}))
vi.mock('../components/trader/AITradersPage', () => ({
  AITradersPage: () => <div data-testid="traders-stub">Traders</div>,
}))

type FetchImpl = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>
type NetState = {
  config: {
    initialized: boolean
    beta_mode: boolean
    setup_token_required: boolean
  }
  failConfig: boolean
  onRegister?: (body: Record<string, unknown>) => Promise<Response>
}

const originalAdapter = axios.defaults.adapter
function httpAxiosDefaults() {
  return (
    httpClient as unknown as {
      axiosInstance: { defaults: { adapter: typeof axios.defaults.adapter } }
    }
  ).axiosInstance.defaults
}
const originalHttpAdapter = httpAxiosDefaults().adapter
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

function jsonRes(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function installAxiosBridge() {
  const bridge = (config: InternalAxiosRequestConfig) =>
    new Promise<AxiosResponse>((resolve, reject) => {
      const u = new URL(config.url || '/', window.location.origin)
      const init: RequestInit = {
        method: (config.method || 'get').toUpperCase(),
      }
      if (config.data !== undefined && config.data !== null) {
        init.body =
          typeof config.data === 'string' ? config.data : JSON.stringify(config.data)
      }
      globalThis
        .fetch(u.pathname + u.search, init)
        .then(async (res) => {
          const text = await res.text()
          const response = {
            data: text,
            status: res.status,
            statusText: res.statusText,
            headers: new AxiosHeaders({ 'content-type': 'application/json' }),
            config,
          } as AxiosResponse
          const validate = config.validateStatus
          if (!response.status || !validate || validate(response.status)) {
            resolve(response)
          } else {
            reject(
              new AxiosError(
                'Request failed with status code ' + response.status,
                response.status >= 400 && response.status < 500
                  ? AxiosError.ERR_BAD_REQUEST
                  : AxiosError.ERR_BAD_RESPONSE,
                config,
                null,
                response
              )
            )
          }
        })
        .catch(reject)
    })
  axios.defaults.adapter = bridge
  httpAxiosDefaults().adapter = bridge
}

function installNetwork(state: NetState) {
  const calls: Array<{ method: string; path: string }> = []
  const impl: FetchImpl = async (input, init) => {
    const raw = typeof input === 'string' || input instanceof URL ? String(input) : input.url
    const url = new URL(raw, window.location.origin)
    const method = (init?.method || 'GET').toUpperCase()
    calls.push({ method, path: url.pathname })
    if (url.pathname === '/api/config' && method === 'GET') {
      await sleep(40)
      if (state.failConfig) throw new Error('simulated background config network failure')
      return jsonRes(state.config)
    }
    if (url.pathname === '/api/register' && method === 'POST') {
      let body: Record<string, unknown> = {}
      try {
        body = JSON.parse(String(init?.body || '{}'))
      } catch {
        body = {}
      }
      if (state.onRegister) return state.onRegister(body)
      return jsonRes({ error: 'registration failed' }, 500)
    }
    return jsonRes({})
  }
  const fn = vi.fn(impl)
  vi.stubGlobal('fetch', fn)
  installAxiosBridge()
  return {
    count: (method: string, path: string) =>
      calls.filter((c) => c.method === method && c.path === path).length,
  }
}

function LocationProbe() {
  const location = useLocation()
  return <span data-testid="route-location">{location.pathname}</span>
}

function HookConfigProbe() {
  const { config, loading, error } = useSystemConfig()
  return (
    <div>
      <span data-testid="hook-config-initialized">
        {config === null ? 'null' : String(config.initialized)}
      </span>
      <span data-testid="hook-config-loading">{String(loading)}</span>
      <span data-testid="hook-config-error">{error ?? 'none'}</span>
    </div>
  )
}

function renderTree(entry: string, children: ReactNode) {
  return render(
    <LanguageProvider>
      <MemoryRouter initialEntries={[entry]}>
        <AuthProvider>
          <ConfirmDialogProvider>
            <TooltipProvider delayDuration={300}>
              {children}
              <LocationProbe />
              <HookConfigProbe />
            </TooltipProvider>
          </ConfirmDialogProvider>
        </AuthProvider>
      </MemoryRouter>
    </LanguageProvider>
  )
}

function makeConfig(initialized: boolean) {
  return { initialized, beta_mode: false, setup_token_required: false }
}

async function expectClosedConverged(
  net: { count: (m: string, p: string) => number },
  cfgBefore: number,
  expectedPath = '/register'
) {
  await waitFor(
    () => {
      expect(document.querySelectorAll('[data-testid="registration-closed"]')).toHaveLength(1)
      expect(screen.getByTestId('hook-config-loading')).toHaveTextContent('false')
      expect(screen.getByTestId('hook-config-initialized')).toHaveTextContent('true')
      expect(screen.getByTestId('route-location').textContent).toBe(expectedPath)
    },
    { timeout: 3000 }
  )
  expect(net.count('POST', '/api/register')).toBe(1)
  expect(net.count('GET', '/api/config')).toBeGreaterThanOrEqual(Math.max(2, cfgBefore + 1))
  await act(async () => {
    await sleep(300)
  })
  expect(screen.getByTestId('route-location').textContent).toBe(expectedPath)
  expect(document.querySelectorAll('[data-testid="registration-closed"]')).toHaveLength(1)
  expect(document.querySelectorAll('[data-testid="setup-form"]')).toHaveLength(0)
  expect(document.querySelectorAll('input[type="password"]')).toHaveLength(0)
  expect(document.querySelectorAll('form button[type="submit"]')).toHaveLength(0)
  expect(document.body.textContent || '').not.toContain('NOT ON THE ACTIVE WHITELIST')
  expect(net.count('POST', '/api/register')).toBe(1)
}

function fillSetupForm(email = 'typed-user@example.test', password = 'Str0ng!Pass99') {
  fireEvent.change(document.querySelector<HTMLInputElement>('#setup-email')!, {
    target: { value: email },
  })
  fireEvent.change(document.querySelector<HTMLInputElement>('#setup-password')!, {
    target: { value: password },
  })
}

describe('registration close and form preservation with real config hook and httpClient (T13 rework AC-01)', () => {
  beforeEach(() => {
    cleanup()
    invalidateSystemConfig()
    window.localStorage.clear()
    window.sessionStorage.clear()
    window.localStorage.setItem('language', 'en')
  })

  afterEach(() => {
    cleanup()
    invalidateSystemConfig()
    axios.defaults.adapter = originalAdapter
    httpAxiosDefaults().adapter = originalHttpAdapter
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    window.localStorage.clear()
  })

  it('converges stale guest /setup to persistent closed card on 403 with config refetch', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    state.onRegister = async () => {
      state.config = makeConfig(true)
      return jsonRes({ error: 'System already initialized' }, 403)
    }
    const net = installNetwork(state)
    renderTree('/setup', <AppRoutes />)
    await screen.findByTestId('setup-form')
    fillSetupForm()
    const cfgBefore = net.count('GET', '/api/config')
    fireEvent.submit(screen.getByTestId('setup-form'))
    await expectClosedConverged(net, cfgBefore, '/register')
  })

  it('sends exactly one register POST on rapid double submit before first 403 settles', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    let releaseRegister!: () => void
    const gate = new Promise<void>((r) => {
      releaseRegister = r
    })
    state.onRegister = async () => {
      await gate
      state.config = makeConfig(true)
      return jsonRes({ error: 'System already initialized' }, 403)
    }
    const net = installNetwork(state)
    renderTree('/setup', <AppRoutes />)
    await screen.findByTestId('setup-form')
    fillSetupForm()
    const cfgBefore = net.count('GET', '/api/config')
    const form = screen.getByTestId('setup-form')
    fireEvent.submit(form)
    fireEvent.submit(form)
    await act(async () => {
      await sleep(20)
    })
    expect(net.count('POST', '/api/register')).toBe(1)
    await act(async () => {
      releaseRegister()
    })
    await expectClosedConverged(net, cfgBefore, '/register')
  })

  it('converges stale guest /register guard SetupPage to closed card on 403', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    state.onRegister = async () => {
      state.config = makeConfig(true)
      return jsonRes({ error: 'System already initialized' }, 403)
    }
    const net = installNetwork(state)
    renderTree('/register', <AppRoutes />)
    await screen.findByTestId('setup-form')
    fillSetupForm()
    const cfgBefore = net.count('GET', '/api/config')
    fireEvent.submit(screen.getByTestId('setup-form'))
    await expectClosedConverged(net, cfgBefore, '/register')
  })

  it('keeps non-403 400 setup inputs and inline error across failure and background refresh', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    state.onRegister = async () =>
      jsonRes({ error: 'Invalid request parameters' }, 400)
    const net = installNetwork(state)
    renderTree('/setup', <AppRoutes />)
    await screen.findByTestId('setup-form')
    fillSetupForm()
    const cfgBefore = net.count('GET', '/api/config')
    fireEvent.submit(screen.getByTestId('setup-form'))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Invalid request parameters'), { timeout: 3000 })
    expect(net.count('POST', '/api/register')).toBe(1)
    expect(net.count('GET', '/api/config')).toBe(cfgBefore)
    expect(screen.getByTestId('route-location').textContent).toBe('/setup')
    expect(document.querySelectorAll('[data-testid="registration-closed"]')).toHaveLength(0)
    expect((document.querySelector('#setup-email') as HTMLInputElement).value).toBe('typed-user@example.test')
    expect((document.querySelector('#setup-password') as HTMLInputElement).value).toBe('Str0ng!Pass99')
    act(() => {
      invalidateSystemConfig()
    })
    await waitFor(() => {
      expect(net.count('GET', '/api/config')).toBeGreaterThan(cfgBefore)
      expect(screen.getByTestId('hook-config-loading')).toHaveTextContent('false')
    }, { timeout: 3000 })
    await act(async () => { await sleep(50) })
    expect(document.querySelectorAll('[data-testid="setup-form"]')).toHaveLength(1)
    expect((document.querySelector('#setup-email') as HTMLInputElement).value).toBe('typed-user@example.test')
    expect((document.querySelector('#setup-password') as HTMLInputElement).value).toBe('Str0ng!Pass99')
    expect(screen.getByRole('alert').textContent).toContain('Invalid request parameters')
    expect(document.querySelectorAll('[data-testid="registration-closed"]')).toHaveLength(0)
    expect(net.count('POST', '/api/register')).toBe(1)
  })

  function fillRegisterForm() {
    fireEvent.change(document.querySelector<HTMLInputElement>('#register-email')!, {
      target: { value: 'typed-user@example.test' },
    })
    const pws = document.querySelectorAll<HTMLInputElement>('input[type="password"]')
    fireEvent.change(pws[0], { target: { value: 'Str0ng!Pass99' } })
    fireEvent.change(pws[1], { target: { value: 'Str0ng!Pass99' } })
  }

  async function expectRegisterFormPreserved(
    net: { count: (m: string, p: string) => number },
    cfgBefore: number
  ) {
    await waitFor(
      () => {
        expect(net.count('GET', '/api/config')).toBeGreaterThan(cfgBefore)
        expect(screen.getByTestId('hook-config-loading')).toHaveTextContent('false')
        expect(screen.getByRole('alert')).toHaveTextContent('Invalid request parameters')
        expect(document.querySelector('#register-email')).not.toBeNull()
      },
      { timeout: 3000 }
    )
    await act(async () => {
      await sleep(50)
    })
    const email = document.querySelector<HTMLInputElement>('#register-email')
    const pw = document.querySelector<HTMLInputElement>('#register-password')
    expect(document.querySelectorAll('form')).toHaveLength(1)
    expect(email?.value).toBe('typed-user@example.test')
    expect(pw?.value).toBe('Str0ng!Pass99')
    expect(screen.getByRole('alert').textContent).toContain('Invalid request parameters')
    expect(document.querySelectorAll('[data-testid="registration-closed"]')).toHaveLength(0)
    expect(net.count('POST', '/api/register')).toBe(1)
  }

  async function submitRegisterAndRefresh(net: { count: (m: string, p: string) => number }) {
    await waitFor(() => {
      const b = document.querySelector<HTMLButtonElement>('form button[type="submit"]')
      expect(b && !b.disabled).toBe(true)
    })
    const cfgBefore = net.count('GET', '/api/config')
    fireEvent.click(document.querySelector<HTMLButtonElement>('form button[type="submit"]')!)
    await expectRegisterFormPreserved(net, cfgBefore)
  }

  it('preserves direct RegisterPage inputs and alert on real-hook 400 refresh', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    state.onRegister = async () => jsonRes({ error: 'Invalid request parameters' }, 400)
    const net = installNetwork(state)
    renderTree('/register', <RegisterPage />)
    await waitFor(() => expect(document.querySelector('#register-email')).not.toBeNull())
    fillRegisterForm()
    await submitRegisterAndRefresh(net)
  })

  it('fails closed when a background config refresh rejects after initialized false', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    const net = installNetwork(state)
    renderTree('/setup', <AppRoutes />)
    await screen.findByTestId('setup-form')
    await waitFor(() => expect(screen.getByTestId('hook-config-loading')).toHaveTextContent('false'))
    const cfgBefore = net.count('GET', '/api/config')
    state.failConfig = true
    act(() => {
      invalidateSystemConfig()
    })
    await waitFor(
      () => {
        expect(net.count('GET', '/api/config')).toBeGreaterThan(cfgBefore)
        expect(screen.getByTestId('hook-config-loading')).toHaveTextContent('false')
        expect(screen.getByTestId('hook-config-error')).toHaveTextContent('FETCH_FAILED')
        expect(screen.getByTestId('hook-config-initialized')).toHaveTextContent('null')
      },
      { timeout: 3000 }
    )
    await act(async () => { await sleep(100) })
    expect(document.querySelectorAll('[data-testid="setup-form"]')).toHaveLength(0)
    expect(document.querySelectorAll('input[type="password"]')).toHaveLength(0)
    expect(
      document.querySelectorAll('[data-testid="setup-config-retry"], [data-testid="registration-closed"]').length
    ).toBeGreaterThanOrEqual(1)
  })

  it('preserves signed-in /register RegisterPage under AppRoutes on real-hook 400 refresh', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    state.onRegister = async () => jsonRes({ error: 'Invalid request parameters' }, 400)
    window.localStorage.setItem('auth_token', 'tok-existing-user')
    window.localStorage.setItem('auth_user', JSON.stringify({ id: 'u-existing', email: 'old@example.test' }))
    window.localStorage.setItem('user_id', 'u-existing')
    const net = installNetwork(state)
    renderTree('/register', <AppRoutes />)
    await waitFor(() => expect(document.querySelector('#register-email')).not.toBeNull())
    fillRegisterForm()
    await submitRegisterAndRefresh(net)
  })

  it('fails closed on guest /register when background config refresh rejects', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    const net = installNetwork(state)
    renderTree('/register', <AppRoutes />)
    await screen.findByTestId('setup-form')
    await waitFor(() => expect(screen.getByTestId('hook-config-loading')).toHaveTextContent('false'))
    const cfgBefore = net.count('GET', '/api/config')
    state.failConfig = true
    act(() => {
      invalidateSystemConfig()
    })
    await waitFor(
      () => {
        expect(net.count('GET', '/api/config')).toBeGreaterThan(cfgBefore)
        expect(screen.getByTestId('hook-config-loading')).toHaveTextContent('false')
        expect(screen.getByTestId('hook-config-error')).toHaveTextContent('FETCH_FAILED')
      },
      { timeout: 3000 }
    )
    await waitFor(() => {
      expect(document.querySelectorAll('[data-testid="setup-form"]')).toHaveLength(0)
      expect(document.querySelectorAll('[data-testid="registration-closed"]')).toHaveLength(1)
    })
    expect(document.querySelectorAll('input[type="password"]')).toHaveLength(0)
  })

  it('closes stale setup on case-insensitive already initialized message without permission denied', async () => {
    const state: NetState = { config: makeConfig(false), failConfig: false }
    state.onRegister = async () => {
      state.config = makeConfig(true)
      return jsonRes({ error: 'System ALREADY INITIALIZED by another tab' }, 400)
    }
    const net = installNetwork(state)
    renderTree('/setup', <AppRoutes />)
    await screen.findByTestId('setup-form')
    fillSetupForm()
    const cfgBefore = net.count('GET', '/api/config')
    fireEvent.submit(screen.getByTestId('setup-form'))
    await expectClosedConverged(net, cfgBefore, '/register')
  })
})
