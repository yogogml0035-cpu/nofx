import type {
  TraderInfo,
  TraderConfigData,
  CreateTraderRequest,
  StartContextResponse,
  StartConfirmRequest,
  StartTraderResponse,
  PositionManagementRequest,
  PositionManagementResponse,
  StateChangedInfo,
  StopContextResponse,
  StopTraderRequest,
  StopOperationStatus,
  StopCancelItem,
  StopOperationResult,
  StopTraderCancelResponse,
  StopTraderResponse,
  ResponsibilityReport,
  StopContractErrorInfo,
  ClosePositionRequest,
  ClosePositionResponse,
  TraderDesiredState,
  TraderRuntimeStatus,
} from '../../types'
import { API_BASE, httpClient } from './helpers'
import { ApiError } from '../httpClient'

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function isStopOperationStatus(value: unknown): value is StopOperationStatus {
  return (
    value === 'succeeded' ||
    value === 'failed' ||
    value === 'pending' ||
    value === 'severe'
  )
}

function isStopCancelItem(value: unknown): value is StopCancelItem {
  return (
    isRecord(value) &&
    typeof value.order_id === 'string' &&
    typeof value.status === 'string'
  )
}

function isResponsibilityReport(value: unknown): value is ResponsibilityReport {
  return (
    isRecord(value) &&
    typeof value.open_position_lifecycles === 'number' &&
    typeof value.open_management_periods === 'number' &&
    typeof value.open_orders === 'number' &&
    typeof value.open_position_records === 'number' &&
    typeof value.pending_stop_operations === 'number' &&
    typeof value.stop_pending_marks === 'number' &&
    (value.active_run === undefined || typeof value.active_run === 'boolean')
  )
}

function readPartialStopOperation(
  details: Record<string, unknown>
): Partial<StopOperationResult> | undefined {
  if (typeof details.operation_id !== 'string') return undefined
  const op: Partial<StopOperationResult> = {
    operation_id: details.operation_id,
  }
  if (typeof details.trader_id === 'string') op.trader_id = details.trader_id
  if (isStopOperationStatus(details.status)) op.status = details.status
  if (typeof details.reason === 'string') op.reason = details.reason
  if (typeof details.run_id === 'number') op.run_id = details.run_id
  if (typeof details.intent_written === 'boolean')
    op.intent_written = details.intent_written
  if (typeof details.authority_revoked === 'boolean')
    op.authority_revoked = details.authority_revoked
  if (typeof details.mark_written === 'boolean')
    op.mark_written = details.mark_written
  if (Array.isArray(details.cancel_items))
    op.cancel_items = details.cancel_items.filter(isStopCancelItem)
  if (typeof details.created_at === 'number') op.created_at = details.created_at
  if (typeof details.updated_at === 'number') op.updated_at = details.updated_at
  return op
}

export function isStopContractError(
  err: unknown
): StopContractErrorInfo | null {
  if (!isRecord(err)) return null
  const statusCode =
    typeof err.statusCode === 'number' ? err.statusCode : undefined
  const errorKey = typeof err.errorKey === 'string' ? err.errorKey : undefined
  const details = isRecord(err.details) ? err.details : undefined
  const code = typeof details?.code === 'string' ? details.code : errorKey
  const message =
    typeof err.message === 'string' && err.message
      ? err.message
      : typeof details?.error === 'string' && details.error
        ? details.error
        : 'Stop request failed'

  if (statusCode === 409 && code === 'STOP_BATCH_CHANGED') {
    const operation = details ? readPartialStopOperation(details) : undefined
    return operation
      ? { code, statusCode, message, operation }
      : { code, statusCode, message }
  }
  if (statusCode === 409 && code === 'STOP_OPERATION_CONFLICT') {
    return { code, statusCode, message }
  }
  if (statusCode === 409 && code === 'REBIND_REQUIRES_STOP') {
    return { code, statusCode, message }
  }
  if (statusCode === 409 && code === 'RESPONSIBILITY_PENDING') {
    const blocking = Array.isArray(details?.blocking)
      ? details.blocking.filter((item): item is string => typeof item === 'string')
      : []
    const info: StopContractErrorInfo = { code, statusCode, message, blocking }
    if (details && isResponsibilityReport(details.responsibilities)) {
      info.responsibilities = details.responsibilities
    }
    if (typeof details?.trader_id === 'string') {
      info.trader_id = details.trader_id
    }
    return info
  }
  if (
    statusCode === 503 &&
    (code === 'STOP_UNCONFIRMED' || code === 'STOP_SEVERE')
  ) {
    const info: StopContractErrorInfo = {
      code,
      statusCode,
      message,
      intent_written: false,
      authority_revoked: false,
    }
    if (details?.status === 'pending' || details?.status === 'severe') {
      info.status = details.status
    }
    if (typeof details?.operation_id === 'string') {
      info.operation_id = details.operation_id
    }
    if (typeof details?.mark_written === 'boolean') {
      info.mark_written = details.mark_written
    }
    if (typeof details?.warning === 'string') {
      info.warning = details.warning
    }
    const operation = details ? readPartialStopOperation(details) : undefined
    if (operation) {
      info.operation = operation
    }
    return info
  }
  return null
}

function stopTrader(
  traderId: string,
  options: StopTraderRequest & { cancel: true }
): Promise<StopTraderCancelResponse>
function stopTrader(
  traderId: string,
  options?: StopTraderRequest & { cancel?: false }
): Promise<StopTraderResponse>
function stopTrader(
  traderId: string,
  options?: StopTraderRequest
): Promise<StopTraderResponse | StopTraderCancelResponse>
async function stopTrader(
  traderId: string,
  options?: StopTraderRequest
): Promise<StopTraderResponse | StopTraderCancelResponse> {
  const result = await httpClient.post<
    StopTraderResponse | StopTraderCancelResponse
  >(`${API_BASE}/traders/${traderId}/stop`, options)
  if (!result.success) {
    throwApiError(
      result.message || 'Failed to stop trader',
      result.errorKey,
      result.errorParams,
      result.statusCode,
      result.details
    )
  }
  return result.data!
}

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

export function isTraderActive(trader?: {
  desired_state?: TraderDesiredState
  runtime_status?: TraderRuntimeStatus
  is_running?: boolean
}): boolean {
  if (!trader) return false
  if (
    trader.desired_state !== undefined ||
    trader.runtime_status !== undefined
  ) {
    return (
      trader.desired_state === 'running' ||
      trader.runtime_status === 'running' ||
      trader.runtime_status === 'recovering' ||
      trader.runtime_status === 'restricted'
    )
  }
  return Boolean(trader.is_running)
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
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to delete trader',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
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

  async getStopContext(
    traderId: string,
    silent?: boolean
  ): Promise<StopContextResponse> {
    const result = await httpClient.request<StopContextResponse>(
      `${API_BASE}/traders/${traderId}/stop-context`,
      { silent }
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to fetch stop context',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
    return result.data!
  },

  async getStopOperation(
    traderId: string,
    operationId: string,
    silent?: boolean
  ): Promise<StopOperationResult> {
    const result = await httpClient.request<StopOperationResult>(
      `${API_BASE}/traders/${traderId}/stop-operations/${encodeURIComponent(operationId)}`,
      { silent }
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to fetch stop operation',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
    return result.data!
  },

  stopTrader,

  async closePosition(
    traderId: string,
    request: ClosePositionRequest
  ): Promise<ClosePositionResponse> {
    const result = await httpClient.post<ClosePositionResponse>(
      `${API_BASE}/traders/${traderId}/close-position`,
      request
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to close position',
        result.errorKey,
        result.errorParams,
        result.statusCode,
        result.details
      )
    }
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
