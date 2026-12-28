import { beforeEach, describe, expect, it, vi } from 'vitest'
import { traderApi, isStateChangedError } from './traders'
import { httpClient } from '../httpClient'

vi.mock('../httpClient', () => ({
  ApiError: class ApiError extends Error {
    errorKey?: string
    errorParams?: Record<string, string>
    statusCode?: number
    details?: unknown
    constructor(
      message: string,
      errorKey?: string,
      errorParams?: Record<string, string>,
      statusCode?: number,
      details?: unknown
    ) {
      super(message)
      this.name = 'ApiError'
      this.errorKey = errorKey
      this.errorParams = errorParams
      this.statusCode = statusCode
      this.details = details
    }
  },
  httpClient: {
    request: vi.fn(),
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

// 运行状态契约：列表、启动和停止都携带 desired_state / runtime_status /
// reason / run_id，兼容字段 is_running 由它们派生。
describe('trader runtime state contract', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('passes the runtime state through the trader list', async () => {
    const trader = {
      trader_id: 'tr-1',
      trader_name: 'Alpha',
      ai_model: 'deepseek',
      is_running: false,
      desired_state: 'running',
      runtime_status: 'restricted',
      reason: 'multiple_desired_running',
      run_id: 3,
      run_strategy_id: 'strategy-1',
    }
    vi.mocked(httpClient.request).mockResolvedValue({
      success: true,
      data: [trader],
    })

    const result = await traderApi.getTraders()

    expect(result[0]).toMatchObject({
      desired_state: 'running',
      runtime_status: 'restricted',
      reason: 'multiple_desired_running',
      run_id: 3,
      run_strategy_id: 'strategy-1',
      is_running: false,
    })
  })

  it('returns the batch a start opens', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: {
        message: 'Trader started',
        desired_state: 'running',
        runtime_status: 'running',
        reason: '',
        run_id: 1,
        run_strategy_id: 'strategy-1',
        is_running: true,
      },
    })

    const result = await traderApi.startTrader('tr-1')

    expect(result).toMatchObject({
      desired_state: 'running',
      runtime_status: 'running',
      reason: '',
      run_id: 1,
      is_running: true,
    })
  })

  it('returns the reason a stop records', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: {
        message: 'Trader stopped',
        desired_state: 'stopped',
        runtime_status: 'stopped',
        reason: 'manual_stop',
        run_id: 1,
        is_running: false,
      },
    })

    const result = await traderApi.stopTrader('tr-1')

    expect(result).toMatchObject({
      desired_state: 'stopped',
      runtime_status: 'stopped',
      reason: 'manual_stop',
      run_id: 1,
      is_running: false,
    })
  })
})

describe('trader handover and position management contract', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('fetches start context for a trader', async () => {
    const payload = {
      trader_id: 'tr-1',
      context_id: 'ctx-1',
      request_id: 'req-1',
      created_at: 1000,
      expires_at: 61000,
      valid_for_seconds: 60,
      strategy: { id: 'strat-1', version: 2 },
      positions: [
        {
          lifecycle_id: 'lc-btc',
          symbol: 'BTCUSDT',
          contract: 'BTCUSDT',
          side: 'long',
          quantity: 0.1,
          entry_price: 50000,
          mark_price: 50100,
          mark_time: 1000,
          origin: 'external',
          protection: {
            status: 'tp_only',
            stop_loss: 0,
            take_profit: 55000,
            coverage_valid: false,
            readable: true,
            reason: 'missing stop loss',
          },
          pending_orders: [],
          permissions: { visible: true, manage: false, add_risk: true },
          restriction: { type: '', until: 0, active: false },
          handover: {
            candidate: true,
            default: '',
            choices: ['add_protection', 'close', 'manual_only'],
          },
          exposure_known: true,
          conflict_pending: false,
          worst_case_exposure: 5010,
        },
      ],
      risk: {
        exposure_known: true,
        add_risk_allowed: true,
        position_notional: 5010,
        pending_worst_case_notional: 0,
        total_notional: 5010,
        by_symbol: { BTCUSDT: 5010 },
      },
      decisions_required: true,
      account: {
        account_key: 'gate:9001',
        exposure_known: true,
        position_notional: 5010,
        pending_worst_case_notional: 0,
        total_notional: 5010,
        by_symbol: { BTCUSDT: 5010 },
      },
    }
    vi.mocked(httpClient.request).mockResolvedValue({
      success: true,
      data: payload,
    })

    const result = await traderApi.getStartContext('tr-1', true)

    expect(httpClient.request).toHaveBeenCalledWith(
      '/api/traders/tr-1/start-context',
      { silent: true }
    )
    expect(result).toEqual(payload)
  })

  it('sends context_id and decisions[] on start confirmation and preserves 409 STATE_CHANGED details', async () => {
    const confirmBody = {
      request_id: 'req-confirm',
      context_id: 'ctx-1',
      decisions: [
        { lifecycle_id: 'lc-btc', choice: 'add_protection' as const, stop_loss: 49000 },
      ],
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: false,
      message: 'The account changed since the start context was reviewed',
      errorKey: 'STATE_CHANGED',
      statusCode: 409,
      details: {
        error: 'The account changed since the start context was reviewed',
        code: 'STATE_CHANGED',
        error_key: 'STATE_CHANGED',
        reason: 'protection_changed',
        context_id: 'ctx-1',
      },
    })

    let caught: unknown
    try {
      await traderApi.startTrader('tr-1', confirmBody)
    } catch (err) {
      caught = err
    }

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/traders/tr-1/start',
      confirmBody
    )
    expect(isStateChangedError(caught)).toEqual({
      reason: 'protection_changed',
      contextId: 'ctx-1',
      message: 'The account changed since the start context was reviewed',
    })
  })

  it('omits body on legacy startTrader call', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: { message: 'Trader started' },
    })

    await traderApi.startTrader('tr-1')

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/traders/tr-1/start',
      undefined
    )
  })

  it('posts position management changes with encoded lifecycle id and preserves 409 details', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: {
        lifecycle_id: 'acct:BTCUSDT:long:100',
        trader_id: 'tr-1',
        restriction: 'no_touch',
        restriction_until: 1760003600000,
        revision: 4,
        active: true,
      },
    })

    const result = await traderApi.updatePositionManagement(
      'tr-1',
      'acct:BTCUSDT:long:100',
      {
        request_id: 'req-mgmt',
        restriction: 'no_touch',
        until: 1760003600000,
        expected_revision: 3,
      }
    )

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/traders/tr-1/positions/acct%3ABTCUSDT%3Along%3A100/management',
      {
        request_id: 'req-mgmt',
        restriction: 'no_touch',
        until: 1760003600000,
        expected_revision: 3,
      }
    )
    expect(result.revision).toBe(4)
  })

  it('returns null from isStateChangedError for unrelated errors', () => {
    expect(isStateChangedError(new Error('network boom'))).toBeNull()
    expect(isStateChangedError(null)).toBeNull()
  })
})
