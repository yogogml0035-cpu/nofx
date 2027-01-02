import { beforeEach, describe, expect, it, vi } from 'vitest'
import { dataApi } from './data'
import { httpClient } from '../httpClient'

vi.mock('../httpClient', () => ({
  httpClient: {
    get: vi.fn(),
    request: vi.fn(),
  },
}))

const reference = {
  key: 'gainers',
  source: 'gate.futures.tickers',
  as_of: '2026-12-27T10:00:00Z',
  status: 'ok',
  items: [
    {
      contract: 'BTC_USDT',
      name: 'BTC',
      change_24h_pct: 5.2,
      mark_price: 65000,
      volume_24h: 123456,
      funding_rate: 0.0001,
    },
  ],
  extras: {
    excluded: {
      source: 'gate.futures.tickers',
      as_of: '2026-12-27T10:00:00Z',
      status: 'ok',
      items: [{ contract: 'BAD_USDT', reason: 'invalid_change' }],
    },
  },
}

describe('data API market reference detail', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('fetches one reference detail through the read-only GET route', async () => {
    vi.mocked(httpClient.get).mockResolvedValue({
      success: true,
      data: reference,
    })

    const result = await dataApi.getMarketReference('gainers')

    expect(httpClient.get).toHaveBeenCalledWith(
      '/api/market/references/gainers'
    )
    expect(result).toEqual(reference)
  })

  it('throws when the detail request fails', async () => {
    vi.mocked(httpClient.get).mockResolvedValue({
      success: false,
      message: 'unauthorized',
    })

    await expect(dataApi.getMarketReference('gainers')).rejects.toThrow(
      'Failed to fetch market reference'
    )
  })
})

describe('data API strict trader_id contract', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('passes full trader_id in query string for status, account and positions', async () => {
    vi.mocked(httpClient.request).mockResolvedValue({
      success: true,
      data: { trader_id: 'full-trader-id-1' },
    } as never)

    await dataApi.getStatus('full-trader-id-1', true)
    await dataApi.getAccount('full-trader-id-1', true)
    await dataApi.getPositions('full-trader-id-1', true)

    expect(httpClient.request).toHaveBeenNthCalledWith(
      1,
      '/api/status?trader_id=full-trader-id-1',
      { silent: true }
    )
    expect(httpClient.request).toHaveBeenNthCalledWith(
      2,
      '/api/account?trader_id=full-trader-id-1',
      { silent: true }
    )
    expect(httpClient.request).toHaveBeenNthCalledWith(
      3,
      '/api/positions?trader_id=full-trader-id-1',
      { silent: true }
    )
  })

  it('refuses to issue requests without a non-empty trader_id so backend cannot fall back', async () => {
    await expect(dataApi.getStatus()).rejects.toThrow('trader_id is required')
    await expect(dataApi.getStatus('')).rejects.toThrow('trader_id is required')
    await expect(dataApi.getPositions()).rejects.toThrow('trader_id is required')
    await expect(dataApi.getPositions('')).rejects.toThrow('trader_id is required')
    await expect(dataApi.getAccount()).rejects.toThrow('trader_id is required')
    await expect(dataApi.getAccount('')).rejects.toThrow('trader_id is required')
    await expect(dataApi.getDecisions('')).rejects.toThrow('trader_id is required')
    await expect(dataApi.getLatestDecisions()).rejects.toThrow(
      'trader_id is required'
    )
    expect(httpClient.request).not.toHaveBeenCalled()
    expect(httpClient.get).not.toHaveBeenCalled()
  })
})

describe('data API decision market reference audit', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('returns the frozen audit of a decision as the backend wrote it', async () => {
    const audit = {
      selection: ['gainers', 'btc_news'],
      strategy_version: 7,
      collected_at: '2026-12-27T10:00:00Z',
      summary_hash: 'abc123',
      summary_text: '## Market Reference\n- Gainers: #14 ETHUSDT +1.20% [candidate]\n',
      items: { gainers: { status: 'ok', ranks: { ETHUSDT: 14 } } },
      tokens: 321,
      request_status: 'sent',
      receipt: 'ok',
    }
    vi.mocked(httpClient.get).mockResolvedValue({
      success: true,
      data: [{ cycle_number: 1, market_reference: audit, success: true }],
    })

    const result = await dataApi.getDecisions('trader-1')

    expect(httpClient.get).toHaveBeenCalledWith(
      '/api/decisions?trader_id=trader-1'
    )
    expect(result[0].market_reference).toEqual(audit)
    expect(result[0].market_reference?.request_status).toBe('sent')
  })
})
