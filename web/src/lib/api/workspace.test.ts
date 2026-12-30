import { beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from './index'
import { httpClient } from '../httpClient'

vi.mock('../httpClient', () => ({
  ApiError: class ApiError extends Error {},
  httpClient: {
    request: vi.fn(),
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

describe('workspace API client', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('fetches authenticated workspace summary from /api/workspace/summary', async () => {
    const payload = {
      traders: [
        {
          trader_id: 'tr-1',
          trader_name: 'Alpha',
          is_running: false,
          ai_model: 'deepseek',
          exchange_id: 'ex-1',
          exchange_name: 'Gate（sub）',
          shared_account: true,
          strategy_id: 's-1',
          strategy_name: 'Momentum',
          total_equity: 107.51,
          total_pnl: 0.24,
          total_pnl_pct: 0.22,
          position_count: 0,
          margin_used_pct: 0,
          safe_mode: false,
          open_blocked: false,
          snapshot_available: true,
          last_updated_at: null,
        },
      ],
      total_equity: 107.51,
      total_pnl: 0.24,
      equity_available: true,
      account_count: 1,
      running_count: 0,
      total_positions: 0,
      alert_count: 0,
      positions: [],
    }
    vi.mocked(httpClient.request).mockResolvedValue({
      success: true,
      data: payload,
    })

    const result = await api.getWorkspaceSummary(true)

    expect(httpClient.request).toHaveBeenCalledWith('/api/workspace/summary', {
      silent: true,
    })
    expect(result).toEqual(payload)
    expect(result.account_count).toBe(1)
    expect(result.equity_available).toBe(true)
    expect(result.traders[0].exchange_name).toBe('Gate（sub）')
    expect(result.traders[0].shared_account).toBe(true)
  })

  it('posts batch equity history to /api/workspace/equity-history-batch', async () => {
    const payload = {
      histories: { 'trader-1': [] },
      count: 1,
      hours: 0,
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: payload,
    })

    const result = await api.getWorkspaceEquityHistoryBatch(['trader-1'], 0)

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/workspace/equity-history-batch',
      { trader_ids: ['trader-1'], hours: 0 }
    )
    expect(result).toEqual(payload)
  })

  it('omits empty trader_ids so backend returns all owned traders', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: { histories: {}, count: 0, hours: 24 },
    })

    await api.getWorkspaceEquityHistoryBatch([], 24)

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/workspace/equity-history-batch',
      { hours: 24 }
    )
  })
})
