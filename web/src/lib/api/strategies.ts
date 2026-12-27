import type {
  Strategy,
  StrategyConfig,
  StrategyUpdateResult,
} from '../../types'
import { API_BASE, httpClient } from './helpers'
import { ApiError } from '../httpClient'

function throwStrategyApiError(
  result: {
    message?: string
    errorKey?: string
    errorParams?: Record<string, string>
    statusCode?: number
    details?: any
  },
  fallback: string
): never {
  throw new ApiError(
    result.message || fallback,
    result.errorKey,
    result.errorParams,
    result.statusCode,
    result.details
  )
}

export const strategyApi = {
  async getStrategies(): Promise<Strategy[]> {
    const result = await httpClient.get<{ strategies: Strategy[] }>(
      `${API_BASE}/strategies`
    )
    if (!result.success) throw new Error('Failed to fetch strategy list')
    const strategies = result.data?.strategies
    return Array.isArray(strategies) ? strategies : []
  },

  // silent=true 时 404 等错误不弹全局 toast（尽力增强场景，如图表标的下拉）
  async getStrategy(strategyId: string, silent?: boolean): Promise<Strategy> {
    const result = await httpClient.request<Strategy>(
      `${API_BASE}/strategies/${strategyId}`,
      { method: 'GET', silent }
    )
    if (!result.success) throw new Error('Failed to fetch strategy')
    return result.data!
  },

  async getDefaultStrategyConfig(): Promise<StrategyConfig> {
    const result = await httpClient.get<StrategyConfig>(
      `${API_BASE}/strategies/default-config`
    )
    if (!result.success)
      throw new Error('Failed to fetch default strategy config')
    return result.data!
  },

  async createStrategy(data: {
    name: string
    description: string
    config: StrategyConfig
  }): Promise<Strategy> {
    const result = await httpClient.post<Strategy>(
      `${API_BASE}/strategies`,
      data
    )
    if (!result.success) {
      throwStrategyApiError(result, 'Failed to create strategy')
    }
    return result.data!
  },

  async updateStrategy(
    strategyId: string,
    data: {
      name?: string
      description?: string
      config?: StrategyConfig
      // The version the page loaded. A stale page is refused with
      // STRATEGY_VERSION_CONFLICT instead of overwriting a newer save.
      expected_version?: number
    }
  ): Promise<StrategyUpdateResult> {
    const result = await httpClient.put<StrategyUpdateResult>(
      `${API_BASE}/strategies/${strategyId}`,
      data
    )
    if (!result.success) {
      throwStrategyApiError(result, 'Failed to update strategy')
    }
    return result.data!
  },

  async deleteStrategy(strategyId: string): Promise<void> {
    const result = await httpClient.delete(
      `${API_BASE}/strategies/${strategyId}`
    )
    if (!result.success) throw new Error('Failed to delete strategy')
  },

  async duplicateStrategy(strategyId: string): Promise<Strategy> {
    const result = await httpClient.post<Strategy>(
      `${API_BASE}/strategies/${strategyId}/duplicate`
    )
    if (!result.success) {
      throwStrategyApiError(result, 'Failed to duplicate strategy')
    }
    return result.data!
  },
}
