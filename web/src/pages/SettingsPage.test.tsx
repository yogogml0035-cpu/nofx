import '@/components/ui/test-dom'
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
import type { AIModel, ExchangeAccountStatus } from '../types'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  realModelModal: false,
  realExchangeModal: false,
  toastError: vi.fn(),
  toastWarning: vi.fn(),
  toastSuccess: vi.fn(),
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

vi.mock('../components/trader/ModelConfigModal', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../components/trader/ModelConfigModal')>()
  return {
    ModelConfigModal: (props: Record<string, unknown> & { onSave: (...args: unknown[]) => void }) =>
      h.realModelModal ? <actual.ModelConfigModal {...(props as any)} /> : (
        <button onClick={() => props.onSave('model-1', 'key')}>save model</button>
      ),
  }
})
vi.mock('../components/trader/ExchangeConfigModal', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../components/trader/ExchangeConfigModal')>()
  return {
    ExchangeConfigModal: (props: Record<string, unknown>) =>
      h.realExchangeModal ? <actual.ExchangeConfigModal {...(props as any)} /> : null,
  }
})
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
  h.realModelModal = false
  h.realExchangeModal = false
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
      expect(missing.className).not.toContain('bg-success')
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

  it('stacks model rows on narrow screens and keeps badges and titles intact', async () => {
    vi.mocked(api.getModelConfigs).mockResolvedValue([
      {
        ...models[2],
        name: 'Claude AI',
        contextWindow: 200000,
        maxOutputTokens: 32000,
      },
      {
        ...models[0],
        contextWindow: 1000000,
        maxOutputTokens: 65536,
      },
    ])
    renderPage('/settings?tab=models')

    await screen.findByText('Claude AI')
    const rows = screen.getAllByTestId('model-config-row')
    expect(rows).toHaveLength(2)
    for (const r of rows) {
      const classes = r.className.split(/\s+/)
      expect(classes).toContain('flex-col')
      expect(classes).toContain('items-stretch')
      expect(classes).toContain('sm:flex-row')
      expect(classes).toContain('sm:items-center')
    }
    const claudeRow = screen
      .getByText('Claude AI')
      .closest('button') as HTMLElement
    expect(within(claudeRow).getByText('Claude AI').textContent).toBe(
      'Claude AI'
    )
    expect(
      within(claudeRow).getByTestId('model-capability-summary').textContent
    ).toContain('context')
    const badge = within(claudeRow).getByText('Missing credentials')
    expect(badge.className).not.toContain('hidden')
    const badgeClasses = badge.parentElement?.className.split(/\s+/) ?? []
    expect(badgeClasses).toContain('flex-wrap')
    expect(badgeClasses).toContain('self-start')
    expect(badgeClasses).toContain('sm:self-center')
    expect(within(rows[1]).getByText('Active')).toBeInTheDocument()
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
      .mockResolvedValueOnce(undefined as never)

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

import { afterEach } from 'vitest'

function FullLocationProbe() {
  const loc = useLocation()
  return <output data-testid="full-loc">{loc.pathname + loc.hash}</output>
}

function settingsTree(url: string, confirm = true) {
  return (
    <MemoryRouter initialEntries={[url]}>
      {confirm ? (
        <ConfirmDialogProvider>
          <SettingsPage />
        </ConfirmDialogProvider>
      ) : (
        <SettingsPage />
      )}
      <FullLocationProbe />
    </MemoryRouter>
  )
}

afterEach(() => {
  h.realModelModal = false
  h.realExchangeModal = false
})

describe('SettingsPage about and notices direct link (U7)', () => {
  it('links to exact /faq#about in en and zh and navigates on click', async () => {
    h.language = 'en'
    const view = render(settingsTree('/settings?tab=models'))
    const link = screen.getByRole('link', { name: 'About & notices' })
    expect(link.getAttribute('href')).toBe('/faq#about')
    h.language = 'zh'
    view.rerender(settingsTree('/settings?tab=models'))
    const zhLink = screen.getByRole('link', { name: '关于与声明' })
    expect(zhLink.getAttribute('href')).toBe('/faq#about')
    h.language = 'en'
    view.rerender(settingsTree('/settings?tab=models'))
    fireEvent.click(screen.getByRole('link', { name: 'About & notices' }))
    expect(screen.getByTestId('full-loc').textContent).toBe('/faq#about')
  })
})

function seedModelApis() {
  const model = {
    id: 'model-1',
    name: 'Model One',
    provider: 'openai',
    enabled: true,
    has_api_key: true,
    usable: true,
    reasoningEffort: 'low',
    contextWindow: 100000,
    maxOutputTokens: 8000,
    api_protocol: 'openai_chat_completions',
  } as AIModel
  vi.mocked(api.getModelConfigs).mockResolvedValue([model])
  vi.mocked(api.getSupportedModels).mockResolvedValue([model])
}

describe('SettingsPage modal model save errors (M1)', () => {
  it('shows persistent safe error inside open modal with details and language re-render without new calls', async () => {
    h.realModelModal = true
    seedModelApis()
    const modelCallsBefore: number[] = []
    vi.mocked(api.updateModelConfigs).mockReset().mockRejectedValueOnce(
      new ApiError('raw SQL http://10.9.9.9/secret', undefined, undefined, 400, {
        code: 'REASONING_EFFORT_UNSUPPORTED',
        operation_id: 'op-safe-77',
      })
    )
    const view = render(settingsTree('/settings?tab=models'))
    fireEvent.click(await screen.findByText('Model One'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Save Configuration' })
    )
    const alert = await screen.findByTestId('model-save-error')
    expect(dialog).toContainElement(alert)
    expect(alert).toHaveTextContent('does not support the selected thinking effort')
    fireEvent.click(screen.getByTestId('model-error-details-trigger'))
    const details = await screen.findByTestId('model-error-details-content')
    expect(details).toHaveTextContent('REASONING_EFFORT_UNSUPPORTED')
    expect(details).toHaveTextContent('op-safe-77')
    expect(document.body.textContent).not.toContain('10.9.9.9')
    modelCallsBefore.push(
      vi.mocked(api.updateModelConfigs).mock.calls.length,
      vi.mocked(api.getModelConfigs).mock.calls.length
    )
    h.language = 'zh'
    view.rerender(settingsTree('/settings?tab=models'))
    await waitFor(() =>
      expect(screen.getByTestId('model-save-error')).toHaveTextContent(
        '当前模型不支持所选思考强度'
      )
    )
    expect(screen.getByTestId('model-error-details-trigger')).toHaveAttribute(
      'aria-expanded',
      'true'
    )
    expect(screen.getByTestId('model-error-details-trigger')).toHaveTextContent(
      '详情'
    )
    expect(vi.mocked(api.updateModelConfigs).mock.calls.length).toBe(modelCallsBefore[0])
    expect(vi.mocked(api.getModelConfigs).mock.calls.length).toBe(modelCallsBefore[1])
  })

  it('shows generic failure with no details trigger when response lacks safe code', async () => {
    h.realModelModal = true
    seedModelApis()
    vi.mocked(api.updateModelConfigs).mockReset().mockRejectedValueOnce(
      new ApiError('RAW_SQL_DETAIL http://10.9.9.9', undefined, undefined, 500, {
        error: 'RAW_SQL_DETAIL',
      })
    )
    render(settingsTree('/settings?tab=models'))
    fireEvent.click(await screen.findByText('Model One'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Save Configuration' })
    )
    const alert = await screen.findByTestId('model-save-error')
    expect(alert).toHaveTextContent('Failed to save model config')
    expect(screen.queryByTestId('model-error-details-trigger')).toBeNull()
    expect(document.body.textContent).not.toContain('RAW_SQL_DETAIL')
    expect(document.body.textContent).not.toContain('10.9.9.9')
  })
})

describe('SettingsPage force flow safe warnings and nested dialogs', () => {
  it('hides trader_id without name, Escape closes only confirm, force failure stays in modal', async () => {
    h.realModelModal = true
    seedModelApis()
    vi.mocked(api.updateModelConfigs)
      .mockReset()
      .mockRejectedValueOnce(
        new ApiError('conflict', undefined, undefined, 409, {
          code: 'MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS',
          affected_traders: [
            { trader_id: 'uuid-hidden-1' },
            { trader_id: 'uuid-hidden-2', trader_name: 'Beta' },
          ],
        })
      )
      .mockRejectedValueOnce(
        new ApiError('conflict', undefined, undefined, 409, {
          code: 'MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS',
          affected_traders: [
            { trader_id: 'uuid-hidden-1' },
            { trader_id: 'uuid-hidden-2', trader_name: 'Beta' },
          ],
        })
      )
      .mockRejectedValueOnce(
        new ApiError('raw desired_state', undefined, undefined, 500, {
          code: 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS',
          stopped_traders: 1,
          error: 'raw desired_state',
          warning: 'raw runtime_status SQL',
        })
      )
    render(settingsTree('/settings?tab=models'))
    fireEvent.click(await screen.findByText('Model One'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Save Configuration' })
    )
    const alertDialog = await screen.findByRole('alertdialog')
    expect(alertDialog).toHaveTextContent('Beta')
    expect(alertDialog.textContent).not.toContain('uuid-hidden-1')
    expect(alertDialog.textContent).not.toContain('uuid-hidden-2')
    fireEvent.keyDown(alertDialog, { key: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).toBeNull()
    )
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(api.updateModelConfigs).toHaveBeenCalledTimes(1)

    fireEvent.click(
      screen.getByRole('button', { name: 'Save Configuration' })
    )
    const secondConfirm = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(secondConfirm).getByRole('button', {
        name: 'Force apply and stop traders',
      })
    )
    const failAlert = await screen.findByTestId('model-save-error')
    expect(screen.getByRole('dialog')).toContainElement(failAlert)
    expect(failAlert).toHaveTextContent('1 affected trader(s) were already stopped')
    expect(failAlert.textContent).not.toContain('desired_state')
    expect(failAlert.textContent).not.toContain('runtime_status')
    expect(failAlert.textContent).not.toContain('SQL')
  })

  it('uses backend stopped_traders count in force success toast and closes modal', async () => {
    seedModelApis()
    vi.mocked(api.updateModelConfigs)
      .mockReset()
      .mockRejectedValueOnce(
        new ApiError('conflict', undefined, undefined, 409, {
          code: 'MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS',
          affected_traders: [{ trader_id: 'a1', trader_name: 'Alpha' }],
        })
      )
      .mockResolvedValueOnce({
        forced: true,
        stopped_traders: 3,
        reload_pending: true,
      } as never)
    render(settingsTree('/settings?tab=models'))
    fireEvent.click(
      await screen.findByRole('button', { name: 'Add Model' })
    )
    const beforeFetch = vi.mocked(api.getModelConfigs).mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: 'save model' }))
    await screen.findByText('Model change affects running traders')
    fireEvent.click(
      screen.getByRole('button', { name: 'Force apply and stop traders' })
    )
    await waitFor(() =>
      expect(h.toastWarning).toHaveBeenCalledWith(
        expect.stringContaining('3 affected trader(s) were stopped')
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: 'save model' })
      ).toBeNull()
    )
    expect(vi.mocked(api.getModelConfigs).mock.calls.length).toBeGreaterThan(beforeFetch)
  })
})

import type { Exchange } from '../types'

describe('SettingsPage exchange blank-secret preserve and readback', () => {
  it('submits empty secrets on edit, refreshes from server and renders readback state', async () => {
    h.realExchangeModal = true
    const okx = {
      id: 'ex-1',
      exchange_type: 'okx',
      account_name: 'OKX Main',
      name: 'OKX Futures',
      type: 'cex',
      enabled: true,
      has_api_key: true,
      has_secret_key: true,
      has_passphrase: true,
      testnet: false,
    } as Exchange
    vi.mocked(api.getExchangeConfigs).mockReset().mockResolvedValue([okx])
    vi.mocked(api.updateExchangeConfigsEncrypted)
      .mockReset()
      .mockResolvedValue(undefined as never)
    render(settingsTree('/settings?tab=exchanges'))
    const row = await screen.findByText('OKX Main')
    fireEvent.click(row.closest('button') as HTMLElement)
    await screen.findByDisplayValue('OKX Main')
    const secrets = Array.from(
      document.querySelectorAll('input[type="password"]')
    ) as HTMLInputElement[]
    expect(secrets.length).toBe(3)
    for (const el of secrets) {
      expect(el.type).toBe('password')
      expect(el.value).toBe('')
    }
    fireEvent.click(screen.getByRole('checkbox', { name: /Use Testnet/i }))
    vi.mocked(api.getExchangeAccountState).mockResolvedValue({
      states: {
        'ex-1': {
          exchange_id: 'ex-1',
          status: 'ok',
          display_balance: '88.00 USDT',
        },
      },
    } as never)
    const exCallsBefore = vi.mocked(api.getExchangeConfigs).mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: /Save Configuration/ }))
    await waitFor(() =>
      expect(api.updateExchangeConfigsEncrypted).toHaveBeenCalledTimes(1)
    )
    const req = vi.mocked(api.updateExchangeConfigsEncrypted).mock.calls[0][0] as {
      exchanges: Record<string, Record<string, unknown>>
    }
    expect(req.exchanges['ex-1'].api_key).toBe('')
    expect(req.exchanges['ex-1'].secret_key).toBe('')
    expect(req.exchanges['ex-1'].passphrase).toBe('')
    expect(req.exchanges['ex-1'].testnet).toBe(true)
    await waitFor(() =>
      expect(
        vi.mocked(api.getExchangeConfigs).mock.calls.length
      ).toBeGreaterThan(exCallsBefore)
    )
    expect(await screen.findByText('88.00 USDT')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })
})

describe('SettingsPage exchange account status localization', () => {
  it('renders localized status text and never raw status enum in zh and en', async () => {
    const cases: Array<[string, string, string]> = [
      ['permission_denied', 'Insufficient permissions', '凭证权限不足'],
      ['missing_credentials', 'Missing credentials', '缺少凭证'],
      ['invalid_credentials', 'Invalid credentials', '凭证无效'],
      ['disabled', 'Account disabled', '账户已停用'],
      ['unavailable', 'Temporarily unavailable', '暂不可用'],
      ['mystery_backend_state', 'Unknown reason', '未知原因'],
    ]
    vi.mocked(api.getExchangeConfigs).mockResolvedValue([
      {
        id: 'ex-status-1',
        exchange_type: 'gate',
        account_name: 'Gate Status',
        name: 'Gate Status',
        type: 'cex',
        enabled: true,
      },
    ])
    for (const [status, enText, zhText] of cases) {
      vi.mocked(api.getExchangeAccountState).mockResolvedValue({
        states: {
          'ex-status-1': {
            exchange_id: 'ex-status-1',
            status: status as ExchangeAccountStatus,
            checked_at: '2026-12-30T00:00:00Z',
          },
        },
      })
      for (const [lang, expected] of [
        ['en', enText],
        ['zh', zhText],
      ] as const) {
        h.language = lang
        const view = renderPage('/settings?tab=exchanges')
        const cardBtn = await screen.findByRole('button', {
          name: /Gate Status/,
        })
        await waitFor(() => expect(cardBtn.textContent).toContain(expected))
        expect(cardBtn.textContent).toContain(
          lang === 'zh' ? '余额不可用：' : 'Balance unavailable:'
        )
        const rawBadge = `${
          lang === 'zh' ? '余额不可用：' : 'Balance unavailable:'
        } ${status}`
        expect(cardBtn.textContent).not.toContain(rawBadge)
        view.unmount()
      }
    }
  })
})
