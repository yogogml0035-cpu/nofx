import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { SettingsPage } from './SettingsPage'
import { api } from '../lib/api'
import { ApiError } from '../lib/httpClient'
import { ConfirmDialogProvider } from '../components/common/ConfirmDialog'
import type { AIModel } from '../types'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  toastError: vi.fn(),
  toastWarning: vi.fn(),
}))

vi.mock('sonner', () => ({
  toast: {
    success: (...args: unknown[]) => h.toastSuccess(...args),
    error: (...args: unknown[]) => h.toastError(...args),
    warning: (...args: unknown[]) => h.toastWarning(...args),
    info: vi.fn(),
  },
}))

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({ user: { email: 'owner@example.test' } }),
}))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

vi.mock('../lib/api', () => ({
  api: {
    getModelConfigs: vi.fn(),
    getSupportedModels: vi.fn(),
    getExchangeConfigs: vi.fn(),
    getExchangeAccountState: vi.fn(),
    updateModelConfigs: vi.fn(),
    updateExchangeConfigsEncrypted: vi.fn(),
    createExchangeEncrypted: vi.fn(),
    deleteExchange: vi.fn(),
  },
}))

vi.mock('../components/trader/ModelConfigModal', () => ({
  ModelConfigModal: ({ onSave }: { onSave: (...args: unknown[]) => void }) => (
    <button onClick={() => onSave('model-1', 'key')}>save model</button>
  ),
}))
vi.mock('../components/trader/ExchangeConfigModal', () => ({
  ExchangeConfigModal: () => null,
}))
vi.mock('../components/trader/TelegramConfigModal', () => ({
  TelegramConfigModal: () => null,
}))

const copy = {
  en: {
    tabs: ['Account', 'AI Models', 'Exchanges', 'Telegram'],
    panels: [
      'Change Password',
      'Add Model',
      'Add Exchange',
      'Configure Telegram Bot',
    ],
  },
  zh: {
    tabs: ['账号', 'AI 模型', '交易所', 'Telegram'],
    panels: ['修改密码', '添加模型', '添加交易所', '配置 Telegram 机器人'],
  },
} as const

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'en'
  vi.mocked(api.getModelConfigs).mockResolvedValue([])
  vi.mocked(api.getSupportedModels).mockResolvedValue([])
  vi.mocked(api.getExchangeConfigs).mockResolvedValue([])
  vi.mocked(api.getExchangeAccountState).mockResolvedValue({ states: {} })
})

describe('settings tabs', () => {
  it.each(['en', 'zh'] as const)(
    'opens all four tabs in %s',
    async (language) => {
      h.language = language
      render(<SettingsPage />)
      copy[language].tabs.forEach((tab, index) => {
        fireEvent.click(screen.getByRole('button', { name: tab }))
        expect(
          screen.getByText(copy[language].panels[index])
        ).toBeInTheDocument()
      })
    }
  )
})

describe('model capability conflict', () => {
  it('asks before forcing the change and retries with force', async () => {
    h.language = 'en'
    const model: AIModel = {
      id: 'model-1',
      name: 'Test Model',
      provider: 'test-provider',
      enabled: true,
      apiKey: '',
    } as AIModel
    vi.mocked(api.getModelConfigs).mockResolvedValue([model])
    vi.mocked(api.getSupportedModels).mockResolvedValue([model])
    vi.mocked(api.updateModelConfigs)
      .mockRejectedValueOnce(
        new ApiError('conflict', undefined, undefined, 409, {
          code: 'MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS',
          affected_traders: [{ trader_id: 'trader-1', trader_name: 'demo' }],
        })
      )
      .mockResolvedValueOnce(undefined)

    render(
      <ConfirmDialogProvider>
        <SettingsPage />
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: 'AI Models' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Add Model' }))
    fireEvent.click(screen.getByRole('button', { name: 'save model' }))

    expect(
      await screen.findByText('Model change affects running traders')
    ).toBeInTheDocument()
    expect(screen.getByText(/demo/)).toBeInTheDocument()
    fireEvent.click(
      screen.getByRole('button', { name: 'Force apply and stop traders' })
    )

    await waitFor(() => expect(api.updateModelConfigs).toHaveBeenCalledTimes(2))
    const [first, second] = vi
      .mocked(api.updateModelConfigs)
      .mock.calls.map((call) => call[0])
    expect(first.force).toBeUndefined()
    expect(second.force).toBe(true)
    expect(second.models).toEqual(first.models)
    await waitFor(() =>
      expect(h.toastWarning).toHaveBeenCalledWith(
        expect.stringContaining('affected trader(s) were stopped')
      )
    )
  })
})
