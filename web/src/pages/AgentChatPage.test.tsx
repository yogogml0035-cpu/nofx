import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { AgentChatPage } from './AgentChatPage'
import { useAgentChatStore } from '../stores/agentChatStore'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  user: { id: 'user-1', email: 'trader@example.test' },
  token: 'token-1',
}))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language, setLanguage: vi.fn() }),
}))

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({ user: h.user, token: h.token }),
}))

const STREAM_URL = '/api/agent/chat/stream'

function storedConversation() {
  return [
    { id: 'm1', role: 'user', text: 'What is my balance?', time: '10:00' },
    {
      id: 'm2',
      role: 'bot',
      text: 'Your balance is 1,234 USDT.',
      time: '10:00',
    },
  ]
}

beforeAll(() => {
  window.HTMLElement.prototype.scrollIntoView = vi.fn()
})

beforeEach(() => {
  useAgentChatStore.setState({
    activeUserId: undefined,
    messages: [],
    draftText: '',
    loading: false,
    hydrated: false,
  })
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue({
      ok: true,
      body: {
        getReader: () => ({
          read: async () => ({ done: true }),
          cancel: async () => {},
        }),
      },
      json: async () => ({}),
    })
  )
})

describe('Agent chat page – history and stream', () => {
  it('renders the stored conversation for the signed-in user', async () => {
    localStorage.setItem(
      'nofxi-agent-chat:user-1',
      JSON.stringify(storedConversation())
    )

    render(<AgentChatPage />)

    expect(await screen.findByText('What is my balance?')).toBeInTheDocument()
    expect(screen.getByText('Your balance is 1,234 USDT.')).toBeInTheDocument()
  })

  it('sends a message to the agent chat stream endpoint', async () => {
    render(<AgentChatPage />)

    fireEvent.change(screen.getByPlaceholderText(/Ask NOFXi anything/), {
      target: { value: 'Check my balance' },
    })
    fireEvent.click(screen.getByTitle('Send'))

    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1))
    const [url, init] = (fetch as ReturnType<typeof vi.fn>).mock.calls[0]
    expect(url).toBe(STREAM_URL)
    expect(init.method).toBe('POST')
    expect(JSON.parse(init.body)).toEqual({
      message: 'Check my balance',
      lang: 'en',
    })
    expect(init.headers.Authorization).toBe('Bearer token-1')
    expect(screen.getByText('Check my balance')).toBeInTheDocument()
  })

  it('stops the current response and aborts the stream', async () => {
    let streamSignal: AbortSignal | undefined
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((_url: string, init: RequestInit) => {
        streamSignal = init.signal as AbortSignal
        return new Promise(() => {})
      })
    )

    render(<AgentChatPage />)

    fireEvent.change(screen.getByPlaceholderText(/Ask NOFXi anything/), {
      target: { value: 'Show my positions' },
    })
    fireEvent.click(screen.getByTitle('Send'))

    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1))
    fireEvent.click(screen.getByTitle('Stop current response'))

    await waitFor(() =>
      expect(
        screen.getByText(/Stopped the current response/)
      ).toBeInTheDocument()
    )
    expect(streamSignal?.aborted).toBe(true)
  })
})
