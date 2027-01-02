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

import { afterEach } from 'vitest'
import { CryptoService } from './helpers'

describe('configApi.updateModelConfigs safe outcome', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('returns typed safe outcome in plaintext mode without raw warning text', async () => {
    vi.spyOn(CryptoService, 'fetchCryptoConfig').mockResolvedValue({
      transport_encryption: false,
    })
    vi.mocked(httpClient.put).mockResolvedValueOnce({
      success: true,
      data: {
        forced: true,
        stopped_traders: 3,
        reload_pending: true,
        message: 'raw backend text',
        warning: 'raw warning text',
      },
    } as never)
    const outcome = await configApi.updateModelConfigs({ models: {} } as never)
    expect(outcome).toEqual({
      forced: true,
      stopped_traders: 3,
      reload_pending: true,
    })
    expect(JSON.stringify(outcome)).not.toContain('raw warning text')
  })

  it('returns guarded safe outcome in encrypted mode and ignores non-integer counts', async () => {
    vi.spyOn(CryptoService, 'fetchCryptoConfig').mockResolvedValue({
      transport_encryption: true,
    })
    vi.spyOn(CryptoService, 'fetchPublicKey').mockResolvedValue('pk')
    vi.spyOn(CryptoService, 'initialize').mockResolvedValue(undefined as never)
    vi.spyOn(CryptoService, 'encryptSensitiveData').mockResolvedValue(
      'enc-payload' as never
    )
    vi.mocked(httpClient.put).mockResolvedValueOnce({
      success: true,
      data: { forced: true, stopped_traders: 2 },
    } as never)
    const outcome = await configApi.updateModelConfigs({ models: {} } as never)
    expect(outcome).toEqual({ forced: true, stopped_traders: 2 })

    vi.mocked(httpClient.put).mockResolvedValueOnce({
      success: true,
      data: { forced: false, stopped_traders: '4' },
    } as never)
    const second = await configApi.updateModelConfigs({ models: {} } as never)
    expect(second?.stopped_traders).toBeUndefined()
  })
})
