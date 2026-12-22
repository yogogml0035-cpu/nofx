import { useState, useEffect, useMemo } from 'react'
import { api } from '../../lib/api'
import { useLanguage } from '../../contexts/LanguageContext'
import { t, type Language } from '../../i18n/translations'
import { MetricTooltip } from '../common/MetricTooltip'
import { formatPrice, formatQuantity } from '../../utils/format'
import { NofxSelect } from '../ui/select'
import {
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

// Format real holding duration from seconds (Item #31 / A1): <60s shows seconds,
// <1h shows minutes+seconds, otherwise hours+minutes+seconds. No integer-minute truncation.
function formatHoldingDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '-'
  if (seconds < 60) return `${Math.floor(seconds)}s`
  const mins = Math.floor(seconds / 60)
  const secs = Math.floor(seconds % 60)
  if (mins < 60) return `${mins}m${secs.toString().padStart(2, '0')}s`
  const hours = Math.floor(mins / 60)
  return `${hours}h${(mins % 60).toString().padStart(2, '0')}m${secs.toString().padStart(2, '0')}s`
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
  color,
  icon,
  subtitle,
  metricKey,
  language = 'en',
}: {
  title: string
  value: string | number
  suffix?: string
  color?: string
  icon: string
  subtitle?: string
  metricKey?: string
  language?: string
}) {
  return (
    <div
      className="rounded-xl p-4 transition-all duration-200 hover:scale-[1.02]"
      style={{
        background: 'var(--color-nofx-bg-lighter)',
        border: '1px solid var(--line)',
        boxShadow: '0 1px 3px rgba(25, 36, 52, 0.035)',
      }}
    >
      <div className="flex items-center gap-2 mb-2">
        <span className="text-lg">{icon}</span>
        <span
          className="text-xs"
          style={{ color: 'var(--color-nofx-text-muted)' }}
        >
          {title}
        </span>
        {metricKey && (
          <MetricTooltip metricKey={metricKey} language={language} size={12} />
        )}
      </div>
      <div className="flex items-baseline gap-1">
        <span
          className="text-xl font-bold font-mono"
          style={{ color: color || 'var(--color-nofx-text)' }}
        >
          {value}
        </span>
        {suffix && (
          <span
            className="text-sm"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {suffix}
          </span>
        )}
      </div>
      {subtitle && (
        <div
          className="text-xs mt-1"
          style={{ color: 'var(--color-nofx-text-muted)' }}
        >
          {subtitle}
        </div>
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
  const pnlColor =
    totalPnl >= 0 ? 'var(--color-nofx-success)' : 'var(--color-nofx-danger)'
  const winRateColor =
    winRate >= 60
      ? 'var(--color-nofx-success)'
      : winRate >= 40
        ? 'var(--color-nofx-accent)'
        : 'var(--color-nofx-danger)'

  return (
    <div
      className="flex items-center justify-between p-3 rounded-xl transition-all duration-200 hover:bg-nofx-gold/10"
      style={{ borderBottom: '1px solid var(--line)' }}
    >
      <div className="flex items-center gap-3">
        <span
          className="font-mono font-semibold"
          style={{ color: 'var(--color-nofx-text)' }}
        >
          {(stat.symbol || '').replace('USDT', '')}
        </span>
        <span
          className="text-xs"
          style={{ color: 'var(--color-nofx-text-muted)' }}
        >
          {t('positionHistoryPanel.tradesCount', language, {
            count: stat.total_trades || 0,
          })}
        </span>
      </div>
      <div className="flex items-center gap-6">
        <div className="text-right">
          <div
            className="text-xs"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistory.winRate', language)}
          </div>
          <div
            className="font-mono font-semibold"
            style={{ color: winRateColor }}
          >
            {winRate.toFixed(1)}%
          </div>
        </div>
        <div className="text-right min-w-[80px]">
          <div
            className="text-xs"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistory.pnl', language)}
          </div>
          <div className="font-mono font-semibold" style={{ color: pnlColor }}>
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
  const iconColor = isLong
    ? 'var(--color-nofx-success)'
    : 'var(--color-nofx-danger)'
  const totalPnl = stat.total_pnl || 0
  const winRate = stat.win_rate || 0
  const tradeCount = stat.trade_count || 0
  const avgPnl = stat.avg_pnl || 0
  const pnlColor =
    totalPnl >= 0 ? 'var(--color-nofx-success)' : 'var(--color-nofx-danger)'

  return (
    <div
      className="rounded-xl p-4"
      style={{
        background: 'var(--color-nofx-bg-lighter)',
        border: `1px solid color-mix(in srgb, ${iconColor} 20%, transparent)`,
      }}
    >
      <div className="flex items-center gap-2 mb-3">
        <span className="text-xl">{isLong ? '📈' : '📉'}</span>
        <span className="font-bold uppercase" style={{ color: iconColor }}>
          {stat.side || 'Unknown'}
        </span>
      </div>
      <div className="grid grid-cols-4 gap-4">
        <div>
          <div
            className="text-xs mb-1"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistory.trades', language)}
          </div>
          <div
            className="font-mono font-semibold"
            style={{ color: 'var(--color-nofx-text)' }}
          >
            {tradeCount}
          </div>
        </div>
        <div>
          <div
            className="text-xs mb-1"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistory.winRate', language)}
          </div>
          <div
            className="font-mono font-semibold"
            style={{
              color:
                winRate >= 60
                  ? 'var(--color-nofx-success)'
                  : winRate >= 40
                    ? 'var(--color-nofx-accent)'
                    : 'var(--color-nofx-danger)',
            }}
          >
            {winRate.toFixed(1)}%
          </div>
        </div>
        <div>
          <div
            className="text-xs mb-1"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistory.totalPnL', language)}
          </div>
          <div className="font-mono font-semibold" style={{ color: pnlColor }}>
            {totalPnl >= 0 ? '+' : ''}
            {formatNumber(totalPnl)}
          </div>
        </div>
        <div>
          <div
            className="text-xs mb-1"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistory.avgPnL', language)}
          </div>
          <div
            className="font-mono font-semibold"
            style={{
              color:
                avgPnl >= 0
                  ? 'var(--color-nofx-success)'
                  : 'var(--color-nofx-danger)',
            }}
          >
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
  const sideColor = isLong
    ? 'var(--color-nofx-success)'
    : 'var(--color-nofx-danger)'
  const pnlColor = isProfitable
    ? 'var(--color-nofx-success)'
    : 'var(--color-nofx-danger)'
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
    <tr
      className="transition-colors duration-200"
      style={{ borderBottom: '1px solid var(--line)' }}
    >
      {/* Symbol */}
      <td>
        <div className="flex items-center gap-2">
          <span
            className="font-mono font-semibold"
            style={{ color: 'var(--color-nofx-text)' }}
          >
            {(position.symbol || '').replace('USDT', '')}
          </span>
          <span
            className="px-2 py-0.5 rounded text-xs font-semibold uppercase"
            style={{
              background: `color-mix(in srgb, ${sideColor} 13%, transparent)`,
              color: sideColor,
              border: `1px solid color-mix(in srgb, ${sideColor} 27%, transparent)`,
            }}
          >
            {side}
          </span>
        </div>
      </td>

      {/* Entry Price */}
      <td
        className="text-right font-mono"
        style={{ color: 'var(--color-nofx-text)' }}
      >
        {formatPrice(entryPrice)}
      </td>

      {/* Exit Price */}
      <td
        className="text-right font-mono"
        style={{ color: 'var(--color-nofx-text)' }}
      >
        {formatPrice(exitPrice)}
      </td>

      {/* Quantity */}
      <td
        className="text-right font-mono"
        style={{ color: 'var(--color-nofx-text-muted)' }}
      >
        {formatQuantity(displayQty)}
      </td>

      {/* Position Value (Entry Price * Quantity) */}
      <td
        className="text-right font-mono"
        style={{ color: 'var(--color-nofx-text)' }}
      >
        {formatNumber(entryPrice * displayQty)}
      </td>

      {/* P&L */}
      <td className="text-right">
        <div
          className="font-mono font-semibold"
          style={{ color: pnlColor }}
          title={`net = gross − entry fee − exit fee + funding
net ${formatAmount(netPnl)} = gross ${formatAmount(grossPnl)} − ${formatAmount(entryFee)} − ${formatAmount(exitFee)} + ${formatAmount(fundingFee)}
source: ${position.pnl_source || 'unknown'}; exit: ${position.exit_source || 'unknown'}`}
        >
          {isProfitable ? '+' : ''}
          {formatAmount(netPnl)}
          <span
            className="ml-1 text-[10px] font-normal"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistoryPanel.netSuffix', language)}
          </span>
        </div>
        <div
          className="text-[10px] font-mono"
          style={{ color: 'var(--color-nofx-text-muted)' }}
        >
          {t('positionHistoryPanel.grossSuffix', language)}{' '}
          {formatSmallAmount(grossPnl)}
        </div>
        <div className="text-xs" style={{ color: pnlColor }}>
          {pnlPct >= 0 ? '+' : ''}
          {pnlPct.toFixed(2)}%
          <span
            className="ml-1"
            style={{ color: 'var(--color-nofx-text-muted)' }}
          >
            {t('positionHistoryPanel.marginReturn', language)}
          </span>
        </div>
      </td>

      {/* Fees: 开/平/资金费逐项可见（R5） */}
      <td
        className="text-right font-mono text-[10px]"
        style={{ color: 'var(--color-nofx-text-muted)' }}
      >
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
      <td
        className="text-left text-[10px]"
        style={{ color: 'var(--color-nofx-text)' }}
      >
        <div className="font-semibold">{association.source}</div>
        <div style={{ color: 'var(--color-nofx-text-muted)' }}>
          {association.decisions}
        </div>
        <div style={{ color: 'var(--color-nofx-text-muted)' }}>
          {position.entry_time_source || '—'}
        </div>
      </td>

      {/* Order / trade / conditional-order links */}
      <td
        className="text-left font-mono text-[9px]"
        style={{ color: 'var(--color-nofx-text-muted)' }}
      >
        {association.links.length > 0 ? (
          association.links.map((line) => <div key={line}>{line}</div>)
        ) : (
          <div>{t('currentPositionFields.none', language)}</div>
        )}
      </td>

      {/* Duration */}
      <td
        className="text-center text-sm"
        style={{ color: 'var(--color-nofx-text-muted)' }}
      >
        {formatHoldingDuration(holdingSeconds)}
      </td>

      {/* Exit Time */}
      <td
        className="text-right text-xs"
        style={{ color: 'var(--color-nofx-text-muted)' }}
      >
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
        setError(err instanceof Error ? err.message : 'Failed to load history')
      } finally {
        setLoading(false)
      }
    }

    if (traderId) {
      fetchData()
    }
  }, [traderId, pageSize])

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
      <div
        className="flex items-center justify-center p-12"
        style={{ color: 'var(--color-nofx-text-muted)' }}
      >
        <div className="animate-spin mr-3">
          <svg className="w-6 h-6" fill="none" viewBox="0 0 24 24">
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
        className="rounded-xl p-6 text-center"
        style={{
          background: 'rgba(214, 67, 58, 0.08)',
          border: '1px solid rgba(214, 67, 58, 0.3)',
          color: 'var(--color-nofx-danger)',
        }}
      >
        {error}
      </div>
    )
  }

  if (positions.length === 0) {
    return (
      <div
        className="rounded-xl p-12 text-center"
        style={{
          background: 'var(--color-nofx-bg-lighter)',
          border: '1px solid var(--line)',
        }}
      >
        <div className="text-4xl mb-4">📊</div>
        <div
          className="text-lg font-semibold mb-2"
          style={{ color: 'var(--color-nofx-text)' }}
        >
          {t('positionHistory.noHistory', language)}
        </div>
        <div style={{ color: 'var(--color-nofx-text-muted)' }}>
          {t('positionHistory.noHistoryDesc', language)}
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-6">
      {/* 统计范围：trader / 运行段 / 窗口起止 / 资金基线与资金费口径（R5） */}
      {stats && (
        <div
          className="rounded-xl p-3 text-xs flex flex-wrap items-center gap-x-4 gap-y-1"
          style={{
            background: 'var(--color-nofx-bg)',
            border: '1px solid var(--line)',
            color: 'var(--color-nofx-text-muted)',
          }}
        >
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
            color={
              (stats.win_rate || 0) >= 60
                ? 'var(--color-nofx-success)'
                : (stats.win_rate || 0) >= 40
                  ? 'var(--color-nofx-accent)'
                  : 'var(--color-nofx-danger)'
            }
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
            color={
              (stats.total_pnl || 0) >= 0
                ? 'var(--color-nofx-success)'
                : 'var(--color-nofx-danger)'
            }
            subtitle={`${t('positionHistory.fee', language)}: -${formatNumber(stats.total_fee || 0)}`}
            metricKey="total_return"
            language={language}
          />
          <StatCard
            icon="📈"
            title={t('positionHistory.profitFactor', language)}
            value={(stats.profit_factor || 0).toFixed(2)}
            color={
              (stats.profit_factor || 0) >= 1.5
                ? 'var(--color-nofx-success)'
                : (stats.profit_factor || 0) >= 1
                  ? 'var(--color-nofx-accent)'
                  : 'var(--color-nofx-danger)'
            }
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
            color={
              profitLossRatio >= 1.5
                ? 'var(--color-nofx-success)'
                : profitLossRatio >= 1
                  ? 'var(--color-nofx-accent)'
                  : 'var(--color-nofx-danger)'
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
            color={
              (stats.sharpe_ratio || 0) >= 1
                ? 'var(--color-nofx-success)'
                : (stats.sharpe_ratio || 0) >= 0
                  ? 'var(--color-nofx-accent)'
                  : 'var(--color-nofx-danger)'
            }
            subtitle={t('positionHistory.sharpeRatioDesc', language)}
            metricKey="sharpe_ratio"
            language={language}
          />
          <StatCard
            icon="🔻"
            title={t('positionHistory.maxDrawdown', language)}
            value={(stats.max_drawdown_pct || 0).toFixed(1)}
            suffix="%"
            color={
              (stats.max_drawdown_pct || 0) <= 10
                ? 'var(--color-nofx-success)'
                : (stats.max_drawdown_pct || 0) <= 20
                  ? 'var(--color-nofx-accent)'
                  : 'var(--color-nofx-danger)'
            }
            metricKey="max_drawdown"
            language={language}
          />
          <StatCard
            icon="🏆"
            title={t('positionHistory.avgWin', language)}
            value={'+' + formatNumber(stats.avg_win || 0)}
            color="var(--color-nofx-success)"
            metricKey="avg_trade_pnl"
            language={language}
          />
          <StatCard
            icon="💸"
            title={t('positionHistory.avgLoss', language)}
            value={'-' + formatNumber(stats.avg_loss || 0)}
            color="var(--color-nofx-danger)"
            language={language}
          />
          <StatCard
            icon="💵"
            title={t('positionHistory.netPnL', language)}
            value={
              ((stats.total_pnl || 0) >= 0 ? '+' : '') +
              formatNumber(stats.total_pnl || 0)
            }
            color={
              (stats.total_pnl || 0) >= 0
                ? 'var(--color-nofx-success)'
                : 'var(--color-nofx-danger)'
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
            color={
              (stats.total_gross || 0) >= 0
                ? 'var(--color-nofx-success)'
                : 'var(--color-nofx-danger)'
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
        <div
          className="rounded-xl p-4"
          style={{
            background: 'var(--color-nofx-bg-lighter)',
            border: '1px solid var(--line)',
          }}
        >
          <div className="flex items-center gap-2 mb-4">
            <span className="text-lg">🏅</span>
            <span
              className="font-semibold"
              style={{ color: 'var(--color-nofx-text)' }}
            >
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
      <div
        className="rounded-xl overflow-hidden"
        style={{
          background: 'var(--color-nofx-bg-lighter)',
          border: '1px solid var(--line)',
        }}
      >
        {/* Filters */}
        <div
          className="flex flex-wrap items-center gap-4 p-4"
          style={{ borderBottom: '1px solid var(--line)' }}
        >
          <div className="flex items-center gap-2">
            <span
              className="text-sm"
              style={{ color: 'var(--color-nofx-text-muted)' }}
            >
              {t('positionHistory.symbol', language)}:
            </span>
            <NofxSelect
              value={filterSymbol}
              onChange={(val) => setFilterSymbol(val)}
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
              className="rounded px-3 py-1.5 text-sm"
              style={{
                background: 'var(--color-nofx-bg-lighter)',
                border: '1px solid var(--line)',
                color: 'var(--color-nofx-text)',
              }}
            />
          </div>

          <div className="flex items-center gap-2">
            <span
              className="text-sm"
              style={{ color: 'var(--color-nofx-text-muted)' }}
            >
              {t('positionHistory.side', language)}:
            </span>
            <div
              className="flex rounded overflow-hidden"
              style={{ border: '1px solid var(--line)' }}
            >
              {['all', 'LONG', 'SHORT'].map((side) => (
                <button
                  key={side}
                  onClick={() => setFilterSide(side)}
                  className="px-3 py-1.5 text-sm capitalize transition-colors"
                  style={{
                    background:
                      filterSide === side
                        ? 'var(--color-nofx-bg-deeper)'
                        : 'transparent',
                    color:
                      filterSide === side
                        ? 'var(--color-nofx-text)'
                        : 'var(--color-nofx-text-muted)',
                  }}
                >
                  {side === 'all' ? t('positionHistory.all', language) : side}
                </button>
              ))}
            </div>
          </div>

          <div className="flex items-center gap-2 ml-auto">
            <span
              className="text-sm"
              style={{ color: 'var(--color-nofx-text-muted)' }}
            >
              {t('positionHistory.sort', language)}:
            </span>
            <NofxSelect
              value={`${sortBy}-${sortOrder}`}
              onChange={(val) => {
                const [by, order] = val.split('-') as [
                  'time' | 'pnl' | 'pnl_pct',
                  'asc' | 'desc',
                ]
                setSortBy(by)
                setSortOrder(order)
              }}
              options={[
                {
                  value: 'time-desc',
                  label: t('positionHistory.latestFirst', language),
                },
                {
                  value: 'time-asc',
                  label: t('positionHistory.oldestFirst', language),
                },
                {
                  value: 'pnl-desc',
                  label: t('positionHistory.highestPnL', language),
                },
                {
                  value: 'pnl-asc',
                  label: t('positionHistory.lowestPnL', language),
                },
              ]}
              className="rounded px-3 py-1.5 text-sm"
              style={{
                background: 'var(--color-nofx-bg-lighter)',
                border: '1px solid var(--line)',
                color: 'var(--color-nofx-text)',
              }}
            />
          </div>
        </div>

        {/* Table */}
        <div className="overflow-x-auto">
          <table className="w-full nofx-panel-table">
            <thead>
              <tr style={{ background: 'var(--color-nofx-bg)' }}>
                <th
                  className="text-left font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.symbol', language)}
                </th>
                <th
                  className="text-right font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.entry', language)}
                </th>
                <th
                  className="text-right font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.exit', language)}
                </th>
                <th
                  className="text-right font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.qty', language)}
                </th>
                <th
                  className="text-right font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.value', language)}
                </th>
                <th
                  className="text-right font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.pnl', language)}
                </th>
                <th
                  className="text-right font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.fee', language)}
                </th>
                <th
                  className="text-left font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('currentPositionFields.source', language)} /{' '}
                  {t('currentPositionFields.decisionsShort', language)}
                </th>
                <th
                  className="text-left font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('currentPositionFields.ordersShort', language)}
                </th>
                <th
                  className="text-center font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
                  {t('positionHistory.duration', language)}
                </th>
                <th
                  className="text-right font-semibold uppercase tracking-wider"
                  style={{ color: 'var(--color-nofx-text-muted)' }}
                >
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
        <div
          className="flex flex-wrap items-center justify-between gap-4 p-4 text-sm"
          style={{
            borderTop: '1px solid var(--line)',
            color: 'var(--color-nofx-text-muted)',
          }}
        >
          {/* Left: Count info */}
          <div className="flex items-center gap-4">
            <span>
              {t('positionHistory.showingPositions', language, {
                count: totalFilteredCount,
                total: positions.length,
              })}
            </span>
            {totalFilteredCount > 0 && (
              <span>
                {t('positionHistory.totalPnL', language)}:{' '}
                <span
                  style={{
                    color:
                      filteredAndSortedPositions.reduce(
                        (sum, p) => sum + (p.net_pnl ?? p.realized_pnl ?? 0),
                        0
                      ) >= 0
                        ? 'var(--color-nofx-success)'
                        : 'var(--color-nofx-danger)',
                  }}
                >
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
          <div className="flex items-center gap-3">
            {/* Page size selector */}
            <div className="flex items-center gap-2">
              <span
                className="text-xs"
                style={{ color: 'var(--color-nofx-text-muted)' }}
              >
                {language === 'zh' ? '每页' : 'Per page'}:
              </span>
              <NofxSelect
                value={pageSize}
                onChange={(val) => setPageSize(Number(val))}
                options={[
                  { value: 20, label: '20' },
                  { value: 50, label: '50' },
                  { value: 100, label: '100' },
                ]}
                className="rounded px-2 py-1 text-sm"
                style={{
                  background: 'var(--color-nofx-bg-lighter)',
                  border: '1px solid var(--line)',
                  color: 'var(--color-nofx-text)',
                }}
              />
            </div>

            {/* Page navigation */}
            {totalPages > 1 && (
              <div className="flex items-center gap-1">
                <button
                  onClick={() => setCurrentPage(1)}
                  disabled={currentPage === 1}
                  className="px-2 py-1 rounded text-xs transition-colors disabled:opacity-30"
                  style={{
                    background:
                      currentPage === 1
                        ? 'transparent'
                        : 'var(--color-nofx-bg-deeper)',
                    color: 'var(--color-nofx-text)',
                  }}
                >
                  «
                </button>
                <button
                  onClick={() => setCurrentPage((p) => Math.max(1, p - 1))}
                  disabled={currentPage === 1}
                  className="px-2 py-1 rounded text-xs transition-colors disabled:opacity-30"
                  style={{
                    background:
                      currentPage === 1
                        ? 'transparent'
                        : 'var(--color-nofx-bg-deeper)',
                    color: 'var(--color-nofx-text)',
                  }}
                >
                  ‹
                </button>
                <span
                  className="px-3 text-xs"
                  style={{ color: 'var(--color-nofx-text)' }}
                >
                  {currentPage} / {totalPages}
                </span>
                <button
                  onClick={() =>
                    setCurrentPage((p) => Math.min(totalPages, p + 1))
                  }
                  disabled={currentPage === totalPages}
                  className="px-2 py-1 rounded text-xs transition-colors disabled:opacity-30"
                  style={{
                    background:
                      currentPage === totalPages
                        ? 'transparent'
                        : 'var(--color-nofx-bg-deeper)',
                    color: 'var(--color-nofx-text)',
                  }}
                >
                  ›
                </button>
                <button
                  onClick={() => setCurrentPage(totalPages)}
                  disabled={currentPage === totalPages}
                  className="px-2 py-1 rounded text-xs transition-colors disabled:opacity-30"
                  style={{
                    background:
                      currentPage === totalPages
                        ? 'transparent'
                        : 'var(--color-nofx-bg-deeper)',
                    color: 'var(--color-nofx-text)',
                  }}
                >
                  »
                </button>
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
