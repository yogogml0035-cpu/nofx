import { useEffect, useRef, useState } from 'react'
import {
  BarChart3,
  Check,
  Copy,
  CreditCard,
  Eye,
  EyeOff,
  Loader2,
  Pencil,
  Play,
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
import { PunkAvatar, getTraderAvatar } from '../common/PunkAvatar'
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
import { formatMoment } from '../trader/positionDisplay'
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
    <div className="nofx-workspace-card group relative overflow-hidden">
      <Icon className="absolute right-3.5 top-3.5 h-6 w-6 text-[#dce4f2] transition-colors group-hover:text-[#c2cfe2]" />
      <div className="text-xs font-medium text-nofx-text-muted">{title}</div>
      {loading ? (
        <div className="mt-2 space-y-2">
          <div className="h-6 w-24 animate-pulse rounded bg-nofx-bg-deeper" />
          <div className="h-3 w-16 animate-pulse rounded bg-nofx-bg-deeper" />
        </div>
      ) : (
        <>
          <div className="mt-2 flex items-baseline gap-1 font-mono text-xl font-semibold text-nofx-text-main">
            <span>{value}</span>
            {unit && (
              <span className="text-xs font-medium text-nofx-text-muted">
                {unit}
              </span>
            )}
          </div>
          {change !== undefined && (
            <div
              className={`mt-1 flex items-center gap-1 text-xs font-semibold ${
                positive ? 'text-nofx-success' : 'text-nofx-danger'
              }`}
            >
              <span>{positive ? '▲' : '▼'}</span>
              <span>
                {positive ? '+' : ''}
                {change.toFixed(2)}%
              </span>
            </div>
          )}
          {subtitle && (
            <div className="mt-1 text-xs text-nofx-text-muted">{subtitle}</div>
          )}
        </>
      )}
    </div>
  )
}

function runtimeStatusDotClass(status: TraderRuntimeStatus): string {
  switch (status) {
    case 'running':
      return 'bg-nofx-success'
    case 'recovering':
      return 'bg-sky-600'
    case 'restricted':
      return 'bg-amber-600'
    case 'failed':
      return 'bg-nofx-danger'
    case 'stopped':
    default:
      return 'bg-nofx-text-muted/60'
  }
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
  const runtimeReason = traderSummary?.reason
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

  const safeModeActive = Boolean(status?.safe_mode || traderSummary?.safe_mode)
  const safeModeReason =
    status?.safe_mode_reason || traderSummary?.safe_mode_reason
  const openBlocked = Boolean(
    status?.protection_monitor?.open_blocked || traderSummary?.open_blocked
  )
  const openBlockReason =
    status?.protection_monitor?.open_block_reason ||
    traderSummary?.open_block_reason
  const positionCount = positions?.length ?? account?.position_count ?? 0

  return (
    <div data-testid="workspace-trader-stage" className="min-w-0 space-y-4">
      <div className="nofx-workspace-card space-y-3">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex min-w-0 items-start gap-3">
            <div className="relative shrink-0">
              <PunkAvatar
                seed={getTraderAvatar(traderId, traderName)}
                size={44}
                className="rounded-xl"
              />
              <span
                data-testid="trader-avatar-status-dot"
                aria-hidden="true"
                className={`absolute -bottom-0.5 -right-0.5 h-3.5 w-3.5 rounded-full border-2 border-white ${runtimeStatusDotClass(runtimeStatus)}`}
              />
            </div>

            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="truncate text-lg font-semibold tracking-tight text-nofx-text-main">
                  {traderName}
                </h1>
                <span className="rounded-md bg-[#f4f7fc] px-2 py-0.5 font-mono text-[11px] text-nofx-text-muted">
                  {traderId.slice(0, 8)}
                </span>
              </div>

              <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-nofx-text-muted">
                {aiModel && (
                  <span className="rounded border border-[#295be8]/20 bg-[#edf2ff] px-2 py-0.5 font-medium text-[#295be8]">
                    {getModelDisplayName(aiModel.split('_').pop() || aiModel)}
                  </span>
                )}
                <span className="rounded border border-[var(--line)] bg-[#f8fafd] px-2 py-0.5 font-medium text-nofx-text-main">
                  {getExchangeDisplayName(exchangeId, exchanges ?? [])}
                </span>
                <span className="rounded border border-[var(--line)] bg-[#f8fafd] px-2 py-0.5 font-medium text-nofx-text-main">
                  {strategyName || t('dashboardPage.noStrategy', language)}
                </span>
                {status && (
                  <>
                    <span className="px-1 text-nofx-text-muted">
                      {t('dashboardPage.cycles', language)}:{' '}
                      <strong className="font-mono text-nofx-text-main">
                        {status.call_count}
                      </strong>
                    </span>
                    <span className="px-1 text-nofx-text-muted">
                      {t('dashboardPage.runtime', language)}:{' '}
                      <strong className="font-mono text-nofx-text-main">
                        {status.runtime_minutes}{' '}
                        {t('dashboardPage.minutes', language)}
                      </strong>
                    </span>
                  </>
                )}
              </div>

              {exchanges && isPerpDex && walletAddress && (
                <div className="mt-1.5 flex items-center gap-1.5 text-[11px] text-nofx-text-muted">
                  <span>{t('dashboardPage.wallet', language)}:</span>
                  <span className="font-mono text-nofx-text-main">
                    {showWalletAddress
                      ? walletAddress
                      : truncateAddress(walletAddress)}
                  </span>
                  <button
                    type="button"
                    onClick={() => setShowWalletAddress((prev) => !prev)}
                    className="rounded p-0.5 hover:bg-nofx-bg-deeper"
                    title={
                      showWalletAddress
                        ? t('traderDashboard.hideAddress', language)
                        : t('traderDashboard.showFullAddress', language)
                    }
                  >
                    {showWalletAddress ? (
                      <EyeOff className="h-3 w-3" />
                    ) : (
                      <Eye className="h-3 w-3" />
                    )}
                  </button>
                  <button
                    type="button"
                    onClick={handleCopyAddress}
                    className="rounded p-0.5 hover:bg-nofx-bg-deeper"
                    title={t('traderDashboard.copyAddress', language)}
                  >
                    {copiedAddress ? (
                      <Check className="h-3 w-3 text-nofx-success" />
                    ) : (
                      <Copy className="h-3 w-3" />
                    )}
                  </button>
                </div>
              )}
            </div>
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => onEditTrader(traderId)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--line)] bg-white px-3 py-1.5 text-xs font-semibold text-nofx-text-main transition-colors hover:border-[#c8d7fc] hover:bg-[#f4f7ff] hover:text-[#295be8]"
            >
              {isRunning ? (
                <Eye className="h-3.5 w-3.5" />
              ) : (
                <Pencil className="h-3.5 w-3.5" />
              )}
              {isRunning ? t('viewConfig', language) : t('edit', language)}
            </button>

            <button
              type="button"
              onClick={() => onToggleTrader(traderId, isRunning, traderName)}
              disabled={isToggling}
              aria-busy={isToggling}
              className={`inline-flex min-w-[5.25rem] items-center justify-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-semibold transition-colors disabled:cursor-wait disabled:opacity-70 ${
                displayedRunning
                  ? 'border-nofx-danger/30 bg-nofx-danger/10 text-nofx-danger hover:bg-nofx-danger/15'
                  : 'border-nofx-success/30 bg-nofx-success/10 text-nofx-success hover:bg-nofx-success/15'
              }`}
            >
              {isToggling ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : displayedRunning ? (
                <Square className="h-3 w-3 fill-current" />
              ) : (
                <Play className="h-3 w-3 fill-current" />
              )}
              {displayedRunning ? t('stop', language) : t('start', language)}
            </button>
          </div>
        </div>

        <div
          className="nofx-workspace-status-bar"
          data-testid="workspace-status-bar"
        >
          <div className="flex flex-wrap items-center gap-2.5">
            <span
              className={
                runtimeStatus === 'running'
                  ? 'font-semibold text-nofx-success'
                  : runtimeStatus === 'recovering'
                    ? 'font-semibold text-sky-700'
                    : runtimeStatus === 'restricted'
                      ? 'font-semibold text-amber-800'
                      : runtimeStatus === 'failed'
                        ? 'font-semibold text-nofx-danger'
                        : 'font-semibold text-nofx-text-muted'
              }
            >
              {runtimeStatus === 'running'
                ? t('dashboardStatus.running', language)
                : runtimeStatus === 'recovering'
                  ? t('workspace.overview.statusRecovering', language)
                  : runtimeStatus === 'restricted'
                    ? t('workspace.overview.statusRestricted', language)
                    : runtimeStatus === 'failed'
                      ? t('workspace.overview.statusFailed', language)
                      : t('dashboardStatus.stopped', language)}
              {runtimeReason ? `: ${runtimeReason}` : ''}
            </span>

            {status?.protection_monitor && (
              <>
                <span
                  className={
                    status.protection_monitor.open_blocked ||
                    status.protection_monitor.alert_level === 'critical'
                      ? 'font-semibold text-nofx-danger'
                      : status.protection_monitor.state === 'degraded' ||
                          status.protection_monitor.alert_level === 'warning'
                        ? 'font-semibold text-amber-700'
                        : status.protection_monitor.state === 'running'
                          ? 'text-nofx-success'
                          : 'text-nofx-text-muted'
                  }
                  title={
                    status.protection_monitor.open_block_reason ||
                    status.protection_monitor.alert_message ||
                    status.protection_monitor.last_reconcile_error ||
                    ''
                  }
                >
                  {t('dashboardStatus.protMonitor', language)}:{' '}
                  {status.protection_monitor.state}
                  {status.protection_monitor.ws_state !== 'disabled'
                    ? ` (WS:${status.protection_monitor.ws_state})`
                    : ''}
                </span>
                {status.protection_monitor.last_reconcile_at_ms > 0 && (
                  <span className="text-nofx-text-muted">
                    {t('dashboardStatus.reconcile', language)}{' '}
                    {formatMoment(
                      status.protection_monitor.last_reconcile_at_ms,
                      language
                    )}
                  </span>
                )}
              </>
            )}

            {openBlocked && (
              <span
                className="rounded bg-nofx-danger/12 px-1.5 py-0.5 font-semibold text-nofx-danger"
                role="alert"
              >
                {t('dashboardStatus.opensBlocked', language)}
                {openBlockReason ? `: ${openBlockReason}` : ''}
              </span>
            )}

            {safeModeActive && (
              <span
                className="rounded bg-amber-500/15 px-1.5 py-0.5 font-semibold text-amber-800"
                role="alert"
              >
                {t('dashboardStatus.safeMode', language)}
                {safeModeReason ? `: ${safeModeReason}` : ''}
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-3">
            {account ? (
              <span>
                {t('dashboardStatus.updated', language)} {lastUpdate}
              </span>
            ) : accountFailed ? (
              <span className="text-nofx-danger">
                {t('traderDashboard.accountFetchFailed', language)}
              </span>
            ) : (
              <span className="inline-block h-3 w-20 animate-pulse rounded bg-nofx-bg-deeper" />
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
              : `${account?.total_equity?.toFixed(2) ?? '--'}`
          }
          unit="USDT"
          change={account ? account.total_pnl_pct || 0 : undefined}
          positive={(account?.total_pnl ?? 0) >= 0}
          loading={!account && !accountFailed}
        />
        <MetricCard
          title={t('availableBalance', language)}
          icon={CreditCard}
          value={
            accountFailed && !account
              ? '--'
              : `${account?.available_balance?.toFixed(2) ?? '--'}`
          }
          unit="USDT"
          subtitle={
            accountFailed && !account
              ? '--'
              : `${
                  account?.available_balance && account?.total_equity
                    ? (
                        (account.available_balance / account.total_equity) *
                        100
                      ).toFixed(1)
                    : '--'
                }% ${t('free', language)}`
          }
          loading={!account && !accountFailed}
        />
        <MetricCard
          title={t('totalPnL', language)}
          icon={TrendingUp}
          value={
            accountFailed && !account
              ? '--'
              : `${
                  account?.total_pnl !== undefined && account.total_pnl >= 0
                    ? '+'
                    : ''
                }${account?.total_pnl?.toFixed(2) ?? '--'}`
          }
          unit="USDT"
          change={account ? account.total_pnl_pct || 0 : undefined}
          positive={(account?.total_pnl ?? 0) >= 0}
          loading={!account && !accountFailed}
        />
        <MetricCard
          title={t('positions', language)}
          icon={BarChart3}
          value={
            accountFailed && !account
              ? '--'
              : `${account?.position_count ?? '--'}`
          }
          unit="ACTIVE"
          subtitle={
            accountFailed && !account
              ? `${t('margin', language)}: --`
              : `${t('margin', language)}: ${account?.margin_used_pct?.toFixed(1) ?? '--'}%`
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
        className="scroll-mt-28 min-w-0 h-[460px] lg:h-[500px]"
      >
        <ChartTabs
          traderId={traderId}
          selectedSymbol={selectedChartSymbol}
          updateKey={chartUpdateKey}
          strategyId={strategyId}
          onSymbolChange={onActiveSymbolChange}
        />
      </div>

      <section className="nofx-workspace-card min-w-0">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--line)] pb-3">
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
                    ? 'bg-[#edf2ff] text-[#295be8]'
                    : 'text-nofx-text-muted hover:bg-[#f4f7fc] hover:text-nofx-text-main'
                }`}
              >
                {tab.label}
              </button>
            ))}
          </div>

          {activeTab === 'decisions' && (
            <div className="flex items-center gap-2">
              {decisions && decisions.length > 0 && (
                <span className="text-xs text-nofx-text-muted">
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
              <div className="py-10 text-center text-sm text-nofx-text-muted">
                {t('traderDashboard.decisionsFetchFailed', language)}
              </div>
            ) : (
              <div className="py-10 text-center">
                <div className="text-sm font-semibold text-nofx-text-main">
                  {t('noDecisionsYet', language)}
                </div>
                <div className="mt-1 text-xs text-nofx-text-muted">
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
