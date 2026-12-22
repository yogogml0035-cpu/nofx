import {
  Bot,
  Users,
  BarChart3,
  Trash2,
  Pencil,
  Eye,
  EyeOff,
  Copy,
  Check,
  Loader2,
} from 'lucide-react'
import type { ReactNode } from 'react'
import type { TraderInfo, Exchange } from '../../types'
import type { Language } from '../../i18n/translations'
import { t } from '../../i18n/translations'
import { PunkAvatar, getTraderAvatar } from '../common/PunkAvatar'
import {
  getModelDisplayName,
  getExchangeDisplayName,
  isPerpDexExchange,
  getWalletAddress,
  truncateAddress,
} from './model-constants'

interface TradersListProps {
  traders: TraderInfo[] | undefined
  isLoading: boolean
  allExchanges: Exchange[]
  configuredModelsCount: number
  configuredExchangesCount: number
  status: string
  summary?: string
  action?: ReactNode
  visibleTraderAddresses: Set<string>
  copiedId: string | null
  togglingTraderIds: Set<string>
  language: Language
  onTraderSelect?: (traderId: string) => void
  onNavigate: (path: string) => void
  onEditTrader: (traderId: string) => void
  onToggleTrader: (traderId: string, running: boolean) => void
  onToggleCompetition: (
    traderId: string,
    currentShowInCompetition: boolean
  ) => void
  onDeleteTrader: (traderId: string) => void
  onToggleTraderAddress: (traderId: string) => void
  onCopyAddress: (id: string, address: string) => void
}

export function TradersList({
  traders,
  isLoading,
  allExchanges,
  configuredModelsCount,
  configuredExchangesCount,
  status,
  summary,
  action,
  visibleTraderAddresses,
  copiedId,
  togglingTraderIds,
  language,
  onTraderSelect,
  onNavigate,
  onEditTrader,
  onToggleTrader,
  onToggleCompetition,
  onDeleteTrader,
  onToggleTraderAddress,
  onCopyAddress,
}: TradersListProps) {
  return (
    <div className="config-card p-4 md:p-6">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3 md:mb-5">
        <div className="flex min-w-0 items-center gap-2.5">
          <Users className="h-5 w-5 shrink-0 text-nofx-gold" />
          <div className="min-w-0">
            <h2 className="truncate font-semibold text-nofx-text">
              {t('currentTraders', language)}
            </h2>
            <p className="mt-0.5 text-xs text-nofx-text-main">
              {status}
              {summary ? (
                <span className="traders-summary"> · {summary}</span>
              ) : null}
            </p>
          </div>
        </div>
        {action}
      </div>

      {isLoading ? (
        <TradersLoadingSkeleton />
      ) : traders && traders.length > 0 ? (
        <div className="space-y-3 md:space-y-4">
          {traders.map((trader) => (
            <TraderRow
              key={trader.trader_id}
              trader={trader}
              allExchanges={allExchanges}
              visibleTraderAddresses={visibleTraderAddresses}
              copiedId={copiedId}
              isTogglePending={togglingTraderIds.has(trader.trader_id)}
              language={language}
              onTraderSelect={onTraderSelect}
              onNavigate={onNavigate}
              onEditTrader={onEditTrader}
              onToggleTrader={onToggleTrader}
              onToggleCompetition={onToggleCompetition}
              onDeleteTrader={onDeleteTrader}
              onToggleTraderAddress={onToggleTraderAddress}
              onCopyAddress={onCopyAddress}
            />
          ))}
        </div>
      ) : (
        <TradersEmptyState
          configuredModelsCount={configuredModelsCount}
          configuredExchangesCount={configuredExchangesCount}
          language={language}
        />
      )}
    </div>
  )
}

function TradersLoadingSkeleton() {
  return (
    <div className="space-y-3 md:space-y-4">
      {[1, 2, 3].map((i) => (
        <div
          key={i}
          className="flex flex-col md:flex-row md:items-center justify-between p-3 md:p-4 rounded-sm gap-3 md:gap-4 animate-pulse bg-white border border-[rgba(25,36,52,0.14)]"
        >
          <div className="flex items-center gap-3 md:gap-4">
            <div className="w-10 h-10 md:w-12 md:h-12 rounded-full skeleton"></div>
            <div className="min-w-0 space-y-2">
              <div className="skeleton h-5 w-32"></div>
              <div className="skeleton h-3 w-24"></div>
            </div>
          </div>
          <div className="flex items-center gap-3 md:gap-4">
            <div className="skeleton h-6 w-16"></div>
            <div className="skeleton h-6 w-16"></div>
            <div className="skeleton h-8 w-20"></div>
          </div>
        </div>
      ))}
    </div>
  )
}

function TradersEmptyState({
  configuredModelsCount,
  configuredExchangesCount,
  language,
}: {
  configuredModelsCount: number
  configuredExchangesCount: number
  language: Language
}) {
  return (
    <div className="py-10 text-center text-nofx-text-muted md:py-12">
      <Bot className="mx-auto mb-3 h-12 w-12 opacity-50 md:h-14 md:w-14" />
      <div className="mb-1.5 text-sm font-semibold text-nofx-text md:text-base">
        {t('noTraders', language)}
      </div>
      <div className="mb-3 text-xs md:text-sm">
        {t('createFirstTrader', language)}
      </div>
      {(configuredModelsCount === 0 || configuredExchangesCount === 0) && (
        <div className="text-xs md:text-sm text-amber-700">
          {configuredModelsCount === 0 && configuredExchangesCount === 0
            ? t('configureModelsAndExchangesFirst', language)
            : configuredModelsCount === 0
              ? t('configureModelsFirst', language)
              : t('configureExchangesFirst', language)}
        </div>
      )}
    </div>
  )
}

function TraderRow({
  trader,
  allExchanges,
  visibleTraderAddresses,
  copiedId,
  isTogglePending,
  language,
  onTraderSelect,
  onNavigate,
  onEditTrader,
  onToggleTrader,
  onToggleCompetition,
  onDeleteTrader,
  onToggleTraderAddress,
  onCopyAddress,
}: {
  trader: TraderInfo
  allExchanges: Exchange[]
  visibleTraderAddresses: Set<string>
  copiedId: string | null
  isTogglePending: boolean
  language: Language
  onTraderSelect?: (traderId: string) => void
  onNavigate: (path: string) => void
  onEditTrader: (traderId: string) => void
  onToggleTrader: (traderId: string, running: boolean) => void
  onToggleCompetition: (
    traderId: string,
    currentShowInCompetition: boolean
  ) => void
  onDeleteTrader: (traderId: string) => void
  onToggleTraderAddress: (traderId: string) => void
  onCopyAddress: (id: string, address: string) => void
}) {
  const exchange = allExchanges.find((e) => e.id === trader.exchange_id)
  const walletAddr = getWalletAddress(exchange)
  const isPerpDex = isPerpDexExchange(exchange?.exchange_type)
  const isVisible = visibleTraderAddresses.has(trader.trader_id)
  const isCopied = copiedId === trader.trader_id
  const displayedRunning = isTogglePending
    ? !trader.is_running
    : trader.is_running

  return (
    <div className="flex flex-col md:flex-row md:items-center justify-between p-3 md:p-4 rounded-sm transition-all hover:-translate-y-px gap-3 md:gap-4 bg-white border border-[rgba(25,36,52,0.14)]">
      <div className="flex min-w-0 flex-1 items-center gap-3 md:gap-4">
        <div className="shrink-0">
          <PunkAvatar
            seed={getTraderAvatar(trader.trader_id, trader.trader_name)}
            size={48}
            className="rounded-lg hidden md:block"
          />
          <PunkAvatar
            seed={getTraderAvatar(trader.trader_id, trader.trader_name)}
            size={40}
            className="rounded-lg md:hidden"
          />
        </div>
        <div className="min-w-0">
          <div className="font-bold text-base md:text-lg truncate text-nofx-text">
            {trader.trader_name}
          </div>
          <div className="text-xs md:text-sm truncate text-nofx-gold">
            {getModelDisplayName(
              trader.ai_model.split('_').pop() || trader.ai_model
            )}{' '}
            Model • {getExchangeDisplayName(trader.exchange_id, allExchanges)}
          </div>
        </div>
      </div>

      <div className="flex min-w-0 shrink-0 flex-wrap items-center gap-3 md:flex-nowrap md:gap-4">
        {/* Wallet Address for Perp-DEX */}
        {isPerpDex && walletAddr && (
          <div className="flex items-center gap-1 px-2 py-1 rounded-sm bg-nofx-gold/10 border border-nofx-gold/30">
            <span className="text-xs font-mono text-nofx-gold">
              {isVisible ? walletAddr : truncateAddress(walletAddr)}
            </span>
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                onToggleTraderAddress(trader.trader_id)
              }}
              className="p-0.5 rounded-sm text-nofx-text-muted hover:bg-nofx-bg-deeper transition-colors"
              title={
                isVisible
                  ? language === 'zh'
                    ? '隐藏'
                    : 'Hide'
                  : language === 'zh'
                    ? '显示'
                    : 'Show'
              }
            >
              {isVisible ? (
                <EyeOff className="w-3 h-3" />
              ) : (
                <Eye className="w-3 h-3" />
              )}
            </button>
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                onCopyAddress(trader.trader_id, walletAddr)
              }}
              className="p-0.5 rounded-sm text-nofx-text-muted hover:bg-nofx-bg-deeper transition-colors"
              title={language === 'zh' ? '复制' : 'Copy'}
            >
              {isCopied ? (
                <Check className="w-3 h-3 text-nofx-success" />
              ) : (
                <Copy className="w-3 h-3" />
              )}
            </button>
          </div>
        )}
        {/* Status */}
        <div className="text-center">
          <div
            className={`whitespace-nowrap rounded px-2 py-1 text-xs font-bold md:px-3 ${
              trader.is_running
                ? 'bg-nofx-success/10 text-nofx-success'
                : 'bg-nofx-danger/10 text-nofx-danger'
            }`}
          >
            {trader.is_running
              ? t('running', language)
              : t('stopped', language)}
          </div>
        </div>

        {/* Actions */}
        <div className="flex min-w-0 flex-wrap items-center gap-1.5 md:flex-nowrap md:gap-2">
          <button
            onClick={() => {
              if (onTraderSelect) {
                onTraderSelect(trader.trader_id)
              } else {
                const slug = `${trader.trader_name}-${trader.trader_id.slice(0, 4)}`
                onNavigate(`/dashboard?trader=${encodeURIComponent(slug)}`)
              }
            }}
            className="px-2 md:px-3 py-1.5 md:py-2 rounded-sm text-xs md:text-sm font-semibold transition-all hover:scale-105 flex items-center gap-1 whitespace-nowrap bg-nofx-gold/10 text-nofx-gold"
          >
            <BarChart3 className="w-3 h-3 md:w-4 md:h-4" />
            {t('view', language)}
          </button>

          <button
            onClick={() => onEditTrader(trader.trader_id)}
            className="px-2 md:px-3 py-1.5 md:py-2 rounded-sm text-xs md:text-sm font-semibold transition-all hover:scale-105 whitespace-nowrap flex items-center gap-1 bg-nofx-gold/10 text-nofx-gold"
          >
            {trader.is_running ? (
              <Eye className="w-3 h-3 md:w-4 md:h-4" />
            ) : (
              <Pencil className="w-3 h-3 md:w-4 md:h-4" />
            )}
            {trader.is_running
              ? t('viewConfig', language)
              : t('edit', language)}
          </button>

          <button
            onClick={() =>
              onToggleTrader(trader.trader_id, trader.is_running || false)
            }
            disabled={isTogglePending}
            aria-busy={isTogglePending}
            className={`inline-flex min-w-[4.5rem] items-center justify-center gap-1 px-2 md:px-3 py-1.5 md:py-2 rounded-sm text-xs md:text-sm font-semibold transition-all hover:scale-105 whitespace-nowrap disabled:cursor-wait disabled:opacity-70 ${
              displayedRunning
                ? 'bg-nofx-danger/10 text-nofx-danger'
                : 'bg-nofx-success/10 text-nofx-success'
            }`}
          >
            {isTogglePending && (
              <Loader2 className="w-3 h-3 md:w-4 md:h-4 animate-spin" />
            )}
            {displayedRunning ? t('stop', language) : t('start', language)}
          </button>

          <button
            onClick={() =>
              onToggleCompetition(
                trader.trader_id,
                trader.show_in_competition ?? true
              )
            }
            className={`px-2 md:px-3 py-1.5 md:py-2 rounded-sm text-xs md:text-sm font-semibold transition-all hover:scale-105 whitespace-nowrap flex items-center gap-1 ${
              trader.show_in_competition !== false
                ? 'bg-nofx-success/10 text-nofx-success'
                : 'bg-nofx-text-muted/10 text-nofx-text-muted'
            }`}
            title={
              trader.show_in_competition !== false
                ? '在竞技场显示'
                : '在竞技场隐藏'
            }
          >
            {trader.show_in_competition !== false ? (
              <Eye className="w-3 h-3 md:w-4 md:h-4" />
            ) : (
              <EyeOff className="w-3 h-3 md:w-4 md:h-4" />
            )}
          </button>

          <button
            onClick={() => onDeleteTrader(trader.trader_id)}
            className="px-2 md:px-3 py-1.5 md:py-2 rounded-sm text-xs md:text-sm font-semibold transition-all hover:scale-105 bg-nofx-danger/10 text-nofx-danger"
          >
            <Trash2 className="w-3 h-3 md:w-4 md:h-4" />
          </button>
        </div>
      </div>
    </div>
  )
}
