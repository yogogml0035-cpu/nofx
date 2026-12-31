import { render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { createChart } from 'lightweight-charts'
import { LanguageProvider } from '../../contexts/LanguageContext'
import { httpClient } from '../../lib/httpClient'
import { AdvancedChart } from './AdvancedChart'

vi.mock('../../lib/httpClient', () => ({
  httpClient: {
    request: vi.fn(),
  },
}))

vi.mock('lightweight-charts', () => {
  const mockSeries = {
    setData: vi.fn(),
    update: vi.fn(),
    createPriceLine: vi.fn(() => ({})),
    removePriceLine: vi.fn(),
    priceScale: vi.fn(() => ({ applyOptions: vi.fn() })),
  }
  const mockChart = {
    addSeries: vi.fn(() => mockSeries),
    applyOptions: vi.fn(),
    removeSeries: vi.fn(),
    remove: vi.fn(),
    timeScale: vi.fn(() => ({
      fitContent: vi.fn(),
      setVisibleLogicalRange: vi.fn(),
    })),
    subscribeCrosshairMove: vi.fn(),
    unsubscribeCrosshairMove: vi.fn(),
    resize: vi.fn(),
  }
  return {
    createChart: vi.fn(() => mockChart),
    createSeriesMarkers: vi.fn(() => ({ setMarkers: vi.fn() })),
    CandlestickSeries: 'Candlestick',
    LineSeries: 'Line',
    HistogramSeries: 'Histogram',
  }
})

describe('AdvancedChart protection overlay', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    window.localStorage.setItem('language', 'en')
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      }
    )
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('shows an explicit alert when open orders fail to load', async () => {
    vi.mocked(httpClient.request).mockImplementation(async (url: string) => {
      if (url.startsWith('/api/klines')) {
        return { success: true, data: [] }
      }
      if (url.startsWith('/api/open-orders')) {
        return {
          success: false,
          message: 'failed to get trigger orders: 500 SERVER_ERROR',
        }
      }
      return { success: true, data: [] }
    })

    render(
      <LanguageProvider>
        <AdvancedChart symbol="BTCUSDT" traderID="trader-1" />
      </LanguageProvider>
    )

    await vi.advanceTimersByTimeAsync(1100)

    await waitFor(() => {
      const alert = screen.getByRole('alert')
      expect(alert.textContent).toContain('Protection orders unreadable')
      expect(alert.textContent).toContain('500 SERVER_ERROR')
    })
  })

  it('renders active SL/TP boundary pills when trigger orders load', async () => {
    vi.mocked(httpClient.request).mockImplementation(async (url: string) => {
      if (url.startsWith('/api/klines')) {
        return { success: true, data: [] }
      }
      if (url.startsWith('/api/open-orders')) {
        return {
          success: true,
          data: [
            {
              order_id: '101',
              symbol: 'BTCUSDT',
              side: 'SELL',
              position_side: 'LONG',
              type: 'STOP_MARKET',
              price: 0,
              stop_price: 92000,
              quantity: 0.01,
              status: 'NEW',
            },
            {
              order_id: '102',
              symbol: 'BTCUSDT',
              side: 'SELL',
              position_side: 'LONG',
              type: 'TAKE_PROFIT_MARKET',
              price: 0,
              stop_price: 105000,
              quantity: 0.01,
              status: 'NEW',
            },
          ],
        }
      }
      return { success: true, data: [] }
    })

    render(
      <LanguageProvider>
        <AdvancedChart symbol="BTCUSDT" traderID="trader-1" />
      </LanguageProvider>
    )

    await vi.advanceTimersByTimeAsync(1100)

    await waitFor(() => {
      expect(screen.queryByRole('alert')).toBeNull()
      expect(screen.getByText(/SL 92000 \(0\.01\)/)).toBeTruthy()
      expect(screen.getByText(/TP 105000 \(0\.01\)/)).toBeTruthy()
    })
  })

  it('renders clean canvas without TradingView attribution link or logo', async () => {
    vi.mocked(httpClient.request).mockImplementation(async (url: string) => {
      if (url.startsWith('/api/klines')) {
        return { success: true, data: [] }
      }
      return { success: true, data: [] }
    })

    const { container } = render(
      <LanguageProvider>
        <AdvancedChart symbol="BTCUSDT" traderID="trader-1" />
      </LanguageProvider>
    )

    await vi.advanceTimersByTimeAsync(1100)

    expect(createChart).toHaveBeenCalledWith(
      expect.any(HTMLElement),
      expect.objectContaining({
        layout: expect.objectContaining({ attributionLogo: false }),
      })
    )
    expect(container.querySelector('a[href*="tradingview.com"]')).toBeNull()
    expect(container.textContent).not.toContain('TradingView')
    expect(container.textContent).not.toContain('Lightweight Charts')
  })
})
