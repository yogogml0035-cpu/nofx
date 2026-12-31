import { useState, useEffect, useMemo } from 'react'
import { api } from '../../lib/api'
import { useLanguage } from '../../contexts/LanguageContext'
import { t, type Language } from '../../i18n/translations'
import { MetricTooltip } from '../common/MetricTooltip'
import { formatPrice, formatQuantity } from '../../utils/format'
import {
  Combobox,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Button } from '@/components/ui/button'
import {
  formatHoldingDuration,
  formatSmallAmount,
  historicalAssociationView,
  statsWindowLabel,
} from './positionDisplay'
import type {
  HistoricalPosition,
  TraderStats,
  SymbolStats,
  DirectionStats,
} from '../../types'

interface PositionHistoryProps {
  traderId: string
}

// Format number with proper decimals (for large numbers)
function formatNumber(value: number, decimals: number = 2): string {
  if (Math.abs(value) >= 1000000) {
    return (value / 1000000).toFixed(2) + 'M'
  }
  if (Math.abs(value) >= 1000) {
    return (value / 1000).toFixed(2) + 'K'
  }
  return value.toFixed(decimals)
}

// Display a small non-zero amount without hiding it as 0.00.
function formatAmount(value: number): string {
  if (Math.abs(value) >= 100) return value.toFixed(2)
  if (Math.abs(value) >= 0.01) return value.toFixed(4)
  if (value === 0) return '0.000000'
  return value.toFixed(6)
}

// Format date
function formatDate(dateStr: string): string {
  if (!dateStr) return '-'
  const date = new Date(dateStr)
  if (isNaN(date.getTime())) return '-'
  return date.toLocaleDateString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
}

// Stats Card Component with formula tooltip
function StatCard({
  title,
  value,
  suffix,
  icon,
  subtitle,
  metricKey,
  language = 'en',
}: {
  title: string
  value: string | number
  suffix?: string
  icon: string
  subtitle?: string
  metricKey?: string
  language?: string
}) {
  return (
    <div className="rounded-lg border border-border bg-card p-4 text-card-foreground">
      <div className="mb-2 flex items-center gap-2">
        <span className="text-lg" aria-hidden="true">{icon}</span>
        <span className="text-xs text-muted-foreground">
          {title}
        </span>
        {metricKey && (
          <MetricTooltip metricKey={metricKey} language={language} size={12} />
        )}
      </div>
      <div className="flex items-baseline gap-1">
        <span className="font-mono text-xl font-bold text-foreground">
          {value}
        </span>
        {suffix && (
          <span className="text-sm text-muted-foreground">
            {suffix}
          </span>
        )}
      </div>
      {subtitle && (
        <div className="mt-1 text-xs text-muted-foreground">{subtitle}</div>
      )}
    </div>
  )
}

// Symbol Stats Row
function SymbolStatsRow({
  stat,
  language,
}: {
  stat: SymbolStats
  language: Language
}) {
  const totalPnl = stat.total_pnl || 0
  const winRate = stat.win_rate || 0

  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border-b border-border p-3 transition-colors hover:bg-muted/60">
      <div className="flex items-center gap-3">
        <span className="font-mono font-semibold text-foreground">
          {(stat.symbol || '').replace('USDT', '')}
        </span>
        <span className="text-xs text-muted-foreground">
          {t('positionHistoryPanel.tradesCount', language, {
            count: stat.total_trades || 0,
          })}
        </span>
      </div>
      <div className="flex items-center gap-6">
        <div className="text-right">
          <div className="text-xs text-muted-foreground">
            {t('positionHistory.winRate', language)}
          </div>
          <div className="font-mono font-semibold text-foreground">
            {winRate.toFixed(1)}%
          </div>
        </div>
        <div className="min-w-[80px] text-right">
          <div className="text-xs text-muted-foreground">
            {t('positionHistory.pnl', language)}
          </div>
          <div className="font-mono font-semibold text-foreground">
            {totalPnl >= 0 ? '+' : ''}
            {formatNumber(totalPnl)}
          </div>
        </div>
      </div>
    </div>
  )
}

// Direction Stats Card
function DirectionStatsCard({
  stat,
  language,
}: {
  stat: DirectionStats
  language: Language
}) {
  const isLong = (stat.side || '').toLowerCase() === 'long'
  const totalPnl = stat.total_pnl || 0
  const winRate = stat.win_rate || 0
  const tradeCount = stat.trade_count || 0
  const avgPnl = stat.avg_pnl || 0

  return (
    <div className="rounded-lg border border-border bg-card p-4 text-card-foreground">
      <div className="mb-3 flex items-center gap-2">
        <span className="text-xl" aria-hidden="true">{isLong ? '📈' : '📉'}</span>
        <span className="font-bold uppercase text-foreground">
          {stat.side || 'Unknown'}
        </span>
      </div>
      <div className="grid grid-cols-4 gap-4">
        <div>
          <div className="mb-1 text-xs text-muted-foreground">
            {t('positionHistory.trades', language)}
          </div>
          <div className="font-mono font-semibold text-foreground">{tradeCount}</div>
        </div>
        <div>
          <div className="mb-1 text-xs text-muted-foreground">
            {t('positionHistory.winRate', language)}
          </div>
          <div className="font-mono font-semibold text-foreground">
            {winRate.toFixed(1)}%
          </div>
        </div>
        <div>
          <div className="mb-1 text-xs text-muted-foreground">
            {t('positionHistory.totalPnL', language)}
          </div>
          <div className="font-mono font-semibold text-foreground">
            {totalPnl >= 0 ? '+' : ''}
            {formatNumber(totalPnl)}
          </div>
        </div>
        <div>
          <div className="mb-1 text-xs text-muted-foreground">
            {t('positionHistory.avgPnL', language)}
          </div>
          <div className="font-mono font-semibold text-foreground">
            {avgPnl >= 0 ? '+' : ''}
            {formatNumber(avgPnl)}
          </div>
        </div>
      </div>
    </div>
  )
}

// Position Row Component
function PositionRow({
  position,
  language,
}: {
  position: HistoricalPosition
  language: Language
}) {
  const side = position.side || ''
  const isLong = side.toUpperCase() === 'LONG'
  // Profit = net (Item #31 / A2): prefer net_pnl, fall back to realized_pnl (migrated rows).
  const netPnl = position.net_pnl ?? position.realized_pnl ?? 0
  const grossPnl = position.gross_pnl ?? position.realized_pnl ?? 0
  const entryFee = position.entry_fee ?? 0
  const exitFee = position.exit_fee ?? 0
  const fundingFee = position.funding_fee ?? 0
  const isProfitable = netPnl >= 0
  // 可见来源、开/平决策与订单/成交/条件单关联（Item #31 / C2.1 R5）。
  const association = historicalAssociationView(position, language)

  // Calculate real holding time in seconds
  const entryTime = position.entry_time
    ? new Date(position.entry_time).getTime()
    : 0
  const exitTime = position.exit_time
    ? new Date(position.exit_time).getTime()
    : 0
  const holdingSeconds =
    entryTime && exitTime && exitTime > entryTime
      ? (exitTime - entryTime) / 1000
      : 0

  // Margin return on net PnL: net / (entry price × base quantity / actual leverage).
  const entryPrice = position.entry_price || 0
  const exitPrice = position.exit_price || 0
  const displayQty = position.entry_quantity || position.quantity || 0
  const leverage = position.leverage || 1
  let pnlPct = 0
  const margin =
    entryPrice > 0 && displayQty > 0 && leverage > 0
      ? (entryPrice * displayQty) / leverage
      : 0
  if (margin > 0) {
    pnlPct = (netPnl / margin) * 100
  }

  return (
    <tr className="border-b border-border transition-colors hover:bg-muted/50">
      {/* Symbol */}
      <td className="px-2.5 py-2 text-left">
        <div className="flex items-center gap-2">
          <span className="font-mono font-semibold text-foreground">
            {(position.symbol || '').replace('USDT', '')}
          </span>
          <span
            className={`rounded px-2 py-0.5 text-xs font-semibold uppercase ${
              isLong
                ? 'bg-secondary text-secondary-foreground'
                : 'bg-muted text-foreground'
            }`}
          >
            {side}
          </span>
        </div>
      </td>

      {/* Entry Price */}
      <td className="px-2.5 py-2 text-right font-mono text-foreground">
        {formatPrice(entryPrice)}
      </td>

      {/* Exit Price */}
      <td className="px-2.5 py-2 text-right font-mono text-foreground">
        {formatPrice(exitPrice)}
      </td>

      {/* Quantity */}
      <td className="px-2.5 py-2 text-right font-mono text-muted-foreground">
        {formatQuantity(displayQty)}
      </td>

      {/* Position Value (Entry Price * Quantity) */}
      <td className="px-2.5 py-2 text-right font-mono text-foreground">
        {formatNumber(entryPrice * displayQty)}
      </td>

      {/* P&L */}
      <td className="px-2.5 py-2 text-right text-foreground">
        <div
          className="font-mono font-semibold text-foreground"
          title={`net = gross − entry fee − exit fee + funding
net ${formatAmount(netPnl)} = gross ${formatAmount(grossPnl)} − ${formatAmount(entryFee)} − ${formatAmount(exitFee)} + ${formatAmount(fundingFee)}
source: ${position.pnl_source || 'unknown'}; exit: ${position.exit_source || 'unknown'}`}
        >
          {isProfitable ? '+' : ''}
          {formatAmount(netPnl)}
          <span
            className="ml-1 text-[10px] font-normal text-muted-foreground"
          >
            {t('positionHistoryPanel.netSuffix', language)}
          </span>
        </div>
        <div className="font-mono text-[10px] text-muted-foreground">
          {t('positionHistoryPanel.grossSuffix', language)}{' '}
          {formatSmallAmount(grossPnl)}
        </div>
        <div className="text-xs text-foreground">
          {pnlPct >= 0 ? '+' : ''}
          {pnlPct.toFixed(2)}%
          <span className="ml-1 text-muted-foreground">
            {t('positionHistoryPanel.marginReturn', language)}
          </span>
        </div>
      </td>

      {/* Fees: 开/平/资金费逐项可见（R5） */}
      <td className="px-2.5 py-2 text-right font-mono text-[10px] text-muted-foreground">
        <div title={t('positionHistory.fee', language)}>
          {t('currentPositionFields.entryFee', language)}{' '}
          {formatSmallAmount(entryFee)}
        </div>
        <div>
          {t('currentPositionFields.exitFee', language)}{' '}
          {formatSmallAmount(exitFee)}
        </div>
        <div>
          {t('currentPositionFields.fundingFee', language)}{' '}
          {formatSmallAmount(fundingFee)}
        </div>
        <div
          className="text-[9px]"
          title={position.funding_note || position.funding_source || ''}
        >
          {position.funding_source || t('modelUsage.unavailable', language)}
        </div>
      </td>

      {/* Source + open/close decision IDs */}
      <td className="px-2.5 py-2 text-left text-[10px] text-foreground">
        <div className="font-semibold">{association.source}</div>
        <div className="text-muted-foreground">{association.decisions}</div>
        <div className="text-muted-foreground">{position.entry_time_source || '—'}</div>
      </td>

      {/* Order / trade / conditional-order links */}
      <td className="px-2.5 py-2 text-left font-mono text-[9px] text-muted-foreground">
        {association.links.length > 0 ? (
          association.links.map((line) => <div key={line}>{line}</div>)
        ) : (
          <div>{t('currentPositionFields.none', language)}</div>
        )}
      </td>

      {/* Duration */}
      <td className="px-2.5 py-2 text-center text-sm text-muted-foreground">
        {formatHoldingDuration(holdingSeconds)}
      </td>

      {/* Exit Time */}
      <td className="px-2.5 py-2 text-right text-xs text-muted-foreground">
        {formatDate(position.exit_time)}
      </td>
    </tr>
  )
}

export function PositionHistory({ traderId }: PositionHistoryProps) {
  const { language } = useLanguage()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [positions, setPositions] = useState<HistoricalPosition[]>([])
  const [stats, setStats] = useState<TraderStats | null>(null)
  const [symbolStats, setSymbolStats] = useState<SymbolStats[]>([])
  const [directionStats, setDirectionStats] = useState<DirectionStats[]>([])

  // Pagination state
  const [pageSize, setPageSize] = useState<number>(20)
  const [currentPage, setCurrentPage] = useState<number>(1)

  // Filter state
  const [filterSymbol, setFilterSymbol] = useState<string>('all')
  const [filterSide, setFilterSide] = useState<string>('all')
  const [sortBy, setSortBy] = useState<'time' | 'pnl' | 'pnl_pct'>('time')
  const [sortOrder, setSortOrder] = useState<'asc' | 'desc'>('desc')

  useEffect(() => {
    const fetchData = async () => {
      try {
        setLoading(true)
        setError(null)
        // Fetch more data than needed to support filtering, but respect pageSize for initial load
        const data = await api.getPositionHistory(
          traderId,
          Math.max(200, pageSize * 5),
          true
        )
        setPositions(data.positions || [])
        setStats(data.stats)
        setSymbolStats(data.symbol_stats || [])
        setDirectionStats(data.direction_stats || [])
      } catch (err) {
        setError(t('traderDashboard.positionsFetchFailed', language))
      } finally {
        setLoading(false)
      }
    }

    if (traderId) {
      fetchData()
    }
  }, [traderId, pageSize, language])

  // Get unique symbols for filter
  const uniqueSymbols = useMemo(() => {
    const symbols = new Set(positions.map((p) => p.symbol))
    return Array.from(symbols).sort()
  }, [positions])

  // Filtered and sorted positions (before pagination)
  const filteredAndSortedPositions = useMemo(() => {
    let result = [...positions]

    // Apply filters
    if (filterSymbol !== 'all') {
      result = result.filter((p) => p.symbol === filterSymbol)
    }
    if (filterSide !== 'all') {
      result = result.filter(
        (p) => (p.side || '').toUpperCase() === filterSide.toUpperCase()
      )
    }

    // Apply sorting
    result.sort((a, b) => {
      let comparison = 0
      switch (sortBy) {
        case 'time':
          comparison =
            new Date(a.exit_time || 0).getTime() -
            new Date(b.exit_time || 0).getTime()
          break
        case 'pnl':
          comparison =
            (a.net_pnl ?? a.realized_pnl ?? 0) -
            (b.net_pnl ?? b.realized_pnl ?? 0)
          break
        case 'pnl_pct': {
          const aPrice = a.entry_price || 1
          const bPrice = b.entry_price || 1
          const aPct = (((a.exit_price || 0) - aPrice) / aPrice) * 100
          const bPct = (((b.exit_price || 0) - bPrice) / bPrice) * 100
          comparison = aPct - bPct
          break
        }
      }
      return sortOrder === 'desc' ? -comparison : comparison
    })

    return result
  }, [positions, filterSymbol, filterSide, sortBy, sortOrder])

  // Pagination calculations
  const totalFilteredCount = filteredAndSortedPositions.length
  const totalPages = Math.ceil(totalFilteredCount / pageSize)

  // Reset to page 1 when filters change
  useEffect(() => {
    setCurrentPage(1)
  }, [filterSymbol, filterSide, sortBy, sortOrder, pageSize])

  // Paginated positions (for display)
  const paginatedPositions = useMemo(() => {
    const startIndex = (currentPage - 1) * pageSize
    return filteredAndSortedPositions.slice(startIndex, startIndex + pageSize)
  }, [filteredAndSortedPositions, currentPage, pageSize])

  // For backwards compatibility, keep filteredPositions as the paginated result
  const filteredPositions = paginatedPositions

  // Calculate profit/loss ratio (avg win / avg loss)
  const profitLossRatio = useMemo(() => {
    if (!stats) return 0
    const avgWin = stats.avg_win || 0
    const avgLoss = stats.avg_loss || 0
    if (avgLoss === 0) return avgWin > 0 ? Infinity : 0
    return avgWin / avgLoss
  }, [stats])

  if (loading) {
    return (
      <div className="flex items-center justify-center p-12 text-muted-foreground">
        <div className="mr-3 animate-spin" aria-hidden="true">
          <svg className="h-6 w-6" fill="none" viewBox="0 0 24 24">
            <circle
              className="opacity-25"
              cx="12"
              cy="12"
              r="10"
              stroke="currentColor"
              strokeWidth="4"
            />
            <path
              className="opacity-75"
              fill="currentColor"
              d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4z"
            />
          </svg>
        </div>
        {t('positionHistory.loading', language)}
      </div>
    )
  }

  if (error) {
    return (
      <div
        role="alert"
        className="rounded-lg border border-destructive/30 bg-destructive/10 p-6 text-center font-medium text-foreground"
      >
        {error}
      </div>
    )
  }

  if (positions.length === 0) {
    return (
      <div className="rounded-lg border border-border bg-card p-12 text-center text-foreground">
        <div className="mb-4 text-4xl" aria-hidden="true">📊</div>
        <div className="mb-2 text-lg font-semibold text-foreground">
          {t('positionHistory.noHistory', language)}
        </div>
        <div className="text-muted-foreground">
          {t('positionHistory.noHistoryDesc', language)}
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-6">
      {/* 统计范围：trader / 运行段 / 窗口起止 / 资金基线与资金费口径（R5） */}
      {stats && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 rounded-lg border border-border bg-muted p-3 text-xs text-muted-foreground">
          <span className="font-mono" data-testid="stats-scope">
            {statsWindowLabel(stats.trader_id || traderId, stats, language)}
          </span>
          <span>
            {t('currentPositionFields.fundingRecorded', language)}:{' '}
            {stats.funding_recorded || 0} ·{' '}
            {t('currentPositionFields.fundingUnavailable', language)}:{' '}
            {stats.funding_unavailable || 0}
          </span>
          {stats.funding_basis && (
            <span className="opacity-80">{stats.funding_basis}</span>
          )}
        </div>
      )}

      {/* Overall Stats - Row 1: Core Metrics */}
      {stats && (
        <div className="grid grid-cols-2 md:grid-cols-4 lg:grid-cols-5 gap-4">
          <StatCard
            icon="📊"
            title={t('positionHistory.totalTrades', language)}
            value={stats.total_trades || 0}
            subtitle={`${t('positionHistory.winLoss', language, { win: stats.win_trades || 0, loss: stats.loss_trades || 0 })} · ${t('positionHistory.zeroTrades', language, { count: stats.zero_trades || 0 })}`}
            language={language}
          />
          <StatCard
            icon="🎯"
            title={t('positionHistory.winRate', language)}
            value={(stats.win_rate || 0).toFixed(1)}
            suffix="%"
            metricKey="win_rate"
            language={language}
          />
          <StatCard
            icon="💰"
            title={t('positionHistory.totalPnL', language)}
            value={
              ((stats.total_pnl || 0) >= 0 ? '+' : '') +
              formatNumber(stats.total_pnl || 0)
            }
            subtitle={`${t('positionHistory.fee', language)}: -${formatNumber(stats.total_fee || 0)}`}
            metricKey="total_return"
            language={language}
          />
          <StatCard
            icon="📈"
            title={t('positionHistory.profitFactor', language)}
            value={(stats.profit_factor || 0).toFixed(2)}
            subtitle={t('positionHistory.profitFactorDesc', language)}
            metricKey="profit_factor"
            language={language}
          />
          <StatCard
            icon="⚖️"
            title={t('positionHistory.plRatio', language)}
            value={
              profitLossRatio === Infinity ? '∞' : profitLossRatio.toFixed(2)
            }
            subtitle={t('positionHistory.plRatioDesc', language)}
            metricKey="expectancy"
            language={language}
          />
        </div>
      )}

      {/* Overall Stats - Row 2: Advanced Metrics */}
      {stats && (
        <div className="grid grid-cols-2 md:grid-cols-4 lg:grid-cols-5 gap-4">
          <StatCard
            icon="📉"
            title={t('positionHistory.sharpeRatio', language)}
            value={(stats.sharpe_ratio || 0).toFixed(2)}
            subtitle={t('positionHistory.sharpeRatioDesc', language)}
            metricKey="sharpe_ratio"
            language={language}
          />
          <StatCard
            icon="🔻"
            title={t('positionHistory.maxDrawdown', language)}
            value={(stats.max_drawdown_pct || 0).toFixed(1)}
            suffix="%"
            metricKey="max_drawdown"
            language={language}
          />
          <StatCard
            icon="🏆"
            title={t('positionHistory.avgWin', language)}
            value={'+' + formatNumber(stats.avg_win || 0)}
            metricKey="avg_trade_pnl"
            language={language}
          />
          <StatCard
            icon="💸"
            title={t('positionHistory.avgLoss', language)}
            value={'-' + formatNumber(stats.avg_loss || 0)}
            language={language}
          />
          <StatCard
            icon="💵"
            title={t('positionHistory.netPnL', language)}
            value={
              ((stats.total_pnl || 0) >= 0 ? '+' : '') +
              formatNumber(stats.total_pnl || 0)
            }
            subtitle={t('positionHistory.netPnLDesc', language)}
            language={language}
          />
          <StatCard
            icon="🧾"
            title={t('positionHistory.grossPnL', language)}
            value={
              ((stats.total_gross || 0) >= 0 ? '+' : '') +
              formatNumber(stats.total_gross || 0)
            }
            subtitle={t('positionHistory.grossPnLDesc', language)}
            language={language}
          />
        </div>
      )}

      {/* Direction Stats */}
      {directionStats.length > 0 && (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          {directionStats.map((stat) => (
            <DirectionStatsCard
              key={stat.side}
              stat={stat}
              language={language}
            />
          ))}
        </div>
      )}

      {/* Symbol Performance */}
      {symbolStats.length > 0 && (
        <div className="rounded-lg border border-border bg-card p-4 text-card-foreground">
          <div className="mb-4 flex items-center gap-2">
            <span className="text-lg" aria-hidden="true">🏅</span>
            <span className="font-semibold text-foreground">
              {t('positionHistory.symbolPerformance', language)}
            </span>
          </div>
          <div className="space-y-1">
            {symbolStats.slice(0, 10).map((stat) => (
              <SymbolStatsRow
                key={stat.symbol}
                stat={stat}
                language={language}
              />
            ))}
          </div>
        </div>
      )}

      {/* Position List */}
      <div className="overflow-hidden rounded-lg border border-border bg-card text-card-foreground">
        {/* Filters */}
        <div className="flex flex-wrap items-center gap-4 border-b border-border p-4">
          <div className="flex items-center gap-2">
            <span className="text-sm text-muted-foreground">
              {t('positionHistory.symbol', language)}:
            </span>
            <Combobox
              value={filterSymbol}
              onValueChange={(val) => setFilterSymbol(val)}
              options={[
                {
                  value: 'all',
                  label: t('positionHistory.allSymbols', language),
                },
                ...uniqueSymbols.map((s) => ({
                  value: s,
                  label: (s || '').replace('USDT', ''),
                })),
              ]}
              aria-label={t('positionHistory.symbol', language)}
              searchPlaceholder={
                language === 'zh' ? '搜索币种…' : 'Search symbols…'
              }
              emptyText={
                language === 'zh' ? '无匹配交易对' : 'No matching symbols'
              }
              className="w-auto min-w-[8rem]"
            />
          </div>

          <div className="flex items-center gap-2">
            <span className="text-sm text-muted-foreground">
              {t('positionHistory.side', language)}:
            </span>
            <div className="flex overflow-hidden rounded-md border border-border">
              {['all', 'LONG', 'SHORT'].map((side) => (
                <Button
                  key={side}
                  type="button"
                  size="sm"
                  variant={filterSide === side ? 'default' : 'outline'}
                  aria-pressed={filterSide === side}
                  onClick={() => setFilterSide(side)}
                  className={`h-8 rounded-none border-0 px-3 text-xs capitalize shadow-none ${
                    filterSide === side
                      ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                      : 'bg-card text-muted-foreground hover:bg-muted hover:text-foreground'
                  }`}
                >
                  {side === 'all' ? t('positionHistory.all', language) : side}
                </Button>
              ))}
            </div>
          </div>

          <div className="ml-auto flex items-center gap-2">
            <span className="text-sm text-muted-foreground">
              {t('positionHistory.sort', language)}:
            </span>
            <Select
              value={`${sortBy}-${sortOrder}`}
              onValueChange={(val) => {
                const [by, order] = val.split('-') as [
                  'time' | 'pnl' | 'pnl_pct',
                  'asc' | 'desc',
                ]
                setSortBy(by)
                setSortOrder(order)
              }}
            >
              <SelectTrigger
                aria-label={t('positionHistory.sort', language)}
                className="w-auto min-w-[9rem]"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="time-desc">
                  {t('positionHistory.latestFirst', language)}
                </SelectItem>
                <SelectItem value="time-asc">
                  {t('positionHistory.oldestFirst', language)}
                </SelectItem>
                <SelectItem value="pnl-desc">
                  {t('positionHistory.highestPnL', language)}
                </SelectItem>
                <SelectItem value="pnl-asc">
                  {t('positionHistory.lowestPnL', language)}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>

        {/* Table */}
        <div className="max-w-full overflow-x-auto">
          <table className="w-full text-left text-xs text-foreground">
            <thead>
              <tr className="border-b border-border bg-muted text-muted-foreground">
                <th className="px-2.5 py-2 text-left font-semibold uppercase tracking-wider">
                  {t('positionHistory.symbol', language)}
                </th>
                <th className="px-2.5 py-2 text-right font-semibold uppercase tracking-wider">
                  {t('positionHistory.entry', language)}
                </th>
                <th className="px-2.5 py-2 text-right font-semibold uppercase tracking-wider">
                  {t('positionHistory.exit', language)}
                </th>
                <th className="px-2.5 py-2 text-right font-semibold uppercase tracking-wider">
                  {t('positionHistory.qty', language)}
                </th>
                <th className="px-2.5 py-2 text-right font-semibold uppercase tracking-wider">
                  {t('positionHistory.value', language)}
                </th>
                <th className="px-2.5 py-2 text-right font-semibold uppercase tracking-wider">
                  {t('positionHistory.pnl', language)}
                </th>
                <th className="px-2.5 py-2 text-right font-semibold uppercase tracking-wider">
                  {t('positionHistory.fee', language)}
                </th>
                <th className="px-2.5 py-2 text-left font-semibold uppercase tracking-wider">
                  {t('currentPositionFields.source', language)} /{' '}
                  {t('currentPositionFields.decisionsShort', language)}
                </th>
                <th className="px-2.5 py-2 text-left font-semibold uppercase tracking-wider">
                  {t('currentPositionFields.ordersShort', language)}
                </th>
                <th className="px-2.5 py-2 text-center font-semibold uppercase tracking-wider">
                  {t('positionHistory.duration', language)}
                </th>
                <th className="px-2.5 py-2 text-right font-semibold uppercase tracking-wider">
                  {t('positionHistory.closedAt', language)}
                </th>
              </tr>
            </thead>
            <tbody>
              {filteredPositions.map((position) => (
                <PositionRow
                  key={position.id}
                  position={position}
                  language={language}
                />
              ))}
            </tbody>
          </table>
        </div>

        {/* Footer with Pagination */}
        <div className="flex flex-wrap items-center justify-between gap-4 border-t border-border p-4 text-sm text-muted-foreground">
          {/* Left: Count info */}
          <div className="flex flex-wrap items-center gap-4">
            <span>
              {t('positionHistory.showingPositions', language, {
                count: totalFilteredCount,
                total: positions.length,
              })}
            </span>
            {totalFilteredCount > 0 && (
              <span>
                {t('positionHistory.totalPnL', language)}:{' '}
                <span className="font-mono font-semibold text-foreground">
                  {filteredAndSortedPositions.reduce(
                    (sum, p) => sum + (p.net_pnl ?? p.realized_pnl ?? 0),
                    0
                  ) >= 0
                    ? '+'
                    : ''}
                  {formatNumber(
                    filteredAndSortedPositions.reduce(
                      (sum, p) => sum + (p.net_pnl ?? p.realized_pnl ?? 0),
                      0
                    )
                  )}
                </span>
              </span>
            )}
          </div>

          {/* Right: Pagination controls */}
          <div className="flex flex-wrap items-center gap-3">
            {/* Page size selector */}
            <div className="flex items-center gap-2">
              <span className="text-xs text-muted-foreground">
                {language === 'zh' ? '每页' : 'Per page'}:
              </span>
              <Select
                value={String(pageSize)}
                onValueChange={(val) => setPageSize(Number(val))}
              >
                <SelectTrigger
                  size="sm"
                  aria-label={language === 'zh' ? '每页' : 'Per page'}
                  className="w-auto min-w-[4.5rem]"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {['20', '50', '100'].map((size) => (
                    <SelectItem key={size} value={size}>
                      {size}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            {/* Page navigation */}
            {totalPages > 1 && (
              <div className="flex items-center gap-1">
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() => setCurrentPage(1)}
                  disabled={currentPage === 1}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  «
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() => setCurrentPage((p) => Math.max(1, p - 1))}
                  disabled={currentPage === 1}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  ‹
                </Button>
                <span className="px-2 text-xs text-foreground">
                  {currentPage} / {totalPages}
                </span>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() =>
                    setCurrentPage((p) => Math.min(totalPages, p + 1))
                  }
                  disabled={currentPage === totalPages}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  ›
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() => setCurrentPage(totalPages)}
                  disabled={currentPage === totalPages}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  »
                </Button>
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
