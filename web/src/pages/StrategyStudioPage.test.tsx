import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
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
    user: { email: 'owner@example.test' },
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
  // Simulate a stale legacy field to ensure the UI ignores is_active completely.
  is_active: true,
  is_default: false,
  config: baseConfig,
  created_at: '2026-12-22T00:00:00Z',
  updated_at: '2026-12-23T00:00:00Z',
}

function mockFetchHandlers(options?: {
  strategies?: unknown[]
  traders?: unknown[]
  onDelete?: (url: string) => void
}) {
  let strategies = [...(options?.strategies ?? [builtInStrategy, userStrategy])]
  const traders = options?.traders ?? []

  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = (init?.method || 'GET').toUpperCase()

    if (url.endsWith('/api/strategies') && method === 'GET') {
      return new Response(JSON.stringify({ strategies }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
    }
    if (url.endsWith('/api/models') && method === 'GET') {
      return new Response(JSON.stringify([]), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
    }
    if (url.endsWith('/api/my-traders') && method === 'GET') {
      return new Response(JSON.stringify(traders), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
    }
    if (url.includes('/api/strategies/') && method === 'DELETE') {
      options?.onDelete?.(url)
      const id = url.split('/api/strategies/')[1]
      strategies = strategies.filter((s: any) => s.id !== id)
      return new Response(JSON.stringify({ message: 'Strategy deleted' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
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

describe('StrategyStudioPage – global is_active removal', () => {
  it('renders no Activate button or Active badge and labels built-in templates clearly', async () => {
    const fetchMock = mockFetchHandlers()
    vi.stubGlobal('fetch', fetchMock)

    renderPage()

    await waitFor(() => {
      expect(screen.getByText('My Custom Strategy')).toBeInTheDocument()
    })

    // Initial selection prefers the first user strategy over the built-in template.
    expect(
      (screen.getByDisplayValue('My Custom Strategy') as HTMLInputElement).value
    ).toBe('My Custom Strategy')

    // No Activate button or Active badge anywhere.
    expect(screen.queryByRole('button', { name: /Activate/i })).toBeNull()
    expect(screen.queryByText('Active')).toBeNull()

    // Built-in template badge is clearly shown.
    expect(screen.getByText('Built-in Template')).toBeInTheDocument()

    // Switch to built-in template: still no Activate button, and name input is disabled.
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
    // Only the non-default strategy has a Delete button; built-in template has none.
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
