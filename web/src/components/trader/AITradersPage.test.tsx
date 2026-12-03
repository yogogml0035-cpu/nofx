import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { AITradersPage } from './AITradersPage'
import { api } from '../../lib/api'
import type { TraderInfo } from '../../types'

// N2: the stop endpoint returns a localized InFlightOrderStopWarning; the page
// must show it next to (not instead of) the "Stopped" toast.

const h = vi.hoisted(() => ({
  language: 'zh' as 'zh' | 'en' | 'id',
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
    toggleCompetition: vi.fn(),
    updateModelConfigs: vi.fn(),
    createExchangeEncrypted: vi.fn(),
    deleteExchange: vi.fn(),
    updateExchangeConfigsEncrypted: vi.fn(),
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

const stoppedLabel: Record<'zh' | 'en' | 'id', string> = {
  zh: '已停止',
  en: 'Stopped',
  id: 'Dihentikan',
}

const stopButtonLabel: Record<'zh' | 'en' | 'id', string> = {
  zh: '停止',
  en: 'Stop',
  id: 'Berhenti',
}

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'zh'
  vi.mocked(api.getModelConfigs).mockResolvedValue([])
  vi.mocked(api.getExchangeConfigs).mockResolvedValue([])
  vi.mocked(api.getSupportedModels).mockResolvedValue([])
  vi.mocked(api.getExchangeAccountState).mockResolvedValue({ states: {} })
})

async function stopTraderThroughUI(
  language: 'zh' | 'en' | 'id',
  warning?: string
) {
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

  it('shows the localized in-flight warning in id', async () => {
    const warning =
      'Dihentikan. Permintaan yang sudah terkirim ke bursa tidak dapat dibatalkan dan mungkin masih tereksekusi.'
    await stopTraderThroughUI('id', warning)
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(stoppedLabel.id)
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
