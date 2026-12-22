import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { CoinSourceEditor } from './CoinSourceEditor'

const mockSymbols = () => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        symbols: [
          {
            symbol: 'BTCUSDT',
            display: 'BTC/USDT',
            name: 'Bitcoin',
            volume_24h: 1_000,
          },
        ],
      }),
    })
  )
}

describe('CoinSourceEditor', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('adds a market to the selected list and emits the new config', async () => {
    mockSymbols()
    const onChange = vi.fn()
    render(<CoinSourceEditor config={{}} onChange={onChange} language="en" />)

    fireEvent.click(await screen.findByRole('button', { name: /BTC\/USDT/ }))

    expect(onChange).toHaveBeenCalledWith({
      static_coins: ['BTCUSDT'],
    })
  })

  it('removes a selected market and emits the filtered config', async () => {
    mockSymbols()
    const onChange = vi.fn()
    render(
      <CoinSourceEditor
        config={{ static_coins: ['BTCUSDT'] }}
        onChange={onChange}
        language="en"
      />
    )

    fireEvent.click(
      await screen.findByRole('button', { name: /remove btc\/usdt/i })
    )

    expect(onChange).toHaveBeenCalledWith({ static_coins: [] })
  })
})
