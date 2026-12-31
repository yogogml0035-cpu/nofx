import { useEffect, useRef, useState } from 'react'
import {
  AlertTriangle,
  BarChart3,
  Check,
  Copy,
  CreditCard,
  Eye,
  EyeOff,
  Loader2,
  Pencil,
  Play,
  Shield,
  ShieldAlert,
  Square,
  TrendingUp,
  Wallet,
  type LucideIcon,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type {
  AccountInfo,
  AskNofxiPayload,
  DecisionRecord,
  Exchange,
  Position,
  StartContextResponse,
  SystemStatus,
  TraderRuntimeStatus,
  WorkspaceTraderSummary,
} from '../../types'
import { ChartTabs } from '../charts/ChartTabs'
import { GridRiskPanel } from '../strategy/GridRiskPanel'
import { DecisionCard } from '../trader/DecisionCard'
import { PositionHistory } from '../trader/PositionHistory'
import {
  getExchangeDisplayName,
  getModelDisplayName,
  getWalletAddress,
  isPerpDexExchange,
  truncateAddress,
} from '../trader/model-constants'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { isTraderActive } from '../../lib/api/traders'
import { WorkspacePositionsTab } from './WorkspacePositionsTab'
import { getEffectiveRuntimeStatus } from './workspaceRefresh'
import { buildProtectionRuntimeDisplay } from './protectionRuntimeDisplay'
import { Button } from '@/components/ui/button'

type DetailTab = 'positions' | 'decisions' | 'history'

interface WorkspaceTraderViewProps {
  traderId: string
  traderSummary?: WorkspaceTraderSummary
  status?: SystemStatus
  account?: AccountInfo
  accountFailed?: boolean
  positions?: Position[]
  positionsFailed?: boolean
  startContext?: StartContextResponse | null
  decisions?: DecisionRecord[]
  decisionsFailed?: boolean
  decisionsLimit: number
  onDecisionsLimitChange: (limit: number) => void
  lastUpdate: string
  exchanges?: Exchange[]
  language: Language
  isToggling: boolean
  onToggleTrader: (traderId: string, isRunning: boolean, name: string) => void
  onEditTrader: (traderId: string) => void
  onActiveSymbolChange: (symbol: string) => void
  onAskNofxi: (payload: AskNofxiPayload) => void
  onRefreshStartContext?: () => Promise<StartContextResponse | undefined>
  onRequestAddProtection?: (lifecycleId: string) => void
}

function MetricCard({
  title,
  value,
  unit,
  change,
  positive,
  subtitle,
  icon: Icon,
  loading,
}: {
  title: string
  value: string
  unit?: string
  change?: number
  positive?: boolean
  subtitle?: string
  icon: LucideIcon
  loading?: boolean
}) {
  return (
    <div className="nofx-workspace-card group relative overflow-hidden text-card-foreground">
      <Icon className="absolute right-3.5 top-3.5 h-6 w-6 text-primary/15" aria-hidden="true" />
      <div className="text-xs font-medium text-muted-foreground">{title}</div>
      {loading ? (
        <div className="mt-2 space-y-2">
          <div className="h-6 w-24 animate-pulse rounded bg-muted" />
          <div className="h-3 w-16 animate-pulse rounded bg-muted" />
        </div>
      ) : (
        <>
          <div className="mt-2 flex items-baseline gap-1 font-mono text-xl font-semibold text-foreground">
            <span>{value}</span>
            {unit && (
              <span className="text-xs font-medium text-muted-foreground">
                {unit}
              </span>
            )}
          </div>
          {change !== undefined && Number.isFinite(change) && (
            <div
              className="mt-1 flex items-center gap-1 text-xs font-semibold text-foreground"
            >
              <span aria-hidden="true">{positive ? '▲' : '▼'}</span>
              <span>
                {positive ? '+' : ''}
                {change.toFixed(2)}%
              </span>
            </div>
          )}
          {subtitle && (
            <div className="mt-1 text-xs text-muted-foreground">{subtitle}</div>
          )}
        </>
      )}
    </div>
  )
}

function runtimeStatusDotClass(status: TraderRuntimeStatus): string {
  switch (status) {
    case 'running':
      return 'bg-success'
    case 'recovering':
      return 'bg-sky-600'
    case 'restricted':
      return 'bg-amber-600'
    case 'failed':
      return 'bg-destructive'
    case 'stopped':
    default:
      return 'bg-muted-foreground/60'
  }
}

function keeperBadgeClass(tone: 'neutral' | 'warning' | 'danger'): string {
  if (tone === 'neutral') {
    return 'inline-flex items-center gap-1 rounded-full border border-border bg-secondary px-2 py-0.5 text-xs font-semibold text-secondary-foreground'
  }
  return 'inline-flex items-center gap-1 rounded-full border border-amber-500/45 bg-amber-500/15 px-2 py-0.5 text-xs font-semibold text-foreground'
}

export function WorkspaceTraderView({
  traderId,
  traderSummary,
  status,
  account,
  accountFailed,
  positions,
  positionsFailed,
  startContext,
  decisions,
  decisionsFailed,
  decisionsLimit,
  onDecisionsLimitChange,
  lastUpdate,
  exchanges,
  language,
  isToggling,
  onToggleTrader,
  onEditTrader,
  onActiveSymbolChange,
  onAskNofxi,
  onRefreshStartContext,
  onRequestAddProtection,
}: WorkspaceTraderViewProps) {
  const [activeTab, setActiveTab] = useState<DetailTab>('positions')
  const [selectedChartSymbol, setSelectedChartSymbol] = useState<
    string | undefined
  >(undefined)
  const [chartUpdateKey, setChartUpdateKey] = useState<number>(0)
  const [showWalletAddress, setShowWalletAddress] = useState(false)
  const [copiedAddress, setCopiedAddress] = useState(false)
  const chartSectionRef = useRef<HTMLDivElement>(null)

  const traderName = traderSummary?.trader_name ?? traderId
  const hasTraderRuntimeState =
    traderSummary?.desired_state !== undefined ||
    traderSummary?.runtime_status !== undefined
  const isRunning = hasTraderRuntimeState
    ? isTraderActive(traderSummary)
    : Boolean(status?.is_running ?? traderSummary?.is_running)
  const runtimeStatus: TraderRuntimeStatus = hasTraderRuntimeState
    ? (traderSummary?.runtime_status ?? (isRunning ? 'running' : 'stopped'))
    : getEffectiveRuntimeStatus({
        runtime_status: traderSummary?.runtime_status,
        is_running: isRunning,
      })
  const displayedRunning = isToggling ? !isRunning : isRunning
  const aiModel = traderSummary?.ai_model ?? ''
  const exchangeId = traderSummary?.exchange_id
  const strategyId = traderSummary?.strategy_id
  const strategyName = traderSummary?.strategy_name

  const currentExchange = exchanges?.find((e) => e.id === exchangeId)
  const walletAddress = getWalletAddress(currentExchange)
  const isPerpDex = isPerpDexExchange(currentExchange?.exchange_type)

  useEffect(() => {
    setSelectedChartSymbol(undefined)
    setShowWalletAddress(false)
    setCopiedAddress(false)
  }, [traderId])

  useEffect(() => {
    if (status?.strategy_type === 'grid_trading' && status?.grid_symbol) {
      setSelectedChartSymbol(status.grid_symbol)
      onActiveSymbolChange(status.grid_symbol)
    }
  }, [onActiveSymbolChange, status?.grid_symbol, status?.strategy_type])

  const handleCopyAddress = async () => {
    if (!walletAddress) return
    try {
      await navigator.clipboard.writeText(walletAddress)
      setCopiedAddress(true)
      setTimeout(() => setCopiedAddress(false), 2000)
    } catch (err) {
      console.error('Failed to copy address:', err)
    }
  }

  const handleSelectSymbol = (symbol: string) => {
    const normalized = symbol.trim().toUpperCase().replace(/_/g, '')
    setSelectedChartSymbol(normalized)
    setChartUpdateKey(Date.now())
    onActiveSymbolChange(normalized)
    chartSectionRef.current?.scrollIntoView({
      behavior: 'smooth',
      block: 'start',
    })
  }

  const handleAskDecision = (decision: DecisionRecord) => {
    const primarySymbol = decision.decisions?.find((a) => a.symbol)?.symbol
    onAskNofxi({
      prompt: t('workspace.askDecisionPrompt', language, {
        cycle: decision.cycle_number,
      }),
      focus: primarySymbol ? { active_symbol: primarySymbol } : undefined,
    })
  }

  const runtimeView = buildProtectionRuntimeDisplay(
    {
      isRunning,
      runtimeStatus,
      quietStopped: status?.quiet_stopped ?? traderSummary?.quiet_stopped,
      positionSnapshotKnown:
        status?.position_snapshot_known ??
        traderSummary?.position_snapshot_known,
      positionCount:
        status?.position_count ?? traderSummary?.position_count,
      pendingIntents:
        status?.pending_intents ?? traderSummary?.pending_intents,
      pendingStopOps:
        status?.pending_stop_ops ?? traderSummary?.pending_stop_ops,
      activeProtectionReplacements:
        status?.active_protection_replacements ??
        traderSummary?.active_protection_replacements,
      keeperState: status?.keeper_state ?? traderSummary?.keeper_state,
      protectionMonitorState:
        status?.protection_monitor_state ??
        traderSummary?.protection_monitor_state,
      openBlocked: Boolean(
        status?.protection_monitor?.open_blocked ??
          traderSummary?.open_blocked
      ),
      safeMode: Boolean(status?.safe_mode || traderSummary?.safe_mode),
      alertReasons:
        status?.alert_reasons ?? traderSummary?.alert_reasons ?? [],
    },
    language
  )
  const formatMetricValue = (v?: number, digits = 2): string =>
    typeof v === 'number' && Number.isFinite(v) ? v.toFixed(digits) : '--'
  const positionCount = positions?.length ?? account?.position_count ?? 0

  return (
    <div data-testid="workspace-trader-stage" className="min-w-0 space-y-4">
      <div className="nofx-workspace-card space-y-3 text-card-foreground">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex min-w-0 items-start gap-3">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="break-words text-lg font-semibold tracking-tight text-foreground">
                  {traderName}
                </h1>
              </div>

              <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                {aiModel && (
                  <span className="rounded border border-primary/20 bg-accent px-2 py-0.5 font-medium text-accent-foreground">
                    {getModelDisplayName(aiModel.split('_').pop() || aiModel)}
                  </span>
                )}
                <span className="rounded border border-border bg-muted px-2 py-0.5 font-medium text-foreground">
                  {getExchangeDisplayName(exchangeId, exchanges ?? [])}
                </span>
                <span className="rounded border border-border bg-muted px-2 py-0.5 font-medium text-foreground">
                  {strategyName || t('dashboardPage.noStrategy', language)}
                </span>
                {status && (
                  <>
                    <span className="px-1 text-muted-foreground">
                      {t('dashboardPage.cycles', language)}:{' '}
                      <strong className="font-mono text-foreground">
                        {status.call_count}
                      </strong>
                    </span>
                    <span className="px-1 text-muted-foreground">
                      {t('dashboardPage.runtime', language)}:{' '}
                      <strong className="font-mono text-foreground">
                        {status.runtime_minutes}{' '}
                        {t('dashboardPage.minutes', language)}
                      </strong>
                    </span>
                  </>
                )}
              </div>

              {exchanges && isPerpDex && walletAddress && (
                <div className="mt-1.5 flex items-center gap-1.5 text-[11px] text-muted-foreground">
                  <span>{t('dashboardPage.wallet', language)}:</span>
                  <span className="font-mono text-foreground">
                    {showWalletAddress
                      ? walletAddress
                      : truncateAddress(walletAddress)}
                  </span>
                  <button
                    type="button"
                    onClick={() => setShowWalletAddress((prev) => !prev)}
                    aria-label={
                      showWalletAddress
                        ? t('traderDashboard.hideAddress', language)
                        : t('traderDashboard.showFullAddress', language)
                    }
                    className="rounded p-0.5 hover:bg-muted"
                    title={
                      showWalletAddress
                        ? t('traderDashboard.hideAddress', language)
                        : t('traderDashboard.showFullAddress', language)
                    }
                  >
                    {showWalletAddress ? (
                      <EyeOff className="h-3 w-3" aria-hidden="true" />
                    ) : (
                      <Eye className="h-3 w-3" aria-hidden="true" />
                    )}
                  </button>
                  <button
                    type="button"
                    onClick={handleCopyAddress}
                    aria-label={t('traderDashboard.copyAddress', language)}
                    className="rounded p-0.5 hover:bg-muted"
                    title={t('traderDashboard.copyAddress', language)}
                  >
                    {copiedAddress ? (
                      <Check className="h-3 w-3 text-primary" aria-hidden="true" />
                    ) : (
                      <Copy className="h-3 w-3" aria-hidden="true" />
                    )}
                  </button>
                </div>
              )}
            </div>
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => onEditTrader(traderId)}
              className="border-border bg-card text-xs font-semibold text-foreground hover:bg-accent hover:text-accent-foreground"
            >
              {isRunning ? (
                <Eye className="h-3.5 w-3.5" aria-hidden="true" />
              ) : (
                <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
              )}
              {isRunning ? t('viewConfig', language) : t('edit', language)}
            </Button>

            <Button
              type="button"
              variant={displayedRunning ? 'destructive' : 'default'}
              size="sm"
              onClick={() => onToggleTrader(traderId, isRunning, traderName)}
              disabled={isToggling}
              aria-busy={isToggling}
              className="min-w-[5.25rem] gap-1.5 text-xs font-semibold"
            >
              {isToggling ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
              ) : displayedRunning ? (
                <Square className="h-3 w-3 fill-current" aria-hidden="true" />
              ) : (
                <Play className="h-3 w-3 fill-current" aria-hidden="true" />
              )}
              {displayedRunning ? t('stop', language) : t('start', language)}
            </Button>
          </div>
        </div>

        <div
          className="flex flex-wrap items-center justify-between gap-2.5 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-foreground"
          data-testid="workspace-status-bar"
        >
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-card px-2.5 py-0.5 text-xs font-semibold text-foreground">
              <span
                data-testid="trader-avatar-status-dot"
                aria-hidden="true"
                className={`h-2 w-2 shrink-0 rounded-full ${runtimeStatusDotClass(runtimeStatus)}`}
              />
              <span>{runtimeView.runtimeLabel}</span>
            </span>

            {runtimeView.keeperLabel && (
              <span
                data-testid="keeper-state-badge"
                className={keeperBadgeClass(runtimeView.keeperTone)}
              >
                {runtimeView.keeperTone === 'neutral' ? (
                  <Shield className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                ) : (
                  <ShieldAlert className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                )}
                <span>{runtimeView.keeperLabel}</span>
              </span>
            )}

            {runtimeView.riskItems.map((item) => (
              <span
                key={item.key}
                className="inline-flex items-center gap-1 rounded-full border border-border bg-secondary px-2 py-0.5 text-xs font-medium text-secondary-foreground"
              >
                <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
                <span>{item.text}</span>
              </span>
            ))}

            {runtimeView.openBlockedLabel && (
              <span
                className="inline-flex items-center gap-1 rounded-md border border-destructive/30 bg-destructive/10 px-2 py-0.5 text-xs font-semibold text-foreground"
                role="alert"
              >
                {runtimeView.openBlockedLabel}
              </span>
            )}

            {runtimeView.safeModeLabel && (
              <span
                className="inline-flex items-center gap-1 rounded-md border border-amber-500/35 bg-amber-500/12 px-2 py-0.5 text-xs font-semibold text-foreground"
                role="alert"
              >
                {runtimeView.safeModeLabel}
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-3">
            {account ? (
              <span className="text-muted-foreground">
                {t('dashboardStatus.updated', language)} {lastUpdate}
              </span>
            ) : accountFailed ? (
              <span className="font-medium text-foreground">
                {t('traderDashboard.accountFetchFailed', language)}
              </span>
            ) : (
              <span className="inline-block h-3 w-20 animate-pulse rounded bg-muted" />
            )}
          </div>
        </div>
      </div>

      <div className="grid grid-cols-2 gap-3 @[760px]:grid-cols-4">
        <MetricCard
          title={t('totalEquity', language)}
          icon={Wallet}
          value={
            accountFailed && !account
              ? '--'
              : formatMetricValue(account?.total_equity)
          }
          unit="USDT"
          change={
            account && Number.isFinite(account.total_pnl_pct)
              ? account.total_pnl_pct
              : undefined
          }
          positive={(account?.total_pnl ?? 0) >= 0}
          loading={!account && !accountFailed}
        />
        <MetricCard
          title={t('availableBalance', language)}
          icon={CreditCard}
          value={
            accountFailed && !account
              ? '--'
              : formatMetricValue(account?.available_balance)
          }
          unit="USDT"
          subtitle={
            account &&
            Number.isFinite(account.available_balance) &&
            Number.isFinite(account.total_equity) &&
            account.total_equity > 0
              ? `${((account.available_balance / account.total_equity) * 100).toFixed(1)}% ${t('free', language)}`
              : `--% ${t('free', language)}`
          }
          loading={!account && !accountFailed}
        />
        <MetricCard
          title={t('totalPnL', language)}
          icon={TrendingUp}
          value={
            accountFailed && !account
              ? '--'
              : typeof account?.total_pnl === 'number' &&
                  Number.isFinite(account.total_pnl)
                ? `${account.total_pnl >= 0 ? '+' : ''}${account.total_pnl.toFixed(2)}`
                : '--'
          }
          unit="USDT"
          change={
            account && Number.isFinite(account.total_pnl_pct)
              ? account.total_pnl_pct
              : undefined
          }
          positive={(account?.total_pnl ?? 0) >= 0}
          loading={!account && !accountFailed}
        />
        <MetricCard
          title={t('positions', language)}
          icon={BarChart3}
          value={
            accountFailed && !account
              ? '--'
              : account && Number.isFinite(account.position_count)
                ? `${account.position_count}`
                : '--'
          }
          unit="ACTIVE"
          subtitle={
            `${t('margin', language)}: ${
              account && Number.isFinite(account.margin_used_pct)
                ? `${account.margin_used_pct.toFixed(1)}%`
                : '--'
            }`
          }
          loading={!account && !accountFailed}
        />
      </div>

      {status?.strategy_type === 'grid_trading' && (
        <div className="min-w-0">
          <GridRiskPanel
            traderId={traderId}
            language={language}
            refreshInterval={5000}
          />
        </div>
      )}

      <div
        ref={chartSectionRef}
        className="scroll-mt-28 min-h-[460px] min-w-0 lg:h-[500px]"
      >
        <ChartTabs
          traderId={traderId}
          selectedSymbol={selectedChartSymbol}
          updateKey={chartUpdateKey}
          strategyId={strategyId}
          onSymbolChange={onActiveSymbolChange}
        />
      </div>

      <section className="nofx-workspace-card min-w-0 text-card-foreground">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-2 border-b border-border pb-3">
          <div role="tablist" className="flex flex-wrap items-center gap-1.5">
            {(
              [
                {
                  id: 'positions',
                  label: `${t('workspace.tabPositions', language)} (${positionCount})`,
                },
                {
                  id: 'decisions',
                  label: t('workspace.tabDecisions', language),
                },
                {
                  id: 'history',
                  label: t('workspace.tabHistory', language),
                },
              ] as const
            ).map((tab) => (
              <button
                key={tab.id}
                type="button"
                role="tab"
                aria-selected={activeTab === tab.id}
                onClick={() => setActiveTab(tab.id)}
                className={`rounded-lg px-3 py-1.5 text-xs font-semibold transition-colors ${
                  activeTab === tab.id
                    ? 'bg-accent text-accent-foreground'
                    : 'text-muted-foreground hover:bg-muted hover:text-foreground'
                }`}
              >
                {tab.label}
              </button>
            ))}
          </div>

          {activeTab === 'decisions' && (
            <div className="flex items-center gap-2">
              {decisions && decisions.length > 0 && (
                <span className="text-xs text-muted-foreground">
                  {t('lastCycles', language, { count: decisions.length })}
                </span>
              )}
              <Select
                value={String(decisionsLimit)}
                onValueChange={(val) => onDecisionsLimitChange(Number(val))}
              >
                <SelectTrigger
                  size="sm"
                  aria-label={t('lastCycles', language, {
                    count: decisionsLimit,
                  })}
                  className="w-auto min-w-[4.5rem] shrink-0"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {[5, 10, 20, 50, 100].map((limit) => (
                    <SelectItem key={limit} value={String(limit)}>
                      {limit}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}
        </div>

        {activeTab === 'positions' && (
          <WorkspacePositionsTab
            traderId={traderId}
            positions={positions}
            positionsFailed={positionsFailed}
            startContext={startContext}
            language={language}
            onSelectSymbol={handleSelectSymbol}
            onAskNofxi={onAskNofxi}
            onRefreshStartContext={onRefreshStartContext}
            onRequestAddProtection={onRequestAddProtection}
          />
        )}

        {activeTab === 'decisions' && (
          <div className="space-y-2.5">
            {decisions && decisions.length > 0 ? (
              decisions.map((decision, idx) => (
                <DecisionCard
                  key={`${decision.cycle_number}-${idx}`}
                  decision={decision}
                  language={language}
                  onSymbolClick={handleSelectSymbol}
                  onAskNofxi={handleAskDecision}
                />
              ))
            ) : decisionsFailed ? (
              <div className="py-10 text-center text-sm text-muted-foreground">
                {t('traderDashboard.decisionsFetchFailed', language)}
              </div>
            ) : (
              <div className="py-10 text-center">
                <div className="text-sm font-semibold text-foreground">
                  {t('noDecisionsYet', language)}
                </div>
                <div className="mt-1 text-xs text-muted-foreground">
                  {t('aiDecisionsWillAppear', language)}
                </div>
              </div>
            )}
          </div>
        )}

        {activeTab === 'history' && <PositionHistory traderId={traderId} />}
      </section>
    </div>
  )
}
