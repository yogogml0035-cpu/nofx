import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { AITradersPage } from './AITradersPage'
import { api } from '../../lib/api'
import { httpClient } from '../../lib/httpClient'
import type { AIModel, TraderInfo } from '../../types'

// AC-08/09/10: stopping opens the shared StopTraderDialog (cancel = zero stop
// calls) and emits ONE localized toast merging InFlightOrderStopWarning.

const h = vi.hoisted(() => ({
  language: 'zh' as 'zh' | 'en',
  toastSuccess: vi.fn(),
  toastWarning: vi.fn(),
  toastError: vi.fn(),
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
    error: (...args: unknown[]) => h.toastError(...args),
    info: vi.fn(),
  },
}))

vi.mock('../../lib/api', () => ({
  api: {
    getTraders: vi.fn(),
    getStartContext: vi.fn(),
    getStopContext: vi.fn(),
    getStopOperation: vi.fn(),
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

const runningTrader = h.trader

const stopButtonLabel: Record<'zh' | 'en', string> = {
  zh: '停止',
  en: 'Stop',
}

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'zh'
  h.trader = runningTrader
  vi.mocked(api.getStartContext).mockResolvedValue({
    trader_id: 'trader-1',
    context_id: 'ctx-empty',
    request_id: 'req-empty',
    created_at: Date.now(),
    expires_at: Date.now() + 60_000,
    valid_for_seconds: 60,
    strategy: { id: 'strat-1', version: 1 },
    positions: [],
    risk: {
      exposure_known: true,
      add_risk_allowed: true,
      position_notional: 0,
      pending_worst_case_notional: 0,
      total_notional: 0,
      by_symbol: {},
    },
    decisions_required: false,
    account: {
      account_key: 'gate:1',
      exposure_known: true,
      position_notional: 0,
      pending_worst_case_notional: 0,
      total_notional: 0,
      by_symbol: {},
    },
  })
  vi.mocked(api.getStopContext).mockResolvedValue({
    trader_id: 'trader-1',
    operation_id: 'op-cfg-1',
    desired_state: 'running',
    runtime_status: 'running',
    reason: '',
    run_id: 2,
    is_running: true,
    in_flight_may_fill: true,
    in_flight_warning:
      '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。',
    emergency_actions: [],
    positions_retained: true,
    protection_retained: true,
    grid_cancel_scope: null,
    cancel_changes_nothing: true,
    run_strategy_version: 1,
  })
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

const confirmStopButtonLabel: Record<'zh' | 'en', string> = {
  zh: '确认停止',
  en: 'Confirm Stop',
}

async function stopTraderThroughUI(language: 'zh' | 'en', warning?: string) {
  h.language = language
  vi.mocked(api.stopTrader).mockResolvedValue(
    warning
      ? ({
          message: 'Trader stopped',
          warning,
          operation_id: 'op-cfg-1',
        } as never)
      : ({ operation_id: 'op-cfg-1' } as never)
  )
  render(<AITradersPage />)
  fireEvent.click(await screen.findByText(stopButtonLabel[language]))
  await screen.findByTestId('stop-trader-dialog')
  expect(api.stopTrader).not.toHaveBeenCalled()
  fireEvent.click(
    screen.getByRole('button', { name: confirmStopButtonLabel[language] })
  )
  await waitFor(() =>
    expect(api.stopTrader).toHaveBeenCalledWith('trader-1', {
      request_id: 'op-cfg-1',
      run_id: 2,
    })
  )
}

describe('AITradersPage stop warning', () => {
  it('shows the shared pre-stop notice, sends zero requests on cancel, and emits ONE merged toast in zh', async () => {
    const warning =
      '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。'
    render(<AITradersPage />)
    fireEvent.click(await screen.findByText(stopButtonLabel.zh))
    const dialog = await screen.findByTestId('stop-trader-dialog')
    expect(dialog).toHaveTextContent('若已有请求送达交易所')
    expect(dialog).toHaveTextContent('网格交易员')
    expect(dialog).toHaveTextContent('不会自动平仓')
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    expect(api.stopTrader).not.toHaveBeenCalled()

    vi.mocked(api.stopTrader).mockResolvedValue({
      message: 'Trader stopped',
      warning,
      operation_id: 'op-cfg-1',
    } as never)
    fireEvent.click(screen.getByText(stopButtonLabel.zh))
    await screen.findByTestId('stop-trader-dialog')
    const confirmBtn = screen.getByRole('button', {
      name: confirmStopButtonLabel.zh,
    })
    fireEvent.click(confirmBtn)
    fireEvent.click(confirmBtn)

    await waitFor(() => expect(api.stopTrader).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(warning, {
        id: 'stop-op-op-cfg-1',
      })
    )
    expect(h.toastWarning).not.toHaveBeenCalled()
    expect(h.toastSuccess).toHaveBeenCalledTimes(1)
  })

  it('emits ONE merged toast in en', async () => {
    const warning =
      'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.'
    await stopTraderThroughUI('en', warning)
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(warning, {
        id: 'stop-op-op-cfg-1',
      })
    )
    expect(h.toastWarning).not.toHaveBeenCalled()
    expect(h.toastSuccess).toHaveBeenCalledTimes(1)
  })

  it('uses the single localized fallback when server omits warning', async () => {
    await stopTraderThroughUI('zh')
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(
        '已停止。若已有请求送达交易所，无法撤回，仍可能成交。',
        { id: 'stop-op-op-cfg-1' }
      )
    )
    expect(h.toastWarning).not.toHaveBeenCalled()
  })

  it('treats pending/unconfirmed stop as non-stopped and never calls toast.success', async () => {
    vi.mocked(api.stopTrader).mockResolvedValue({
      operation_id: 'op-cfg-pend',
      status: 'pending',
      intent_written: false,
      authority_revoked: false,
    } as never)
    render(<AITradersPage />)
    fireEvent.click(await screen.findByText(stopButtonLabel.zh))
    await screen.findByTestId('stop-trader-dialog')
    fireEvent.click(
      screen.getByRole('button', { name: confirmStopButtonLabel.zh })
    )
    await waitFor(() =>
      expect(h.toastWarning).toHaveBeenCalledWith(
        expect.stringContaining('停止尚未确证'),
        expect.objectContaining({ id: 'stop-op-op-cfg-1' })
      )
    )
    expect(h.toastSuccess).not.toHaveBeenCalled()
    expect(await screen.findByTestId('pending-stop-banner')).toHaveTextContent(
      'op-cfg-pend'
    )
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
  it('disables confirm while stopping and ignores repeat clicks', async () => {
    let resolveStop: (() => void) | undefined
    vi.mocked(api.stopTrader).mockReturnValue(
      new Promise((resolve) => {
        resolveStop = () =>
          resolve({
            message: 'Trader stopped',
            operation_id: 'op-cfg-1',
          } as never)
      })
    )
    render(<AITradersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '停止' }))
    await screen.findByTestId('stop-trader-dialog')
    const confirmBtn = screen.getByRole('button', { name: '确认停止' })
    fireEvent.click(confirmBtn)

    await waitFor(() =>
      expect(screen.getByRole('button', { name: /正在停止/ })).toBeDisabled()
    )
    fireEvent.click(screen.getByRole('button', { name: /正在停止/ }))
    expect(api.stopTrader).toHaveBeenCalledTimes(1)

    resolveStop?.()
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(
        '已停止。若已有请求送达交易所，无法撤回，仍可能成交。',
        { id: 'stop-op-op-cfg-1' }
      )
    )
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
    expect(api.getStartContext).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(api.startTrader).toHaveBeenCalledTimes(1))

    resolveStart?.()
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledWith('已启动'))
  })
})

describe('AITradersPage handover modal entry', () => {
  it('passes purpose=start and never starts or opens modal when start precheck rejects with handoff error', async () => {
    h.trader = { ...runningTrader, is_running: false }
    vi.mocked(api.getStartContext).mockRejectedValue(
      new Error('该交易所账户当前归属环境「owner-a」，本次未启动任何交易员。')
    )
    render(<AITradersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '启动' }))

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1))
    expect(h.toastError).toHaveBeenCalledWith(expect.stringContaining('owner-a'))
    expect(api.getStartContext).toHaveBeenCalledWith('trader-1', false, 'start')
    expect(api.startTrader).not.toHaveBeenCalled()
    expect(screen.queryByTestId('start-handover-modal')).toBeNull()
  })

  it('opens StartHandoverModal when start-context reports positions, cancel sends zero start requests, confirm sends context_id and decisions', async () => {
    h.trader = { ...runningTrader, is_running: false }
    vi.mocked(api.getStartContext).mockResolvedValue({
      trader_id: 'trader-1',
      context_id: 'ctx-pos-1',
      request_id: 'req-pos-1',
      created_at: Date.now(),
      expires_at: Date.now() + 60_000,
      valid_for_seconds: 60,
      strategy: { id: 'strat-1', version: 2 },
      positions: [
        {
          lifecycle_id: 'lc-eth-1',
          symbol: 'ETHUSDT',
          contract: 'ETHUSDT',
          side: 'long',
          quantity: 1,
          entry_price: 3000,
          mark_price: 3050,
          mark_time: Date.now(),
          origin: 'external',
          protection: {
            status: 'sl_only',
            stop_loss: 2800,
            take_profit: 0,
            coverage_valid: true,
            readable: true,
          },
          pending_orders: [],
          permissions: { visible: true, manage: true, add_risk: true },
          restriction: { type: '', until: 0, active: false },
          handover: {
            candidate: true,
            default: 'take_over',
            choices: ['take_over', 'manual_only', 'close'],
          },
          exposure_known: true,
          conflict_pending: false,
          worst_case_exposure: 3050,
        },
      ],
      risk: {
        exposure_known: true,
        add_risk_allowed: true,
        position_notional: 3050,
        pending_worst_case_notional: 0,
        total_notional: 3050,
        by_symbol: { ETHUSDT: 3050 },
      },
      decisions_required: true,
      account: {
        account_key: 'gate:1',
        exposure_known: true,
        position_notional: 3050,
        pending_worst_case_notional: 0,
        total_notional: 3050,
        by_symbol: { ETHUSDT: 3050 },
      },
    })
    vi.mocked(api.startTrader).mockResolvedValue({
      desired_state: 'running',
      runtime_status: 'running',
      reason: '',
      run_id: 2,
      is_running: true,
      handover: { taken_over: ['lc-eth-1'] },
    })

    render(<AITradersPage />)
    fireEvent.click(await screen.findByRole('button', { name: '启动' }))
    expect(
      await screen.findByTestId('start-handover-modal')
    ).toBeInTheDocument()

    // Cancel sends zero POST /start calls.
    const cancelBtns = screen.getAllByRole('button', { name: '取消' })
    fireEvent.click(cancelBtns[cancelBtns.length - 1])
    expect(screen.queryByTestId('start-handover-modal')).toBeNull()
    expect(api.startTrader).not.toHaveBeenCalled()

    // Reopen and confirm.
    fireEvent.click(screen.getByRole('button', { name: '启动' }))
    expect(
      await screen.findByTestId('start-handover-modal')
    ).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '确认并启动' }))

    await waitFor(() => expect(api.startTrader).toHaveBeenCalledTimes(1))
    expect(api.startTrader).toHaveBeenCalledWith(
      'trader-1',
      expect.objectContaining({
        context_id: 'ctx-pos-1',
        decisions: [{ lifecycle_id: 'lc-eth-1', choice: 'take_over' }],
      })
    )
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(
        expect.stringContaining('已接管：1')
      )
    )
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

  it('counts and controls a desired-running restricted trader as active even when is_running is false', async () => {
    h.trader = {
      trader_id: 'trader-1',
      trader_name: 'demo',
      ai_model: 'model-1',
      exchange_id: 'exchange-1',
      is_running: false,
      desired_state: 'running',
      runtime_status: 'restricted',
    }
    vi.mocked(api.getTraderConfig).mockResolvedValue({
      trader_id: 'trader-1',
      trader_name: 'demo',
      ai_model: 'model-1',
      exchange_id: 'exchange-1',
      is_cross_margin: true,
      scan_interval_minutes: 3,
      initial_balance: 100,
      is_running: false,
      desired_state: 'running',
      runtime_status: 'restricted',
    })
    render(<AITradersPage />)

    expect(await screen.findByText(/1 个交易员运行中/)).toBeTruthy()
    expect(screen.getByTestId('trader-status-badge-trader-1')).toHaveTextContent(
      '受限'
    )
    expect(screen.getByRole('button', { name: '停止' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: '启动' })).toBeNull()
    expect(screen.getByRole('button', { name: '查看配置' })).toBeTruthy()
  })
})
