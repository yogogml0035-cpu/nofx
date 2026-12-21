import { useState, useEffect } from 'react'
import { httpClient } from '../../lib/httpClient'
// icons reserved for future use

interface TickerData {
  symbol: string
  lastPrice: string
  priceChangePercent: string
  highPrice: string
  lowPrice: string
  volume: string
}

const SYMBOLS = ['BTCUSDT', 'ETHUSDT', 'SOLUSDT']

const SYMBOL_ICONS: Record<string, string> = {
  BTC: '₿',
  ETH: 'Ξ',
  SOL: '◎',
}

export function MarketTicker() {
  const [tickers, setTickers] = useState<Record<string, TickerData>>({})
  const [loading, setLoading] = useState(true)

  const fetchTickers = async () => {
    try {
      // Batch fetch: single API call for all symbols
      const res = await httpClient.request<TickerData[]>(
        `/api/agent/tickers?symbols=${SYMBOLS.join(',')}`,
        { silent: true }
      )
      const data = res.data
      const map: Record<string, TickerData> = {}
      if (Array.isArray(data)) {
        data.forEach((r: TickerData) => {
          if (r.lastPrice && r.symbol) map[r.symbol] = r
        })
      }
      setTickers(map)
    } catch {
      // ignore — will retry on next interval
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    fetchTickers()
    const interval = setInterval(fetchTickers, 15000)
    return () => clearInterval(interval)
  }, [])

  const formatPrice = (price: string) => {
    const n = parseFloat(price)
    if (n >= 1000)
      return n.toLocaleString('en-US', {
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
      })
    if (n >= 1) return n.toFixed(2)
    return n.toFixed(4)
  }

  const formatVolume = (vol: string) => {
    const n = parseFloat(vol)
    if (n >= 1e9) return (n / 1e9).toFixed(1) + 'B'
    if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M'
    if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K'
    return n.toFixed(0)
  }

  if (loading) {
    return (
      <div className="flex flex-col gap-1.5">
        {SYMBOLS.map((sym) => (
          <div
            key={sym}
            className="h-14 rounded-[10px] border border-[var(--line)] bg-white p-3"
          >
            <div className="h-2.5 w-3/5 animate-pulse rounded bg-nofx-bg-deeper" />
          </div>
        ))}
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-1.5">
      {SYMBOLS.map((sym) => {
        const t = tickers[sym]
        if (!t) return null
        const pct = parseFloat(t.priceChangePercent)
        const isUp = pct > 0
        const isDown = pct < 0
        const color = isUp
          ? 'text-[#2e8b57]'
          : isDown
            ? 'text-[#d6433a]'
            : 'text-nofx-text-muted'
        const iconClass = isUp
          ? 'bg-[rgba(46,139,87,0.1)] text-[#2e8b57]'
          : isDown
            ? 'bg-[rgba(214,67,58,0.1)] text-[#d6433a]'
            : 'bg-[#f0f3f8] text-nofx-text-muted'
        const label = sym.replace('USDT', '')
        const icon = SYMBOL_ICONS[label] || label[0]

        return (
          <div
            key={sym}
            className="flex cursor-default items-center justify-between rounded-[10px] border border-[var(--line)] bg-white px-3 py-2.5 transition hover:bg-[#f7f9fe]"
          >
            <div className="flex items-center gap-2">
              <div
                className={`grid h-7 w-7 place-items-center rounded-lg font-sans text-[13px] font-bold ${iconClass}`}
              >
                {icon}
              </div>
              <div>
                <div className="text-[12.5px] font-semibold tracking-tight text-nofx-text">
                  {label}
                </div>
                <div className="text-[10px] text-nofx-text-muted">
                  Vol(USDT) {formatVolume(t.volume)}
                </div>
              </div>
            </div>
            <div className="text-right">
              <div className="font-mono text-[12.5px] font-semibold tracking-tight text-nofx-text">
                ${formatPrice(t.lastPrice)}
              </div>
              <div className={`font-mono text-[10.5px] font-semibold ${color}`}>
                {isUp ? '+' : ''}
                {pct.toFixed(2)}%
              </div>
            </div>
          </div>
        )
      })}
    </div>
  )
}
