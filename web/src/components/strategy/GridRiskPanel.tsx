import { useState, useEffect, useCallback } from 'react'
import {
  Shield,
  TrendingUp,
  AlertTriangle,
  Activity,
  Box,
  ChevronDown,
  ChevronUp,
} from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import type { GridRiskInfo } from '../../types'
import { gridRisk, ts } from '../../i18n/strategy-translations'

interface GridRiskPanelProps {
  traderId: string
  language?: string
  refreshInterval?: number // ms, default 5000
}

export function GridRiskPanel({
  traderId,
  language = 'en',
  refreshInterval = 5000,
}: GridRiskPanelProps) {
  const [riskInfo, setRiskInfo] = useState<GridRiskInfo | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [expanded, setExpanded] = useState(false)

  const fetchRiskInfo = useCallback(async () => {
    try {
      const token = localStorage.getItem('auth_token')
      const response = await fetch(`/api/traders/${traderId}/grid-risk`, {
        headers: {
          Authorization: `Bearer ${token}`,
        },
      })

      if (!response.ok) {
        throw new Error(`HTTP ${response.status}`)
      }

      const data = await response.json()
      setRiskInfo(data)
      setError(null)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unknown error')
    } finally {
      setLoading(false)
    }
  }, [traderId])

  useEffect(() => {
    fetchRiskInfo()
    const interval = setInterval(fetchRiskInfo, refreshInterval)
    return () => clearInterval(interval)
  }, [fetchRiskInfo, refreshInterval])

  // Data colours, not theme tokens; darkened for the light panel.
  const getRegimeColor = (regime: string) => {
    switch (regime) {
      case 'narrow':
        return '#2e8b57'
      case 'standard':
        return '#b7791f'
      case 'wide':
        return '#c2410c'
      case 'volatile':
        return '#d6433a'
      case 'trending':
        return '#6d28d9'
      default:
        return '#707e92'
    }
  }

  const getBreakoutColor = (level: string) => {
    switch (level) {
      case 'none':
        return '#2e8b57'
      case 'short':
        return '#b7791f'
      case 'mid':
        return '#c2410c'
      case 'long':
        return '#d6433a'
      default:
        return '#707e92'
    }
  }

  const getPositionColor = (percent: number) => {
    if (percent < 50) return '#2e8b57'
    if (percent < 80) return '#b7791f'
    return '#d6433a'
  }

  const formatPrice = (price: number) => {
    if (price === 0) return '-'
    if (price >= 1000)
      return price.toLocaleString('en-US', {
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
      })
    if (price >= 1) return price.toFixed(4)
    return price.toFixed(6)
  }

  const formatUSD = (value: number) => {
    return `$${value.toLocaleString('en-US', { minimumFractionDigits: 0, maximumFractionDigits: 0 })}`
  }

  if (loading) {
    return (
      <div className="px-3.5 py-2.5 text-center text-xs text-nofx-text-muted">
        {ts(gridRisk.loading, language)}
      </div>
    )
  }

  if (error) {
    return (
      <div className="px-3.5 py-2.5 text-center text-xs text-nofx-danger">
        {ts(gridRisk.error, language)}: {error}
      </div>
    )
  }

  if (!riskInfo) {
    return (
      <div className="px-3.5 py-2.5 text-center text-xs text-nofx-text-muted">
        {ts(gridRisk.noData, language)}
      </div>
    )
  }

  const regimeColor = getRegimeColor(riskInfo.regime_level)
  const regimeLabel = ts(
    gridRisk[(riskInfo.regime_level || 'standard') as keyof typeof gridRisk],
    language
  )
  const positionColor = getPositionColor(riskInfo.position_percent)

  return (
    <div>
      {/* Collapsible Header */}
      <div
        className="flex cursor-pointer items-center justify-between px-3.5 py-2.5 transition-colors hover:bg-nofx-bg"
        onClick={() => setExpanded(!expanded)}
      >
        <div className="flex items-center gap-2">
          <Shield className="h-3.5 w-3.5 text-nofx-gold" />
          <span className="tm-px text-xs text-nofx-text-main">
            {ts(gridRisk.gridRisk, language)}
          </span>
        </div>
        {/* Summary badges when collapsed */}
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2 text-xs">
            <span
              className="rounded-sm px-2 py-0.5"
              style={{ background: regimeColor + '20', color: regimeColor }}
            >
              {regimeLabel}
            </span>
            <span className="tm-mono text-xs text-nofx-text-main">
              {riskInfo.effective_leverage.toFixed(1)}x
            </span>
            <span className="tm-mono text-xs" style={{ color: positionColor }}>
              {riskInfo.position_percent.toFixed(0)}%
            </span>
          </div>
          {expanded ? (
            <ChevronUp className="h-4 w-4 text-nofx-text-muted" />
          ) : (
            <ChevronDown className="h-4 w-4 text-nofx-text-muted" />
          )}
        </div>
      </div>

      {/* Expanded Content */}
      {expanded && (
        <div className="grid grid-cols-2 border-t border-[var(--tm-hair)]">
          {/* Leverage */}
          <RiskCell
            icon={TrendingUp}
            title={ts(gridRisk.leverageInfo, language)}
            className="border-b border-r border-[var(--tm-hair)]"
          >
            <div className="grid grid-cols-3 gap-1 text-xs">
              <RiskValue label={ts(gridRisk.currentLeverage, language)}>
                {riskInfo.current_leverage}x
              </RiskValue>
              <RiskValue
                label={ts(gridRisk.effectiveLeverage, language)}
                className="text-nofx-gold"
              >
                {riskInfo.effective_leverage.toFixed(2)}x
              </RiskValue>
              <RiskValue
                label={ts(gridRisk.recommendedLeverage, language)}
                className={
                  riskInfo.current_leverage > riskInfo.recommended_leverage
                    ? 'text-nofx-danger'
                    : 'text-nofx-success'
                }
              >
                {riskInfo.recommended_leverage}x
              </RiskValue>
            </div>
          </RiskCell>

          {/* Position */}
          <RiskCell
            icon={Activity}
            title={ts(gridRisk.positionInfo, language)}
            className="border-b border-[var(--tm-hair)]"
          >
            <div className="grid grid-cols-3 gap-1 text-xs">
              <RiskValue label={ts(gridRisk.currentPosition, language)}>
                {formatUSD(riskInfo.current_position)}
              </RiskValue>
              <RiskValue label={ts(gridRisk.maxPosition, language)}>
                {formatUSD(riskInfo.max_position)}
              </RiskValue>
              <RiskValue
                label={ts(gridRisk.positionPercent, language)}
                style={{ color: positionColor }}
              >
                {riskInfo.position_percent.toFixed(1)}%
              </RiskValue>
            </div>
            {/* Mini progress bar */}
            <div className="mt-2 h-1 overflow-hidden rounded-full bg-[var(--tm-hair)]">
              <div
                className="h-full rounded-full"
                style={{
                  width: `${Math.min(riskInfo.position_percent, 100)}%`,
                  background: positionColor,
                }}
              />
            </div>
          </RiskCell>

          {/* Market State */}
          <RiskCell
            icon={Shield}
            title={ts(gridRisk.marketState, language)}
            className="border-b border-r border-[var(--tm-hair)]"
          >
            <div className="grid grid-cols-2 gap-2 text-xs">
              <RiskValue
                label={ts(gridRisk.regimeLevel, language)}
                style={{ color: regimeColor }}
              >
                {regimeLabel}
              </RiskValue>
              <RiskValue label={ts(gridRisk.currentPrice, language)}>
                {formatPrice(riskInfo.current_price)}
              </RiskValue>
              <RiskValue
                label={ts(gridRisk.breakoutLevel, language)}
                style={{ color: getBreakoutColor(riskInfo.breakout_level) }}
              >
                {ts(
                  gridRisk[
                    (riskInfo.breakout_level || 'none') as keyof typeof gridRisk
                  ],
                  language
                )}
              </RiskValue>
              <RiskValue
                label={ts(gridRisk.breakoutDirection, language)}
                style={{
                  color:
                    riskInfo.breakout_direction === 'up'
                      ? '#2e8b57'
                      : riskInfo.breakout_direction === 'down'
                        ? '#d6433a'
                        : '#707e92',
                }}
              >
                {riskInfo.breakout_direction
                  ? ts(
                      gridRisk[
                        riskInfo.breakout_direction as keyof typeof gridRisk
                      ],
                      language
                    )
                  : '-'}
              </RiskValue>
            </div>
          </RiskCell>

          {/* Liquidation */}
          <RiskCell
            icon={AlertTriangle}
            iconClassName="text-nofx-danger"
            title={ts(gridRisk.liquidationInfo, language)}
            className="border-b border-[var(--tm-hair)]"
          >
            <div className="grid grid-cols-2 gap-2 text-xs">
              <RiskValue
                label={ts(gridRisk.liquidationPrice, language)}
                className="text-nofx-danger"
              >
                {riskInfo.liquidation_price > 0
                  ? formatPrice(riskInfo.liquidation_price)
                  : '-'}
              </RiskValue>
              <RiskValue
                label={ts(gridRisk.liquidationDistance, language)}
                className="text-nofx-danger"
              >
                {riskInfo.liquidation_distance > 0
                  ? `${riskInfo.liquidation_distance.toFixed(1)}%`
                  : '-'}
              </RiskValue>
            </div>
          </RiskCell>

          {/* Box State */}
          <RiskCell
            icon={Box}
            title={ts(gridRisk.boxState, language)}
            className="col-span-2"
          >
            <div className="grid grid-cols-3 gap-2 text-xs">
              <RiskRange label={ts(gridRisk.shortBox, language)}>
                {formatPrice(riskInfo.short_box_lower)} -{' '}
                {formatPrice(riskInfo.short_box_upper)}
              </RiskRange>
              <RiskRange label={ts(gridRisk.midBox, language)}>
                {formatPrice(riskInfo.mid_box_lower)} -{' '}
                {formatPrice(riskInfo.mid_box_upper)}
              </RiskRange>
              <RiskRange label={ts(gridRisk.longBox, language)}>
                {formatPrice(riskInfo.long_box_lower)} -{' '}
                {formatPrice(riskInfo.long_box_upper)}
              </RiskRange>
            </div>
          </RiskCell>
        </div>
      )}
    </div>
  )
}

function RiskCell({
  icon: Icon,
  title,
  iconClassName,
  className,
  children,
}: {
  icon: LucideIcon
  title: string
  iconClassName?: string
  className?: string
  children: React.ReactNode
}) {
  return (
    <div className={`p-2.5 ${className ?? ''}`}>
      <div className="mb-2 flex items-center gap-1">
        <Icon className={`h-3 w-3 ${iconClassName ?? 'text-nofx-gold'}`} />
        <span className="tm-sc">{title}</span>
      </div>
      {children}
    </div>
  )
}

function RiskValue({
  label,
  className,
  style,
  children,
}: {
  label: string
  className?: string
  style?: React.CSSProperties
  children: React.ReactNode
}) {
  return (
    <div>
      <div className="tm-sc">{label}</div>
      <div
        className={`tm-mono text-xs text-nofx-text-main ${className ?? ''}`}
        style={style}
      >
        {children}
      </div>
    </div>
  )
}

function RiskRange({
  label,
  children,
}: {
  label: string
  children: React.ReactNode
}) {
  return (
    <div className="flex justify-between gap-2">
      <span className="tm-sc">{label}</span>
      <span className="tm-mono text-xs text-nofx-text-main">{children}</span>
    </div>
  )
}
