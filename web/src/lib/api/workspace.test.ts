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

function batchPayload(revision: number, net: string) {
  return {
    from: '2026-12-22T00:00:00Z',
    to: '2026-12-29T00:00:00Z',
    hours: 168,
    revision,
    count: 1,
    complete: true,
    known_subtotal: net,
    pending_review: false,
    gaps: [],
    traders: {
      'trader-1': {
        trader_id: 'trader-1',
        trader_name: 'Alpha',
        exchange_id: 'ex-1',
        exchange_name: 'Gate（main）',
        shared_account: false,
        complete: true,
        amount_known: true,
        state: 'known',
        net,
        known_subtotal: net,
        start: '2026-12-22T00:00:00Z',
        end: '2026-12-29T00:00:00Z',
        gaps: [],
        segments: [],
      },
    },
  }
}

describe('workspace API client', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('does not expose the retired legacy equity-history client', () => {
    expect('getEquityHistory' in api).toBe(false)
  })

  it('fetches the revisioned contribution summary contract', async () => {
    const payload = {
      from: '2026-12-22T00:00:00Z',
      to: '2026-12-29T00:00:00Z',
      hours: 168,
      revision: 3,
      account_coverage: {
        covered: 1,
        total: 1,
        account_count: 1,
        coverage: '1/1',
        cold_start_fallback: false,
        unverified: 0,
      },
      trader_contribution: {
        present: true,
        complete: true,
        amount_known: true,
        state: 'known',
        net: '0.24',
        known_subtotal: '0.24',
        gaps: [],
      },
      known_unattributed: {
        present: false,
        complete: true,
        amount_known: true,
        state: 'known_zero',
        net: '0',
        known_subtotal: '0',
        gaps: [],
      },
      manual_only: {
        present: false,
        complete: true,
        amount_known: true,
        state: 'known_zero',
        net: '0',
        known_subtotal: '0',
        gaps: [],
      },
      manual_independent: {
        present: false,
        complete: true,
        amount_known: true,
        state: 'known_zero',
        net: '0',
        known_subtotal: '0',
        gaps: [],
      },
      completeness: {
        complete: true,
        known_subtotal: '0.24',
        pending_review: false,
        gaps: [],
      },
      conservation: [],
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
          present: true,
          amount_known: true,
          state: 'known',
          net: '0.24',
          known_subtotal: '0.24',
          complete: true,
          pending_review: false,
          gaps: [],
          position_count: 0,
          safe_mode: false,
          open_blocked: false,
        },
      ],
      total_equity: 107.51,
      total_pnl: 0.24,
      equity_available: true,
      account_count: 1,
      running_count: 0,
      total_positions: 0,
      managed_position_count: 0,
      manual_position_count: 0,
      pending_position_count: 0,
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
    expect(result.revision).toBe(3)
    expect(result.account_coverage.coverage).toBe('1/1')
    expect(result.traders[0].net).toBe('0.24')
    expect(result.traders[0].shared_account).toBe(true)
  })

  it('posts contribution batch requests with to and revision', async () => {
    const payload = batchPayload(3, '0.24')
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: payload,
    })

    const result = await api.getWorkspaceEquityHistoryBatch(
      ['trader-1'],
      168,
      '2026-12-29T00:00:00Z',
      3
    )

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/workspace/equity-history-batch',
      {
        trader_ids: ['trader-1'],
        hours: 168,
        to: '2026-12-29T00:00:00Z',
        revision: 3,
      }
    )
    expect(result).toEqual(payload)
  })

  it('omits empty trader_ids so the backend returns all owned traders', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: batchPayload(0, '0'),
    })

    await api.getWorkspaceEquityHistoryBatch([], 24)

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/workspace/equity-history-batch',
      { hours: 24 }
    )
  })

  it('re-fetches the complete new revision after 409 without splicing', async () => {
    vi.mocked(httpClient.post)
      .mockResolvedValueOnce({
        success: false,
        statusCode: 409,
        details: {
          code: 'WORKSPACE_REVISION_STALE',
          revision: 8,
        },
      })
      .mockResolvedValueOnce({
        success: true,
        data: batchPayload(8, '5'),
      })

    const result = await api.getWorkspaceEquityHistoryBatch(
      ['trader-1'],
      168,
      '2026-12-29T00:00:00Z',
      3
    )

    expect(httpClient.post).toHaveBeenCalledTimes(2)
    expect(httpClient.post).toHaveBeenNthCalledWith(
      1,
      '/api/workspace/equity-history-batch',
      {
        trader_ids: ['trader-1'],
        hours: 168,
        to: '2026-12-29T00:00:00Z',
        revision: 3,
      }
    )
    expect(httpClient.post).toHaveBeenNthCalledWith(
      2,
      '/api/workspace/equity-history-batch',
      {
        trader_ids: ['trader-1'],
        hours: 168,
        to: '2026-12-29T00:00:00Z',
        revision: 8,
      }
    )
    expect(result).toEqual(batchPayload(8, '5'))
    expect(result.traders['trader-1'].net).toBe('5')
  })

  it('fetches workspace recovery and returns null on 404 while throwing on server errors', async () => {
    const payload = {
      status: 'restricted',
      restricted_count: 1,
      failed_count: 0,
      conflict_count: 1,
      pending_count: 0,
      items: [],
      conflicts: [
        {
          account_key: 'acct-a',
          exchange_name: 'Gate',
          conflict_kind: 'multiple_desired_running',
          reason: 'two traders marked running',
          autonomous_writes_paused: true,
          candidates: [
            {
              trader_id: 'tr-a',
              trader_name: 'Alpha',
              desired_state: 'running',
              runtime_status: 'restricted',
              run_strategy_version: 2,
            },
            {
              trader_id: 'tr-b',
              trader_name: 'Bravo',
              desired_state: 'running',
              runtime_status: 'restricted',
              run_strategy_version: 1,
            },
          ],
        },
      ],
    }

    vi.mocked(httpClient.request).mockResolvedValueOnce({
      success: true,
      data: payload,
    })
    expect(await api.getWorkspaceRecovery(true)).toEqual(payload)
    expect(httpClient.request).toHaveBeenCalledWith('/api/workspace/recovery', {
      silent: true,
    })

    vi.mocked(httpClient.request).mockResolvedValueOnce({
      success: false,
      statusCode: 404,
      message: 'not found',
    })
    expect(await api.getWorkspaceRecovery(true)).toBeNull()

    vi.mocked(httpClient.request).mockResolvedValueOnce({
      success: false,
      statusCode: 500,
      message: 'boom',
    })
    await expect(api.getWorkspaceRecovery(true)).rejects.toThrow('boom')
  })

  it('posts explicit conflict resolution selection to the ticket 31 recovery endpoint', async () => {
    const req = {
      account_key: 'acct-a',
      keep_trader_id: 'tr-a',
      stop_trader_ids: ['tr-b'],
      request_id: 'req-resolve-1',
    }
    const resp = {
      account_key: 'acct-a',
      kept_trader_id: 'tr-a',
      stopped_trader_ids: ['tr-b'],
      status: 'recovering',
    }
    vi.mocked(httpClient.post).mockResolvedValueOnce({
      success: true,
      data: resp,
    })

    expect(await api.resolveWorkspaceRecoveryConflict(req)).toEqual(resp)
    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/workspace/recovery/conflicts/resolve',
      req
    )
  })
})
