import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { SWRConfig } from 'swr'
import { AuthProvider, useAuth } from './AuthContext'
import { useAgentChatStore } from '../stores/agentChatStore'

const h = vi.hoisted(() => ({ post: vi.fn() }))

vi.mock('../lib/config', () => ({
  getSystemConfig: vi.fn().mockResolvedValue({ initialized: true }),
  invalidateSystemConfig: vi.fn(),
}))
vi.mock('../lib/httpClient', () => ({
  reset401Flag: vi.fn(),
  httpClient: { post: h.post },
}))
vi.mock('./LanguageContext', () => ({
  useLanguage: () => ({ language: 'en', setLanguage: vi.fn() }),
}))

function Probe() {
  const { user, logout, login } = useAuth()
  const location = useLocation()
  return (
    <div>
      <span data-testid="who">{user?.email ?? 'anon'}</span>
      <span data-testid="path">{location.pathname + location.search}</span>
      <button type="button" onClick={logout}>logout</button>
      <button type="button" onClick={() => login('b@example.com', 'pw')}>loginB</button>
    </div>
  )
}

function seedUserA(map: Map<string, unknown>) {
  localStorage.setItem('auth_token', 'tok-A')
  localStorage.setItem('auth_user', JSON.stringify({ id: 'u-a', email: 'a@example.com' }))
  localStorage.setItem('user_id', 'u-a')
  localStorage.setItem('language', 'zh')
  map.set('positions-private-a', { secret: 'POSITION_SECRET_A' })
  useAgentChatStore.getState().setDraftText('private draft A')
}

function renderAuth(map: Map<string, unknown>, initialEntry = '/workspace') {
  return render(
    <SWRConfig value={{ provider: () => map as never }}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <AuthProvider>
          <Probe />
        </AuthProvider>
      </MemoryRouter>
    </SWRConfig>
  )
}

describe('AuthContext private state isolation on logout, 401, and user switch', () => {
  beforeEach(() => {
    localStorage.clear()
    sessionStorage.clear()
    useAgentChatStore.getState().clearAllSessionMemory()
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input)
        if (url.includes('/api/logout')) {
          return { ok: true, json: async () => ({ message: 'Logged out' }) }
        }
        return {
          ok: true,
          json: async () => ({
            token: 'tok-B',
            user_id: 'u-b',
            email: 'b@example.com',
          }),
        }
      })
    )
  })

  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })

  it('logout clears user_id, SWR cache, chat memory and returnUrl, keeps language, posts logout', async () => {
    const map = new Map<string, unknown>()
    seedUserA(map)
    sessionStorage.setItem('returnUrl', '/settings?tab=models')
    renderAuth(map)
    await waitFor(() => expect(screen.getByTestId('who')).toHaveTextContent('a@example.com'))

    fireEvent.click(screen.getByRole('button', { name: 'logout' }))
    await waitFor(() => expect(screen.getByTestId('path')).toHaveTextContent('/'))
    expect(screen.getByTestId('who')).toHaveTextContent('anon')
    expect(localStorage.getItem('auth_token')).toBeNull()
    expect(localStorage.getItem('auth_user')).toBeNull()
    expect(localStorage.getItem('user_id')).toBeNull()
    expect(localStorage.getItem('language')).toBe('zh')
    expect(sessionStorage.getItem('returnUrl')).toBeNull()
    expect(map.size).toBe(0)
    expect(useAgentChatStore.getState().draftText).toBe('')
    expect(useAgentChatStore.getState().messages).toHaveLength(0)
    expect(fetch).toHaveBeenCalledWith(
      '/api/logout',
      expect.objectContaining({
        method: 'POST',
        headers: { Authorization: 'Bearer tok-A' },
      })
    )
  })

  it('unauthorized event clears user_id, SWR cache and auth state', async () => {
    const map = new Map<string, unknown>()
    seedUserA(map)
    renderAuth(map)
    await waitFor(() => expect(screen.getByTestId('who')).toHaveTextContent('a@example.com'))

    act(() => {
      window.dispatchEvent(new Event('unauthorized'))
    })
    expect(screen.getByTestId('who')).toHaveTextContent('anon')
    expect(localStorage.getItem('user_id')).toBeNull()
    expect(localStorage.getItem('auth_token')).toBeNull()
    expect(map.size).toBe(0)
  })

  it('switching directly from user A to user B clears user A SWR cache and replaces user_id', async () => {
    const map = new Map<string, unknown>()
    seedUserA(map)
    renderAuth(map)
    await waitFor(() => expect(screen.getByTestId('who')).toHaveTextContent('a@example.com'))

    fireEvent.click(screen.getByRole('button', { name: 'loginB' }))
    await waitFor(() => expect(screen.getByTestId('who')).toHaveTextContent('b@example.com'))
    expect(localStorage.getItem('user_id')).toBe('u-b')
    expect(localStorage.getItem('auth_token')).toBe('tok-B')
    expect(map.size).toBe(0)
  })

  it('rejects protocol-relative returnUrl and preserves internal returnUrl paths', async () => {
    const map = new Map<string, unknown>()
    sessionStorage.setItem('returnUrl', '//evil.example.com/phish')
    renderAuth(map)
    await screen.findByRole('button', { name: 'loginB' })

    fireEvent.click(screen.getByRole('button', { name: 'loginB' }))
    await waitFor(() => expect(screen.getByTestId('who')).toHaveTextContent('b@example.com'))
    expect(screen.getByTestId('path').textContent).toBe('/workspace')
    expect(sessionStorage.getItem('returnUrl')).toBeNull()
    cleanup()

    const map2 = new Map<string, unknown>()
    sessionStorage.setItem('returnUrl', '/settings?tab=models')
    renderAuth(map2)
    await screen.findByRole('button', { name: 'loginB' })
    fireEvent.click(screen.getByRole('button', { name: 'loginB' }))
    await waitFor(() =>
      expect(screen.getByTestId('path').textContent).toBe('/settings?tab=models')
    )
  })
})
