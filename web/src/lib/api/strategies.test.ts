import { beforeEach, describe, expect, it, vi } from 'vitest'
import { strategyApi } from './strategies'
import { ApiError, httpClient } from '../httpClient'

vi.mock('../httpClient', () => ({
  ApiError: class ApiError extends Error {
    errorKey?: string
    errorParams?: Record<string, string>
    statusCode?: number
    details?: any
    constructor(
      message: string,
      errorKey?: string,
      errorParams?: Record<string, string>,
      statusCode?: number,
      details?: any
    ) {
      super(message)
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

const rejectedResult = {
  success: false,
  message: 'invalid strategy config field "schema_version": must be 2',
  errorKey: 'STRATEGY_CONFIG_INVALID',
  errorParams: { field: 'schema_version', reason: 'must be 2' },
  statusCode: 400,
  details: {
    error: 'invalid strategy config field "schema_version": must be 2',
    code: 'STRATEGY_CONFIG_INVALID',
    error_key: 'STRATEGY_CONFIG_INVALID',
    error_params: { field: 'schema_version', reason: 'must be 2' },
  },
}

describe('strategy API client', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('posts an imported config unchanged and never adds schema_version', async () => {
    const oldFile = {
      name: 'Old grid file',
      description: '',
      config: {
        strategy_type: 'grid_trading' as const,
        grid_config: {
          symbol: 'BTCUSDT',
          grid_count: 10,
          total_investment: 1000,
          leverage: 5,
          upper_price: 0,
          lower_price: 0,
          use_atr_bounds: true,
          atr_multiplier: 2,
          distribution: 'gaussian' as const,
          max_drawdown_pct: 15,
          stop_loss_pct: 5,
          daily_loss_limit_pct: 10,
          use_maker_only: true,
        },
      },
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: { id: 'strategy-1' },
    })

    await strategyApi.createStrategy(oldFile as any)

    expect(httpClient.post).toHaveBeenCalledWith('/api/strategies', oldFile)
    expect(httpClient.post).toHaveBeenCalledTimes(1)
    expect('schema_version' in oldFile.config).toBe(false)
  })

  it('surfaces the backend STRATEGY_CONFIG_INVALID contract on create', async () => {
    vi.mocked(httpClient.post).mockResolvedValue(rejectedResult)

    let caught: unknown
    try {
      await strategyApi.createStrategy({
        name: 'bad',
        description: '',
        config: { schema_version: 1 } as any,
      })
    } catch (error) {
      caught = error
    }

    expect(caught).toBeInstanceOf(ApiError)
    const apiError = caught as ApiError
    expect(apiError.errorKey).toBe('STRATEGY_CONFIG_INVALID')
    expect(apiError.errorParams).toEqual({
      field: 'schema_version',
      reason: 'must be 2',
    })
    expect(apiError.statusCode).toBe(400)
    expect(apiError.details?.code).toBe('STRATEGY_CONFIG_INVALID')
  })

  it('surfaces the backend STRATEGY_CONFIG_INVALID contract on update', async () => {
    vi.mocked(httpClient.put).mockResolvedValue(rejectedResult)

    await expect(
      strategyApi.updateStrategy('strategy-1', {
        config: { schema_version: 1 } as any,
        expected_version: 1,
      })
    ).rejects.toMatchObject({
      errorKey: 'STRATEGY_CONFIG_INVALID',
      statusCode: 400,
    })
  })

  it('surfaces the backend STRATEGY_CONFIG_INVALID contract on duplicate', async () => {
    vi.mocked(httpClient.post).mockResolvedValue(rejectedResult)

    await expect(
      strategyApi.duplicateStrategy('strategy-1')
    ).rejects.toMatchObject({
      errorKey: 'STRATEGY_CONFIG_INVALID',
      statusCode: 400,
    })
  })

  it('returns the v2 default config from the server unchanged', async () => {
    const defaultConfig = {
      schema_version: 2 as const,
      strategy_type: 'ai_trading' as const,
      language: 'zh' as const,
      market_reference: [],
      ai_config: {
        coin_source: {},
        indicators: {
          klines: {
            primary_timeframe: '5m',
            primary_count: 20,
            enable_multi_timeframe: true,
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
    vi.mocked(httpClient.get).mockResolvedValue({
      success: true,
      data: defaultConfig,
    })

    const result = await strategyApi.getDefaultStrategyConfig()

    expect(httpClient.get).toHaveBeenCalledWith(
      '/api/strategies/default-config'
    )
    expect(result).toEqual(defaultConfig)
    expect(result.schema_version).toBe(2)
    expect(result.market_reference).toEqual([])
  })

  it('sends the loaded version as the save expectation and returns the impact', async () => {
    const impact = {
      message: 'Strategy updated successfully',
      version: 3,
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
    }
    vi.mocked(httpClient.put).mockResolvedValue({
      success: true,
      data: impact,
    })

    const result = await strategyApi.updateStrategy('strategy-1', {
      name: 'Shared',
      expected_version: 2,
    })

    expect(httpClient.put).toHaveBeenCalledWith(
      '/api/strategies/strategy-1',
      expect.objectContaining({ expected_version: 2 })
    )
    expect(result.version).toBe(3)
    expect(result.affected_traders).toEqual(impact.affected_traders)
  })

  it('surfaces STRATEGY_VERSION_CONFLICT for a stale page', async () => {
    vi.mocked(httpClient.put).mockResolvedValue({
      success: false,
      message: 'Strategy was saved by someone else; reload before saving',
      errorKey: 'STRATEGY_VERSION_CONFLICT',
      statusCode: 409,
      details: { current_version: 4 },
    })

    await expect(
      strategyApi.updateStrategy('strategy-1', { expected_version: 2 })
    ).rejects.toMatchObject({
      errorKey: 'STRATEGY_VERSION_CONFLICT',
      statusCode: 409,
    })
  })
})
