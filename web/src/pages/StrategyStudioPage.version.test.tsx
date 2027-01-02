import '@/components/ui/test-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StrategyStudioPage } from './StrategyStudioPage'
import { ConfirmDialogProvider } from '../components/common/ConfirmDialog'
import type { MarketReference, Strategy, StrategyConfig } from '../types'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  toastSuccess: vi.fn(),
  toastWarning: vi.fn(),
  toastError: vi.fn(),
}))

vi.mock('sonner', () => ({
  toast: {
    success: (...args: unknown[]) => h.toastSuccess(...args),
    warning: (...args: unknown[]) => h.toastWarning(...args),
    error: (...args: unknown[]) => h.toastError(...args),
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

const config: StrategyConfig = {
  schema_version: 2,
  strategy_type: 'ai_trading',
  language: 'en',
  market_reference: [],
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
      enable_funding_rate: false,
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

const pendingStrategy: Strategy = {
  id: 'strat-shared',
  name: 'Shared',
  description: '',
  is_default: false,
  config,
  version: 2,
  affected_traders: [
    {
      id: 'trader-short',
      name: 'Short-term',
      running_version: 1,
      pending: true,
      can_start: true,
      reasons: [],
    },
  ],
  created_at: '2026-12-27T00:00:00Z',
  updated_at: '2026-12-27T00:00:00Z',
}

const reference: MarketReference = {
  key: 'gainers',
  source: 'gate.futures.tickers',
  as_of: null,
  status: 'unknown',
  items: [],
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

const putBodies: any[] = []

function mockFetch(
  options: { onSave?: () => Response; list?: Strategy[] } = {}
) {
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = (init?.method || 'GET').toUpperCase()
    if (url.endsWith('/api/strategies') && method === 'GET') {
      return jsonResponse({ strategies: options.list ?? [pendingStrategy] })
    }
    if (url.includes('/api/strategies/default-config') && method === 'GET') {
      return jsonResponse(config)
    }
    if (url.includes('/api/strategies/') && method === 'PUT') {
      putBodies.push(init?.body ? JSON.parse(String(init.body)) : {})
      return options.onSave?.() ?? jsonResponse({ message: 'ok', version: 3 })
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

beforeEach(() => {
  vi.clearAllMocks()
  putBodies.length = 0
  h.language = 'en'
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('StrategyStudioPage strategy version', () => {
  it('shows the same pending hint the server reports for the strategy', async () => {
    vi.stubGlobal('fetch', mockFetch())
    renderPage()
    expect(
      await screen.findByText(
        'Saved. Short-term keeps running v1; the next explicit start would use v2.'
      )
    ).toBeTruthy()
  })

  it('saves with the loaded version as the expectation', async () => {
    vi.stubGlobal('fetch', mockFetch())
    renderPage()
    await screen.findByDisplayValue('Shared')
    fireEvent.change(screen.getByDisplayValue('Shared'), {
      target: { value: 'Shared renamed' },
    })
    fireEvent.click(screen.getByRole('button', { name: /save/i }))
    await waitFor(() => expect(putBodies).toHaveLength(1))
    expect(putBodies[0].expected_version).toBe(2)
    expect(putBodies[0].name).toBe('Shared renamed')
  })

  it('asks for a reload instead of overwriting when the page is stale', async () => {
    vi.stubGlobal(
      'fetch',
      mockFetch({
        onSave: () =>
          jsonResponse(
            {
              error: 'Strategy was saved by someone else; reload before saving',
              code: 'STRATEGY_VERSION_CONFLICT',
              error_key: 'STRATEGY_VERSION_CONFLICT',
              current_version: 4,
            },
            409
          ),
      })
    )
    renderPage()
    await screen.findByDisplayValue('Shared')
    fireEvent.change(screen.getByDisplayValue('Shared'), {
      target: { value: 'Stale edit' },
    })
    fireEvent.click(screen.getByRole('button', { name: /save/i }))
    expect(
      await screen.findByText(
        'This strategy was saved elsewhere. The latest version has been reloaded; review it and save again.'
      )
    ).toBeTruthy()
    expect(h.toastSuccess).not.toHaveBeenCalled()
  })
})

describe('C8 version conflict truthful reload and reviewed retry', () => {
  it('reloads server winner, clears dirty, never blind retries, then saves reviewed edit with new version', async () => {
    const v2: Strategy = { ...pendingStrategy, name: 'Shared v2', version: 2 }
    const v4: Strategy = {
      ...pendingStrategy,
      name: 'Concurrent Save v4',
      version: 4,
      affected_traders: [],
    }
    let serverList: Strategy[] = [v2]
    let putCount = 0
    const bodies: Array<Record<string, unknown>> = []
    const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const method = (init?.method || 'GET').toUpperCase()
      if (url.endsWith('/api/strategies') && method === 'GET') {
        return jsonResponse({ strategies: serverList })
      }
      if (url.includes('/api/strategies/') && method === 'PUT') {
        putCount += 1
        const body = JSON.parse(String(init?.body || '{}'))
        bodies.push(body)
        if (putCount === 1) {
          serverList = [v4]
          return jsonResponse(
            { error: 'conflict', code: 'STRATEGY_VERSION_CONFLICT', current_version: 4 },
            409
          )
        }
        serverList = [{ ...v4, name: String(body.name), version: 5 }]
        return jsonResponse({ message: 'ok', version: 5, affected_traders: [] })
      }
      return jsonResponse({}, 404)
    })
    vi.stubGlobal('fetch', fn)
    renderPage()
    await screen.findByDisplayValue('Shared v2')
    fireEvent.change(screen.getByDisplayValue('Shared v2'), {
      target: { value: 'Stale local edit' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(
      await screen.findByText(
        'This strategy was saved elsewhere. The latest version has been reloaded; review it and save again.'
      )
    ).toBeInTheDocument()
    await screen.findByDisplayValue('Concurrent Save v4')
    expect(screen.queryByDisplayValue('Stale local edit')).toBeNull()
    expect(screen.queryByText(/●\s*Unsaved/)).toBeNull()
    const disabledSave = screen.getByRole('button', { name: 'Save' })
    expect(disabledSave).toBeDisabled()
    fireEvent.click(disabledSave)
    await waitFor(() => expect(putCount).toBe(1))

    fireEvent.change(screen.getByDisplayValue('Concurrent Save v4'), {
      target: { value: 'Reviewed edit' },
    })
    const enabledSave = screen.getByRole('button', { name: 'Save' })
    expect(enabledSave).toBeEnabled()
    fireEvent.click(enabledSave)
    await waitFor(() => expect(putCount).toBe(2))
    expect(bodies[1].expected_version).toBe(4)
    expect(bodies[1].name).toBe('Reviewed edit')
    expect(h.toastSuccess).toHaveBeenCalledTimes(1)
  })
})
