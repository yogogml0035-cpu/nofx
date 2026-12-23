import { useEffect, useState, useRef } from 'react'
import { mutate } from 'swr'
import { api } from '../lib/api'
import { ChartTabs } from '../components/charts/ChartTabs'
import { DecisionCard } from '../components/trader/DecisionCard'
import { PositionHistory } from '../components/trader/PositionHistory'
import { confirmToast, notify } from '../lib/notify'
import { formatPrice, formatQuantity } from '../utils/format'

// Real holding duration (Item #31 / A1): seconds under a minute, minutes+seconds under an hour.
function formatHoldingDuration(seconds?: number): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0)
    return '-'
  if (seconds < 60) return `${Math.floor(seconds)}s`
  const mins = Math.floor(seconds / 60)
  const secs = Math.floor(seconds % 60)
  if (mins < 60) return `${mins}m${secs.toString().padStart(2, '0')}s`
  const hours = Math.floor(mins / 60)
  return `${hours}h${(mins % 60).toString().padStart(2, '0')}m${secs.toString().padStart(2, '0')}s`
}

// Real unrealized PnL precision (Item #31 / L1, interaction-spec §1): small non-zero values
// must stay visible instead of rounding to 0.00.
function formatUnrealizedPnl(value?: number): string {
  if (value === undefined || !Number.isFinite(value)) return '-'
  const sign = value > 0 ? '+' : ''
  if (value === 0) return '0.00'
  if (Math.abs(value) < 0.01) {
    const precise = value.toFixed(4)
    if (Number(precise) === 0) return value > 0 ? '<0.0001' : '>-0.0001'
    return precise
  }
  return `${sign}${value.toFixed(2)}`
}
import { t, type Language } from '../i18n/translations'
import {
  LogOut,
  Loader2,
  Eye,
  EyeOff,
  Copy,
  Check,
  TriangleAlert,
  Monitor,
  Wallet,
  CreditCard,
  TrendingUp,
  BarChart3,
  Brain,
  type LucideIcon,
} from 'lucide-react'
import { NofxSelect } from '../components/ui/select'
import { PunkAvatar, getTraderAvatar } from '../components/common/PunkAvatar'
import { GridRiskPanel } from '../components/strategy/GridRiskPanel'
import {
  entrySourceLabel,
  feeView,
  firstSeenLabel,
  formatMoment,
  marginBasisLabel,
  protectionView,
} from '../components/trader/positionDisplay'
import type {
  SystemStatus,
  AccountInfo,
  Position,
  DecisionRecord,
  Statistics,
  TraderInfo,
  Exchange,
} from '../types'

// --- Helper Functions ---

// Get friendly AI model display name
function getModelDisplayName(modelId: string): string {
  switch (modelId.toLowerCase()) {
    case 'deepseek':
      return 'DeepSeek'
    case 'qwen':
      return 'Qwen'
    case 'claude':
      return 'Claude'
    default:
      return modelId.toUpperCase()
  }
}

// Helper function to get exchange display name from exchange ID (UUID)
function getExchangeDisplayNameFromList(
  exchangeId: string | undefined,
  exchanges: Exchange[] | undefined
): string {
  if (!exchangeId) return 'Unknown'
  const exchange = exchanges?.find((e) => e.id === exchangeId)
  if (!exchange) return exchangeId.substring(0, 8).toUpperCase() + '...'
  const typeName = exchange.exchange_type?.toUpperCase() || exchange.name
  return exchange.account_name
    ? `${typeName} - ${exchange.account_name}`
    : typeName
}

// Helper function to check if exchange is a perp-dex type (wallet-based)
function isPerpDexExchange(exchangeType: string | undefined): boolean {
  if (!exchangeType) return false
  const perpDexTypes = ['lighter', 'aster']
  return perpDexTypes.includes(exchangeType.toLowerCase())
}

// Helper function to get wallet address for perp-dex exchanges
function getWalletAddress(exchange: Exchange | undefined): string | undefined {
  if (!exchange) return undefined
  const type = exchange.exchange_type?.toLowerCase()
  switch (type) {
    case 'lighter':
      return exchange.lighterWalletAddr
    case 'aster':
      return exchange.asterSigner
    default:
      return undefined
  }
}

// Helper function to truncate wallet address for display
function truncateAddress(address: string, startLen = 6, endLen = 4): string {
  if (address.length <= startLen + endLen + 3) return address
  return `${address.slice(0, startLen)}...${address.slice(-endLen)}`
}

// --- Components ---

interface TraderDashboardPageProps {
  selectedTrader?: TraderInfo
  traders?: TraderInfo[]
  tradersError?: Error
  selectedTraderId?: string
  onTraderSelect: (traderId: string) => void
  onNavigateToTraders: () => void
  status?: SystemStatus
  account?: AccountInfo
  accountFailed?: boolean
  positions?: Position[]
  positionsFailed?: boolean
  decisions?: DecisionRecord[]
  decisionsFailed?: boolean
  decisionsLimit: number
  onDecisionsLimitChange: (limit: number) => void
  stats?: Statistics
  lastUpdate: string
  language: Language
  exchanges?: Exchange[]
}

export function TraderDashboardPage({
  selectedTrader,
  status,
  account,
  accountFailed,
  positions,
  positionsFailed,
  decisions,
  decisionsFailed,
  decisionsLimit,
  onDecisionsLimitChange,
  lastUpdate,
  language,
  traders,
  tradersError,
  selectedTraderId,
  onTraderSelect,
  onNavigateToTraders,
  exchanges,
}: TraderDashboardPageProps) {
  const [closingPosition, setClosingPosition] = useState<string | null>(null)
  const [selectedChartSymbol, setSelectedChartSymbol] = useState<
    string | undefined
  >(undefined)
  const [chartUpdateKey, setChartUpdateKey] = useState<number>(0)
  const chartSectionRef = useRef<HTMLDivElement>(null)
  const [showWalletAddress, setShowWalletAddress] = useState<boolean>(false)
  const [copiedAddress, setCopiedAddress] = useState<boolean>(false)

  // Current positions pagination
  const [positionsPageSize, setPositionsPageSize] = useState<number>(20)
  const [positionsCurrentPage, setPositionsCurrentPage] = useState<number>(1)

  // Calculate paginated positions
  const totalPositions = positions?.length || 0
  const totalPositionPages = Math.ceil(totalPositions / positionsPageSize)
  const paginatedPositions =
    positions?.slice(
      (positionsCurrentPage - 1) * positionsPageSize,
      positionsCurrentPage * positionsPageSize
    ) || []

  // Reset page when positions change
  useEffect(() => {
    setPositionsCurrentPage(1)
  }, [selectedTraderId, positionsPageSize])

  // Auto-set chart symbol for grid trading
  useEffect(() => {
    if (status?.strategy_type === 'grid_trading' && status?.grid_symbol) {
      setSelectedChartSymbol(status.grid_symbol)
    }
  }, [status?.strategy_type, status?.grid_symbol])

  // Get current exchange info for perp-dex wallet display
  const currentExchange = exchanges?.find(
    (e) => e.id === selectedTrader?.exchange_id
  )
  const walletAddress = getWalletAddress(currentExchange)
  const isPerpDex = isPerpDexExchange(currentExchange?.exchange_type)

  // Copy wallet address to clipboard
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

  // Handle symbol click from Decision Card
  const handleSymbolClick = (symbol: string) => {
    // Set the selected symbol
    setSelectedChartSymbol(symbol)
    // Scroll to chart section
    setTimeout(() => {
      chartSectionRef.current?.scrollIntoView({
        behavior: 'smooth',
        block: 'start',
      })
    }, 100)
  }

  // Close position handler
  const handleClosePosition = async (symbol: string, side: string) => {
    if (!selectedTraderId) return

    const sideLabel = side === 'LONG' ? 'LONG' : 'SHORT'
    const confirmMsg = t('traderDashboard.confirmClosePosition', language, {
      symbol,
      side: sideLabel,
    })

    const confirmed = await confirmToast(confirmMsg, {
      title: t('traderDashboard.confirmClose', language),
      okText: t('traderDashboard.confirm', language),
      cancelText: t('traderDashboard.cancel', language),
    })

    if (!confirmed) return

    setClosingPosition(symbol)
    try {
      await api.closePosition(selectedTraderId, symbol, side)
      notify.success(t('traderDashboard.positionClosed', language))
      // Use SWR mutate to refresh data instead of reloading page
      await Promise.all([
        mutate(`positions-${selectedTraderId}`),
        mutate(`account-${selectedTraderId}`),
      ])
    } catch (err: unknown) {
      const errorMsg =
        err instanceof Error
          ? err.message
          : t('traderDashboard.closeFailed', language)
      notify.error(errorMsg)
    } finally {
      setClosingPosition(null)
    }
  }

  const traderSwitcher =
    traders && traders.length > 0 ? (
      <div
        role="group"
        aria-label={t('dashboardPage.switchTrader', language)}
        className="max-w-[165px] px-2 py-1 rounded-md border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter text-xs font-medium text-nofx-text-main"
      >
        <NofxSelect
          value={selectedTraderId || ''}
          onChange={(val) => onTraderSelect(val)}
          options={traders.map((t) => ({
            value: t.trader_id,
            label: t.trader_name,
          }))}
        />
      </div>
    ) : null
  // If API failed with error, show empty state (likely backend not running)
  if (tradersError) {
    return (
      <div className="flex min-h-[60vh] items-center justify-center">
        <div className="max-w-md text-center">
          <DashboardStateIcon icon={TriangleAlert} />
          <h2 className="mb-2 text-xl font-semibold text-nofx-text-main">
            {t('traderDashboard.connectionFailed', language)}
          </h2>
          <p className="mb-5 text-sm text-nofx-text-muted">
            {t('traderDashboard.connectionFailedDesc', language)}
          </p>
          <DashboardStateButton onClick={() => window.location.reload()}>
            {t('traderDashboard.retry', language)}
          </DashboardStateButton>
        </div>
      </div>
    )
  }

  // If traders is loaded and empty, show empty state
  if (traders && traders.length === 0) {
    return (
      <div className="flex min-h-[60vh] items-center justify-center">
        <div className="max-w-md text-center">
          <DashboardStateIcon icon={Monitor} />
          <h2 className="mb-2 text-xl font-semibold text-nofx-text-main">
            {t('dashboardEmptyTitle', language)}
          </h2>
          <p className="mb-5 text-sm text-nofx-text-muted">
            {t('dashboardEmptyDescription', language)}
          </p>
          <DashboardStateButton onClick={onNavigateToTraders}>
            {t('goToTradersPage', language)}
          </DashboardStateButton>
        </div>
      </div>
    )
  }

  // If traders is still loading or selectedTrader is not ready, show skeleton
  if (!selectedTrader) {
    return (
      <div className="nofx-terminal nofx-dashboard">
        <DashboardHeading language={language} />
        <div className="nofx-dashboard-body">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 px-3.5 py-1.5">
            {[24, 16, 20, 24].map((w) => (
              <span
                key={w}
                className="inline-block h-3 rounded bg-nofx-bg-deeper animate-pulse"
                style={{ width: w * 4 }}
              />
            ))}
          </div>
          <div className="tm-rule" />
          <div className="nofx-dashboard-metrics grid grid-cols-2 lg:grid-cols-4">
            {[0, 1, 2, 3].map((i) => (
              <div key={i}>
                <div className="h-3 w-24 rounded bg-nofx-bg-deeper animate-pulse" />
                <div className="mt-3 h-6 w-32 rounded bg-nofx-bg-deeper animate-pulse" />
              </div>
            ))}
          </div>
          <div className="tm-rule" />
          <div className="h-72 animate-pulse bg-nofx-bg" />
        </div>
      </div>
    )
  }

  return (
    <div className="nofx-terminal nofx-dashboard">
      <DashboardHeading language={language} />
      <div className="nofx-dashboard-body">
        <div className="nofx-dashboard-trader">
          <div className="flex min-w-0 items-start gap-4">
            <div className="relative shrink-0">
              <PunkAvatar
                seed={getTraderAvatar(
                  selectedTrader.trader_id,
                  selectedTrader.trader_name
                )}
                size={56}
                className="rounded-xl"
              />
              <span
                className={`absolute -bottom-1 -right-1 h-4 w-4 rounded-full border-2 border-white ${
                  selectedTrader.is_running
                    ? 'bg-nofx-success'
                    : 'bg-nofx-text-muted'
                }`}
              />
            </div>
            <div className="min-w-0">
              <h2 className="flex flex-wrap items-center gap-3 text-2xl font-semibold tracking-tight text-nofx-text-main">
                <span>{selectedTrader.trader_name}</span>
                <span className="flex items-center gap-2">
                  {traderSwitcher}
                </span>
              </h2>
              <div className="mt-1 flex items-center gap-2 text-xs text-nofx-text-muted">
                <span className="h-1.5 w-1.5 rounded-full bg-nofx-gold" />
                ID: {selectedTrader.trader_id.slice(0, 8)}...
              </div>
              <div className="mt-3 flex flex-wrap items-center gap-x-6 gap-y-2 pl-2 text-sm text-nofx-text-muted">
                <span className="flex items-center gap-2">
                  <span className="opacity-60">
                    {t('dashboardPage.model', language)}:
                  </span>
                  <span className="rounded border border-nofx-gold/25 bg-nofx-gold/10 px-2 py-0.5 text-xs font-medium tracking-wide text-nofx-gold">
                    {getModelDisplayName(
                      selectedTrader.ai_model.split('_').pop() ||
                        selectedTrader.ai_model
                    )}
                  </span>
                </span>
                <span className="flex items-center gap-2">
                  <span className="opacity-60">
                    {t('dashboardPage.exchange', language)}:
                  </span>
                  <span className="font-medium text-nofx-text-main">
                    {getExchangeDisplayNameFromList(
                      selectedTrader.exchange_id,
                      exchanges
                    )}
                  </span>
                </span>
                <span className="flex items-center gap-2">
                  <span className="opacity-60">
                    {t('dashboardPage.strategy', language)}:
                  </span>
                  <span className="font-medium tracking-wide text-nofx-gold">
                    {selectedTrader.strategy_name ||
                      t('dashboardPage.noStrategy', language)}
                  </span>
                </span>
                {status && (
                  <>
                    <span className="hidden w-px h-3 bg-nofx-gold/15 md:block" />
                    <span>
                      {t('dashboardPage.cycles', language)}:{' '}
                      <span className="text-nofx-text-main">
                        {status.call_count}
                      </span>
                    </span>
                    <span className="hidden w-px h-3 bg-nofx-gold/15 md:block" />
                    <span>
                      {t('dashboardPage.runtime', language)}:{' '}
                      <span className="text-nofx-text-main">
                        {status.runtime_minutes}{' '}
                        {t('dashboardPage.minutes', language)}
                      </span>
                    </span>
                  </>
                )}
              </div>
              {exchanges && isPerpDex && (
                <div className="mt-3 flex items-center gap-2 text-xs text-nofx-text-muted">
                  <span className="opacity-60">
                    {t('dashboardPage.wallet', language)}:
                  </span>
                  {walletAddress ? (
                    <>
                      <span className="font-mono text-nofx-text-main">
                        {showWalletAddress
                          ? walletAddress
                          : truncateAddress(walletAddress)}
                      </span>
                      <button
                        type="button"
                        onClick={() => setShowWalletAddress(!showWalletAddress)}
                        className="rounded p-1 transition-colors hover:bg-nofx-bg-deeper hover:text-nofx-text-main"
                        title={
                          showWalletAddress
                            ? t('traderDashboard.hideAddress', language)
                            : t('traderDashboard.showFullAddress', language)
                        }
                      >
                        {showWalletAddress ? (
                          <EyeOff className="h-3.5 w-3.5" />
                        ) : (
                          <Eye className="h-3.5 w-3.5" />
                        )}
                      </button>
                      <button
                        type="button"
                        onClick={handleCopyAddress}
                        className="rounded p-1 transition-colors hover:bg-nofx-bg-deeper hover:text-nofx-text-main"
                        title={t('traderDashboard.copyAddress', language)}
                      >
                        {copiedAddress ? (
                          <Check className="h-3.5 w-3.5 text-nofx-success" />
                        ) : (
                          <Copy className="h-3.5 w-3.5" />
                        )}
                      </button>
                    </>
                  ) : (
                    <span>
                      {t('traderDashboard.noAddressConfigured', language)}
                    </span>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>

        <div
          className="nofx-dashboard-status flex flex-wrap items-center justify-between gap-2"
          data-testid="dashboard-status-bar"
        >
          <div className="flex flex-wrap items-center gap-3">
            <span
              className={
                (status?.is_running ?? selectedTrader.is_running)
                  ? 'text-nofx-success font-semibold'
                  : 'text-nofx-text-muted font-semibold'
              }
            >
              {(status?.is_running ?? selectedTrader.is_running)
                ? language === 'zh'
                  ? '运行中'
                  : 'RUNNING'
                : language === 'zh'
                  ? '已停止'
                  : 'STOPPED'}
            </span>
            {status?.protection_monitor && (
              <>
                <span
                  className={
                    status.protection_monitor.open_blocked ||
                    status.protection_monitor.alert_level === 'critical'
                      ? 'text-nofx-danger font-semibold'
                      : status.protection_monitor.state === 'degraded' ||
                          status.protection_monitor.alert_level === 'warning'
                        ? 'text-nofx-gold font-semibold'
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
                  {language === 'zh' ? '保护监控' : 'PROT'}:{' '}
                  {status.protection_monitor.state}
                  {status.protection_monitor.ws_state !== 'disabled'
                    ? ` (WS:${status.protection_monitor.ws_state})`
                    : ''}
                </span>
                {status.protection_monitor.open_blocked && (
                  <span
                    className="rounded-sm bg-nofx-danger/15 px-1.5 py-0.5 text-nofx-danger font-semibold"
                    role="alert"
                  >
                    {language === 'zh' ? '新开仓已阻断' : 'OPENS BLOCKED'}
                    {status.protection_monitor.open_block_reason
                      ? `: ${status.protection_monitor.open_block_reason}`
                      : ''}
                  </span>
                )}
                {status.protection_monitor.last_reconcile_at_ms > 0 && (
                  <span className="text-nofx-text-muted">
                    {language === 'zh' ? '对账' : 'RECONCILE'}{' '}
                    {formatMoment(
                      status.protection_monitor.last_reconcile_at_ms,
                      language
                    )}
                  </span>
                )}
              </>
            )}
            {status?.safe_mode && (
              <span className="rounded-sm bg-nofx-gold/15 px-1.5 py-0.5 text-nofx-gold font-semibold">
                {language === 'zh' ? '安全模式' : 'SAFE MODE'}
              </span>
            )}
          </div>
          {account ? (
            <div className="flex flex-wrap items-center gap-4">
              <span>
                {language === 'zh' ? '更新于' : 'UPDATED'} {lastUpdate}
              </span>
              <span>EQ {account.total_equity?.toFixed(2)}</span>
              <span>PNL {account.total_pnl?.toFixed(2)}</span>
            </div>
          ) : accountFailed ? (
            <span className="text-nofx-danger">
              {t('traderDashboard.accountFetchFailed', language)}
            </span>
          ) : (
            <span className="inline-block h-3 w-24 animate-pulse rounded bg-nofx-bg-deeper" />
          )}
        </div>

        {/* Account Overview */}
        <div className="nofx-dashboard-metrics grid grid-cols-2 gap-4 lg:grid-cols-4">
          <StatCard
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
          <StatCard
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
                : `${account?.available_balance && account?.total_equity ? ((account.available_balance / account.total_equity) * 100).toFixed(1) : '--'}% ${t('free', language)}`
            }
            loading={!account && !accountFailed}
          />
          <StatCard
            title={t('totalPnL', language)}
            icon={TrendingUp}
            value={
              accountFailed && !account
                ? '--'
                : `${account?.total_pnl !== undefined && account.total_pnl >= 0 ? '+' : ''}${account?.total_pnl?.toFixed(2) ?? '--'}`
            }
            unit="USDT"
            change={account ? account.total_pnl_pct || 0 : undefined}
            positive={(account?.total_pnl ?? 0) >= 0}
            loading={!account && !accountFailed}
          />
          <StatCard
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
        <div className="tm-rule" />

        {/* Grid Risk Panel - Only show for grid trading strategy */}
        {status?.strategy_type === 'grid_trading' && selectedTraderId && (
          <>
            <div className="min-w-0">
              <GridRiskPanel
                traderId={selectedTraderId}
                language={language}
                refreshInterval={5000}
              />
            </div>
            <div className="tm-rule" />
          </>
        )}

        <div
          className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,65fr)_minmax(0,35fr)] lg:h-[620px] lg:items-stretch"
          data-testid="dashboard-main-grid"
        >
          <DashboardSection
            className="flex min-h-0 flex-col p-0 lg:h-full"
            data-testid="dashboard-chart-pane"
          >
            {/* Chart Tabs (Equity / K-line) */}
            <div
              ref={chartSectionRef}
              className="scroll-mt-24 flex-1 min-h-0 lg:h-full"
            >
              <ChartTabs
                traderId={selectedTrader.trader_id}
                selectedSymbol={selectedChartSymbol}
                updateKey={chartUpdateKey}
                strategyId={selectedTrader.strategy_id}
              />
            </div>
          </DashboardSection>

          <DashboardSection
            className="nofx-dashboard-card flex min-h-0 flex-col overflow-hidden p-0 lg:h-full"
            data-testid="dashboard-decisions-pane"
          >
            <div className="flex min-h-0 flex-1 flex-col p-4">
              <div className="mb-3 flex shrink-0 items-center gap-3 border-b border-[var(--line)] pb-3">
                <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[#eef0ff] text-[#5b5bd6]">
                  <Brain className="h-4 w-4" />
                </div>
                <div className="min-w-0 flex-1">
                  <h2 className="text-base font-semibold text-nofx-text-main">
                    {t('recentDecisions', language)}
                  </h2>
                  {decisions && decisions.length > 0 && (
                    <div className="text-xs text-nofx-text-muted">
                      {t('lastCycles', language, {
                        count: decisions.length,
                      })}
                    </div>
                  )}
                </div>
                <NofxSelect
                  value={decisionsLimit}
                  onChange={(val) => onDecisionsLimitChange(Number(val))}
                  options={[
                    { value: 5, label: '5' },
                    { value: 10, label: '10' },
                    { value: 20, label: '20' },
                    { value: 50, label: '50' },
                    { value: 100, label: '100' },
                  ]}
                  className="shrink-0 rounded-md border border-[rgba(25,36,52,0.14)] bg-white px-2 py-1 text-xs font-medium text-nofx-text-main"
                />
              </div>

              <div className="custom-scrollbar min-h-0 flex-1 space-y-2.5 overflow-y-auto pr-1">
                {decisions && decisions.length > 0 ? (
                  decisions.map((decision, i) => (
                    <DecisionCard
                      key={i}
                      decision={decision}
                      language={language}
                      onSymbolClick={handleSymbolClick}
                    />
                  ))
                ) : decisionsFailed ? (
                  <div className="py-10 text-center text-sm text-nofx-text-muted">
                    {t('traderDashboard.decisionsFetchFailed', language)}
                  </div>
                ) : (
                  <div className="flex h-full flex-col items-center justify-center py-10 text-center">
                    <div className="text-sm font-semibold text-nofx-text-main">
                      {t('noDecisionsYet', language)}
                    </div>
                    <div className="text-sm text-nofx-text-muted">
                      {t('aiDecisionsWillAppear', language)}
                    </div>
                  </div>
                )}
              </div>
            </div>
          </DashboardSection>
        </div>
        <div className="tm-rule" />
        <DashboardSection className="nofx-dashboard-card">
          <div>
            <div className="mb-2 flex items-baseline gap-2.5">
              <span className="tm-px text-xs">
                {t('currentPositions', language)}
              </span>
              {positions && positions.length > 0 && (
                <span className="tm-sc">
                  {positions.length} {t('active', language)}
                </span>
              )}
            </div>
            {positions && positions.length > 0 ? (
              <div>
                <div className="overflow-x-auto">
                  <table className="nofx-dashboard-positions w-full">
                    <thead className="text-left">
                      <tr>
                        <th className="whitespace-nowrap text-left">
                          {t('symbol', language)}
                        </th>
                        <th className="whitespace-nowrap text-center">
                          {t('side', language)}
                        </th>
                        <th className="whitespace-nowrap text-center">
                          {t('traderDashboard.action', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right hidden md:table-cell"
                          title={t('entryPrice', language)}
                        >
                          {t('traderDashboard.entry', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right hidden md:table-cell"
                          title={t('markPrice', language)}
                        >
                          {t('traderDashboard.mark', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right"
                          title={t('quantity', language)}
                        >
                          {t('traderDashboard.qty', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right hidden md:table-cell"
                          title={t('positionValue', language)}
                        >
                          {t('traderDashboard.value', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-center hidden md:table-cell"
                          title={t('leverage', language)}
                        >
                          {t('traderDashboard.lev', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right"
                          title={t('unrealizedPnL', language)}
                        >
                          {t('traderDashboard.uPnL', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right hidden md:table-cell"
                          title={t('currentPositionFields.fees', language)}
                        >
                          {t('currentPositionFields.fees', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-center hidden md:table-cell"
                          title={t(
                            'currentPositionFields.protection',
                            language
                          )}
                        >
                          {t('currentPositionFields.protection', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right hidden md:table-cell"
                          title={t('currentPositionFields.margin', language)}
                        >
                          {t('currentPositionFields.margin', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right hidden md:table-cell"
                          title={t('currentPositionFields.firstSeen', language)}
                        >
                          {t('currentPositionFields.firstSeen', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-center hidden md:table-cell"
                          title="Holding duration since the real entry time"
                        >
                          {t('positionHistory.duration', language)}
                        </th>
                        <th
                          className="whitespace-nowrap text-right hidden md:table-cell"
                          title={t('liqPrice', language)}
                        >
                          {t('traderDashboard.liq', language)}
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {paginatedPositions.map((pos, i) => {
                        const fees = feeView(pos, language)
                        const protection = protectionView(pos, language)
                        return (
                          <tr
                            key={i}
                            className="cursor-pointer"
                            onClick={() => {
                              setSelectedChartSymbol(pos.symbol)
                              setChartUpdateKey(Date.now())
                              if (chartSectionRef.current) {
                                chartSectionRef.current.scrollIntoView({
                                  behavior: 'smooth',
                                  block: 'start',
                                })
                              }
                            }}
                          >
                            <td className="whitespace-nowrap text-left font-mono font-semibold text-nofx-text-main">
                              {pos.symbol}
                            </td>
                            <td className="whitespace-nowrap text-center">
                              <span
                                className={`rounded-sm px-1.5 py-0.5 text-[10px] font-bold uppercase tracking-wider ${
                                  pos.side === 'long'
                                    ? 'bg-nofx-success/10 text-nofx-success'
                                    : 'bg-nofx-danger/10 text-nofx-danger'
                                }`}
                              >
                                {t(
                                  pos.side === 'long' ? 'long' : 'short',
                                  language
                                )}
                              </span>
                            </td>
                            <td className="whitespace-nowrap text-center">
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation()
                                  handleClosePosition(
                                    pos.symbol,
                                    pos.side.toUpperCase()
                                  )
                                }}
                                disabled={closingPosition === pos.symbol}
                                className="mx-auto inline-flex items-center gap-1 rounded-sm border border-nofx-danger/30 bg-nofx-danger/10 px-2 py-1 text-[10px] font-semibold text-nofx-danger transition-colors hover:bg-nofx-danger/20 disabled:cursor-not-allowed disabled:opacity-50"
                                title={t(
                                  'traderDashboard.closePosition',
                                  language
                                )}
                              >
                                {closingPosition === pos.symbol ? (
                                  <Loader2 className="h-3 w-3 animate-spin" />
                                ) : (
                                  <LogOut className="h-3 w-3" />
                                )}
                                {t('traderDashboard.close', language)}
                              </button>
                            </td>
                            <td className="whitespace-nowrap text-right font-mono text-nofx-text-main hidden md:table-cell">
                              {formatPrice(pos.entry_price)}
                            </td>
                            <td className="whitespace-nowrap text-right font-mono text-nofx-text-main hidden md:table-cell">
                              {formatPrice(pos.mark_price)}
                              {pos.snapshot_time_ms ? (
                                <div className="text-[9px] font-normal text-nofx-text-muted">
                                  @{' '}
                                  {formatMoment(pos.snapshot_time_ms, language)}
                                </div>
                              ) : null}
                            </td>
                            <td className="whitespace-nowrap text-right font-mono text-nofx-text-main">
                              {formatQuantity(pos.quantity)}
                            </td>
                            <td className="whitespace-nowrap text-right font-mono font-semibold text-nofx-text-main hidden md:table-cell">
                              {(pos.quantity * pos.mark_price).toFixed(2)}
                            </td>
                            <td className="whitespace-nowrap text-center font-mono text-nofx-gold hidden md:table-cell">
                              {pos.leverage}x
                            </td>
                            <td className="whitespace-nowrap text-right font-mono">
                              <span
                                className={`font-semibold ${
                                  pos.unrealized_pnl >= 0
                                    ? 'text-nofx-success'
                                    : 'text-nofx-danger'
                                }`}
                              >
                                {formatUnrealizedPnl(pos.unrealized_pnl)}
                              </span>
                            </td>
                            <td className="whitespace-nowrap text-right font-mono text-[10px] text-nofx-text-muted hidden md:table-cell">
                              <div>{fees.entry}</div>
                              <div>{fees.exit}</div>
                              <div title={pos.funding_note || ''}>
                                {fees.funding}
                              </div>
                              <div
                                className="text-[8px]"
                                title={pos.funding_note || ''}
                              >
                                {pos.funding_source ||
                                  t('modelUsage.unavailable', language)}
                              </div>
                            </td>
                            <td className="whitespace-nowrap text-center font-mono text-[10px] text-nofx-text-muted hidden md:table-cell">
                              <div>
                                {t('currentPositionFields.stopLoss', language)}{' '}
                                {protection.stopLoss}
                              </div>
                              <div>
                                {t(
                                  'currentPositionFields.takeProfit',
                                  language
                                )}{' '}
                                {protection.takeProfit}
                              </div>
                              <div
                                className={
                                  protection.tone === 'ok'
                                    ? 'text-nofx-success font-semibold'
                                    : protection.tone === 'danger'
                                      ? 'text-nofx-danger font-semibold'
                                      : protection.tone === 'warn'
                                        ? 'text-nofx-gold font-semibold'
                                        : 'text-nofx-text-muted'
                                }
                                title={pos.protection_reason || ''}
                              >
                                {protection.status}
                              </div>
                              {pos.protection_captured_at_ms ? (
                                <div className="text-[8px]">
                                  {t(
                                    'currentPositionFields.capturedAt',
                                    language
                                  )}{' '}
                                  {protection.capturedAt}
                                </div>
                              ) : null}
                            </td>
                            <td className="whitespace-nowrap text-right font-mono text-[10px] text-nofx-text-muted hidden md:table-cell">
                              {marginBasisLabel(pos, language)}
                            </td>
                            <td className="whitespace-nowrap text-right font-mono text-[9px] text-nofx-text-muted hidden md:table-cell">
                              {firstSeenLabel(pos, language)}
                            </td>
                            <td
                              className="whitespace-nowrap text-center font-mono text-nofx-text-muted hidden md:table-cell"
                              title={
                                pos.entry_time_ms
                                  ? t('dashboardPage.entryOpened', language, {
                                      time: new Date(
                                        pos.entry_time_ms
                                      ).toLocaleString(),
                                      source:
                                        pos.entry_time_source || 'unknown',
                                    })
                                  : t('dashboardPage.entryPending', language)
                              }
                            >
                              <div>
                                {pos.entry_time_ms
                                  ? formatHoldingDuration(pos.holding_seconds)
                                  : t('dashboardPage.entryPending', language)}
                              </div>
                              <div className="text-[9px]">
                                {t(
                                  'currentPositionFields.entrySource',
                                  language
                                )}
                                : {entrySourceLabel(pos)}
                              </div>
                            </td>
                            <td className="whitespace-nowrap text-right font-mono text-nofx-text-muted hidden md:table-cell">
                              {formatPrice(pos.liquidation_price)}
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
                {totalPositions > 10 && (
                  <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--tm-hair)] pt-4 text-xs text-nofx-text-muted">
                    <span>
                      {t('traderDashboard.showingPositions', language, {
                        shown: paginatedPositions.length,
                        total: totalPositions,
                      })}
                    </span>
                    <div className="flex items-center gap-3">
                      <div className="flex items-center gap-2">
                        <span>{t('traderDashboard.perPage', language)}:</span>
                        <NofxSelect
                          value={positionsPageSize}
                          onChange={(val) => setPositionsPageSize(Number(val))}
                          options={[
                            { value: 20, label: '20' },
                            { value: 50, label: '50' },
                            { value: 100, label: '100' },
                          ]}
                          className="rounded border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter px-2 py-1 text-xs text-nofx-text-main"
                        />
                      </div>
                      {totalPositionPages > 1 && (
                        <div className="flex items-center gap-1">
                          {[
                            '«',
                            '‹',
                            `${positionsCurrentPage} / ${totalPositionPages}`,
                            '›',
                            '»',
                          ].map((label, idx) => {
                            const isText = idx === 2
                            const isFirst = idx === 0
                            const isPrev = idx === 1
                            const isNext = idx === 3
                            const isLast = idx === 4
                            if (isText)
                              return (
                                <span
                                  key={idx}
                                  className="px-3 text-nofx-text-main"
                                >
                                  {label}
                                </span>
                              )

                            let onClick = () => {}
                            let disabled = false

                            if (isFirst) {
                              onClick = () => setPositionsCurrentPage(1)
                              disabled = positionsCurrentPage === 1
                            }
                            if (isPrev) {
                              onClick = () =>
                                setPositionsCurrentPage((p) =>
                                  Math.max(1, p - 1)
                                )
                              disabled = positionsCurrentPage === 1
                            }
                            if (isNext) {
                              onClick = () =>
                                setPositionsCurrentPage((p) =>
                                  Math.min(totalPositionPages, p + 1)
                                )
                              disabled =
                                positionsCurrentPage === totalPositionPages
                            }
                            if (isLast) {
                              onClick = () =>
                                setPositionsCurrentPage(totalPositionPages)
                              disabled =
                                positionsCurrentPage === totalPositionPages
                            }

                            return (
                              <button
                                key={idx}
                                type="button"
                                onClick={onClick}
                                disabled={disabled}
                                className={`rounded px-2 py-1 transition-colors ${
                                  disabled
                                    ? 'cursor-not-allowed opacity-30'
                                    : 'bg-nofx-bg text-nofx-text-main hover:bg-nofx-bg-deeper'
                                }`}
                              >
                                {label}
                              </button>
                            )
                          })}
                        </div>
                      )}
                    </div>
                  </div>
                )}
              </div>
            ) : positionsFailed ? (
              <div className="py-10 text-center text-sm text-nofx-text-muted">
                {t('traderDashboard.positionsFetchFailed', language)}
              </div>
            ) : (
              <div className="py-10 text-center">
                <div className="text-sm font-semibold text-nofx-text-main">
                  {t('noPositions', language)}
                </div>
                <div className="text-sm text-nofx-text-muted">
                  {t('noActivePositions', language)}
                </div>
              </div>
            )}
          </div>
        </DashboardSection>
        <div className="tm-rule" />

        {/* Position History Section */}
        {selectedTraderId && (
          <>
            <DashboardSection>
              <div className="mb-3 flex items-baseline gap-2.5">
                <span className="tm-px text-xs">
                  {t('positionHistory.title', language)}
                </span>
              </div>
              <PositionHistory traderId={selectedTraderId} />
            </DashboardSection>
          </>
        )}
      </div>
    </div>
  )
}

function DashboardHeading({ language }: { language: Language }) {
  return (
    <div className="nofx-dashboard-heading">
      <div>
        <h1>{t('dashboardPage.title', language)}</h1>
        <p>{t('dashboardPage.subtitle', language)}</p>
      </div>
    </div>
  )
}

function DashboardSection({
  children,
  className,
}: {
  children: React.ReactNode
  className?: string
}) {
  return <div className={`min-w-0 p-3 px-4 ${className ?? ''}`}>{children}</div>
}

function DashboardStateIcon({ icon: Icon }: { icon: LucideIcon }) {
  return (
    <div className="mx-auto mb-5 flex h-12 w-12 items-center justify-center rounded-full bg-nofx-gold/10 text-nofx-gold">
      <Icon className="h-6 w-6" />
    </div>
  )
}

function DashboardStateButton({
  onClick,
  children,
}: {
  onClick: () => void
  children: React.ReactNode
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="rounded-lg bg-nofx-gold px-4 py-2 text-sm font-semibold text-white transition-colors hover:bg-nofx-gold-highlight"
    >
      {children}
    </button>
  )
}

function StatCard({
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
  icon?: LucideIcon
  loading?: boolean
}) {
  return (
    <div className="group relative overflow-hidden">
      {Icon && (
        <Icon className="absolute right-4 top-4 h-9 w-9 text-[#dbe3ef] transition-colors group-hover:text-[#c2cfe2]" />
      )}
      <div className="tm-sc">{title}</div>
      {loading ? (
        <div className="mt-2.5 space-y-2">
          <div className="h-6 w-24 animate-pulse rounded bg-nofx-bg-deeper" />
          <div className="h-3 w-16 animate-pulse rounded bg-nofx-bg-deeper" />
        </div>
      ) : (
        <>
          <div className="tm-mono mt-2.5 flex items-baseline gap-1.5 text-nofx-text-main">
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
            <div className="mt-2 text-xs text-nofx-text-muted">{subtitle}</div>
          )}
        </>
      )}
    </div>
  )
}
