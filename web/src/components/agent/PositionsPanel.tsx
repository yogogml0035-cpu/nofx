import useSWR from 'swr'
import { useEffect } from 'react'
import { useAuth } from '../../contexts/AuthContext'
import { useLanguage } from '../../contexts/LanguageContext'
import { api } from '../../lib/api'
import { t } from '../../i18n/translations'
import { ArrowUpRight, ArrowDownRight, Wallet } from 'lucide-react'
import type { Position, TraderInfo } from '../../types'

export function PositionsPanel() {
  const { user, token } = useAuth()
  const { language } = useLanguage()

  const { data: traders, mutate: mutateTraders } = useSWR<TraderInfo[]>(
    user && token ? 'agent-traders' : null,
    api.getTraders,
    { refreshInterval: 30000, shouldRetryOnError: false }
  )

  // Get first running trader's positions
  const runningTrader = traders?.find((t) => t.is_running)
  const traderId = runningTrader?.trader_id

  const { data: positions, mutate: mutatePositions } = useSWR<Position[]>(
    traderId ? `agent-positions-${traderId}` : null,
    () => api.getPositions(traderId),
    { refreshInterval: 15000, shouldRetryOnError: false }
  )

  useEffect(() => {
    const handleRefresh = () => {
      void mutateTraders()
      void mutatePositions()
    }
    window.addEventListener('agent-config-refresh', handleRefresh)
    return () =>
      window.removeEventListener('agent-config-refresh', handleRefresh)
  }, [mutatePositions, mutateTraders])

  if (!user || !token) {
    return (
      <div className="px-3.5 py-5 text-center text-xs text-nofx-text-muted">
        <Wallet size={20} className="mx-auto mb-2 opacity-50" />
        <div>{t('agentChat.loginToViewPositions', language)}</div>
      </div>
    )
  }

  const openPositions = positions?.filter((p) => p.quantity !== 0) || []

  if (openPositions.length === 0) {
    return (
      <div className="px-3.5 py-4 text-center text-xs text-nofx-text-muted">
        {t('agentChat.noOpenPositions', language)}
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-1.5">
      {openPositions.map((pos, i) => {
        const pnl = pos.unrealized_pnl
        const isProfit = pnl >= 0
        const color = isProfit ? 'text-[#2e8b57]' : 'text-[#d6433a]'
        const side =
          pos.side?.toUpperCase() || (pos.quantity > 0 ? 'LONG' : 'SHORT')
        const rawSymbol = pos.symbol || ''
        // Stock symbols are pure letters (1-5 chars), crypto has USDT suffix
        const isStock =
          /^[A-Z]{1,5}$/.test(rawSymbol) && !rawSymbol.endsWith('USDT')
        const symbol = isStock ? rawSymbol : rawSymbol.replace('USDT', '')
        const currencyPrefix = isStock ? '$' : ''

        return (
          <div
            key={i}
            className="rounded-[10px] border border-[var(--line)] bg-white px-3 py-2.5"
          >
            <div className="mb-1.5 flex items-center justify-between">
              <div className="flex items-center gap-1.5">
                <span className="text-[13px] font-semibold text-nofx-text">
                  {symbol}
                </span>
                {isStock && (
                  <span className="text-[10px] text-nofx-text-muted">🇺🇸</span>
                )}
                <span
                  className={`rounded px-1.5 py-px text-[10px] font-semibold ${
                    side === 'LONG'
                      ? 'bg-[rgba(46,139,87,0.12)] text-[#268058]'
                      : 'bg-[rgba(214,67,58,0.12)] text-[#d6433a]'
                  }`}
                >
                  {isStock
                    ? side === 'LONG'
                      ? t('agentChat.hold', language)
                      : 'SHORT'
                    : side}
                </span>
              </div>
              <div
                className={`flex items-center gap-0.5 text-xs font-semibold ${color}`}
              >
                {isProfit ? (
                  <ArrowUpRight size={12} />
                ) : (
                  <ArrowDownRight size={12} />
                )}
                {isProfit ? '+' : ''}
                {currencyPrefix}
                {pnl.toFixed(2)}
              </div>
            </div>
            <div className="flex justify-between text-[11px] text-nofx-text-muted">
              <span>
                {isStock
                  ? t('agentChat.shares', language)
                  : t('agentChat.qty', language)}
                : {pos.quantity}
              </span>
              <span>
                {t('agentChat.entry', language)}: {currencyPrefix}
                {pos.entry_price.toFixed(2)}
              </span>
            </div>
          </div>
        )
      })}
    </div>
  )
}
