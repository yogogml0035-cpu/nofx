import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ExchangeConfigModal } from './ExchangeConfigModal'
import type { Exchange } from '../../types'

// 选中 Binance 后会拉取服务器 IP；测试里不发真实请求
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
