import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { AuthProvider, useAuth } from './AuthContext'
import { useAgentChatStore } from '../stores/agentChatStore'

vi.mock('../lib/config', () => ({
  getSystemConfig: vi.fn().mockResolvedValue({ initialized: true }),
  invalidateSystemConfig: vi.fn(),
}))
vi.mock('./LanguageContext', () => ({
  useLanguage: () => ({ language: 'en', setLanguage: vi.fn() }),
}))

let captured: ReturnType<typeof useAuth> | null = null
function CaptureAuth() {
  captured = useAuth()
  return <div data-testid="auth-ready">ready</div>
}

describe('T08 logout and 401 unauthorized synchronously clear Zustand chat memory', () => {
  beforeEach(() => {
    localStorage.clear()
    sessionStorage.clear()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({}) }))
    useAgentChatStore.setState({
      activeUserId: 'u-1',
      messages: [{ id: 'm1', role: 'user', text: 'private message', time: '' }],
      draftText: 'unsent secret draft',
      loading: true,
      hydrated: true,
      streamController: null,
    })
  })

  it('logout clears messages, draft, loading and aborts active stream synchronously', async () => {
    const controller = new AbortController()
    useAgentChatStore.setState({ streamController: controller })
    render(
      <MemoryRouter initialEntries={['/workspace']}>
        <AuthProvider>
          <CaptureAuth />
        </AuthProvider>
      </MemoryRouter>
    )
    await screen.findByTestId('auth-ready')
    act(() => {
      captured!.logout()
    })
    const st = useAgentChatStore.getState()
    expect(st.messages).toEqual([])
    expect(st.draftText).toBe('')
    expect(st.loading).toBe(false)
    expect(st.streamController).toBeNull()
    expect(controller.signal.aborted).toBe(true)
  })

  it('unauthorized event clears memory synchronously and preserves unrelated preferences in localStorage', async () => {
    localStorage.setItem('nofxi-language', 'zh')
    render(
      <MemoryRouter initialEntries={['/workspace']}>
        <AuthProvider>
          <CaptureAuth />
        </AuthProvider>
      </MemoryRouter>
    )
    await screen.findByTestId('auth-ready')
    act(() => {
      window.dispatchEvent(new Event('unauthorized'))
    })
    const st = useAgentChatStore.getState()
    expect(st.messages).toEqual([])
    expect(st.draftText).toBe('')
    expect(localStorage.getItem('nofxi-language')).toBe('zh')
  })
})
