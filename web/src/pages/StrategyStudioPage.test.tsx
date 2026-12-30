import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { StrategyStudioPage } from './StrategyStudioPage'
import { ConfirmDialogProvider } from '../components/common/ConfirmDialog'
import { dataApi } from '../lib/api/data'
import type { MarketReference, MarketReferenceKey } from '../types'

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

vi.mock('../lib/api/data', () => ({
  dataApi: { getMarketReference: vi.fn() },
}))

const marketReference: MarketReferenceKey[] = []

const baseConfig = {
  schema_version: 2 as const,
  strategy_type: 'ai_trading' as const,
  language: 'en' as const,
  market_reference: marketReference,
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
    custom_prompt: 'keep this prompt',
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

const gridConfig = {
  schema_version: 2 as const,
  strategy_type: 'grid_trading' as const,
  language: 'en' as const,
  market_reference: marketReference,
  grid_config: {
    symbol: 'BTCUSDT',
    grid_count: 10,
    total_investment: 1000,
    leverage: 5,
    upper_price: 0,
    lower_price: 0,
    use_atr_bounds: true,
    atr_multiplier: 2,
    distribution: 'uniform' as const,
    max_drawdown_pct: 15,
    stop_loss_pct: 5,
    daily_loss_limit_pct: 10,
    use_maker_only: true,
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
  is_default: false,
  config: baseConfig,
  created_at: '2026-12-22T00:00:00Z',
  updated_at: '2026-12-23T00:00:00Z',
}

const gridStrategy = {
  id: 'strat-grid-1',
  name: 'Grid Strategy',
  description: 'Synthetic grid strategy',
  is_default: false,
  config: gridConfig,
  created_at: '2026-12-22T00:00:00Z',
  updated_at: '2026-12-23T00:00:00Z',
}

const reference: MarketReference = {
  key: 'gainers',
  source: 'gate.futures.tickers',
  as_of: '2026-12-27T10:00:00Z',
  status: 'ok',
  items: [
    {
      contract: 'BTC_USDT',
      name: 'BTC',
      change_24h_pct: 5,
      mark_price: 65000,
      volume_24h: 123456,
      funding_rate: null,
    },
  ],
  extras: {
    excluded: {
      source: 'gate.futures.tickers',
      as_of: '2026-12-27T10:00:00Z',
      status: 'ok',
      items: [],
    },
  },
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function mockFetchHandlers(options?: {
  strategies?: unknown[]
  defaultConfig?: unknown
  onCreate?: (body: any) => Response
  onSave?: (url: string, init?: RequestInit) => Response
  onDelete?: (url: string) => void
}) {
  let strategies = [...(options?.strategies ?? [builtInStrategy, userStrategy])]

  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = (init?.method || 'GET').toUpperCase()

    if (url.endsWith('/api/strategies') && method === 'GET') {
      return jsonResponse({ strategies })
    }
    if (url.includes('/api/strategies/default-config') && method === 'GET') {
      return jsonResponse(options?.defaultConfig ?? baseConfig)
    }
    if (url.endsWith('/api/strategies') && method === 'POST') {
      const body = init?.body ? JSON.parse(String(init.body)) : {}
      if (options?.onCreate) {
        const response = options.onCreate(body)
        if (response.ok) {
          strategies = [
            ...strategies,
            {
              id: 'strat-new',
              name: body.name,
              description: body.description || '',
              is_default: false,
              config: body.config,
              created_at: '2026-12-27T00:00:00Z',
              updated_at: '2026-12-27T00:00:00Z',
            },
          ]
        }
        return response
      }
      return jsonResponse({ id: 'strat-new' })
    }
    if (url.includes('/api/strategies/') && method === 'PUT') {
      return options?.onSave?.(url, init) ?? jsonResponse({})
    }
    if (url.includes('/api/strategies/') && method === 'DELETE') {
      options?.onDelete?.(url)
      const id = url.split('/api/strategies/')[1]
      strategies = strategies.filter((s: { id?: string }) => s.id !== id)
      return jsonResponse({ message: 'Strategy deleted' })
    }
    if (url.endsWith('/api/my-traders') && method === 'GET') {
      return jsonResponse([])
    }
    return jsonResponse({}, 404)
  })
}

function renderPage() {
  return render(
    <ConfirmDialogProvider>
      <StrategyStudioPage />
    </ConfirmDialogProvider>
  )
}

function queryDirtyIndicator() {
  return screen.queryByText(h.language === 'en' ? /●\s*Unsaved/ : /●\s*未保存/)
}

function openMarketReference(language: 'en' | 'zh' = 'en') {
  const btn = screen.getByRole('button', {
    name: language === 'zh' ? '市场参考' : 'Market Reference',
  })
  if (btn.getAttribute('aria-expanded') !== 'true') fireEvent.click(btn)
}

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'en'
  vi.mocked(dataApi.getMarketReference).mockResolvedValue(reference)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('StrategyStudioPage market reference', () => {
  it('starts a new strategy with all twelve items unselected', async () => {
    vi.stubGlobal(
      'fetch',
      mockFetchHandlers({
        strategies: [builtInStrategy],
        defaultConfig: baseConfig,
        onCreate: () => jsonResponse({ id: 'strat-new' }),
      })
    )

    renderPage()
    await screen.findByText('System Built-in')
    fireEvent.click(screen.getByTitle('New Strategy'))

    await screen.findByDisplayValue('New Strategy')
    openMarketReference()
    await waitFor(() =>
      expect(screen.getAllByRole('checkbox')).toHaveLength(12)
    )
    const boxes = screen.getAllByRole('checkbox') as HTMLInputElement[]
    expect(boxes.every((box) => !box.checked)).toBe(true)
  })

  it('shows the same collapsible twelve-item section for a grid strategy', async () => {
    vi.stubGlobal('fetch', mockFetchHandlers({ strategies: [gridStrategy] }))

    renderPage()
    await screen.findByText('Grid Strategy')

    const header = screen.getByRole('button', { name: 'Market Reference' })
    const section = header.parentElement
    expect(section).not.toBeNull()
    expect(section).toHaveClass('rounded-lg', 'overflow-hidden')
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(header.firstElementChild?.querySelector('svg')).not.toBeNull()
    expect(header.querySelectorAll('svg').length).toBe(2)
    expect(
      within(section as HTMLElement).queryAllByRole('checkbox')
    ).toHaveLength(0)

    fireEvent.click(header)
    expect(header).toHaveAttribute('aria-expanded', 'true')
    expect(
      within(section as HTMLElement).getAllByRole('checkbox')
    ).toHaveLength(12)

    fireEvent.click(header)
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(
      within(section as HTMLElement).queryAllByRole('checkbox')
    ).toHaveLength(0)
    expect(queryDirtyIndicator()).not.toBeInTheDocument()
  })

  it('collapses and reopens market reference without dirtying config', async () => {
    const fetchMock = mockFetchHandlers({ strategies: [userStrategy] })
    vi.stubGlobal('fetch', fetchMock)

    renderPage()
    await screen.findByText('My Custom Strategy')
    const header = screen.getByRole('button', { name: 'Market Reference' })
    expect(header).toHaveAttribute('aria-expanded', 'false')

    openMarketReference()
    expect(screen.getAllByRole('checkbox')).toHaveLength(12)
    fireEvent.click(header)
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0)
    expect(queryDirtyIndicator()).not.toBeInTheDocument()

    openMarketReference()
    expect(header).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getAllByRole('checkbox')).toHaveLength(12)
    expect(queryDirtyIndicator()).not.toBeInTheDocument()
    const writes = fetchMock.mock.calls.filter(([, init]) => {
      const method = (init?.method || 'GET').toUpperCase()
      return method === 'PUT' || method === 'POST'
    })
    expect(writes).toHaveLength(0)
  })

  it('marks the page dirty when a reference selection changes', async () => {
    vi.stubGlobal('fetch', mockFetchHandlers({ strategies: [userStrategy] }))

    renderPage()
    await screen.findByText('My Custom Strategy')
    openMarketReference()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Top Gainers' }))

    expect(queryDirtyIndicator()).toBeInTheDocument()
  })

  it('expands an unselected item without saving or marking dirty', async () => {
    const fetchMock = mockFetchHandlers({ strategies: [userStrategy] })
    vi.stubGlobal('fetch', fetchMock)

    renderPage()
    await screen.findByText('My Custom Strategy')
    openMarketReference()
    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))

    expect(await screen.findByText('BTC_USDT')).toBeInTheDocument()
    expect(queryDirtyIndicator()).not.toBeInTheDocument()
    const writes = fetchMock.mock.calls.filter(([, init]) => {
      const method = (init?.method || 'GET').toUpperCase()
      return method === 'PUT' || method === 'POST'
    })
    expect(writes).toHaveLength(0)
  })

  it('does not rebuild content or mark dirty when the language changes', async () => {
    const fetchMock = mockFetchHandlers({ strategies: [userStrategy] })
    vi.stubGlobal('fetch', fetchMock)
    const { rerender } = renderPage()
    await screen.findByText('My Custom Strategy')
    openMarketReference()
    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))
    await screen.findByText('BTC_USDT')

    h.language = 'zh'
    rerender(
      <ConfirmDialogProvider>
        <StrategyStudioPage />
      </ConfirmDialogProvider>
    )

    expect(screen.getByText('市场参考')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '市场参考' })).toHaveAttribute(
      'aria-expanded',
      'true'
    )
    expect(screen.getByText('BTC_USDT')).toBeInTheDocument()
    expect(dataApi.getMarketReference).toHaveBeenCalledTimes(1)
    expect(queryDirtyIndicator()).not.toBeInTheDocument()
    const writes = fetchMock.mock.calls.filter(([, init]) => {
      const method = (init?.method || 'GET').toUpperCase()
      return method === 'PUT' || method === 'POST'
    })
    expect(writes).toHaveLength(0)
  })

  it('lets the built-in template expand but not toggle or save', async () => {
    const fetchMock = mockFetchHandlers({ strategies: [builtInStrategy] })
    vi.stubGlobal('fetch', fetchMock)

    renderPage()
    await screen.findByText('System Built-in')
    openMarketReference()
    expect(screen.getByRole('checkbox', { name: 'Top Gainers' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))

    expect(await screen.findByText('BTC_USDT')).toBeInTheDocument()
    expect(queryDirtyIndicator()).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /^Save$/ })
    ).not.toBeInTheDocument()
  })

  it('shows the failing field from STRATEGY_CONFIG_INVALID', async () => {
    vi.stubGlobal(
      'fetch',
      mockFetchHandlers({
        strategies: [userStrategy],
        onSave: () =>
          jsonResponse(
            {
              error:
                'invalid strategy config field "schema_version": must be 2',
              code: 'STRATEGY_CONFIG_INVALID',
              error_key: 'STRATEGY_CONFIG_INVALID',
              error_params: { field: 'schema_version', reason: 'must be 2' },
            },
            400
          ),
      })
    )

    renderPage()
    await screen.findByText('My Custom Strategy')
    openMarketReference()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Top Gainers' }))
    fireEvent.click(screen.getByRole('button', { name: /^Save$/ }))

    expect(
      await screen.findByText('schema_version: must be 2')
    ).toBeInTheDocument()
  })

  it('uses the wide two-column layout without the preview or test column', async () => {
    vi.stubGlobal('fetch', mockFetchHandlers({ strategies: [userStrategy] }))

    const { container } = renderPage()
    await screen.findByText('My Custom Strategy')

    expect(
      screen.queryByRole('button', { name: /AI Test/i })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Prompt Preview')).not.toBeInTheDocument()
    expect(
      container.querySelector('[class*="lg:grid-cols-[224px_minmax(0,1fr)]"]')
    ).not.toBeNull()
    expect(container.querySelector('[class*="xl:grid-cols-"]')).toBeNull()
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
