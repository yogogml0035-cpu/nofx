import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { AuthProvider, useAuth } from './AuthContext'

const h = vi.hoisted(() => ({
  language: 'id' as string,
  post: vi.fn(),
}))

vi.mock('../lib/config', () => ({
  getSystemConfig: vi.fn().mockResolvedValue({ initialized: true }),
  invalidateSystemConfig: vi.fn(),
}))
vi.mock('../lib/httpClient', () => ({
  reset401Flag: vi.fn(),
  httpClient: { post: h.post },
}))
vi.mock('./LanguageContext', () => ({
  useLanguage: () => ({ language: h.language, setLanguage: vi.fn() }),
}))

function LocationProbe() {
  const location = useLocation()
  return (
    <div data-testid="auth-location">
      {location.pathname}
      {location.search}
    </div>
  )
}

function RegisterProbe() {
  const { register } = useAuth()
  return (
    <button onClick={() => register('user@example.test', 'Password1!')}>
      register
    </button>
  )
}

function RegisterProbeWithToken() {
  const { register } = useAuth()
  return (
    <button
      onClick={() =>
        register('user@example.test', 'Password1!', undefined, 'invite-token')
      }
    >
      register with token
    </button>
  )
}

function AdminLoginProbe() {
  const { loginAdmin } = useAuth()
  return <button onClick={() => loginAdmin('secret')}>admin login</button>
}

describe('AuthContext register language and post-auth routing', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    sessionStorage.clear()
    h.language = 'id'
    h.post.mockResolvedValue({
      success: true,
      data: {
        token: 'token',
        user_id: 'user-1',
        email: 'user@example.test',
        message: 'ok',
      },
    })
  })

  it('sends English to the server when the language preference is the removed Indonesian value and navigates to /workspace', async () => {
    render(
      <MemoryRouter initialEntries={['/register']}>
        <AuthProvider>
          <RegisterProbe />
          <LocationProbe />
        </AuthProvider>
      </MemoryRouter>
    )

    const button = await screen.findByRole('button', { name: 'register' })
    fireEvent.click(button)

    await waitFor(() => expect(h.post).toHaveBeenCalledTimes(1))
    expect(h.post).toHaveBeenCalledWith('/api/register', {
      email: 'user@example.test',
      password: 'Password1!',
      lang: 'en',
    })
    await waitFor(() =>
      expect(screen.getByTestId('auth-location')).toHaveTextContent(
        '/workspace'
      )
    )
  })

  it('sends the setup token only when one is provided', async () => {
    render(
      <MemoryRouter>
        <AuthProvider>
          <RegisterProbeWithToken />
        </AuthProvider>
      </MemoryRouter>
    )

    const button = await screen.findByRole('button', {
      name: 'register with token',
    })
    fireEvent.click(button)

    await waitFor(() => expect(h.post).toHaveBeenCalledTimes(1))
    expect(h.post).toHaveBeenCalledWith('/api/register', {
      email: 'user@example.test',
      password: 'Password1!',
      lang: 'en',
      setup_token: 'invite-token',
    })
  })

  it('redirects admin login to /workspace by default and respects returnUrl when set', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
      ok: true,
      json: async () => ({
        token: 'admin-token',
        user_id: 'admin',
        email: 'admin@localhost',
      }),
    } as Response)

    const { unmount } = render(
      <MemoryRouter initialEntries={['/login']}>
        <AuthProvider>
          <AdminLoginProbe />
          <LocationProbe />
        </AuthProvider>
      </MemoryRouter>
    )

    fireEvent.click(await screen.findByRole('button', { name: 'admin login' }))
    await waitFor(() =>
      expect(screen.getByTestId('auth-location')).toHaveTextContent(
        '/workspace'
      )
    )
    unmount()

    sessionStorage.setItem('returnUrl', '/strategy')
    render(
      <MemoryRouter initialEntries={['/login']}>
        <AuthProvider>
          <AdminLoginProbe />
          <LocationProbe />
        </AuthProvider>
      </MemoryRouter>
    )

    fireEvent.click(await screen.findByRole('button', { name: 'admin login' }))
    await waitFor(() =>
      expect(screen.getByTestId('auth-location')).toHaveTextContent('/strategy')
    )
    fetchMock.mockRestore()
  })
})
