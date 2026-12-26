import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { AITradersPage } from './AITradersPage'
import { api } from '../../lib/api'
import { httpClient } from '../../lib/httpClient'
import type { AIModel, TraderInfo } from '../../types'

// N2: the stop endpoint returns a localized InFlightOrderStopWarning; the page
// must show it next to (not instead of) the "Stopped" toast. The start endpoint
// returns `warnings[]` the same way.

const h = vi.hoisted(() => ({
  language: 'zh' as 'zh' | 'en',
  toastSuccess: vi.fn(),
  toastWarning: vi.fn(),
  trader: {
    trader_id: 'trader-1',
    trader_name: 'demo',
    ai_model: 'model-1',
    exchange_id: 'exchange-1',
    is_running: true,
  } as TraderInfo,
}))

vi.mock('sonner', () => ({
  toast: {
    success: (...args: unknown[]) => h.toastSuccess(...args),
    warning: (...args: unknown[]) => h.toastWarning(...args),
    error: vi.fn(),
    info: vi.fn(),
  },
}))

vi.mock('../../lib/api', () => ({
  api: {
    getTraders: vi.fn(),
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
  httpClient: {
    get: vi.fn(),
  },
}))

vi.mock('swr', () => ({
  default: vi.fn(() => ({
    data: [h.trader],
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

const stoppedLabel: Record<'zh' | 'en', string> = {
  zh: '已停止',
  en: 'Stopped',
}

const runningTrader = h.trader

const stopButtonLabel: Record<'zh' | 'en', string> = {
  zh: '停止',
  en: 'Stop',
}

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'zh'
  h.trader = runningTrader
  vi.mocked(api.getModelConfigs).mockResolvedValue([])
  vi.mocked(api.getExchangeConfigs).mockResolvedValue([])
  vi.mocked(api.getSupportedModels).mockResolvedValue([])
  vi.mocked(api.getExchangeAccountState).mockResolvedValue({ states: {} })
  vi.mocked(api.getTelegramConfig).mockResolvedValue(null)
  vi.mocked(httpClient.get).mockResolvedValue({
    success: true,
    data: { strategies: [] },
  } as never)
})

describe('AITradersPage model protocol', () => {
  it('forwards the switched api_protocol to the model update', async () => {
    vi.mocked(api.getModelConfigs).mockResolvedValue([
      {
        id: 'openai_main',
        name: 'OpenAI',
        provider: 'openai',
        enabled: true,
        apiKey: 'sk-test',
        api_protocol: 'openai_chat_completions',
        usable: true,
        reasoningEffort: 'low',
        contextWindow: 128000,
        maxOutputTokens: 8000,
      } as AIModel,
    ])
    vi.mocked(api.getSupportedModels).mockResolvedValue([
      {
        id: 'openai',
        name: 'OpenAI',
        provider: 'openai',
        default_api_protocol: 'openai_responses',
      } as never,
    ])
    render(<AITradersPage />)

    const [modelButton] = await screen.findAllByRole('button', {
      name: /OpenAI/,
    })
    fireEvent.click(modelButton)
    fireEvent.click(
      await screen.findByRole('button', { name: 'Responses API' })
    )
    fireEvent.click(screen.getByRole('button', { name: '保存配置' }))

    await waitFor(() => expect(api.updateModelConfigs).toHaveBeenCalledTimes(1))
    const payload = vi.mocked(api.updateModelConfigs).mock.calls[0][0]
    expect(payload.models.openai_main.api_protocol).toBe('openai_responses')
  })
})

async function stopTraderThroughUI(language: 'zh' | 'en', warning?: string) {
  h.language = language
  vi.mocked(api.stopTrader).mockResolvedValue(
    warning ? { message: 'Trader stopped', warning } : {}
  )
  render(<AITradersPage />)
  fireEvent.click(await screen.findByText(stopButtonLabel[language]))
  await waitFor(() => expect(api.stopTrader).toHaveBeenCalledWith('trader-1'))
}

describe('AITradersPage stop warning', () => {
  it('shows the localized in-flight warning in zh', async () => {
    const warning =
      '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。'
    await stopTraderThroughUI('zh', warning)
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(stoppedLabel.zh)
    )
    expect(h.toastWarning).toHaveBeenCalledWith(warning)
  })

  it('shows the localized in-flight warning in en', async () => {
    const warning =
      'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.'
    await stopTraderThroughUI('en', warning)
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(stoppedLabel.en)
    )
    expect(h.toastWarning).toHaveBeenCalledWith(warning)
  })

  it('keeps the plain Stopped toast without a warning', async () => {
    await stopTraderThroughUI('zh')
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(stoppedLabel.zh)
    )
    expect(h.toastWarning).not.toHaveBeenCalled()
  })
})

async function startTraderThroughUI(warnings?: string[]) {
  h.trader = { ...runningTrader, is_running: false }
  vi.mocked(api.startTrader).mockResolvedValue(warnings ? { warnings } : {})
  render(<AITradersPage />)
  fireEvent.click(await screen.findByText('启动'))
  await waitFor(() => expect(api.startTrader).toHaveBeenCalledWith('trader-1'))
}

describe('AITradersPage start warning', () => {
  it('shows the server warnings after start instead of the Started toast', async () => {
    await startTraderThroughUI(['模型上下文不足', '交易所余额偏低'])
    expect(h.toastWarning).toHaveBeenCalledWith(
      '模型上下文不足；交易所余额偏低'
    )
    expect(h.toastSuccess).not.toHaveBeenCalled()
  })

  it('keeps the plain Started toast without start warnings', async () => {
    await startTraderThroughUI()
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledWith('已启动'))
    expect(h.toastWarning).not.toHaveBeenCalled()
  })
})

describe('AITradersPage trader toggle feedback', () => {
  it('flips the action immediately and ignores repeat clicks while stopping', async () => {
    let resolveStop: (() => void) | undefined
    vi.mocked(api.stopTrader).mockReturnValue(
      new Promise((resolve) => {
        resolveStop = () => resolve({ message: 'Trader stopped' })
      })
    )
    render(<AITradersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '停止' }))

    const startButton = screen.getByRole('button', { name: '启动' })
    expect(startButton).toBeDisabled()
    expect(startButton).toHaveAttribute('aria-busy', 'true')

    fireEvent.click(startButton)
    expect(api.stopTrader).toHaveBeenCalledTimes(1)

    resolveStop?.()
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledWith('已停止'))
  })

  it('flips the action immediately and ignores repeat clicks while starting', async () => {
    h.trader = { ...runningTrader, is_running: false }
    let resolveStart: (() => void) | undefined
    vi.mocked(api.startTrader).mockReturnValue(
      new Promise((resolve) => {
        resolveStart = () => resolve({})
      })
    )
    render(<AITradersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '启动' }))

    const stopButton = screen.getByRole('button', { name: '停止' })
    expect(stopButton).toBeDisabled()
    expect(stopButton).toHaveAttribute('aria-busy', 'true')

    fireEvent.click(stopButton)
    expect(api.startTrader).toHaveBeenCalledTimes(1)

    resolveStart?.()
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledWith('已启动'))
  })
})

describe('AITradersPage configuration entries', () => {
  it('opens the Telegram config from the page entry', async () => {
    render(<AITradersPage />)
    fireEvent.click(
      await screen.findByRole('button', { name: /Telegram 机器人/ })
    )
    expect(await screen.findByText('Telegram Bot 配置')).toBeTruthy()
  })

  it('opens the model and exchange pickers from the page entries', async () => {
    const { unmount } = render(<AITradersPage />)
    fireEvent.click(await screen.findByRole('button', { name: '添加模型' }))
    expect(await screen.findByText('选择 AI 模型提供商')).toBeTruthy()
    unmount()

    render(<AITradersPage />)
    fireEvent.click(await screen.findByRole('button', { name: '添加交易所' }))
    expect(await screen.findByText('选择您的交易所')).toBeTruthy()
  })

  it('lists configured models and exchanges with their status', async () => {
    vi.mocked(api.getModelConfigs).mockResolvedValue([
      {
        id: 'model-1',
        name: 'DeepSeek_V4 Chat',
        provider: 'deepseek',
        enabled: true,
        apiKey: 'sk-test',
      },
    ])
    vi.mocked(api.getExchangeConfigs).mockResolvedValue([
      {
        id: 'exchange-1',
        name: 'Binance Futures',
        exchange_type: 'binance',
        account_name: '主账户',
        type: 'cex',
        enabled: true,
      },
    ])
    vi.mocked(api.getExchangeAccountState).mockResolvedValue({
      states: {
        'exchange-1': {
          exchange_id: 'exchange-1',
          status: 'ok',
          display_balance: '10000.00 USDT',
          checked_at: '2026-12-21T00:00:00Z',
        },
      },
    })
    render(<AITradersPage />)
    expect(await screen.findByText('主账户 · CEX')).toBeTruthy()
    expect(await screen.findByText('10000.00 USDT')).toBeTruthy()
    expect(screen.getByText('V4 Chat')).toBeTruthy()
  })

  it('opens a running trader configuration in read-only mode', async () => {
    vi.mocked(api.getTraderConfig).mockResolvedValue({
      trader_id: 'trader-1',
      trader_name: 'demo',
      ai_model: 'model-1',
      exchange_id: 'exchange-1',
      is_cross_margin: true,
      scan_interval_minutes: 3,
      initial_balance: 100,
      is_running: true,
    })
    render(<AITradersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '查看配置' }))

    await waitFor(() =>
      expect(api.getTraderConfig).toHaveBeenCalledWith('trader-1')
    )
    expect(
      await screen.findByText('该交易员正在运行，配置仅可查看；停止后可修改。')
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: '保存修改' })).toBeNull()
  })
})
