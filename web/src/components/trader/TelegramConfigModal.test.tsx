import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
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
