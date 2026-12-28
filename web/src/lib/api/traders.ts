import type {
  TraderInfo,
  TraderConfigData,
  CreateTraderRequest,
  TraderRuntimeState,
  StartContextResponse,
  StartConfirmRequest,
  StartTraderResponse,
  PositionManagementRequest,
  PositionManagementResponse,
  StateChangedInfo,
} from '../../types'
import { API_BASE, httpClient } from './helpers'
import { ApiError } from '../httpClient'

export function isStateChangedError(err: unknown): StateChangedInfo | null {
  if (!err || typeof err !== 'object') return null
  const e = err as {
    statusCode?: number
    errorKey?: string
    message?: string
    details?: Record<string, unknown>
  }
  const code = e.details?.code
  if (
    e.statusCode === 409 &&
    (code === 'STATE_CHANGED' ||
      e.errorKey === 'STATE_CHANGED' ||
      typeof e.details?.reason === 'string')
  ) {
    return {
      reason:
        typeof e.details?.reason === 'string' && e.details.reason
          ? e.details.reason
          : 'state_changed',
      contextId:
        typeof e.details?.context_id === 'string'
          ? e.details.context_id
          : undefined,
      message: e.message || 'State changed',
    }
  }
  return null
}

export function newClientRequestId(prefix = 'req'): string {
  const random =
    typeof globalThis.crypto?.randomUUID === 'function'
      ? globalThis.crypto.randomUUID()
      : `${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
  return `${prefix}-${random}`
}

function throwApiError(
  message: string,
  errorKey?: string,
  errorParams?: Record<string, string>,
  statusCode?: number,
  details?: any
): never {
  throw new ApiError(message, errorKey, errorParams, statusCode, details)
}

export const traderApi = {
  async getTraders(silent?: boolean): Promise<TraderInfo[]> {
    const result = await httpClient.request<TraderInfo[]>(
      `${API_BASE}/my-traders`,
      { silent }
    )
    if (!result.success) throw new Error('Failed to fetch trader list')
    return Array.isArray(result.data) ? result.data : []
  },

  async createTrader(request: CreateTraderRequest): Promise<TraderInfo> {
    const result = await httpClient.post<TraderInfo>(
      `${API_BASE}/traders`,
      request
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to create trader',
        result.errorKey,
        result.errorParams,
        result.statusCode
      )
    }
    return result.data!
  },

  async deleteTrader(traderId: string): Promise<void> {
    const result = await httpClient.delete(`${API_BASE}/traders/${traderId}`)
    if (!result.success) throw new Error('Failed to delete trader')
  },

  async getStartContext(
    traderId: string,
    silent?: boolean
  ): Promise<StartContextResponse> {
    const result = await httpClient.request<StartContextResponse>(
      `${API_BASE}/traders/${traderId}/start-context`,
      { silent }
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to fetch start context',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
    return result.data!
  },

  async startTrader(
    traderId: string,
    confirm?: StartConfirmRequest
  ): Promise<StartTraderResponse> {
    const result = await httpClient.post<StartTraderResponse>(
      `${API_BASE}/traders/${traderId}/start`,
      confirm
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to start trader',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
    return result.data!
  },

  async updatePositionManagement(
    traderId: string,
    lifecycleId: string,
    request: PositionManagementRequest
  ): Promise<PositionManagementResponse> {
    const result = await httpClient.post<PositionManagementResponse>(
      `${API_BASE}/traders/${traderId}/positions/${encodeURIComponent(lifecycleId)}/management`,
      request
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to update position management',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
    return result.data!
  },

  async stopTrader(
    traderId: string
  ): Promise<TraderRuntimeState & { message?: string; warning?: string }> {
    const result = await httpClient.post<
      TraderRuntimeState & { message?: string; warning?: string }
    >(`${API_BASE}/traders/${traderId}/stop`)
    if (!result.success) throw new Error('Failed to stop trader')
    return result.data!
  },

  async closePosition(
    traderId: string,
    symbol: string,
    side: string
  ): Promise<{ message: string }> {
    const result = await httpClient.post<{ message: string }>(
      `${API_BASE}/traders/${traderId}/close-position`,
      { symbol, side }
    )
    if (!result.success) throw new Error('Failed to close position')
    return result.data!
  },

  async updateTraderPrompt(
    traderId: string,
    customPrompt: string
  ): Promise<void> {
    const result = await httpClient.put(
      `${API_BASE}/traders/${traderId}/prompt`,
      { custom_prompt: customPrompt }
    )
    if (!result.success) throw new Error('Failed to update custom prompt')
  },

  async getTraderConfig(traderId: string): Promise<TraderConfigData> {
    const result = await httpClient.get<TraderConfigData>(
      `${API_BASE}/traders/${traderId}/config`
    )
    if (!result.success) throw new Error('Failed to fetch trader config')
    return result.data!
  },

  async updateTrader(
    traderId: string,
    request: CreateTraderRequest
  ): Promise<TraderInfo> {
    const result = await httpClient.put<TraderInfo>(
      `${API_BASE}/traders/${traderId}`,
      request
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to update trader',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
    return result.data!
  },
}
