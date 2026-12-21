import useSWR from 'swr'
import { useEffect } from 'react'
import { useAuth } from '../../contexts/AuthContext'
import { useLanguage } from '../../contexts/LanguageContext'
import { api } from '../../lib/api'
import { t } from '../../i18n/translations'
import { Activity, CircleOff, Bot } from 'lucide-react'
import type { TraderInfo } from '../../types'

export function TraderStatusPanel() {
  const { user, token } = useAuth()
  const { language } = useLanguage()

  const { data: traders, mutate } = useSWR<TraderInfo[]>(
    user && token ? 'agent-sidebar-traders' : null,
    api.getTraders,
    { refreshInterval: 30000, shouldRetryOnError: false }
  )

  useEffect(() => {
    const handleRefresh = () => {
      void mutate()
    }
    window.addEventListener('agent-config-refresh', handleRefresh)
    return () =>
      window.removeEventListener('agent-config-refresh', handleRefresh)
  }, [mutate])

  if (!user || !token) {
    return (
      <div className="px-3.5 py-5 text-center text-xs text-nofx-text-muted">
        <Bot size={20} className="mx-auto mb-2 opacity-50" />
        <div>{t('agentChat.loginToViewTraders', language)}</div>
      </div>
    )
  }

  if (!traders || traders.length === 0) {
    return (
      <div className="px-3.5 py-4 text-center text-xs text-nofx-text-muted">
        {t('agentChat.noTradersConfigured', language)}
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-1.5">
      {traders.map((trader) => (
        <div
          key={trader.trader_id}
          className="flex items-center justify-between rounded-[10px] border border-[var(--line)] bg-white px-3 py-2.5"
        >
          <div className="flex items-center gap-2">
            <div
              className={`grid h-7 w-7 place-items-center rounded-lg ${
                trader.is_running ? 'bg-[rgba(46,139,87,0.1)]' : 'bg-[#f0f3f8]'
              }`}
            >
              {trader.is_running ? (
                <Activity size={14} color="#2e8b57" />
              ) : (
                <CircleOff size={14} color="#707e92" />
              )}
            </div>
            <div>
              <div className="text-[13px] font-semibold text-nofx-text">
                {trader.trader_name}
              </div>
              <div className="text-[10px] text-nofx-text-muted">
                {trader.trader_id.slice(0, 8)}...
              </div>
            </div>
          </div>
          <div
            className={`rounded-md px-2 py-0.5 text-[10px] font-semibold ${
              trader.is_running
                ? 'bg-[rgba(46,139,87,0.12)] text-[#268058]'
                : 'bg-[#f0f3f8] text-nofx-text-muted'
            }`}
          >
            {trader.is_running
              ? t('agentChat.running', language)
              : t('agentChat.stopped', language)}
          </div>
        </div>
      ))}
    </div>
  )
}
