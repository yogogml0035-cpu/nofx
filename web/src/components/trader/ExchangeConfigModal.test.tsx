import '@/components/ui/test-dom'
import { afterEach } from 'vitest'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ExchangeConfigModal } from './ExchangeConfigModal'
import type { Exchange } from '../../types'

vi.mock('../../lib/api', () => ({
  api: {
    getServerIP: vi
      .fn()
      .mockResolvedValue({ public_ip: '203.0.113.7', message: '' }),
  },
}))

// 环境检查用 fetch 探测传输加密；jsdom 里当作未启用，交易所卡片才可点
vi.mock('../../lib/crypto', () => ({
  CryptoService: {
    fetchCryptoConfig: vi
      .fn()
      .mockRejectedValue(new Error('no backend in tests')),
  },
  diagnoseWebCryptoEnvironment: vi.fn(),
}))

const localTemplates = [
  'Binance Futures',
  'OKX Futures',
  'Bitget Futures',
  'Gate.io Futures',
  'Bybit Futures',
  'KuCoin Futures',
  'Aster DEX',
  'Lighter',
  'Indodax',
]

const savedExchange: Exchange = {
  id: 'ex-1',
  exchange_type: 'okx',
  account_name: 'Saved OKX',
  name: 'OKX Futures',
  type: 'cex',
  enabled: true,
  has_api_key: true,
  has_secret_key: true,
  has_passphrase: true,
}

type Props = React.ComponentProps<typeof ExchangeConfigModal>

function renderModal(overrides: Partial<Props> = {}) {
  const onSave = vi.fn().mockResolvedValue(undefined)
  const onDelete = vi.fn()
  const onClose = vi.fn()
  render(
    <ExchangeConfigModal
      allExchanges={[]}
      editingExchangeId={null}
      onSave={onSave}
      onDelete={onDelete}
      onClose={onClose}
      language="en"
      {...overrides}
    />
  )
  return { onSave, onDelete, onClose }
}

async function selectTemplate(name: RegExp) {
  const card = screen.getByRole('button', { name })
  await waitFor(() => expect(card).toBeEnabled())
  fireEvent.click(card)
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('ExchangeConfigModal local templates', () => {
  it('offers the nine local exchange templates and no Hyperliquid', async () => {
    renderModal()
    await waitFor(() => {
      for (const name of localTemplates) {
        expect(
          screen.getByRole('button', { name: new RegExp(name) })
        ).toBeEnabled()
      }
    })
    expect(
      screen.queryByRole('button', { name: /Hyperliquid/i })
    ).not.toBeInTheDocument()
  })

  it('creates an exchange with the trimmed credentials', async () => {
    const { onSave } = renderModal()
    await selectTemplate(/Gate\.io Futures/)
    fireEvent.change(screen.getByPlaceholderText('e.g., Main Account'), {
      target: { value: '  Main  ' },
    })
    fireEvent.change(screen.getByPlaceholderText('Enter API Key'), {
      target: { value: ' key ' },
    })
    fireEvent.change(screen.getByPlaceholderText('Enter Secret Key'), {
      target: { value: ' secret ' },
    })
    fireEvent.click(screen.getByRole('button', { name: /Save Configuration/ }))
    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        null,
        'gate',
        'Main',
        'key',
        'secret',
        '',
        false
      )
    )
  })

  it('includes the passphrase for OKX', async () => {
    const { onSave } = renderModal()
    await selectTemplate(/OKX Futures/)
    fireEvent.change(screen.getByPlaceholderText('e.g., Main Account'), {
      target: { value: 'Hedged' },
    })
    fireEvent.change(screen.getByPlaceholderText('Enter API Key'), {
      target: { value: 'okx-key' },
    })
    fireEvent.change(screen.getByPlaceholderText('Enter Secret Key'), {
      target: { value: 'okx-secret' },
    })
    fireEvent.change(screen.getByPlaceholderText('Enter Passphrase'), {
      target: { value: 'okx-pass' },
    })
    fireEvent.click(screen.getByRole('button', { name: /Save Configuration/ }))
    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        null,
        'okx',
        'Hedged',
        'okx-key',
        'okx-secret',
        'okx-pass',
        false
      )
    )
  })

  it('edits an existing exchange in place and deletes it', async () => {
    const { onSave, onDelete } = renderModal({
      editingExchangeId: savedExchange.id,
      allExchanges: [savedExchange],
    })
    const savedFields = screen.getAllByPlaceholderText(
      'Saved. Re-enter to replace.'
    )
    expect(savedFields).toHaveLength(3)
    fireEvent.change(savedFields[0], { target: { value: 'new-key' } })
    fireEvent.change(savedFields[1], { target: { value: 'new-secret' } })
    fireEvent.change(savedFields[2], { target: { value: 'new-pass' } })
    fireEvent.click(screen.getByRole('button', { name: /Save Configuration/ }))
    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        'ex-1',
        'okx',
        'Saved OKX',
        'new-key',
        'new-secret',
        'new-pass',
        false
      )
    )

    fireEvent.click(screen.getByRole('button', { name: 'Delete exchange' }))
    expect(onDelete).toHaveBeenCalledWith('ex-1')
  })
})
import { act, within } from '@testing-library/react'
import { t } from '../../i18n/translations'

describe('ExchangeConfigModal secret preserve and create validation', () => {
  it('allows edit with all secrets blank and passes empty strings plus non-secret changes', async () => {
    const { onSave } = renderModal({
      editingExchangeId: savedExchange.id,
      allExchanges: [{ ...savedExchange, testnet: false }],
    })
    await screen.findByRole('button', { name: /Save Configuration/ })
    const secrets = Array.from(
      document.querySelectorAll('input[type="password"]')
    ) as HTMLInputElement[]
    expect(secrets).toHaveLength(3)
    for (const el of secrets) {
      expect(el.value).toBe('')
      expect(el.required).toBe(false)
    }
    fireEvent.click(screen.getByRole('checkbox', { name: /Use Testnet/i }))
    fireEvent.click(screen.getByRole('button', { name: /Save Configuration/ }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(onSave).toHaveBeenCalledWith(
      'ex-1',
      'okx',
      'Saved OKX',
      '',
      '',
      '',
      true
    )
  })

  it('blocks edit when a required secret is neither typed nor stored and shows role=alert', async () => {
    const { onSave } = renderModal({
      editingExchangeId: savedExchange.id,
      allExchanges: [{ ...savedExchange, has_passphrase: false }],
    })
    fireEvent.click(
      await screen.findByRole('button', { name: /Save Configuration/ })
    )
    await waitFor(() => expect(screen.getByRole('alert')).toBeVisible())
    expect(onSave).not.toHaveBeenCalled()
  })

  it('blocks create with blank secrets, shows role=alert, and keeps secret inputs masked', async () => {
    const { onSave } = renderModal()
    await selectTemplate(/OKX Futures/)
    fireEvent.change(screen.getByPlaceholderText('e.g., Main Account'), {
      target: { value: 'New OKX' },
    })
    const secrets = Array.from(
      document.querySelectorAll('input[type="password"]')
    ) as HTMLInputElement[]
    expect(secrets.length).toBeGreaterThanOrEqual(3)
    for (const el of secrets) {
      expect(el.type).toBe('password')
      expect(el.value).toBe('')
    }
    fireEvent.click(screen.getByRole('button', { name: /Save Configuration/ }))
    await waitFor(() => expect(screen.getByRole('alert')).toBeVisible())
    expect((screen.getByRole('alert').textContent || '').trim().length).toBeGreaterThan(0)
    expect(onSave).not.toHaveBeenCalled()
  })
})

describe('ExchangeConfigModal TwoStage nested dialog coexistence', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('unmounts outer Radix dialog while TwoStage is open and restores fields on cancel', async () => {
    renderModal()
    await selectTemplate(/Lighter/)
    const wallet = screen.getByPlaceholderText(
      t('enterLighterWalletAddress', 'en')
    )
    fireEvent.change(wallet, { target: { value: '0xWallet123' } })
    fireEvent.click(screen.getByRole('button', { name: /Secure Input/ }))

    const dialogs = document.querySelectorAll('[role="dialog"]')
    expect(dialogs).toHaveLength(1)
    expect(dialogs[0]).toHaveTextContent('Two-Stage Private Key Input')
    expect(
      screen.queryByPlaceholderText(t('enterLighterWalletAddress', 'en'))
    ).toBeNull()
    expect(document.body.style.pointerEvents).not.toBe('none')

    const stageInput = dialogs[0].querySelector(
      'input[type="password"]'
    ) as HTMLInputElement
    expect(stageInput).not.toBeNull()
    const part1 = 'ab'.repeat(29)
    fireEvent.change(stageInput, { target: { value: part1 } })
    expect(stageInput.value).toBe(part1)
    fireEvent.click(within(dialogs[0] as HTMLElement).getByRole('button', { name: 'Cancel' }))

    await waitFor(() =>
      expect(
        screen.getByPlaceholderText(t('enterLighterWalletAddress', 'en'))
      ).toHaveValue('0xWallet123')
    )
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  })

  it('Escape cancels TwoStage once and returns focusable outer exchange form', async () => {
    const onClose = vi.fn()
    render(
      <ExchangeConfigModal
        allExchanges={[]}
        editingExchangeId={null}
        onSave={vi.fn()}
        onDelete={vi.fn()}
        onClose={onClose}
        language="en"
      />
    )
    await selectTemplate(/Lighter/)
    fireEvent.click(screen.getByRole('button', { name: /Secure Input/ }))
    expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(1)
    fireEvent.keyDown(document, { key: 'Escape' })
    await waitFor(() =>
      expect(
        screen.getByPlaceholderText(t('enterLighterWalletAddress', 'en'))
      ).toBeInTheDocument()
    )
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  })
})

describe('ExchangeConfigModal Aster TwoStage completion', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('passes completed key into masked form field and correct onSave positions', async () => {
    const { onSave } = renderModal()
    await selectTemplate(/Aster DEX/)
    fireEvent.change(screen.getByPlaceholderText('e.g., Main Account'), { target: { value: 'Aster Main' } })
    fireEvent.change(
      screen.getByPlaceholderText(t('enterAsterUser', 'en')),
      { target: { value: '0xUserWallet' } }
    )
    fireEvent.change(
      screen.getByPlaceholderText(t('enterAsterSigner', 'en')),
      { target: { value: '0xSignerWallet' } }
    )
    vi.useFakeTimers()
    fireEvent.click(screen.getByRole('button', { name: /Secure Input/ }))
    const stage1 = document.querySelector(
      '[role="dialog"] input[type="password"]'
    ) as HTMLInputElement
    fireEvent.change(stage1, { target: { value: 'a'.repeat(58) } })
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    await act(async () => {
      await Promise.resolve()
      vi.advanceTimersByTime(2200)
    })
    const stage2 = document.querySelector(
      '[role="dialog"] input[type="password"]'
    ) as HTMLInputElement
    fireEvent.change(stage2, { target: { value: 'b'.repeat(6) } })
    fireEvent.click(
      screen.getByRole('button', { name: /Encrypt & Submit/ })
    )
    vi.useRealTimers()

    const fullKey = 'a'.repeat(58) + 'b'.repeat(6)
    const formSecret = await waitFor(() => {
      const el = screen.getByDisplayValue(
        fullKey
      ) as HTMLInputElement
      expect(el).toBeTruthy()
      return el
    })
    expect(formSecret.type).toBe('password')
    expect(document.body.textContent).not.toContain(fullKey)
    fireEvent.click(screen.getByRole('button', { name: /Save Configuration/ }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    const call = onSave.mock.calls[0]
    expect(call[7]).toBe('0xUserWallet')
    expect(call[8]).toBe('0xSignerWallet')
    expect(call[9]).toBe(fullKey)
  })
})
