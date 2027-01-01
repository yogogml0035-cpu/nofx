import { Bot, Users, BarChart3, Trash2, Pencil, Eye, EyeOff, Copy, Check, Loader2 } from 'lucide-react'
import type { ReactNode } from 'react'
import type { TraderInfo, Exchange, TraderRuntimeStatus } from '../../types'
import type { Language } from '../../i18n/translations'
import { t } from '../../i18n/translations'
import { isTraderActive } from '../../lib/api/traders'
import { buildWorkspacePath, getTraderSlug } from '../../router/paths'
import { Button } from '@/components/ui/button'
import { getModelDisplayName, getExchangeDisplayName, isPerpDexExchange, getWalletAddress, truncateAddress } from './model-constants'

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
  onDeleteTrader: (traderId: string) => void
  onToggleTraderAddress: (traderId: string) => void
  onCopyAddress: (id: string, address: string) => void
}

export function TradersList(props: TradersListProps) {
  const { traders, isLoading, configuredModelsCount, configuredExchangesCount, status, summary, action, language } = props
  return (
    <div className="rounded-lg border border-border bg-card p-4 text-card-foreground shadow-sm md:p-6">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3 md:mb-5">
        <div className="flex min-w-0 items-center gap-2.5">
          <Users className="h-5 w-5 shrink-0 text-primary" aria-hidden="true" />
          <div className="min-w-0">
            <h2 className="truncate text-base font-semibold text-foreground">{t('currentTraders', language)}</h2>
            <p className="mt-0.5 text-xs text-muted-foreground">{status}{summary ? <span className="traders-summary"> · {summary}</span> : null}</p>
          </div>
        </div>
        {action}
      </div>
      {isLoading ? <TradersLoadingSkeleton /> : traders && traders.length > 0 ? (
        <div className="space-y-3">
          {traders.map((trader) => <TraderRow key={trader.trader_id} trader={trader} allExchanges={props.allExchanges} visibleTraderAddresses={props.visibleTraderAddresses} copiedId={props.copiedId} isTogglePending={props.togglingTraderIds.has(trader.trader_id)} language={language} onTraderSelect={props.onTraderSelect} onNavigate={props.onNavigate} onEditTrader={props.onEditTrader} onToggleTrader={props.onToggleTrader} onDeleteTrader={props.onDeleteTrader} onToggleTraderAddress={props.onToggleTraderAddress} onCopyAddress={props.onCopyAddress} />)}
        </div>
      ) : (
        <TradersEmptyState configuredModelsCount={configuredModelsCount} configuredExchangesCount={configuredExchangesCount} language={language} />
      )}
    </div>
  )
}

function TradersLoadingSkeleton() {
  return (
    <div className="space-y-3">
      {[1, 2, 3].map((i) => (
        <div key={i} className="space-y-2 rounded-lg border border-border bg-muted p-4" aria-busy="true">
          <div className="h-4 w-40 animate-pulse rounded bg-background" />
          <div className="h-3 w-64 max-w-full animate-pulse rounded bg-background" />
        </div>
      ))}
    </div>
  )
}

function TradersEmptyState({ configuredModelsCount, configuredExchangesCount, language }: {
  configuredModelsCount: number
  configuredExchangesCount: number
  language: Language
}) {
  return (
    <div className="py-10 text-center text-muted-foreground md:py-12">
      <Bot className="mx-auto mb-3 h-10 w-10" aria-hidden="true" />
      <div className="mb-1.5 text-sm font-semibold text-foreground">{t('noTraders', language)}</div>
      <div className="mb-3 text-xs">{t('createFirstTrader', language)}</div>
      {(configuredModelsCount === 0 || configuredExchangesCount === 0) && (
        <div className="text-xs text-foreground">
          {configuredModelsCount === 0 && configuredExchangesCount === 0
            ? t('configureModelsAndExchangesFirst', language)
            : configuredModelsCount === 0 ? t('configureModelsFirst', language) : t('configureExchangesFirst', language)}
        </div>
      )}
    </div>
  )
}

function traderStatusBadge(status: TraderRuntimeStatus, language: Language): { className: string; label: string } {
  switch (status) {
    case 'running':
      return { className: 'bg-accent text-accent-foreground border-primary/30', label: t('running', language) }
    case 'recovering':
      return { className: 'bg-muted text-foreground border-border', label: t('workspace.overview.statusRecovering', language) }
    case 'restricted':
      return { className: 'bg-secondary text-secondary-foreground border-border', label: t('workspace.overview.statusRestricted', language) }
    case 'failed':
      return { className: 'bg-destructive/10 text-foreground border-destructive/40', label: t('workspace.overview.statusFailed', language) }
    default:
      return { className: 'bg-muted text-muted-foreground border-border', label: t('stopped', language) }
  }
}

function TraderRow({ trader, allExchanges, visibleTraderAddresses, copiedId, isTogglePending, language, onTraderSelect, onNavigate, onEditTrader, onToggleTrader, onDeleteTrader, onToggleTraderAddress, onCopyAddress }: {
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
  onDeleteTrader: (traderId: string) => void
  onToggleTraderAddress: (traderId: string) => void
  onCopyAddress: (id: string, address: string) => void
}) {
  const exchange = allExchanges.find((e) => e.id === trader.exchange_id)
  const walletAddr = getWalletAddress(exchange)
  const isPerpDex = isPerpDexExchange(exchange?.exchange_type)
  const isVisible = visibleTraderAddresses.has(trader.trader_id)
  const isCopied = copiedId === trader.trader_id
  const isActive = isTraderActive(trader)
  const runtimeStatus: TraderRuntimeStatus = trader.runtime_status ?? (isActive ? 'running' : 'stopped')
  const statusBadge = traderStatusBadge(runtimeStatus, language)
  const displayedRunning = isTogglePending ? !isActive : isActive

  const toggleAddrLabel = isVisible ? (language === 'zh' ? '隐藏' : 'Hide') : (language === 'zh' ? '显示' : 'Show')
  const copyAddrLabel = language === 'zh' ? '复制' : 'Copy'
  const deleteLabel = language === 'zh' ? '删除' : 'Delete'

  return (
    <div className="flex flex-col justify-between gap-3 rounded-lg border border-border bg-background p-3 transition-colors hover:bg-accent/20 md:flex-row md:items-center md:p-4">
      <div className="min-w-0 flex-1">
        <div className="truncate text-base font-semibold text-foreground">{trader.trader_name}</div>
        <div className="truncate text-xs text-muted-foreground sm:text-sm">
          {getModelDisplayName(trader.ai_model.split('_').pop() || trader.ai_model)} Model • {getExchangeDisplayName(trader.exchange_id, allExchanges)}
        </div>
      </div>
      <div className="flex min-w-0 shrink-0 flex-wrap items-center gap-2 sm:gap-3">
        {isPerpDex && walletAddr && (
          <div className="flex items-center gap-1 rounded-md border border-border bg-muted px-2 py-1">
            <span className="font-mono text-xs text-foreground">{isVisible ? walletAddr : truncateAddress(walletAddr)}</span>
            <Button type="button" variant="ghost" size="icon" onClick={() => onToggleTraderAddress(trader.trader_id)} aria-label={toggleAddrLabel} aria-pressed={isVisible} title={toggleAddrLabel} className="h-6 w-6">
              {isVisible ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
            </Button>
            <Button type="button" variant="ghost" size="icon" onClick={() => onCopyAddress(trader.trader_id, walletAddr)} aria-label={copyAddrLabel} title={copyAddrLabel} className="h-6 w-6">
              {isCopied ? <Check className="h-3 w-3 text-primary" /> : <Copy className="h-3 w-3" />}
            </Button>
          </div>
        )}
        <div data-testid={`trader-status-badge-${trader.trader_id}`} className={`whitespace-nowrap rounded-md border px-2.5 py-1 text-xs font-semibold ${statusBadge.className}`}>
          {statusBadge.label}
        </div>

        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <Button type="button" variant="outline" size="sm" onClick={() => { if (onTraderSelect) onTraderSelect(trader.trader_id); else onNavigate(buildWorkspacePath({ traderSlug: getTraderSlug(trader) })) }}>
            <BarChart3 className="h-3.5 w-3.5" aria-hidden="true" />
            {t('view', language)}
          </Button>
          <Button type="button" variant="outline" size="sm" onClick={() => onEditTrader(trader.trader_id)}>
            {isActive ? <Eye className="h-3.5 w-3.5" aria-hidden="true" /> : <Pencil className="h-3.5 w-3.5" aria-hidden="true" />}
            {isActive ? t('viewConfig', language) : t('edit', language)}
          </Button>
          <Button
            type="button"
            variant={displayedRunning ? 'destructive' : 'default'}
            size="sm"
            onClick={() => onToggleTrader(trader.trader_id, isActive)}
            disabled={isTogglePending}
            aria-busy={isTogglePending}
            className="min-w-[4.5rem]"
          >
            {isTogglePending && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
            {displayedRunning ? t('stop', language) : t('start', language)}
          </Button>
          <Button type="button" variant="ghost" size="icon" onClick={() => onDeleteTrader(trader.trader_id)} aria-label={deleteLabel} title={deleteLabel} className="h-8 w-8">
            <Trash2 className="h-4 w-4" aria-hidden="true" />
          </Button>
        </div>
      </div>
    </div>
  )
}
