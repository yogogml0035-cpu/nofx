import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { AITradersPage } from './AITradersPage'
import { api } from '../../lib/api'
import { httpClient } from '../../lib/httpClient'
import type { Strategy, TraderInfo } from '../../types'

const h = vi.hoisted(() => ({
  language: 'zh' as 'zh' | 'en',
  trader: {
    trader_id: 'trader-short',
    trader_name: 'Short-term',
    ai_model: 'model-1',
    exchange_id: 'exchange-1',
    strategy_id: 'strat-shared',
    is_running: true,
  } as TraderInfo,
  strategies: [] as Strategy[],
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

vi.mock('../../lib/api', () => ({
  api: {
    getTraders: vi.fn(),
    getStartContext: vi.fn(),
    getStopContext: vi.fn(),
    getStopOperation: vi.fn(),
    getStrategies: vi.fn(),
    stopTrader: vi.fn(),
    startTrader: vi.fn(),
    getModelConfigs: vi.fn(),
    getExchangeConfigs: vi.fn(),
    getSupportedModels: vi.fn(),
    getExchangeAccountState: vi.fn(),
    createTrader: vi.fn(),
    deleteTrader: vi.fn(),
    updateTrader: vi.fn(),
    getTraderConfig: vi.fn(),
    updateModelConfigs: vi.fn(),
    createExchangeEncrypted: vi.fn(),
    deleteExchange: vi.fn(),
    updateExchangeConfigsEncrypted: vi.fn(),
    getTelegramConfig: vi.fn(),
  },
}))

vi.mock('../../lib/httpClient', () => ({
  httpClient: { get: vi.fn() },
}))

vi.mock('swr', () => ({
  default: vi.fn((key: string) => ({
    data: key === 'traders' ? [h.trader] : h.strategies,
    mutate: vi.fn(),
    isLoading: false,
  })),
}))

vi.mock('react-router-dom', () => ({
  useNavigate: () => vi.fn(),
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language, setLanguage: vi.fn() }),
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ user: { id: 'user-1' }, token: 'token-1' }),
}))

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'zh'
  vi.mocked(api.getModelConfigs).mockResolvedValue([])
  vi.mocked(api.getExchangeConfigs).mockResolvedValue([])
  vi.mocked(api.getSupportedModels).mockResolvedValue([])
  vi.mocked(api.getExchangeAccountState).mockResolvedValue({ states: {} })
  h.strategies = [
    {
      id: 'strat-shared',
      name: 'Shared',
      description: '',
      is_default: false,
      version: 2,
      config: { schema_version: 2, market_reference: [] } as never,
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
      created_at: '2026-12-27T00:00:00Z',
      updated_at: '2026-12-27T00:00:00Z',
    },
  ]
})

describe('AITradersPage strategy version hint', () => {
  it('shows the same pending content as the strategy editor', async () => {
    render(<AITradersPage />)
    expect(
      await screen.findByText(
        '已保存。Short-term 仍按 v1 运行，下次主动启动才使用 v2。'
      )
    ).toBeTruthy()
  })

  it('shows nothing for a trader whose strategy is not pending', async () => {
    h.strategies = []
    const { container } = render(<AITradersPage />)
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(container.textContent).not.toContain('下次主动启动')
  })
})
