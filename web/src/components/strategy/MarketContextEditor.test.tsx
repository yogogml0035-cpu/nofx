import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState } from 'react'
import { MarketContextEditor } from './MarketContextEditor'
import { dataApi } from '../../lib/api/data'
import {
  MARKET_REFERENCE_KEYS,
  type MarketReference,
  type MarketReferenceKey,
} from '../../types'

vi.mock('../../lib/api/data', () => ({
  dataApi: { getMarketReference: vi.fn() },
}))

const h = vi.hoisted(() => ({ language: 'en' as 'en' | 'zh' }))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

const enLabels = [
  'Top Gainers',
  'Top Losers',
  'Turnover',
  'Positive Funding',
  'Negative Funding',
  'Liquidation Hotspots',
  'Market Overview',
  'Fear & Greed',
  'BTC Social',
  'BTC News',
  'Market Announcements',
  'Gate Announcements',
]

function ranking(contracts: string[]): MarketReference {
  return {
    key: 'gainers',
    source: 'gate.futures.tickers',
    as_of: '2026-12-27T10:00:00Z',
    status: 'ok',
    items: contracts.map((contract) => ({
      contract,
      name: contract,
      change_24h_pct: 1,
      mark_price: 2,
      volume_24h: 3,
      funding_rate: null,
    })),
    extras: {
      excluded: {
        source: 'gate.futures.tickers',
        as_of: '2026-12-27T10:00:00Z',
        status: 'ok',
        items: [],
      },
    },
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'en'
})

function expandSection(language: 'en' | 'zh' = 'en') {
  const btn = screen.getByRole('button', {
    name: language === 'zh' ? '市场参考' : 'Market Reference',
  })
  if (btn.getAttribute('aria-expanded') !== 'true') fireEvent.click(btn)
}

describe('MarketContextEditor', () => {
  it('collapses the whole section by default and expands or collapses it on demand', () => {
    const onChange = vi.fn()
    render(
      <MarketContextEditor config={[]} onChange={onChange} language="en" />
    )

    const header = screen.getByRole('button', { name: 'Market Reference' })
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0)

    fireEvent.click(header)
    expect(header).toHaveAttribute('aria-expanded', 'true')
    expect(header.querySelectorAll('svg').length).toBe(2)
    expect(header.firstElementChild?.querySelector('svg')).not.toBeNull()
    expect(screen.getByText('Selected 0/12')).toBeInTheDocument()
    const boxes = screen.getAllByRole('checkbox') as HTMLInputElement[]
    expect(boxes).toHaveLength(12)
    expect(boxes.every((box) => !box.checked)).toBe(true)
    expect(boxes.map((box) => box.getAttribute('aria-label'))).toEqual(enLabels)
    expect(MARKET_REFERENCE_KEYS).toHaveLength(12)

    fireEvent.click(header)
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0)
    expect(onChange).not.toHaveBeenCalled()
    expect(dataApi.getMarketReference).not.toHaveBeenCalled()
  })

  it('emits the selection in the fixed order when toggling', () => {
    const onChange = vi.fn()
    function Harness() {
      const [config, setConfig] = useState<MarketReferenceKey[]>([])
      return (
        <MarketContextEditor
          config={config}
          onChange={(next) => {
            setConfig(next)
            onChange(next)
          }}
          language="en"
        />
      )
    }
    render(<Harness />)
    expandSection()

    fireEvent.click(screen.getByRole('checkbox', { name: 'BTC News' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Top Gainers' }))

    expect(onChange).toHaveBeenLastCalledWith(['gainers', 'btc_news'])
    expect(screen.getByText('Selected 2/12')).toBeInTheDocument()
  })

  it('expands an unselected item without changing the selection', async () => {
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(
      ranking(['B_USDT', 'A_USDT'])
    )
    const onChange = vi.fn()
    render(
      <MarketContextEditor config={[]} onChange={onChange} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))

    expect(await screen.findByText('B_USDT')).toBeInTheDocument()
    expect(screen.getByText('A_USDT')).toBeInTheDocument()
    const bodyRows = within(screen.getByRole('table'))
      .getAllByRole('row')
      .slice(1)
    expect(bodyRows[0]).toHaveTextContent('B_USDT')
    expect(bodyRows[1]).toHaveTextContent('A_USDT')
    expect(onChange).not.toHaveBeenCalled()
    expect(
      screen.getByRole('checkbox', { name: 'Top Gainers' })
    ).not.toBeChecked()
  })

  it('refreshes the detail without changing the selection', async () => {
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(ranking(['B_USDT']))
    const onChange = vi.fn()
    render(
      <MarketContextEditor config={[]} onChange={onChange} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))
    await screen.findByText('B_USDT')
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))

    await waitFor(() =>
      expect(dataApi.getMarketReference).toHaveBeenCalledTimes(2)
    )
    expect(onChange).not.toHaveBeenCalled()
  })

  it('collapses without changing the selection', async () => {
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(ranking(['B_USDT']))
    const onChange = vi.fn()
    render(
      <MarketContextEditor config={[]} onChange={onChange} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))
    await screen.findByText('B_USDT')
    fireEvent.click(
      screen.getByRole('button', { name: /^Collapse Top Gainers/ })
    )

    expect(screen.queryByText('B_USDT')).not.toBeInTheDocument()
    expect(onChange).not.toHaveBeenCalled()
  })

  it('does not refetch or change selection when the language changes', async () => {
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(ranking(['B_USDT']))
    const onChange = vi.fn()
    const { rerender } = render(
      <MarketContextEditor config={[]} onChange={onChange} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))
    await screen.findByText('B_USDT')
    h.language = 'zh'
    rerender(
      <MarketContextEditor config={[]} onChange={onChange} language="zh" />
    )

    expect(screen.getByText('涨幅榜')).toBeInTheDocument()
    expect(dataApi.getMarketReference).toHaveBeenCalledTimes(1)
    expect(onChange).not.toHaveBeenCalled()
  })

  it('ignores a late response from the previously expanded item', async () => {
    let resolveGainers: (value: MarketReference) => void = () => {}
    let resolveNews: (value: MarketReference) => void = () => {}
    vi.mocked(dataApi.getMarketReference).mockImplementation((key) => {
      if (key === 'gainers') {
        return new Promise((resolve) => {
          resolveGainers = resolve
        })
      }
      if (key === 'btc_news') {
        return new Promise((resolve) => {
          resolveNews = resolve
        })
      }
      return Promise.reject(new Error('unexpected key'))
    })
    const onChange = vi.fn()
    render(
      <MarketContextEditor config={[]} onChange={onChange} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))
    fireEvent.click(screen.getByRole('button', { name: /BTC News/ }))

    await act(async () => {
      resolveNews({
        key: 'btc_news',
        source: 'gate.mcp.news',
        as_of: '2026-12-27T10:00:00Z',
        status: 'ok',
        items: [
          {
            title: 'Fresh news',
            url: 'https://example.test/news',
            source: 'wire',
            published_at: 1,
          },
        ],
      })
    })
    expect(await screen.findByText('Fresh news')).toBeInTheDocument()

    await act(async () => {
      resolveGainers(ranking(['LATE_USDT']))
    })
    await waitFor(() =>
      expect(screen.queryByText('LATE_USDT')).not.toBeInTheDocument()
    )
    expect(screen.getByText('Fresh news')).toBeInTheDocument()
    expect(onChange).not.toHaveBeenCalled()
  })

  it('lets a read-only template expand but not toggle', async () => {
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(ranking(['B_USDT']))
    const onChange = vi.fn()
    render(
      <MarketContextEditor
        config={[]}
        onChange={onChange}
        language="en"
        disabled
      />
    )
    expandSection()

    expect(screen.getByRole('checkbox', { name: 'Top Gainers' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))

    expect(await screen.findByText('B_USDT')).toBeInTheDocument()
    expect(onChange).not.toHaveBeenCalled()
  })

  it('shows a failed hot-topics source as failed, not as no hot topics', async () => {
    const social: MarketReference = {
      key: 'btc_social',
      source: 'gate.mcp.social_sentiment',
      as_of: '2026-12-27T10:00:00Z',
      status: 'ok',
      items: [
        {
          coin: 'BTC',
          overall_sentiment: 0.1,
          sentiment_label: 'neutral',
          mention_count: 10,
          positive_ratio: 0.4,
          negative_ratio: 0.3,
          neutral_ratio: 0.3,
          top_tweets: [],
        },
      ],
      extras: {
        hot_topics: {
          source: 'gate.mcp.hot_topics',
          as_of: null,
          status: 'failed',
          error: 'source timeout',
        },
        mention_burst: {
          source: 'gate.mcp.mention_burst',
          as_of: '2026-12-27T10:00:00Z',
          status: 'ok',
          items: [
            {
              coin: 'BTC',
              window: '24h',
              is_burst: false,
              current_mentions: 10,
              previous_mentions: 8,
              growth_rate: 0.25,
            },
          ],
        },
      },
    }
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(social)
    render(
      <MarketContextEditor config={[]} onChange={() => {}} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /BTC Social/ }))

    expect(await screen.findByText('source timeout')).toBeInTheDocument()
    expect(
      screen.queryByText('No hot topics in the window')
    ).not.toBeInTheDocument()
  })

  it('shows a failed main source as failed, not as empty data', async () => {
    const failed: MarketReference = {
      key: 'overview',
      source: 'gate.mcp.market_overview',
      as_of: null,
      status: 'failed',
      items: [],
      extras: {
        error: {
          source: 'gate.mcp.market_overview',
          as_of: null,
          status: 'failed',
          error: 'source timeout',
        },
      },
    }
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(failed)
    render(
      <MarketContextEditor config={[]} onChange={() => {}} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Market Overview/ }))

    expect(await screen.findByText('source timeout')).toBeInTheDocument()
    expect(screen.queryByText('No data')).not.toBeInTheDocument()
  })

  it('shows overview extras with their own status and time', async () => {
    const overview: MarketReference = {
      key: 'overview',
      source: 'gate.mcp.market_overview',
      as_of: '2026-12-27T10:00:00Z',
      status: 'ok',
      items: [
        {
          total_market_cap: 1,
          market_cap_change_24h: 0,
          total_volume_24h: 1,
          btc_dominance: 50,
          eth_dominance: 10,
          btc_price: 65000,
          fear_greed_index: 50,
          fear_greed_label: 'Neutral',
          ahr999: 1,
          altcoin_season_index: 50,
          active_coins_count: 100,
          updated_at: '2026-12-27T10:00:00Z',
        },
      ],
      extras: {
        macro_calendar: {
          source: 'gate.mcp.macro_calendar',
          as_of: '2026-12-27T09:00:00Z',
          status: 'stale',
          items: [
            {
              snapshot_time: '2026-12-27T09:00:00Z',
              upcoming_events: [
                { event_name: 'CPI', event_date: '2026-12-28' },
              ],
            },
          ],
        },
        btc_reserve: {
          source: 'gate.mcp.exchange_reserves',
          as_of: '2026-12-27T09:30:00Z',
          status: 'ok',
          items: [
            {
              exchange: 'gate',
              asset: 'BTC',
              reserve_amount: 100,
              change_24h_pct: 1.2,
            },
          ],
        },
      },
    }
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(overview)
    render(
      <MarketContextEditor config={[]} onChange={() => {}} language="en" />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Market Overview/ }))

    expect(await screen.findByText('CPI')).toBeInTheDocument()
    expect(screen.getByText('Macro calendar')).toBeInTheDocument()
    expect(screen.getByText('Gate BTC reserve')).toBeInTheDocument()
    expect(screen.getByText('Stale')).toBeInTheDocument()
  })

  it('expands and collapses an item by clicking its row chevron', async () => {
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(ranking(['B_USDT']))
    const onChange = vi.fn()
    render(
      <MarketContextEditor config={[]} onChange={onChange} language="en" />
    )
    expandSection()

    const rowBtn = screen.getByRole('button', { name: 'Expand Top Gainers' })
    const chevron = rowBtn.querySelector('svg')
    expect(chevron).not.toBeNull()

    fireEvent.click(chevron!)
    expect(await screen.findByText('B_USDT')).toBeInTheDocument()

    const expandedBtn = screen.getByRole('button', {
      name: 'Collapse Top Gainers',
    })
    const expandedChevron = expandedBtn.querySelector('svg')
    expect(expandedChevron).not.toBeNull()
    fireEvent.click(expandedChevron!)

    expect(screen.queryByText('B_USDT')).not.toBeInTheDocument()
    expect(expandedBtn).toHaveAttribute('aria-expanded', 'false')
    expect(onChange).not.toHaveBeenCalled()
  })

  it('restores an open item on section reopen without refetching or dirtying config', async () => {
    vi.mocked(dataApi.getMarketReference).mockResolvedValue(ranking(['B_USDT']))
    const onChange = vi.fn()
    render(
      <MarketContextEditor
        config={['gainers']}
        onChange={onChange}
        language="en"
      />
    )
    expandSection()

    fireEvent.click(screen.getByRole('button', { name: /Top Gainers/ }))
    expect(await screen.findByText('B_USDT')).toBeInTheDocument()
    expect(dataApi.getMarketReference).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: 'Market Reference' }))
    expect(screen.queryByText('B_USDT')).not.toBeInTheDocument()
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0)

    expandSection()
    expect(screen.getByText('B_USDT')).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Top Gainers' })).toBeChecked()
    expect(dataApi.getMarketReference).toHaveBeenCalledTimes(1)
    expect(onChange).not.toHaveBeenCalled()
  })
})
