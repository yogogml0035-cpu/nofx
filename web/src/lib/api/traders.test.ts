import { beforeEach, describe, expect, it, vi } from 'vitest'
import { traderApi } from './traders'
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
