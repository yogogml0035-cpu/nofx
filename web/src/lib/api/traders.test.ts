import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  traderApi,
  isStateChangedError,
  isStopContractError,
  isTraderActive,
} from './traders'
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

  it('passes purpose=start only when an explicit start purpose is requested', async () => {
    vi.mocked(httpClient.request).mockResolvedValue({
      success: true,
      data: { positions: [] },
    })

    await traderApi.getStartContext('tr-1', false, 'start')
    expect(httpClient.request).toHaveBeenCalledWith(
      '/api/traders/tr-1/start-context',
      { silent: false, params: { purpose: 'start' } }
    )

    vi.mocked(httpClient.request).mockClear()
    await traderApi.getStartContext('tr-1', true)
    expect(httpClient.request).toHaveBeenCalledWith(
      '/api/traders/tr-1/start-context',
      { silent: true }
    )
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

  it('posts the reviewed account, lifecycle, revision, quantity and request id on close', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: {
        message: 'Position closed successfully',
        operation_id: 'intent-1',
        stage: 'sent',
      },
    })

    const result = await traderApi.closePosition('tr-1', {
      account_key: 'gate:9001',
      lifecycle_id: 'lc-btc',
      lifecycle_revision: 4,
      quantity: 0.05,
      request_id: 'close-1',
      symbol: 'BTCUSDT',
      side: 'LONG',
    })

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/traders/tr-1/close-position',
      {
        account_key: 'gate:9001',
        lifecycle_id: 'lc-btc',
        lifecycle_revision: 4,
        quantity: 0.05,
        request_id: 'close-1',
        symbol: 'BTCUSDT',
        side: 'LONG',
      }
    )
    expect(result.stage).toBe('sent')
    expect(result.operation_id).toBe('intent-1')
  })

  it('returns null from isStateChangedError for unrelated errors', () => {
    expect(isStateChangedError(new Error('network boom'))).toBeNull()
    expect(isStateChangedError(null)).toBeNull()
  })
})

describe('trader stop, operation query, and responsibility contract', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('fetches pre-stop explanation context with runtime state fields', async () => {
    const payload = {
      trader_id: 'tr-1',
      operation_id: 'op-preview',
      in_flight_may_fill: true,
      in_flight_warning: '已发送的请求无法撤回，可能仍会成交。',
      emergency_actions: [
        {
          kind: 'emergency_close_on_lost_stop',
          authorized: true,
          description:
            'If an own position loses its verified stop loss, the protection monitor may close that position.',
        },
      ],
      positions_retained: true,
      protection_retained: true,
      grid_cancel_scope: null,
      cancel_changes_nothing: true,
      desired_state: 'running' as const,
      runtime_status: 'running' as const,
      reason: '',
      run_id: 7,
      run_strategy_id: 'strat-1',
      run_strategy_version: 3,
      is_running: true,
    }
    vi.mocked(httpClient.request).mockResolvedValue({
      success: true,
      data: payload,
    })

    const result = await traderApi.getStopContext('tr-1', true)

    expect(httpClient.request).toHaveBeenCalledWith(
      '/api/traders/tr-1/stop-context',
      { silent: true }
    )
    expect(result).toEqual(payload)
  })

  it('reads one stored stop operation including cancel_items', async () => {
    const op = {
      operation_id: 'op:1',
      trader_id: 'tr-1',
      status: 'succeeded' as const,
      reason: 'manual_stop',
      run_id: 7,
      intent_written: true,
      authority_revoked: true,
      mark_written: false,
      cancel_items: [{ order_id: 'grid-1', status: 'cancel_failed' }],
      created_at: 1760000000000,
      updated_at: 1760000000100,
    }
    vi.mocked(httpClient.request).mockResolvedValue({
      success: true,
      data: op,
    })

    const result = await traderApi.getStopOperation('tr-1', 'op:1')

    expect(httpClient.request).toHaveBeenCalledWith(
      '/api/traders/tr-1/stop-operations/op%3A1',
      { silent: undefined }
    )
    expect(result).toEqual(op)
  })

  it('keeps legacy single-arg stopTrader call with no request body and returns merged operation + runtime state', async () => {
    const payload = {
      operation_id: 'op-auto',
      trader_id: 'tr-1',
      status: 'succeeded' as const,
      reason: 'manual_stop',
      run_id: 7,
      intent_written: true,
      authority_revoked: true,
      mark_written: false,
      cancel_items: [],
      created_at: 1760000000000,
      updated_at: 1760000000050,
      message: 'Trader stopped',
      warning: 'Requests already sent cannot be recalled.',
      desired_state: 'stopped' as const,
      runtime_status: 'stopped' as const,
      run_strategy_id: 'strat-1',
      run_strategy_version: 3,
      is_running: false,
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: payload,
    })

    const result = await traderApi.stopTrader('tr-1')

    expect(httpClient.post).toHaveBeenCalledWith(
      '/api/traders/tr-1/stop',
      undefined
    )
    expect(result).toEqual(payload)
  })

  it('posts optional request_id and run_id on stopTrader and handles already_stopped', async () => {
    const payload = {
      operation_id: 'op-idem',
      trader_id: 'tr-1',
      status: 'succeeded' as const,
      reason: 'manual_stop',
      run_id: 7,
      intent_written: true,
      authority_revoked: false,
      mark_written: false,
      cancel_items: [],
      created_at: 1760000000000,
      updated_at: 1760000000050,
      message: 'Trader already stopped',
      warning: 'Requests already sent cannot be recalled.',
      already_stopped: true,
      desired_state: 'stopped' as const,
      runtime_status: 'stopped' as const,
      run_strategy_id: 'strat-1',
      run_strategy_version: 3,
      is_running: false,
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: payload,
    })

    const result = await traderApi.stopTrader('tr-1', {
      request_id: 'op-idem',
      run_id: 7,
    })

    expect(httpClient.post).toHaveBeenCalledWith('/api/traders/tr-1/stop', {
      request_id: 'op-idem',
      run_id: 7,
    })
    expect(result.already_stopped).toBe(true)
    expect(result.operation_id).toBe('op-idem')
  })

  it('posts cancel: true on stopTrader and returns the no-op cancel response', async () => {
    const cancelResponse = {
      cancelled: true as const,
      changed: false as const,
      trader_id: 'tr-1',
      message: 'Stop cancelled; the runtime state and cancel requests are unchanged',
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: true,
      data: cancelResponse,
    })

    const result = await traderApi.stopTrader('tr-1', { cancel: true })

    expect(httpClient.post).toHaveBeenCalledWith('/api/traders/tr-1/stop', {
      cancel: true,
    })
    expect(result).toEqual(cancelResponse)
  })

  it('preserves typed ApiError details on 400 invalid request_id', async () => {
    vi.mocked(httpClient.post).mockResolvedValue({
      success: false,
      message: 'Invalid request_id',
      statusCode: 400,
      details: { error: 'Invalid request_id' },
    })

    await expect(
      traderApi.stopTrader('tr-1', { request_id: '../../bad' })
    ).rejects.toMatchObject({
      name: 'ApiError',
      statusCode: 400,
      message: 'Invalid request_id',
      details: { error: 'Invalid request_id' },
    })
  })

  it('preserves and parses 409 STOP_BATCH_CHANGED with failed operation payload', async () => {
    const details = {
      operation_id: 'op-late',
      trader_id: 'tr-1',
      status: 'failed',
      reason: 'stale_run_batch',
      run_id: 8,
      intent_written: false,
      authority_revoked: false,
      mark_written: false,
      cancel_items: [],
      created_at: 1760000000000,
      updated_at: 1760000000001,
      error: 'The stop names an older run batch; the current batch keeps running',
      code: 'STOP_BATCH_CHANGED',
      error_key: 'STOP_BATCH_CHANGED',
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: false,
      message: details.error,
      errorKey: 'STOP_BATCH_CHANGED',
      statusCode: 409,
      details,
    })

    let caught: unknown
    try {
      await traderApi.stopTrader('tr-1', { request_id: 'op-late', run_id: 7 })
    } catch (err) {
      caught = err
    }

    expect(isStopContractError(caught)).toEqual({
      code: 'STOP_BATCH_CHANGED',
      statusCode: 409,
      message: details.error,
      operation: {
        operation_id: 'op-late',
        trader_id: 'tr-1',
        status: 'failed',
        reason: 'stale_run_batch',
        run_id: 8,
        intent_written: false,
        authority_revoked: false,
        mark_written: false,
        cancel_items: [],
        created_at: 1760000000000,
        updated_at: 1760000000001,
      },
    })
  })

  it('preserves and parses 409 STOP_OPERATION_CONFLICT', async () => {
    const details = {
      error: 'This operation id belongs to another stop request',
      code: 'STOP_OPERATION_CONFLICT',
      error_key: 'STOP_OPERATION_CONFLICT',
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: false,
      message: details.error,
      errorKey: 'STOP_OPERATION_CONFLICT',
      statusCode: 409,
      details,
    })

    let caught: unknown
    try {
      await traderApi.stopTrader('tr-1', { request_id: 'op-foreign' })
    } catch (err) {
      caught = err
    }

    expect(isStopContractError(caught)).toEqual({
      code: 'STOP_OPERATION_CONFLICT',
      statusCode: 409,
      message: details.error,
    })
  })

  it('preserves and parses 503 STOP_UNCONFIRMED (with and without operation row)', async () => {
    const detailsWithOp = {
      operation_id: 'op-retry',
      trader_id: 'tr-1',
      status: 'pending',
      reason: 'stop_unconfirmed',
      run_id: 7,
      intent_written: false,
      authority_revoked: false,
      mark_written: true,
      cancel_items: [],
      created_at: 1760000000000,
      updated_at: 1760000000001,
      error:
        'The stop intent was not confirmed in the database; this instance can no longer open risk. Retry the same request to confirm it.',
      code: 'STOP_UNCONFIRMED',
      error_key: 'STOP_UNCONFIRMED',
      warning: 'Requests already sent cannot be recalled.',
    }
    vi.mocked(httpClient.post).mockResolvedValueOnce({
      success: false,
      message: detailsWithOp.error,
      errorKey: 'STOP_UNCONFIRMED',
      statusCode: 503,
      details: detailsWithOp,
    })

    let caughtWithOp: unknown
    try {
      await traderApi.stopTrader('tr-1', { request_id: 'op-retry' })
    } catch (err) {
      caughtWithOp = err
    }

    expect(isStopContractError(caughtWithOp)).toEqual({
      code: 'STOP_UNCONFIRMED',
      statusCode: 503,
      message: detailsWithOp.error,
      status: 'pending',
      operation_id: 'op-retry',
      intent_written: false,
      authority_revoked: false,
      mark_written: true,
      warning: detailsWithOp.warning,
      operation: {
        operation_id: 'op-retry',
        trader_id: 'tr-1',
        status: 'pending',
        reason: 'stop_unconfirmed',
        run_id: 7,
        intent_written: false,
        authority_revoked: false,
        mark_written: true,
        cancel_items: [],
        created_at: 1760000000000,
        updated_at: 1760000000001,
      },
    })

    // Pre-operation DB unavailability path (api/handler_trader.go:2449-2455)
    const dbDownDetails = {
      error: 'Database unavailable; cannot verify ownership or confirm stop.',
      code: 'STOP_UNCONFIRMED',
      error_key: 'STOP_UNCONFIRMED',
      intent_written: false,
      authority_revoked: false,
    }
    vi.mocked(httpClient.post).mockResolvedValueOnce({
      success: false,
      message: dbDownDetails.error,
      errorKey: 'STOP_UNCONFIRMED',
      statusCode: 503,
      details: dbDownDetails,
    })

    let caughtDbDown: unknown
    try {
      await traderApi.stopTrader('tr-1', { request_id: 'op-dberr' })
    } catch (err) {
      caughtDbDown = err
    }

    expect(isStopContractError(caughtDbDown)).toEqual({
      code: 'STOP_UNCONFIRMED',
      statusCode: 503,
      message: dbDownDetails.error,
      intent_written: false,
      authority_revoked: false,
    })
  })

  it('preserves and parses 503 STOP_SEVERE', async () => {
    const details = {
      operation_id: 'op-severe',
      trader_id: 'tr-1',
      status: 'severe',
      reason: 'stop_unconfirmed',
      run_id: 7,
      intent_written: false,
      authority_revoked: false,
      mark_written: false,
      cancel_items: [],
      created_at: 1760000000000,
      updated_at: 1760000000001,
      error:
        'Neither the stop-pending mark nor the database could record the stop; the stop did not take effect and this instance can no longer open risk.',
      code: 'STOP_SEVERE',
      error_key: 'STOP_SEVERE',
      warning: 'Requests already sent cannot be recalled.',
    }
    vi.mocked(httpClient.post).mockResolvedValue({
      success: false,
      message: details.error,
      errorKey: 'STOP_SEVERE',
      statusCode: 503,
      details,
    })

    let caught: unknown
    try {
      await traderApi.stopTrader('tr-1', { request_id: 'op-severe' })
    } catch (err) {
      caught = err
    }

    expect(isStopContractError(caught)).toEqual({
      code: 'STOP_SEVERE',
      statusCode: 503,
      message: details.error,
      status: 'severe',
      operation_id: 'op-severe',
      intent_written: false,
      authority_revoked: false,
      mark_written: false,
      warning: details.warning,
      operation: {
        operation_id: 'op-severe',
        trader_id: 'tr-1',
        status: 'severe',
        reason: 'stop_unconfirmed',
        run_id: 7,
        intent_written: false,
        authority_revoked: false,
        mark_written: false,
        cancel_items: [],
        created_at: 1760000000000,
        updated_at: 1760000000001,
      },
    })
  })

  it('parses 409 REBIND_REQUIRES_STOP and 409 RESPONSIBILITY_PENDING from updateTrader', async () => {
    const updateReq = {
      name: 'Alpha',
      ai_model_id: 'model-1',
      exchange_id: 'ex-2',
      strategy_id: 'strat-1',
    }
    vi.mocked(httpClient.put).mockResolvedValueOnce({
      success: false,
      message:
        'Stop the trader before rebinding it to another exchange account',
      errorKey: 'REBIND_REQUIRES_STOP',
      statusCode: 409,
      details: {
        error:
          'Stop the trader before rebinding it to another exchange account',
        code: 'REBIND_REQUIRES_STOP',
        error_key: 'REBIND_REQUIRES_STOP',
      },
    })

    let caughtRebind: unknown
    try {
      await traderApi.updateTrader('tr-1', updateReq)
    } catch (err) {
      caughtRebind = err
    }

    expect(isStopContractError(caughtRebind)).toEqual({
      code: 'REBIND_REQUIRES_STOP',
      statusCode: 409,
      message:
        'Stop the trader before rebinding it to another exchange account',
    })

    const responsibilities = {
      open_position_lifecycles: 1,
      open_management_periods: 0,
      open_orders: 0,
      open_position_records: 0,
      pending_stop_operations: 0,
      stop_pending_marks: 0,
    }
    vi.mocked(httpClient.put).mockResolvedValueOnce({
      success: false,
      message:
        'The trader still holds responsibilities on its current account; they cannot be preserved across a rebind',
      errorKey: 'RESPONSIBILITY_PENDING',
      statusCode: 409,
      details: {
        error:
          'The trader still holds responsibilities on its current account; they cannot be preserved across a rebind',
        code: 'RESPONSIBILITY_PENDING',
        error_key: 'RESPONSIBILITY_PENDING',
        blocking: ['open position lifecycles'],
        responsibilities,
      },
    })

    let caughtResp: unknown
    try {
      await traderApi.updateTrader('tr-1', updateReq)
    } catch (err) {
      caughtResp = err
    }

    expect(isStopContractError(caughtResp)).toEqual({
      code: 'RESPONSIBILITY_PENDING',
      statusCode: 409,
      message:
        'The trader still holds responsibilities on its current account; they cannot be preserved across a rebind',
      blocking: ['open position lifecycles'],
      responsibilities,
    })

    // Also accepts trader_id emitted by DELETE /api/exchanges/:id
    expect(
      isStopContractError({
        statusCode: 409,
        errorKey: 'RESPONSIBILITY_PENDING',
        message: 'blocked',
        details: {
          code: 'RESPONSIBILITY_PENDING',
          trader_id: 'tr-1',
          blocking: ['active run'],
          responsibilities: { ...responsibilities, active_run: true },
        },
      })
    ).toEqual({
      code: 'RESPONSIBILITY_PENDING',
      statusCode: 409,
      message: 'blocked',
      trader_id: 'tr-1',
      blocking: ['active run'],
      responsibilities: { ...responsibilities, active_run: true },
    })
  })

  it('preserves ApiError on getStopContext and getStopOperation failures and ignores unrelated errors', async () => {
    vi.mocked(httpClient.request).mockResolvedValueOnce({
      success: false,
      message: 'Read trader responsibilities failed',
      statusCode: 500,
      details: { error: 'Read trader responsibilities failed' },
    })
    await expect(traderApi.getStopContext('tr-1')).rejects.toMatchObject({
      name: 'ApiError',
      statusCode: 500,
      message: 'Read trader responsibilities failed',
    })

    vi.mocked(httpClient.request).mockResolvedValueOnce({
      success: false,
      message: 'Stop operation unavailable',
      statusCode: 503,
      details: { error: 'Stop operation unavailable' },
    })
    await expect(
      traderApi.getStopOperation('tr-1', 'op-1')
    ).rejects.toMatchObject({
      name: 'ApiError',
      statusCode: 503,
      message: 'Stop operation unavailable',
    })

    expect(isStopContractError(null)).toBeNull()
    expect(isStopContractError(new Error('network boom'))).toBeNull()
    expect(
      isStopContractError({
        statusCode: 409,
        errorKey: 'STATE_CHANGED',
        message: 'state changed',
        details: { code: 'STATE_CHANGED' },
      })
    ).toBeNull()
    expect(
      isStopContractError({
        statusCode: 500,
        errorKey: 'STOP_BATCH_CHANGED',
        message: 'wrong status',
        details: { code: 'STOP_BATCH_CHANGED' },
      })
    ).toBeNull()
  })

  it('preserves 409 STATE_CHANGED on closePosition and 409 RESPONSIBILITY_PENDING on deleteTrader', async () => {
    vi.mocked(httpClient.post).mockResolvedValueOnce({
      success: false,
      message: 'The position changed; fetch the positions again',
      errorKey: 'STATE_CHANGED',
      statusCode: 409,
      details: {
        error: 'The position changed; fetch the positions again',
        code: 'STATE_CHANGED',
        error_key: 'STATE_CHANGED',
      },
    })

    let closeErr: unknown
    try {
      await traderApi.closePosition('tr-1', {
        account_key: 'gate:9001',
        lifecycle_id: 'lc-btc',
        lifecycle_revision: 4,
        quantity: 0.05,
        request_id: 'close-1',
        symbol: 'BTCUSDT',
        side: 'LONG',
      })
    } catch (err) {
      closeErr = err
    }

    expect(isStateChangedError(closeErr)).toEqual({
      reason: 'state_changed',
      contextId: undefined,
      message: 'The position changed; fetch the positions again',
    })

    const responsibilities = {
      open_position_lifecycles: 1,
      open_management_periods: 0,
      open_orders: 0,
      open_position_records: 0,
      pending_stop_operations: 0,
      stop_pending_marks: 0,
    }
    vi.mocked(httpClient.delete).mockResolvedValueOnce({
      success: false,
      message:
        'The trader still holds responsibilities that deleting it would drop',
      errorKey: 'RESPONSIBILITY_PENDING',
      statusCode: 409,
      details: {
        error:
          'The trader still holds responsibilities that deleting it would drop',
        code: 'RESPONSIBILITY_PENDING',
        error_key: 'RESPONSIBILITY_PENDING',
        blocking: ['open position'],
        responsibilities,
      },
    })

    let deleteErr: unknown
    try {
      await traderApi.deleteTrader('tr-1')
    } catch (err) {
      deleteErr = err
    }

    expect(isStopContractError(deleteErr)).toEqual({
      code: 'RESPONSIBILITY_PENDING',
      statusCode: 409,
      message:
        'The trader still holds responsibilities that deleting it would drop',
      blocking: ['open position'],
      responsibilities,
    })
  })

  it('derives active state from desired_state and runtime_status before legacy is_running fallback', () => {
    expect(
      isTraderActive({
        desired_state: 'running',
        runtime_status: 'restricted',
        is_running: false,
      })
    ).toBe(true)
    expect(
      isTraderActive({
        desired_state: 'running',
        runtime_status: 'recovering',
        is_running: false,
      })
    ).toBe(true)
    expect(
      isTraderActive({
        desired_state: 'stopped',
        runtime_status: 'restricted',
        is_running: false,
      })
    ).toBe(false)
    expect(
      isTraderActive({
        desired_state: 'stopped',
        runtime_status: 'recovering',
        is_running: false,
      })
    ).toBe(false)
    expect(
      isTraderActive({
        desired_state: 'stopped',
        runtime_status: 'failed',
        is_running: false,
      })
    ).toBe(false)
    expect(
      isTraderActive({
        desired_state: 'stopped',
        runtime_status: 'stopped',
        is_running: true,
      })
    ).toBe(false)
    expect(isTraderActive({ is_running: true })).toBe(true)
    expect(isTraderActive({ is_running: false })).toBe(false)
  })
})
