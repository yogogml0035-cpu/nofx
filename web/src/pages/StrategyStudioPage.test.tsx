import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StrategyStudioPage } from './StrategyStudioPage'
import { ConfirmDialogProvider } from '../components/common/ConfirmDialog'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
    info: vi.fn(),
  },
}))

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    token: 'test-token',
    user: { id: 'u-1', email: 'owner@example.test' },
    isLoading: false,
  }),
}))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

vi.mock('../components/strategy/TokenEstimateBar', () => ({
  TokenEstimateBar: () => null,
}))

const baseConfig = {
  strategy_type: 'ai_trading' as const,
  language: 'en' as const,
  ai_config: {
    coin_source: { static_coins: ['BTCUSDT'], excluded_coins: [] },
    indicators: {
      klines: {
        primary_timeframe: '15m',
        primary_count: 50,
        enable_multi_timeframe: false,
        selected_timeframes: ['15m'],
      },
      enable_raw_klines: true,
      enable_ema: false,
      enable_macd: false,
      enable_rsi: false,
      enable_atr: false,
      enable_boll: false,
      enable_volume: true,
      enable_oi: true,
      enable_funding_rate: true,
    },
    risk_control: {
      max_positions: 3,
      btc_eth_max_leverage: 5,
      altcoin_max_leverage: 5,
      position_percent: 10,
      max_margin_usage: 0.9,
      min_risk_reward_ratio: 3,
      min_confidence: 75,
    },
  },
}

const builtInStrategy = {
  id: 'strat-default',
  name: 'System Built-in',
  description: 'Read-only built-in template',
  is_default: true,
  config: baseConfig,
  created_at: '2026-12-20T00:00:00Z',
  updated_at: '2026-12-20T00:00:00Z',
}

const userStrategy = {
  id: 'strat-user-1',
  name: 'My Custom Strategy',
  description: 'Custom user strategy',
  is_active: true,
  is_default: false,
  config: baseConfig,
  created_at: '2026-12-22T00:00:00Z',
  updated_at: '2026-12-23T00:00:00Z',
}

const sampleModels = [
  { id: 'm-1', name: 'DeepSeek R1', provider: 'deepseek', enabled: true },
  { id: 'm-2', name: 'Claude Sonnet', provider: 'anthropic', enabled: true },
  { id: 'm-off', name: 'Disabled Model', provider: 'openai', enabled: false },
]

function jsonResponse(body: unknown) {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  })
}

function mockFetchHandlers(options?: {
  strategies?: unknown[]
  models?: unknown[]
  traders?: unknown[]
  onDelete?: (url: string) => void
  onTestRun?: (url: string, init?: RequestInit) => Promise<Response>
}) {
  let strategies = [...(options?.strategies ?? [builtInStrategy, userStrategy])]
  const models = options?.models ?? []
  const traders = options?.traders ?? []

  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = (init?.method || 'GET').toUpperCase()

    if (url.endsWith('/api/strategies') && method === 'GET') {
      return jsonResponse({ strategies })
    }
    if (url.endsWith('/api/models') && method === 'GET') {
      return jsonResponse(models)
    }
    if (url.endsWith('/api/my-traders') && method === 'GET') {
      return jsonResponse(traders)
    }
    if (url.endsWith('/api/strategies/test-run') && options?.onTestRun) {
      return options.onTestRun(url, init)
    }
    if (url.includes('/api/strategies/') && method === 'DELETE') {
      options?.onDelete?.(url)
      const id = url.split('/api/strategies/')[1]
      strategies = strategies.filter((s: { id?: string }) => s.id !== id)
      return jsonResponse({ message: 'Strategy deleted' })
    }
    return new Response(JSON.stringify({}), { status: 404 })
  })
}

function renderPage() {
  return render(
    <ConfirmDialogProvider>
      <StrategyStudioPage />
    </ConfirmDialogProvider>
  )
}

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'en'
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('StrategyStudioPage AI test model selector', () => {
  it('uses NofxSelect for the AI test model selector with zero native select elements, submits the chosen model, and disables during test run', async () => {
    let resolveTestRun: ((res: Response) => void) | undefined
    const fetchMock = mockFetchHandlers({
      strategies: [userStrategy],
      models: sampleModels,
      onTestRun: () =>
        new Promise<Response>((resolve) => {
          resolveTestRun = resolve
        }),
    })
    vi.stubGlobal('fetch', fetchMock)

    const { container } = renderPage()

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
    vi.stubGlobal(
      'fetch',
      mockFetchHandlers({ strategies: [userStrategy], models: [] })
    )

    const { container } = renderPage()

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

describe('StrategyStudioPage global is_active removal', () => {
  it('renders no Activate button or Active badge and labels built-in templates clearly', async () => {
    vi.stubGlobal('fetch', mockFetchHandlers())

    renderPage()

    await waitFor(() => {
      expect(screen.getByText('My Custom Strategy')).toBeInTheDocument()
    })

    expect(
      (screen.getByDisplayValue('My Custom Strategy') as HTMLInputElement).value
    ).toBe('My Custom Strategy')

    expect(screen.queryByRole('button', { name: /Activate/i })).toBeNull()
    expect(screen.queryByText('Active')).toBeNull()
    expect(screen.getByText('Built-in Template')).toBeInTheDocument()

    fireEvent.click(screen.getByText('System Built-in'))
    await waitFor(() => {
      expect(screen.getByDisplayValue('System Built-in')).toBeDisabled()
    })
    expect(screen.queryByRole('button', { name: /Activate/i })).toBeNull()
  })

  it('shows Chinese 系统内置模板 badge and no 激活 UI', async () => {
    h.language = 'zh'
    vi.stubGlobal('fetch', mockFetchHandlers())

    renderPage()

    await waitFor(() => {
      expect(screen.getByText('系统内置模板')).toBeInTheDocument()
    })
    expect(screen.queryByRole('button', { name: /激活/ })).toBeNull()
    expect(screen.queryByText('激活中')).toBeNull()
  })

  it('allows deleting a non-default unreferenced strategy without active restriction', async () => {
    const deletedUrls: string[] = []
    vi.stubGlobal(
      'fetch',
      mockFetchHandlers({
        onDelete: (url) => deletedUrls.push(url),
      })
    )

    renderPage()

    await waitFor(() => {
      expect(screen.getByText('My Custom Strategy')).toBeInTheDocument()
    })

    const deleteButtons = screen.getAllByTitle('Delete')
    expect(deleteButtons).toHaveLength(1)
    expect(deleteButtons[0]).not.toBeDisabled()

    fireEvent.click(deleteButtons[0])

    await waitFor(() => {
      expect(screen.getByText('Confirm Delete')).toBeInTheDocument()
    })
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))

    await waitFor(() => {
      expect(deletedUrls).toContain('/api/strategies/strat-user-1')
    })
  })
})
