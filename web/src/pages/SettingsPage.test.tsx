import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import {
  BrowserRouter,
  MemoryRouter,
  useLocation,
  useNavigate,
} from 'react-router-dom'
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
    keys: ['account', 'models', 'exchanges', 'telegram'],
    panels: [
      'Change Password',
      'Add Model',
      'Add Exchange',
      'Configure Telegram Bot',
    ],
  },
  zh: {
    tabs: ['账号', 'AI 模型', '交易所', 'Telegram'],
    keys: ['account', 'models', 'exchanges', 'telegram'],
    panels: ['修改密码', '添加模型', '添加交易所', '配置 Telegram 机器人'],
  },
} as const

function LocationProbe() {
  const location = useLocation()
  return <output data-testid="location">{location.search}</output>
}

function JumpTo({ to }: { to: string }) {
  const navigate = useNavigate()
  return <button onClick={() => navigate(to)}>jump</button>
}

function renderPage(url = '/settings') {
  return render(
    <MemoryRouter initialEntries={[url]}>
      <SettingsPage />
      <LocationProbe />
    </MemoryRouter>
  )
}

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
      renderPage()
      for (const [index, tab] of copy[language].tabs.entries()) {
        const button = screen.getByRole('tab', { name: tab })
        expect(button).toHaveAttribute('aria-label', tab)
        fireEvent.click(button)
        expect(button).toHaveAttribute('aria-selected', 'true')
        expect(
          screen.getByText(copy[language].panels[index])
        ).toBeInTheDocument()
        expect(screen.getByTestId('location')).toHaveTextContent(
          `?tab=${copy[language].keys[index]}`
        )
      }
    }
  )

  it.each([
    ['/settings?tab=models', 'AI Models'],
    ['/settings?tab=exchanges', 'Exchanges'],
    ['/settings?tab=unknown', 'Account'],
    ['/settings', 'Account'],
  ])('opens %s on the %s tab', async (url, selected) => {
    renderPage(url)

    const tabs = screen.getAllByRole('tab')
    expect(tabs).toHaveLength(4)
    expect(
      tabs.filter((tab) => tab.getAttribute('aria-selected') === 'true')
    ).toEqual([screen.getByRole('tab', { name: selected })])
  })

  it('writes ?tab= with replace so Back leaves the settings page', () => {
    window.history.replaceState({}, '', '/settings')
    const historyLength = window.history.length
    render(
      <BrowserRouter>
        <SettingsPage />
      </BrowserRouter>
    )

    fireEvent.click(screen.getByRole('tab', { name: 'AI Models' }))

    expect(window.location.search).toBe('?tab=models')
    expect(window.history.length).toBe(historyLength)
  })

  it('follows an external URL change', async () => {
    render(
      <MemoryRouter initialEntries={['/settings?tab=models']}>
        <SettingsPage />
        <JumpTo to="/settings?tab=exchanges" />
      </MemoryRouter>
    )
    await screen.findByText('Add Model')

    fireEvent.click(screen.getByRole('button', { name: 'jump' }))

    expect(
      await screen.findByRole('button', { name: 'Add Exchange' })
    ).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Exchanges' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
  })
})

describe('model list protocol and availability', () => {
  const models: AIModel[] = [
    {
      id: 'openai',
      name: 'OpenAI',
      provider: 'openai',
      enabled: true,
      has_api_key: true,
      api_protocol: 'openai_responses',
      usable: true,
    },
    {
      id: 'deepseek',
      name: 'DeepSeek',
      provider: 'deepseek',
      enabled: false,
      has_api_key: true,
      api_protocol: 'openai_chat_completions',
      usable: false,
    },
    {
      id: 'claude',
      name: 'Claude',
      provider: 'claude',
      enabled: true,
      has_api_key: false,
      api_protocol: 'anthropic_messages',
      usable: false,
    },
  ]

  function row(name: string): HTMLElement {
    return screen.getByText(name).closest('button') as HTMLElement
  }

  it.each([
    ['en', 'Missing credentials'],
    ['zh', '缺少凭证'],
  ] as const)(
    'badges the protocol and the credential gap in %s',
    async (language, label) => {
      h.language = language
      vi.mocked(api.getModelConfigs).mockResolvedValue(models)
      renderPage()
      fireEvent.click(
        screen.getByRole('tab', {
          name: language === 'zh' ? 'AI 模型' : 'AI Models',
        })
      )

      await screen.findByText('OpenAI')
      expect(within(row('OpenAI')).getByText('Responses')).toBeInTheDocument()
      expect(
        within(row('DeepSeek')).getByText('Chat Completions')
      ).toBeInTheDocument()
      expect(within(row('Claude')).getByText('Messages')).toBeInTheDocument()

      const missing = within(row('Claude')).getByText(label)
      expect(missing.className).not.toContain('bg-nofx-success')
      expect(
        within(row('Claude')).queryByText(
          language === 'zh' ? '已启用' : 'Active'
        )
      ).not.toBeInTheDocument()
      expect(
        within(row('OpenAI')).getByText(language === 'zh' ? '已启用' : 'Active')
      ).toBeInTheDocument()
      expect(within(row('DeepSeek')).queryByText(label)).not.toBeInTheDocument()
    }
  )

  it('treats a missing usable flag as not usable', async () => {
    h.language = 'en'
    vi.mocked(api.getModelConfigs).mockResolvedValue([
      { ...models[0], usable: undefined },
    ])
    renderPage()
    fireEvent.click(screen.getByRole('tab', { name: 'AI Models' }))

    await screen.findByText('OpenAI')
    expect(
      within(row('OpenAI')).getByText('Missing credentials')
    ).toBeInTheDocument()
    expect(screen.queryByText('Active')).not.toBeInTheDocument()
  })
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
        <MemoryRouter>
          <SettingsPage />
        </MemoryRouter>
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('tab', { name: 'AI Models' }))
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

  it('shows only safe localized business reasons on model save and force failures', async () => {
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

    vi.mocked(api.updateModelConfigs).mockRejectedValueOnce(
      new ApiError('Update model failed: sqlite RAW_SQL_DETAIL http://10.9.9.9', undefined, undefined, 500, {
        code: 'UNLISTED_INTERNAL_ERROR',
        error: 'sqlite RAW_SQL_DETAIL',
      })
    )
    const firstRender = render(
      <ConfirmDialogProvider>
        <MemoryRouter>
          <SettingsPage />
        </MemoryRouter>
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('tab', { name: 'AI Models' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Add Model' }))
    fireEvent.click(screen.getByRole('button', { name: 'save model' }))
    await waitFor(() => expect(h.toastError).toHaveBeenCalled())
    expect(h.toastError).toHaveBeenLastCalledWith('Failed to save model config')
    for (const call of h.toastError.mock.calls) {
      expect(String(call[0])).not.toContain('RAW_SQL_DETAIL')
      expect(String(call[0])).not.toContain('10.9.9.9')
    }
    firstRender.unmount()

    h.toastError.mockClear()
    vi.mocked(api.updateModelConfigs)
      .mockReset()
      .mockRejectedValueOnce(
        new ApiError('conflict', undefined, undefined, 409, {
          code: 'MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS',
          affected_traders: [{ trader_id: 'trader-1', trader_name: 'demo' }],
        })
      )
      .mockRejectedValueOnce(
        new ApiError('Update model big failed: sqlite RAW_FORCE_SQL', undefined, undefined, 500, {
          code: 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS',
          stopped_traders: 1,
          error: 'Update model big failed: sqlite RAW_FORCE_SQL',
          warning: {
            code: 'MODEL_FORCED_STOP_WRITE_FAILED',
            params: { stopped_traders: 1 },
          },
        })
      )
    render(
      <ConfirmDialogProvider>
        <MemoryRouter>
          <SettingsPage />
        </MemoryRouter>
      </ConfirmDialogProvider>
    )
    fireEvent.click(screen.getByRole('tab', { name: 'AI Models' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Add Model' }))
    fireEvent.click(screen.getByRole('button', { name: 'save model' }))

    const confirmTitle = await screen.findByText('Model change affects running traders')
    const dialogText = confirmTitle.parentElement?.parentElement?.textContent || ''
    expect(dialogText).not.toContain('desired_state')
    expect(dialogText).not.toContain('runtime_status')
    expect(dialogText).not.toContain('model_capability_reduced')

    fireEvent.click(
      screen.getByRole('button', { name: 'Force apply and stop traders' })
    )
    await waitFor(() => expect(h.toastError).toHaveBeenCalled())
    const lastCall = h.toastError.mock.calls[h.toastError.mock.calls.length - 1]
    expect(lastCall?.[0]).toBe(
      'Model config was not saved; 1 affected trader(s) were already stopped and must be started manually.'
    )
    expect(lastCall?.[1]).toBeUndefined()
    for (const call of h.toastError.mock.calls) {
      expect(String(call[0])).not.toContain('RAW_FORCE_SQL')
      expect(String(call[0])).not.toContain('desired_state')
      expect(String(call[0])).not.toContain('runtime_status')
    }
  })
})
