import '@/components/ui/test-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { toast } from 'sonner'
import { TelegramConfigModal } from './TelegramConfigModal'
import { api } from '../../lib/api'
import type { AIModel, TelegramConfig } from '../../types'

const TOKEN_PLACEHOLDER = '123456789:ABCdefGHIjklmNOPQRstuvwxYZ'
const VALID_TOKEN = '123456789:ABCdefGHIjklmNOPQRstuvwxYZabcDEF123456'
const pendingConfig: TelegramConfig = {
  token_masked: '123456:ABC***XYZ',
  is_bound: false,
}
const enabledModel: AIModel = {
  id: 'm1',
  name: 'T01 Model',
  provider: 'synthetic',
  enabled: true,
}

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    info: vi.fn(),
    warning: vi.fn(),
  },
}))

vi.mock('../../lib/api', () => ({
  api: {
    getTelegramConfig: vi.fn(),
    getModelConfigs: vi.fn(),
    updateTelegramConfig: vi.fn(),
    unbindTelegram: vi.fn(),
    updateTelegramModel: vi.fn(),
    createTelegramBindToken: vi.fn(),
  },
}))

function renderModal() {
  return render(<TelegramConfigModal onClose={() => {}} language="en" />)
}

async function openTokenForm() {
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: /Check Status/i })
    ).toBeInTheDocument()
  )
  fireEvent.click(screen.getByRole('button', { name: /Reconfigure Token/i }))
}

describe('TelegramConfigModal', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.mocked(api.getTelegramConfig).mockResolvedValue(pendingConfig)
    vi.mocked(api.getModelConfigs).mockResolvedValue([enabledModel])
  })

  it('saves the pasted token with the selected model', async () => {
    renderModal()
    await openTokenForm()

    fireEvent.change(screen.getByPlaceholderText(TOKEN_PLACEHOLDER), {
      target: { value: ` ${VALID_TOKEN} ` },
    })
    const modelTrigger = screen.getByRole('button', {
      name: 'Select AI Model (optional)',
    })
    fireEvent.click(modelTrigger)
    const listbox = await screen.findByRole('listbox')
    fireEvent.click(
      within(listbox).getByRole('option', {
        name: 'T01 Model (synthetic)',
      })
    )
    expect(modelTrigger).toHaveTextContent('T01 Model (synthetic)')
    await waitFor(() => expect(modelTrigger).toHaveFocus())
    fireEvent.click(screen.getByRole('button', { name: /Save & Continue/i }))

    await waitFor(() =>
      expect(api.updateTelegramConfig).toHaveBeenCalledWith(VALID_TOKEN, 'm1')
    )
  })

  it('rejects a malformed token without calling the API', async () => {
    renderModal()
    await openTokenForm()

    fireEvent.change(screen.getByPlaceholderText(TOKEN_PLACEHOLDER), {
      target: { value: 'not-a-token' },
    })
    fireEvent.click(screen.getByRole('button', { name: /Save & Continue/i }))

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        'Invalid Bot Token format. Expected "numbers:alphanumeric"'
      )
    )
    expect(api.updateTelegramConfig).not.toHaveBeenCalled()
  })

  it('moves to the active step when the binding check finds the bot bound', async () => {
    renderModal()
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: /Check Status/i })
      ).toBeInTheDocument()
    )
    vi.mocked(api.getTelegramConfig).mockResolvedValue({
      ...pendingConfig,
      is_bound: true,
      model_id: 'm1',
    })

    fireEvent.click(screen.getByRole('button', { name: /Check Status/i }))

    await waitFor(() =>
      expect(screen.getByText('Telegram Bot is Active!')).toBeInTheDocument()
    )
    expect(api.getTelegramConfig).toHaveBeenCalledTimes(2)
  })

  it('generates a bind token on step 1 and displays the /start command', async () => {
    vi.mocked(api.createTelegramBindToken).mockResolvedValueOnce({
      token: 'tok123',
      command: '/start tok123',
      expires_at: new Date(Date.now() + 120_000).toISOString(),
      expires_in_seconds: 120,
    })
    renderModal()
    const btn = await screen.findByRole('button', {
      name: 'Generate bind token',
    })
    fireEvent.click(btn)

    await waitFor(() =>
      expect(api.createTelegramBindToken).toHaveBeenCalledTimes(1)
    )
    expect(await screen.findByText('/start tok123')).toBeInTheDocument()
    expect(screen.getByText(/Expires at/)).toBeInTheDocument()
  })

  it('clears the displayed bind token when Unbind is clicked', async () => {
    vi.mocked(api.getTelegramConfig)
      .mockResolvedValueOnce({ ...pendingConfig, is_bound: true, model_id: 'm1' })
      .mockResolvedValueOnce(pendingConfig)
    vi.mocked(api.createTelegramBindToken).mockResolvedValueOnce({
      token: 'tok789',
      command: '/start tok789',
      expires_at: new Date(Date.now() + 120_000).toISOString(),
      expires_in_seconds: 120,
    })
    vi.mocked(api.unbindTelegram).mockResolvedValueOnce(undefined)

    renderModal()
    const genBtn = await screen.findByRole('button', {
      name: 'Generate bind token',
    })
    fireEvent.click(genBtn)
    expect(await screen.findByText('/start tok789')).toBeInTheDocument()

    const unbindBtn = screen.getByRole('button', { name: /Unbind Account/i })
    fireEvent.click(unbindBtn)

    await waitFor(() => expect(api.unbindTelegram).toHaveBeenCalledTimes(1))
    expect(screen.queryByText('/start tok789')).not.toBeInTheDocument()
  })
})

const twoModels: AIModel[] = [
  { id: 'm1', name: 'Alpha GPT', provider: 'openai', enabled: true },
  { id: 'm2', name: 'Beta Claude', provider: 'anthropic', enabled: true },
]

describe('TelegramConfigModal shadcn controls and masked bot token', () => {
  it('keeps bot token password input and never renders full token after save', async () => {
    vi.mocked(api.getTelegramConfig)
      .mockResolvedValueOnce(pendingConfig)
      .mockResolvedValue({ ...pendingConfig, token_masked: '123456:ABC***XYZ' })
    vi.mocked(api.updateTelegramConfig).mockResolvedValue(undefined as never)
    renderModal()
    await openTokenForm()
    const tokenInput = screen.getByPlaceholderText(TOKEN_PLACEHOLDER)
    expect(tokenInput).toHaveAttribute('type', 'password')
    fireEvent.change(tokenInput, { target: { value: VALID_TOKEN } })
    const beforeCalls = vi.mocked(api.getTelegramConfig).mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: /Save & Continue/i }))
    await waitFor(() =>
      expect(vi.mocked(api.getTelegramConfig).mock.calls.length).toBeGreaterThan(beforeCalls)
    )
    expect(await screen.findByText('123456:ABC***XYZ')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(VALID_TOKEN)
  })

  it('filters model Combobox by typing and selects with ArrowDown and Enter', async () => {
    vi.mocked(api.getModelConfigs).mockResolvedValue(twoModels)
    vi.mocked(api.updateTelegramConfig).mockResolvedValue(undefined as never)
    renderModal()
    await openTokenForm()
    const trigger = screen.getByRole('button', {
      name: 'Select AI Model (optional)',
    })
    fireEvent.click(trigger)
    const search = await screen.findByRole('combobox', {
      name: /Search models/,
    })
    fireEvent.change(search, { target: { value: 'Beta' } })
    await waitFor(() =>
      expect(screen.getAllByRole('option')).toHaveLength(1)
    )
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'Enter' })
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(trigger).toHaveTextContent('Beta Claude (anthropic)')
    fireEvent.change(screen.getByPlaceholderText(TOKEN_PLACEHOLDER), {
      target: { value: VALID_TOKEN },
    })
    fireEvent.click(screen.getByRole('button', { name: /Save & Continue/i }))
    await waitFor(() =>
      expect(api.updateTelegramConfig).toHaveBeenCalledWith(VALID_TOKEN, 'm2')
    )
  })

  it('filters bound-bot model Combobox and saves selected model id', async () => {
    vi.mocked(api.getTelegramConfig).mockResolvedValue({
      ...pendingConfig,
      is_bound: true,
      model_id: 'm1',
    })
    vi.mocked(api.getModelConfigs).mockResolvedValue(twoModels)
    vi.mocked(api.updateTelegramModel).mockResolvedValue(undefined as never)
    renderModal()
    await screen.findByText('Telegram Bot is Active!')
    const trigger = screen.getByRole('button', {
      name: 'AI Model (for natural language)',
    })
    fireEvent.click(trigger)
    const search = await screen.findByRole('combobox', {
      name: /Search models/,
    })
    fireEvent.change(search, { target: { value: 'Beta' } })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(1))
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'Enter' })
    await waitFor(() => expect(trigger).toHaveTextContent('Beta Claude'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(api.updateTelegramModel).toHaveBeenCalledWith('m2')
    )
  })
})

describe('TelegramConfigModal binding command guidance', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.mocked(api.getTelegramConfig).mockResolvedValue(pendingConfig)
    vi.mocked(api.getModelConfigs).mockResolvedValue([enabledModel])
  })

  const codeTexts = () =>
    Array.from(document.querySelectorAll('code')).map((el) => el.textContent)

  it('guides full /start <token> without bare /start code chip in en and zh', async () => {
    const { unmount } = renderModal()
    await screen.findByRole('button', { name: /Check Status/i })
    expect(codeTexts()).not.toContain('/start')
    expect(
      screen.getByText('Generate a bind token below and copy the command')
    ).toBeInTheDocument()
    const banner = screen.getByText(/Waiting for/)
    expect(banner.textContent).toContain('/start <token>')
    expect(banner.textContent).not.toContain('/start...')
    unmount()

    render(<TelegramConfigModal onClose={() => {}} language="zh" />)
    await screen.findByRole('button', { name: /检查绑定状态/ })
    expect(codeTexts()).not.toContain('/start')
    expect(
      screen.getByText('点击下方生成绑定令牌并复制命令')
    ).toBeInTheDocument()
    const zhBanner = screen.getByText(/等待发送绑定命令/)
    expect(zhBanner.textContent).toContain('/start <token>')
    expect(zhBanner.textContent).not.toMatch(/[{}]/)
  })

  it('noStartReceived toast asks for full /start <token> command in en and zh', async () => {
    const { unmount } = renderModal()
    fireEvent.click(
      await screen.findByRole('button', { name: /Check Status/i })
    )
    await waitFor(() => expect(toast.info).toHaveBeenCalledTimes(1))
    const enMsg = String(vi.mocked(toast.info).mock.calls[0][0])
    expect(enMsg).toContain('/start <token>')
    expect(enMsg).not.toMatch(/[{}]/)
    unmount()

    render(<TelegramConfigModal onClose={() => {}} language="zh" />)
    fireEvent.click(await screen.findByRole('button', { name: /检查绑定状态/ }))
    await waitFor(() => expect(toast.info).toHaveBeenCalledTimes(2))
    const zhMsg = String(vi.mocked(toast.info).mock.calls[1][0])
    expect(zhMsg).toContain('/start <token>')
    expect(zhMsg).not.toMatch(/[{}]/)
  })

  it('hides pending prompts when config becomes bound at step 1', async () => {
    vi.mocked(api.getTelegramConfig)
      .mockResolvedValueOnce(pendingConfig)
      .mockResolvedValueOnce({ ...pendingConfig, is_bound: true })
    vi.mocked(api.updateTelegramConfig).mockResolvedValue(undefined as never)
    renderModal()
    fireEvent.click(
      await screen.findByRole('button', { name: /Reconfigure Token/i })
    )
    fireEvent.change(screen.getByPlaceholderText(TOKEN_PLACEHOLDER), {
      target: { value: VALID_TOKEN },
    })
    fireEvent.click(screen.getByRole('button', { name: /Save & Continue/i }))
    await waitFor(() => expect(api.getTelegramConfig).toHaveBeenCalledTimes(2))
    await act(async () => {})
    expect(screen.queryByRole('button', { name: /Check Status/i })).toBeNull()
    expect(screen.queryByText(/Waiting for|等待/)).toBeNull()
  })
})
