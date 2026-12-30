import { beforeEach, describe, expect, it, vi } from 'vitest'
import { configApi } from './config'
import { isStopContractError } from './traders'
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
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

describe('configApi.deleteExchange error contract', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('preserves 409 RESPONSIBILITY_PENDING details for stop contract handling', async () => {
    const responsibilities = {
      open_position_lifecycles: 1,
      open_management_periods: 1,
      open_orders: 0,
      open_position_records: 0,
      pending_stop_operations: 0,
      stop_pending_marks: 0,
    }
    const message =
      'The exchange account still carries responsibilities for a bound trader; they cannot be preserved after removing this credential'
    vi.mocked(httpClient.delete).mockResolvedValueOnce({
      success: false,
      message,
      errorKey: 'RESPONSIBILITY_PENDING',
      statusCode: 409,
      details: {
        error: message,
        code: 'RESPONSIBILITY_PENDING',
        error_key: 'RESPONSIBILITY_PENDING',
        trader_id: 'tr-1',
        blocking: ['open position', 'active run'],
        responsibilities,
      },
    })

    let caught: unknown
    try {
      await configApi.deleteExchange('ex-1')
    } catch (err) {
      caught = err
    }

    expect(httpClient.delete).toHaveBeenCalledWith('/api/exchanges/ex-1')
    expect(isStopContractError(caught)).toEqual({
      code: 'RESPONSIBILITY_PENDING',
      statusCode: 409,
      message,
      trader_id: 'tr-1',
      blocking: ['open position', 'active run'],
      responsibilities,
    })
  })
})
