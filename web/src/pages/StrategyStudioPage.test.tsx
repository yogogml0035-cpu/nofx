import '@/components/ui/test-dom'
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

import { toast } from 'sonner'

const cloneJson = <T,>(value: T): T => JSON.parse(JSON.stringify(value))

function userStrategyWith(overrides: Record<string, unknown> = {}) {
  const { config, ...rest } = overrides as {
    config?: unknown
  } & Record<string, unknown>
  return {
    ...cloneJson(userStrategy),
    version: 3,
    affected_traders: [],
    ...rest,
    config: config ?? cloneJson(userStrategy.config),
  }
}

function trackedFetch(initialList: unknown[]) {
  let list = cloneJson(initialList) as Array<Record<string, unknown>>
  const puts: Array<Record<string, unknown>> = []
  const posts: Array<{ body: Record<string, unknown>; headers: unknown }> = []
  const traderWrites: string[] = []
  const urls: Array<{ url: string; method: string }> = []
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = (init?.method || 'GET').toUpperCase()
    urls.push({ url, method })
    if (url.endsWith('/api/strategies') && method === 'GET') {
      return jsonResponse({ strategies: list })
    }
    if (url.includes('/api/strategies/default-config') && method === 'GET') {
      return jsonResponse(cloneJson(baseConfig))
    }
    if (url.includes('/api/strategies/') && method === 'PUT') {
      const body = init?.body ? JSON.parse(String(init.body)) : {}
      puts.push(body)
      return jsonResponse({
        message: 'ok',
        version: (body.expected_version as number) + 1,
        affected_traders: [],
      })
    }
    if (url.endsWith('/api/strategies') && method === 'POST') {
      const body = init?.body ? JSON.parse(String(init.body)) : {}
      posts.push({ body, headers: init?.headers })
      list = [
        ...list,
        {
          id: 'strat-imported',
          name: String(body.name || 'Imported'),
          description: String(body.description || ''),
          is_default: false,
          config: body.config,
          version: 1,
        },
      ]
      return jsonResponse({ id: 'strat-imported' })
    }
    if (url.endsWith('/api/my-traders') && method === 'GET') {
      return jsonResponse([])
    }
    if (url.includes('/api/traders/')) {
      traderWrites.push(`${method} ${url}`)
    }
    return jsonResponse({}, 404)
  })
  return {
    fn,
    puts,
    posts,
    traderWrites,
    urls,
    setList: (next: unknown[]) => {
      list = cloneJson(next) as Array<Record<string, unknown>>
    },
  }
}

const langTriggerName = (lang: 'en' | 'zh') =>
  lang === 'zh' ? '策略语言' : 'Strategy language'

function checkedRefStates() {
  return (screen.getAllByRole('checkbox') as HTMLInputElement[]).map(
    (box) => box.checked
  )
}

describe('StrategyStudioPage AC-04 language switch invariance', () => {
  it('clean switch preserves selection, expanded item, clean flag and zero fetches/saves', async () => {
    const s = userStrategyWith({
      name: 'Clean Strategy',
      config: {
        ...cloneJson(baseConfig),
        language: 'en',
        market_reference: ['gainers'],
      },
    })
    const fetcher = trackedFetch([s])
    vi.stubGlobal('fetch', fetcher.fn)
    const view = renderPage()
    await screen.findByDisplayValue('Clean Strategy')
    openMarketReference()
    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))
    await screen.findByText('BTC_USDT')
    const beforeChecked = checkedRefStates()
    expect(beforeChecked[0]).toBe(true)
    expect(beforeChecked[1]).toBe(false)
    const beforeUrls = fetcher.urls.length
    const beforeDefault = fetcher.urls.filter((u) =>
      u.url.includes('default-config')
    ).length

    h.language = 'zh'
    view.rerender(
      <ConfirmDialogProvider>
        <StrategyStudioPage />
      </ConfirmDialogProvider>
    )
    expect(queryDirtyIndicator()).toBeNull()
    expect(checkedRefStates()).toEqual(beforeChecked)
    expect(screen.getByText('BTC_USDT')).toBeInTheDocument()
    expect(screen.getByText('涨幅榜').closest('button')).toHaveAttribute(
      'aria-expanded',
      'true'
    )
    expect(screen.getByRole('combobox', { name: '策略语言' })).toHaveTextContent(
      'English'
    )
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(dataApi.getMarketReference).toHaveBeenCalledTimes(1)
    expect(
      fetcher.urls.slice(beforeUrls).filter((u) => u.url.includes('default-config'))
    ).toHaveLength(0)
    expect(
      fetcher.urls.filter((u) => u.url.includes('default-config')).length
    ).toBe(beforeDefault)
    expect(fetcher.puts).toHaveLength(0)
    expect(fetcher.posts).toHaveLength(0)
  })

  it('dirty switch preserves edits, config.language and refs with 0 fetches then saves original language', async () => {
    const s = userStrategyWith({
      name: 'Original Name',
      version: 7,
      config: {
        ...cloneJson(baseConfig),
        language: 'en',
        market_reference: ['gainers'],
      },
    })
    const fetcher = trackedFetch([s])
    vi.stubGlobal('fetch', fetcher.fn)
    const view = renderPage()
    await screen.findByDisplayValue('Original Name')
    fireEvent.change(screen.getByDisplayValue('Original Name'), {
      target: { value: 'My Edited Name' },
    })
    openMarketReference()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Top Losers' }))
    fireEvent.click(screen.getByRole('button', { name: /Top Losers/ }))
    await screen.findByText('BTC_USDT')
    const defaultBefore = fetcher.urls.filter((u) => u.url.includes('default-config')).length
    const writeBefore = fetcher.urls.filter((u) => u.method !== 'GET').length
    const refBefore = vi.mocked(dataApi.getMarketReference).mock.calls.length

    h.language = 'zh'
    view.rerender(
      <ConfirmDialogProvider>
        <StrategyStudioPage />
      </ConfirmDialogProvider>
    )
    expect(queryDirtyIndicator()).toBeInTheDocument()
    expect(screen.getByDisplayValue('My Edited Name')).toBeInTheDocument()
    const expectedChecked = [true, true, ...Array(10).fill(false)]
    expect(checkedRefStates()).toEqual(expectedChecked)
    expect(screen.getByText('跌幅榜').closest('button')).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('BTC_USDT')).toBeInTheDocument()
    expect(fetcher.urls.filter((u) => u.url.includes('default-config'))).toHaveLength(defaultBefore)
    expect(fetcher.urls.filter((u) => u.method !== 'GET')).toHaveLength(writeBefore)
    expect(vi.mocked(dataApi.getMarketReference).mock.calls.length).toBe(refBefore)

    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(fetcher.puts).toHaveLength(1))
    expect((fetcher.puts[0].config as { language: string }).language).toBe('en')
    expect(fetcher.puts[0].name).toBe('My Edited Name')
    expect(fetcher.puts[0].expected_version).toBe(7)
    expect((fetcher.puts[0].config as { market_reference: string[] }).market_reference).toEqual(['gainers', 'losers'])
  })

  it('keeps dirty name and config edits across window focus background refetch', async () => {
    const s = userStrategyWith({
      name: 'Original Name',
      version: 7,
      config: {
        ...cloneJson(baseConfig),
        language: 'en',
        market_reference: ['gainers'],
      },
    })
    const fetcher = trackedFetch([s])
    vi.stubGlobal('fetch', fetcher.fn)
    renderPage()
    await screen.findByDisplayValue('Original Name')
    fireEvent.change(screen.getByDisplayValue('Original Name'), {
      target: { value: 'My Edited Name' },
    })
    openMarketReference()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Top Losers' }))
    const listGetsBefore = fetcher.urls.filter(
      (u) => u.url.endsWith('/api/strategies') && u.method === 'GET'
    ).length
    fireEvent(window, new Event('focus'))
    await waitFor(() =>
      expect(
        fetcher.urls.filter(
          (u) => u.url.endsWith('/api/strategies') && u.method === 'GET'
        ).length
      ).toBeGreaterThan(listGetsBefore)
    )
    await screen.findByDisplayValue('My Edited Name')
    expect(screen.getByDisplayValue('My Edited Name')).toBeInTheDocument()
    expect(queryDirtyIndicator()).toBeInTheDocument()
    expect(checkedRefStates()).toEqual([
      true,
      true,
      ...Array(10).fill(false),
    ])
  })

  it('explicit strategy language Select sets config.language only on user choice', async () => {
    const s = userStrategyWith({
      name: 'Original Name',
      version: 3,
      config: { ...cloneJson(baseConfig), language: 'en' },
    })
    const fetcher = trackedFetch([s])
    vi.stubGlobal('fetch', fetcher.fn)
    const view = renderPage()
    await screen.findByDisplayValue('Original Name')
    expect(queryDirtyIndicator()).toBeNull()
    fireEvent.click(
      screen.getByRole('combobox', { name: 'Strategy language' })
    )
    const listbox = await screen.findByRole('listbox')
    fireEvent.click(within(listbox).getByRole('option', { name: '中文' }))
    await waitFor(() =>
      expect(
        screen.getByRole('combobox', { name: 'Strategy language' })
      ).toHaveTextContent('中文')
    )
    expect(queryDirtyIndicator()).toBeInTheDocument()

    h.language = 'zh'
    view.rerender(
      <ConfirmDialogProvider>
        <StrategyStudioPage />
      </ConfirmDialogProvider>
    )
    expect(
      screen.getByRole('combobox', { name: '策略语言' })
    ).toHaveTextContent('中文')
    expect(queryDirtyIndicator()).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(fetcher.puts).toHaveLength(1))
    expect((fetcher.puts[0].config as { language: string }).language).toBe('zh')
    expect(fetcher.puts[0].expected_version).toBe(3)
  })
})

describe('StrategyStudioPage AC-05 import and read-only built-ins', () => {
  it('exposes keyboard-accessible import button and imports file preserving config.language', async () => {
    const fetcher = trackedFetch([userStrategyWith()])
    vi.stubGlobal('fetch', fetcher.fn)
    const { container } = renderPage()
    await screen.findByDisplayValue('My Custom Strategy')
    expect(
      screen.getByRole('button', { name: /Import Strategy/ })
    ).toBeInTheDocument()
    const input = container.querySelector(
      'input[type="file"]'
    ) as HTMLInputElement
    const fileConfig = { ...cloneJson(baseConfig), language: 'en' }
    const mockFile = {
      name: 'import.json',
      text: async () =>
        JSON.stringify({ name: 'Imported EN', description: 'd', config: fileConfig }),
    } as unknown as File
    fireEvent.change(input, { target: { files: [mockFile] } })
    await waitFor(() => expect(fetcher.posts).toHaveLength(1))
    expect(fetcher.posts[0].body.config).toMatchObject({ language: 'en' })
    expect(String(fetcher.posts[0].body.name)).toContain('Imported EN')
  })

  it('rejects invalid {} import with error notification and zero POST', async () => {
    const fetcher = trackedFetch([userStrategyWith()])
    vi.stubGlobal('fetch', fetcher.fn)
    const { container } = renderPage()
    await screen.findByDisplayValue('My Custom Strategy')
    const input = container.querySelector(
      'input[type="file"]'
    ) as HTMLInputElement
    fireEvent.change(input, {
      target: {
        files: [{ name: 'bad.json', text: async () => '{}' } as unknown as File],
      },
    })
    await waitFor(() => expect(vi.mocked(toast.error)).toHaveBeenCalled())
    expect(fetcher.posts).toHaveLength(0)
  })

  it('keeps built-in template fully read-only and clean on UI language switch', async () => {
    const builtin = {
      ...cloneJson(builtInStrategy),
      version: 3,
      config: { ...cloneJson(baseConfig), language: 'en' },
    }
    const fetcher = trackedFetch([builtin])
    vi.stubGlobal('fetch', fetcher.fn)
    const view = renderPage()
    await screen.findByDisplayValue('System Built-in')
    openMarketReference()
    const defaultBefore = fetcher.urls.filter((u) =>
      u.url.includes('default-config')
    ).length
    expect(screen.getByDisplayValue('System Built-in')).toBeDisabled()
    expect(screen.getByRole('combobox', { name: 'Strategy language' })).toBeDisabled()
    expect(screen.queryByRole('button', { name: /^Save$/ })).toBeNull()
    expect(screen.queryByText('Active')).toBeNull()
    expect(screen.queryByRole('button', { name: /Activate/i })).toBeNull()

    h.language = 'zh'
    view.rerender(
      <ConfirmDialogProvider>
        <StrategyStudioPage />
      </ConfirmDialogProvider>
    )
    expect(queryDirtyIndicator()).toBeNull()
    expect(screen.queryByRole('button', { name: '保存' })).toBeNull()
    expect(screen.getByText('系统内置模板')).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: '策略语言' })).toBeDisabled()
    expect(screen.getByRole('combobox', { name: '策略语言' })).toHaveTextContent('English')
    expect(fetcher.urls.filter((u) => u.url.includes('default-config'))).toHaveLength(defaultBefore)
    expect(fetcher.puts).toHaveLength(0)
  })
})

describe('StrategyStudioPage AC-05 shared save confirmation and running version isolation', () => {
  it('lists bound names, cancel keeps dirty with 0 PUT, confirm sends 1 PUT expected_version=version and keeps running versions', async () => {
    const affected = [
      { id: 't1', name: 'Alpha', running_version: 1, pending: false, can_start: true, reasons: [] },
      { id: 't2', name: 'Beta', running_version: 2, pending: false, can_start: true, reasons: [] },
    ]
    const shared = userStrategyWith({
      id: 'strat-shared',
      name: 'Shared Strat',
      version: 3,
      affected_traders: affected,
      config: { ...cloneJson(baseConfig), language: 'en' },
    })
    const fetcher = trackedFetch([shared])
    vi.stubGlobal('fetch', fetcher.fn)
    renderPage()
    await screen.findByDisplayValue('Shared Strat')
    const notice = screen.getByTestId('shared-strategy-notice')
    expect(notice).toHaveTextContent('Alpha')
    expect(notice).toHaveTextContent('Beta')
    expect(notice.textContent).not.toContain('t1')

    fireEvent.change(screen.getByDisplayValue('Shared Strat'), {
      target: { value: 'Shared Edited' },
    })
    const saveBtn = screen.getByRole('button', { name: 'Save' })
    fireEvent.click(saveBtn)
    fireEvent.click(saveBtn)
    const dialog = await screen.findByRole('alertdialog')
    expect(screen.getAllByRole('alertdialog')).toHaveLength(1)
    expect(fetcher.puts).toHaveLength(0)
    expect(dialog.textContent).toContain('Alpha')
    expect(dialog.textContent).toContain('Beta')
    expect(dialog.textContent).toContain('4')
    expect(dialog.textContent).toMatch(/running/i)

    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(fetcher.puts).toHaveLength(0)
    expect(queryDirtyIndicator()).toBeInTheDocument()
    expect(screen.getByDisplayValue('Shared Edited')).toBeInTheDocument()

    fetcher.setList([
      {
        ...shared,
        version: 4,
        affected_traders: [
          { ...affected[0], pending: true },
          { ...affected[1], pending: true },
        ],
      },
    ])
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    const secondDialog = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(secondDialog).getByRole('button', { name: 'Save' })
    )
    await waitFor(() => expect(fetcher.puts).toHaveLength(1))
    expect(fetcher.puts[0].expected_version).toBe(3)
    expect(fetcher.puts[0].name).toBe('Shared Edited')
    expect(
      await screen.findByText('Saved. Alpha keeps running v1; the next explicit start would use v4.')
    ).toBeInTheDocument()
    expect(screen.getByText('Saved. Beta keeps running v2; the next explicit start would use v4.')).toBeInTheDocument()
    expect(fetcher.traderWrites).toHaveLength(0)
    expect(fetcher.puts).toHaveLength(1)
  })
})
