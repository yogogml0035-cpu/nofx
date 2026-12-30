import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { LanguageProvider } from '../../contexts/LanguageContext'
import { strategyApi } from '../../lib/api/strategies'
import { ChartTabs } from './ChartTabs'

vi.mock('./EquityChart', () => ({
  EquityChart: () => <div data-testid="equity-chart">equity</div>,
}))

vi.mock('./AdvancedChart', () => ({
  AdvancedChart: ({
    symbol,
    interval,
  }: {
    symbol: string
    interval: string
  }) => (
    <div data-testid="advanced-chart">
      {symbol} ({interval})
    </div>
  ),
}))

vi.mock('../../lib/api/strategies', () => ({
  strategyApi: {
    getStrategy: vi.fn(),
  },
}))

describe('ChartTabs kline symbol selector', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    window.localStorage.setItem('language', 'en')
    vi.mocked(strategyApi.getStrategy).mockResolvedValue({
      id: 'strat-1',
      name: 'Momentum',
      description: '',
      is_active: false,
      is_default: false,
      created_at: '',
      updated_at: '',
      config: {
        strategy_type: 'ai_trading',
        ai_config: {
          coin_source: {
            static_coins: ['BTC_USDT', 'ETHUSDT', 'SOLUSDT'],
          },
        },
      },
    } as never)
  })

  it('renders the kline symbol selector as an accessible combobox without native select and switches symbols', async () => {
    const { container } = render(
      <LanguageProvider>
        <ChartTabs traderId="trader-1" strategyId="strat-1" />
      </LanguageProvider>
    )

    fireEvent.click(screen.getByRole('button', { name: /Market Chart/i }))

    await waitFor(() =>
      expect(strategyApi.getStrategy).toHaveBeenCalledWith('strat-1', true)
    )

    expect(container.querySelectorAll('select')).toHaveLength(0)

    const symbolTrigger = screen.getByRole('combobox', { name: 'Symbol' })
    expect(symbolTrigger.tagName).toBe('BUTTON')
    expect(symbolTrigger).toHaveTextContent('BTCUSDT')
    expect(screen.getByTestId('advanced-chart')).toHaveTextContent(
      'BTCUSDT (5m)'
    )

    fireEvent.click(symbolTrigger)
    fireEvent.click(await screen.findByRole('option', { name: 'ETHUSDT' }))

    expect(symbolTrigger).toHaveTextContent('ETHUSDT')
    await waitFor(() =>
      expect(screen.getByTestId('advanced-chart')).toHaveTextContent(
        'ETHUSDT (5m)'
      )
    )
  })

  it('notifies onSymbolChange immediately with default BTCUSDT when clicking Market Chart tab, and on subsequent switches', async () => {
    const onSymbolChange = vi.fn()
    render(
      <LanguageProvider>
        <ChartTabs
          traderId="trader-1"
          strategyId="strat-1"
          onSymbolChange={onSymbolChange}
        />
      </LanguageProvider>
    )

    fireEvent.click(screen.getByRole('button', { name: /Market Chart/i }))
    expect(onSymbolChange).toHaveBeenCalledWith('BTCUSDT')
    await waitFor(() =>
      expect(strategyApi.getStrategy).toHaveBeenCalledWith('strat-1', true)
    )

    const symbolTrigger = screen.getByRole('combobox', { name: 'Symbol' })
    fireEvent.click(symbolTrigger)
    fireEvent.click(await screen.findByRole('option', { name: 'SOLUSDT' }))
    expect(onSymbolChange).toHaveBeenCalledWith('SOLUSDT')

    const input = screen.getByPlaceholderText('Sym')
    fireEvent.change(input, { target: { value: 'doge' } })
    fireEvent.submit(input.closest('form')!)
    expect(onSymbolChange).toHaveBeenCalledWith('DOGEUSDT')
  })

  it('filters kline symbols by typed search with empty state and selects with ArrowDown/Enter', async () => {
    render(
      <LanguageProvider>
        <ChartTabs traderId="trader-1" strategyId="strat-1" />
      </LanguageProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: /Market Chart/i }))
    await waitFor(() =>
      expect(strategyApi.getStrategy).toHaveBeenCalledWith('strat-1', true)
    )

    const trigger = screen.getByRole('combobox', { name: 'Symbol' })
    fireEvent.click(trigger)

    const search = await screen.findByRole('textbox', {
      name: 'Symbol',
    })
    await screen.findAllByRole('option')

    fireEvent.change(search, { target: { value: 'SOL' } })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(1))
    expect(screen.getByRole('option')).toHaveTextContent('SOLUSDT')

    fireEvent.change(search, { target: { value: 'DOES-NOT-EXIST' } })
    await waitFor(() => expect(screen.queryAllByRole('option')).toHaveLength(0))
    expect(screen.getByText('No matching symbols')).toBeInTheDocument()

    fireEvent.change(search, { target: { value: 'ETH' } })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(1))
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'Enter' })

    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    await waitFor(() =>
      expect(screen.getByTestId('advanced-chart')).toHaveTextContent(
        'ETHUSDT (5m)'
      )
    )
  })
})
