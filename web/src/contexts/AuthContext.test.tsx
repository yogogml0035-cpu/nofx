import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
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

describe('AuthContext register language', () => {
  beforeEach(() => {
    vi.clearAllMocks()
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

  it('sends English to the server when the language preference is the removed Indonesian value', async () => {
    render(
      <MemoryRouter>
        <AuthProvider>
          <RegisterProbe />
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
})
