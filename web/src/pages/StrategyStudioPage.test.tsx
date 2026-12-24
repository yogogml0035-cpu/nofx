import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { LanguageProvider } from '../contexts/LanguageContext'
import { StrategyStudioPage } from './StrategyStudioPage'

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    token: 'test-token',
    user: { id: 'u-1', email: 'trader@example.com' },
    isLoading: false,
  }),
}))

const sampleStrategy = {
  id: 'strat-1',
  name: 'Momentum',
  description: 'Trend following',
  is_active: false,
  is_default: false,
  created_at: '2026-12-20T00:00:00Z',
  updated_at: '2026-12-20T00:00:00Z',
  config: {
    strategy_type: 'ai_trading',
    language: 'en',
    ai_config: {
      coin_source: { source_type: 'static', static_coins: ['BTCUSDT'] },
      indicators: {
        klines: {
          primary_timeframe: '5m',
          primary_count: 30,
          longer_timeframe: '1h',
          longer_count: 20,
          enable_multi_timeframe: false,
          selected_timeframes: ['5m'],
        },
      },
      risk_control: { max_margin_usage: 0.8 },
    },
  },
}

const sampleModels = [
  { id: 'm-1', name: 'DeepSeek R1', provider: 'deepseek', enabled: true },
  { id: 'm-2', name: 'Claude Sonnet', provider: 'anthropic', enabled: true },
  { id: 'm-off', name: 'Disabled Model', provider: 'openai', enabled: false },
]

function jsonResponse(body: unknown) {
  return {
    ok: true,
    json: async () => body,
  } as Response
}

describe('StrategyStudioPage AI test model selector', () => {
  const fetchMock = vi.fn()

  beforeEach(() => {
    vi.clearAllMocks()
    window.localStorage.setItem('language', 'en')
    vi.stubGlobal('fetch', fetchMock)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('uses NofxSelect for the AI test model selector with zero native select elements, submits the chosen model, and disables during test run', async () => {
    let resolveTestRun: ((res: Response) => void) | undefined
    fetchMock.mockImplementation((input: RequestInfo | URL) => {
      const url = String(input)
      if (url.endsWith('/api/strategies')) {
        return Promise.resolve(jsonResponse({ strategies: [sampleStrategy] }))
      }
      if (url.endsWith('/api/models')) {
        return Promise.resolve(jsonResponse(sampleModels))
      }
      if (url.endsWith('/api/strategies/test-run')) {
        return new Promise<Response>((resolve) => {
          resolveTestRun = resolve
        })
      }
      return Promise.resolve(
        jsonResponse({ total: 100, model_limits: [], suggestions: [] })
      )
    })

    const { container } = render(
      <LanguageProvider>
        <StrategyStudioPage />
      </LanguageProvider>
    )

    fireEvent.click(await screen.findByRole('button', { name: /AI Test/i }))

    const combobox = await screen.findByRole('combobox', {
      name: 'Select AI Model',
    })
    expect(container.querySelectorAll('select')).toHaveLength(0)
    expect(combobox.tagName).toBe('BUTTON')
    expect(combobox).toHaveTextContent('DeepSeek R1 (deepseek)')

    fireEvent.click(combobox)
    expect(screen.queryByRole('option', { name: /Disabled Model/ })).toBeNull()
    fireEvent.click(
      screen.getByRole('option', { name: 'Claude Sonnet (anthropic)' })
    )
    expect(combobox).toHaveTextContent('Claude Sonnet (anthropic)')

    fireEvent.click(screen.getByRole('button', { name: /Run AI Test/i }))
    expect(combobox).toBeDisabled()

    await act(async () => {
      resolveTestRun?.(jsonResponse({ duration_ms: 1200, ai_response: 'ok' }))
    })

    await waitFor(() => expect(combobox).not.toBeDisabled())

    const testRunCall = fetchMock.mock.calls.find(([url]) =>
      String(url).endsWith('/api/strategies/test-run')
    )
    expect(testRunCall).toBeDefined()
    const payload = JSON.parse(String(testRunCall?.[1]?.body))
    expect(payload.ai_model_id).toBe('m-2')
  })

  it('shows the empty-models warning when no enabled models exist', async () => {
    fetchMock.mockImplementation((input: RequestInfo | URL) => {
      const url = String(input)
      if (url.endsWith('/api/strategies')) {
        return Promise.resolve(jsonResponse({ strategies: [sampleStrategy] }))
      }
      if (url.endsWith('/api/models')) {
        return Promise.resolve(jsonResponse([]))
      }
      return Promise.resolve(
        jsonResponse({ total: 100, model_limits: [], suggestions: [] })
      )
    })

    const { container } = render(
      <LanguageProvider>
        <StrategyStudioPage />
      </LanguageProvider>
    )

    fireEvent.click(await screen.findByRole('button', { name: /AI Test/i }))

    expect(
      await screen.findByText('Please configure AI model first')
    ).toBeInTheDocument()
    expect(container.querySelectorAll('select')).toHaveLength(0)
    expect(
      screen.queryByRole('combobox', { name: 'Select AI Model' })
    ).toBeNull()
  })
})
