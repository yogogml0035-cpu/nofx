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
      traders: [],
      total_equity: 0,
      total_pnl: 0,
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
