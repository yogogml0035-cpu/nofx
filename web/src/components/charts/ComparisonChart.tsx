import { useEffect, useMemo, useRef, useState } from 'react'
import {
  CartesianGrid,
  ComposedChart,
  Line,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import useSWR from 'swr'
import {
  BarChart3,
  Check,
  ChevronDown,
  EyeOff,
  Search,
  TrendingUp,
} from 'lucide-react'
import { api } from '../../lib/api'
import { getTraderColor } from '../../utils/traderColors'
import { useLanguage } from '../../contexts/LanguageContext'
import { t, type Language } from '../../i18n/translations'
import type { WorkspaceTraderContributionSeries } from '../../types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

const TIME_PERIODS = [
  { key: '1d', hours: 24 },
  { key: '3d', hours: 72 },
  { key: '7d', hours: 168 },
  { key: '30d', hours: 720 },
  { key: 'all', hours: 0 },
] as const

const DEFAULT_HOURS = 168
const COMPACT_TRADER_THRESHOLD = 6

interface ComparisonChartProps {
  traders: Array<{ trader_id: string; trader_name: string }>
  hours?: number
  onHoursChange?: (hours: number) => void
  summaryRevision?: number
  summaryTo?: string
  userId?: string
}

interface SegmentPoint {
  ts: number
  timestamp: string
  value: number
}

interface ChartLine {
  key: string
  traderId: string
  traderName: string
  color: string
  accountLabel?: string
  points: SegmentPoint[]
}

type ChartRow = {
  ts: number
  timestamp: string
  time: string
} & Record<string, string | number | undefined>

function formatChartTime(timestamp: string, hours: number): string {
  const date = new Date(timestamp)
  if (hours > 0 && hours <= 24) {
    return date.toLocaleTimeString('zh-CN', {
      hour: '2-digit',
      minute: '2-digit',
    })
  }
  if (hours > 24 && hours <= 72) {
    return `${date.getMonth() + 1}/${date.getDate()} ${date
      .getHours()
      .toString()
      .padStart(2, '0')}:${date.getMinutes().toString().padStart(2, '0')}`
  }
  return `${date.getMonth() + 1}/${date.getDate()}`
}

function formatRangeTimestamp(timestamp: string): string {
  const date = new Date(timestamp)
  if (Number.isNaN(date.getTime())) return timestamp
  const y = date.getUTCFullYear()
  const m = String(date.getUTCMonth() + 1).padStart(2, '0')
  const d = String(date.getUTCDate()).padStart(2, '0')
  const hh = String(date.getUTCHours()).padStart(2, '0')
  const mm = String(date.getUTCMinutes()).padStart(2, '0')
  return `${y}/${m}/${d}\u00A0${hh}:${mm}\u00A0UTC`
}

function parseFiniteNet(raw: string | null | undefined): number | null {
  if (raw === null || raw === undefined || raw.trim() === '') return null
  const value = Number(raw)
  return Number.isFinite(value) ? value : null
}

function netToneColor(raw: string | null | undefined): string {
  const value = parseFiniteNet(raw)
  if (value === null) return '#707e92'
  return value >= 0 ? '#2E8B57' : '#D6433A'
}

function formatUsdt(raw: string | null | undefined, unknownLabel: string) {
  const value = parseFiniteNet(raw)
  if (value === null) return unknownLabel
  return `${value >= 0 ? '+' : ''}${value.toFixed(2)} USDT`
}

function hasSeriesPoints(
  series: WorkspaceTraderContributionSeries | undefined
): boolean {
  if (!series) return false
  return series.segments.some((segment) =>
    segment.points.some((point) => {
      const time = Date.parse(point.timestamp)
      const val = Number(point.net)
      return Number.isFinite(time) && Number.isFinite(val)
    })
  )
}

function noDataReason(
  series: WorkspaceTraderContributionSeries | undefined,
  language: Language
): string {
  const gapMsg = series?.gaps?.find((gap) => gap.message?.trim())?.message
  if (gapMsg) return gapMsg
  const gapCode = series?.gaps?.[0]?.code
  if (gapCode) return gapCode
  if (series && !series.amount_known) {
    return t('workspace.chart.noDataUnknown', language)
  }
  return t('workspace.chart.noDataInWindow', language)
}

function computeYDomain(
  rows: ChartRow[],
  lines: ChartLine[]
): [number, number] | ['auto', 'auto'] {
  if (rows.length === 0 || lines.length === 0) return ['auto', 'auto']
  let min = Infinity
  let max = -Infinity
  for (const row of rows) {
    for (const line of lines) {
      const raw = row[line.key]
      if (typeof raw !== 'number' || !Number.isFinite(raw)) continue
      if (raw < min) min = raw
      if (raw > max) max = raw
    }
  }
  if (!Number.isFinite(min) || !Number.isFinite(max)) return ['auto', 'auto']
  if (min === max) {
    const pad = Math.max(Math.abs(min) * 0.1, 1)
    return [Number((min - pad).toFixed(4)), Number((max + pad).toFixed(4))]
  }
  const pad = (max - min) * 0.1
  return [Number((min - pad).toFixed(4)), Number((max + pad).toFixed(4))]
}

export function ComparisonChart({
  traders,
  hours,
  onHoursChange,
  summaryRevision,
  summaryTo,
  userId,
}: ComparisonChartProps) {
  const { language } = useLanguage()
  const [localHours, setLocalHours] = useState<number>(hours ?? DEFAULT_HOURS)
  const selectedHours = hours ?? localHours
  const [hiddenTraderIds, setHiddenTraderIds] = useState<Set<string>>(
    () => new Set()
  )
  const [pickerOpen, setPickerOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [isOverflowing, setIsOverflowing] = useState(false)
  const legendMeasureRef = useRef<HTMLDivElement>(null)
  const pickerRef = useRef<HTMLDivElement>(null)

  const handleSelectHours = (nextHours: number) => {
    if (onHoursChange) {
      onHoursChange(nextHours)
    } else {
      setLocalHours(nextHours)
    }
  }

  const traderIds = useMemo(
    () => traders.map((trader) => trader.trader_id),
    [traders]
  )
  const tradersKey = useMemo(() => [...traderIds].sort().join(','), [traderIds])
  const cursorRef = useRef<{
    hours: number
    to?: string
    revision?: number
  }>({
    hours: selectedHours,
    to: summaryTo,
    revision: summaryRevision,
  })

  useEffect(() => {
    cursorRef.current = {
      hours: selectedHours,
      to: summaryTo,
      revision: summaryRevision,
    }
  }, [selectedHours, summaryRevision, summaryTo])

  const swrKey =
    traders.length > 0
      ? `workspace-contributions-${userId ?? 'default'}-${selectedHours}-${tradersKey}-${summaryRevision ?? 'auto'}`
      : null

  const {
    data: batch,
    isLoading,
    error,
    mutate,
  } = useSWR(
    swrKey,
    async () => {
      const hasSummaryCursor =
        summaryRevision !== undefined || summaryTo !== undefined
      const cursor = hasSummaryCursor
        ? { to: summaryTo, revision: summaryRevision }
        : cursorRef.current.hours === selectedHours
          ? cursorRef.current
          : { to: undefined, revision: undefined }
      const data = await api.getWorkspaceEquityHistoryBatch(
        traderIds,
        selectedHours,
        cursor.to,
        cursor.revision
      )
      // A 409 is retried inside the API client with the complete new revision.
      // Save its cutoff/revision so later polls never send an older cursor.
      cursorRef.current = {
        hours: selectedHours,
        to: data.to,
        revision: data.revision,
      }
      return data
    },
    {
      refreshInterval: 30000,
      revalidateOnFocus: false,
      dedupingInterval: 0,
      keepPreviousData: false,
    }
  )

  const seriesById = useMemo(() => {
    const map = new Map<string, WorkspaceTraderContributionSeries | undefined>()
    for (const trader of traders) {
      map.set(trader.trader_id, batch?.traders?.[trader.trader_id])
    }
    return map
  }, [batch, traders])

  const plottableTraderIds = useMemo(
    () =>
      traders
        .filter((trader) => hasSeriesPoints(seriesById.get(trader.trader_id)))
        .map((trader) => trader.trader_id),
    [seriesById, traders]
  )

  const visiblePlottableCount = useMemo(
    () => plottableTraderIds.filter((id) => !hiddenTraderIds.has(id)).length,
    [hiddenTraderIds, plottableTraderIds]
  )

  const allDataCurvesHidden =
    plottableTraderIds.length > 0 && visiblePlottableCount === 0

  useEffect(() => {
    const el = legendMeasureRef.current
    if (!el) return
    const checkOverflow = () => {
      if (el.clientWidth === 0) return
      setIsOverflowing(el.scrollWidth > el.clientWidth + 1)
    }
    checkOverflow()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(checkOverflow)
    observer.observe(el)
    return () => observer.disconnect()
  }, [traders, batch, language])

  useEffect(() => {
    if (!pickerOpen) return
    const onPointerDown = (event: MouseEvent) => {
      if (
        pickerRef.current &&
        !pickerRef.current.contains(event.target as Node)
      ) {
        setPickerOpen(false)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setPickerOpen(false)
    }
    document.addEventListener('mousedown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('mousedown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [pickerOpen])

  const isCompactMode =
    traders.length > COMPACT_TRADER_THRESHOLD || isOverflowing

  const toggleTrader = (traderId: string) => {
    setHiddenTraderIds((prev) => {
      const next = new Set(prev)
      if (next.has(traderId)) {
        next.delete(traderId)
      } else {
        next.add(traderId)
      }
      return next
    })
  }

  const restoreAll = () => {
    setHiddenTraderIds(new Set())
  }

  const hideAll = () => {
    setHiddenTraderIds(new Set(plottableTraderIds))
  }

  const {
    chartData,
    rowsByTs,
    chartLines,
    allPointCount,
    actualStart,
    actualEnd,
    xDomain,
  } = useMemo(() => {
    const rows = new Map<string, ChartRow>()
    const byTs = new Map<number, ChartRow>()
    const lines: ChartLine[] = []
    let totalPoints = 0
    let minMs = Infinity
    let maxMs = -Infinity
    let minIso: string | null = null
    let maxIso: string | null = null
    let visibleMinTs = Infinity
    let visibleMaxTs = -Infinity

    for (const trader of traders) {
      const series = seriesById.get(trader.trader_id)
      if (!series) continue
      if (series.start) {
        const ms = Date.parse(series.start)
        if (Number.isFinite(ms) && ms < minMs) {
          minMs = ms
          minIso = series.start
        }
      }
      if (series.end) {
        const ms = Date.parse(series.end)
        if (Number.isFinite(ms) && ms > maxMs) {
          maxMs = ms
          maxIso = series.end
        }
      }
      const isHidden = hiddenTraderIds.has(trader.trader_id)
      const traderColor = getTraderColor(traders, trader.trader_id)
      series.segments.forEach((segment, segmentIndex) => {
        totalPoints += segment.points.length
        if (isHidden) return
        const dataKey = `${trader.trader_id}__segment_${segmentIndex}`
        const accountLabel = segment.exchange_name
          ? segment.shared_account
            ? `${segment.exchange_name} (${t('workspace.chart.sharedAccount', language)})`
            : segment.exchange_name
          : segment.account_key || undefined
        const linePoints: SegmentPoint[] = []
        segment.points.forEach((point) => {
          const date = new Date(point.timestamp)
          const val = Number(point.net)
          if (Number.isNaN(date.getTime()) || !Number.isFinite(val)) return
          const ms = date.getTime()
          if (ms < minMs) {
            minMs = ms
            minIso = date.toISOString()
          }
          if (ms > maxMs) {
            maxMs = ms
            maxIso = date.toISOString()
          }
          if (ms < visibleMinTs) visibleMinTs = ms
          if (ms > visibleMaxTs) visibleMaxTs = ms
          const timestamp = date.toISOString()
          linePoints.push({ ts: ms, timestamp, value: val })
          let row = rows.get(timestamp)
          if (!row) {
            row = {
              ts: ms,
              timestamp,
              time: formatChartTime(timestamp, selectedHours),
            }
            rows.set(timestamp, row)
            byTs.set(ms, row)
          }
          row[dataKey] = val
        })
        linePoints.sort((a, b) => a.ts - b.ts)
        lines.push({
          key: dataKey,
          traderId: trader.trader_id,
          traderName: trader.trader_name,
          color: traderColor,
          accountLabel,
          points: linePoints,
        })
      })
    }

    const domain: [number, number] | ['auto', 'auto'] = !Number.isFinite(
      visibleMinTs
    )
      ? ['auto', 'auto']
      : visibleMinTs === visibleMaxTs
        ? [visibleMinTs - 3600_000, visibleMaxTs + 3600_000]
        : [visibleMinTs, visibleMaxTs]

    return {
      chartData: Array.from(rows.values()).sort((a, b) => a.ts - b.ts),
      rowsByTs: byTs,
      chartLines: lines,
      allPointCount: totalPoints,
      actualStart: minIso,
      actualEnd: maxIso,
      xDomain: domain,
    }
  }, [hiddenTraderIds, language, selectedHours, seriesById, traders])

  const yDomain = useMemo(
    () => computeYDomain(chartData, chartLines),
    [chartData, chartLines]
  )

  const filteredTraders = useMemo(() => {
    const query = searchQuery.trim().toLowerCase()
    if (!query) return traders
    return traders.filter(
      (tr) =>
        tr.trader_name.toLowerCase().includes(query) ||
        tr.trader_id.toLowerCase().includes(query)
    )
  }, [searchQuery, traders])

  const rangeControls = (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="flex flex-wrap items-center gap-1">
        {TIME_PERIODS.map((period) => {
          const active = selectedHours === period.hours
          return (
            <Button
              key={period.key}
              type="button"
              size="sm"
              variant={active ? 'default' : 'outline'}
              aria-pressed={active}
              onClick={() => handleSelectHours(period.hours)}
              className={`h-8 px-3 text-xs ${
                active
                  ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                  : 'border-border bg-card text-muted-foreground hover:bg-accent hover:text-accent-foreground'
              }`}
            >
              {t(`comparisonChart.${period.key}`, language)}
            </Button>
          )
        })}
      </div>
      <div className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
        <span className="rounded bg-accent px-2 py-0.5 font-medium text-accent-foreground">
          {t('workspace.chart.unitUsdt', language)}
        </span>
        {batch && !batch.complete ? (
          <span className="font-medium text-foreground">
            {t('workspace.summary.incomplete', language)}
          </span>
        ) : null}
        {actualStart && actualEnd ? (
          <span data-testid="chart-actual-range" className="font-mono">
            {t('workspace.chart.actualRange', language, {
              start: formatRangeTimestamp(actualStart),
              end: formatRangeTimestamp(actualEnd),
            })}
          </span>
        ) : null}
      </div>
    </div>
  )

  if (isLoading) {
    return (
      <div className="space-y-4">
        {rangeControls}
        <div className="flex flex-col items-center justify-center py-20">
          <div className="relative flex h-16 w-16 animate-pulse items-center justify-center rounded-full border border-border bg-muted">
            <TrendingUp className="h-6 w-6 text-primary" aria-hidden="true" />
          </div>
          <div className="mt-4 text-sm font-medium text-muted-foreground">
            {t('loadingChartData', language) || 'Loading chart data...'}
          </div>
        </div>
      </div>
    )
  }

  if (error) {
    return (
      <div className="space-y-4">
        {rangeControls}
        <div className="flex flex-col items-center justify-center py-20 text-center">
          <div className="text-sm font-medium text-foreground">
            {t('workspace.summary.loadFailed', language)}
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="mt-3 border-border text-xs"
            onClick={() => void mutate()}
          >
            {t('workspace.summary.retry', language)}
          </Button>
        </div>
      </div>
    )
  }

  const renderLegendChip = (trader: {
    trader_id: string
    trader_name: string
  }) => {
    const series = seriesById.get(trader.trader_id)
    const color = getTraderColor(traders, trader.trader_id)
    const hasPoints = hasSeriesPoints(series)
    const isHidden = hiddenTraderIds.has(trader.trader_id)
    const showReturn =
      series?.return !== undefined &&
      series?.return !== null &&
      Number.isFinite(series.return)

    if (!hasPoints) {
      const reason = noDataReason(series, language)
      return (
        <div
          key={trader.trader_id}
          data-testid={`chart-legend-nodata-${trader.trader_id}`}
          title={reason}
          className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-dashed border-border bg-muted px-3 py-1.5 text-xs text-muted-foreground"
        >
          <span
            className="h-2 w-2 shrink-0 rounded-full opacity-60"
            style={{ background: color }}
            aria-hidden="true"
          />
          <span className="max-w-[110px] truncate font-medium">
            {trader.trader_name}
          </span>
          <span className="text-[10px]">
            {t('workspace.chart.noData', language)} · {reason}
          </span>
        </div>
      )
    }

    return (
      <button
        key={trader.trader_id}
        type="button"
        aria-pressed={!isHidden}
        onClick={() => toggleTrader(trader.trader_id)}
        className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-3 py-1.5 text-xs transition-colors ${
          isHidden
            ? 'border-border bg-muted text-muted-foreground'
            : 'border-border bg-card text-card-foreground shadow-2xs hover:bg-accent/50'
        }`}
      >
        <span
          className="h-2 w-2 shrink-0 rounded-full"
          style={{
            background: color,
            opacity: isHidden ? 0.45 : 1,
          }}
          aria-hidden="true"
        />
        <span
          className={`max-w-[120px] truncate font-semibold ${
            isHidden ? 'line-through' : ''
          }`}
        >
          {trader.trader_name}
        </span>
        <span
          className="font-mono font-semibold"
          style={{
            color: isHidden ? '#707e92' : netToneColor(series?.net),
          }}
        >
          {formatUsdt(series?.net, t('workspace.summary.unknown', language))}
        </span>
        {showReturn ? (
          <span className="font-mono text-[10px] text-muted-foreground">
            {t('workspace.summary.returnRate', language, {
              value: (series!.return! * 100).toFixed(2),
            })}
          </span>
        ) : null}
        {series?.gaps?.length ? (
          <span
            className="text-[10px] font-semibold text-foreground"
            title={series.gaps.map((gap) => gap.message || gap.code).join(', ')}
          >
            {t(
              series.gaps.length === 1
                ? 'workspace.summary.gapCountOne'
                : 'workspace.summary.gapCount',
              language,
              {
                count: series.gaps.length,
              }
            )}
          </span>
        ) : null}
      </button>
    )
  }

  return (
    <div className="space-y-3">
      {rangeControls}

      <div className="relative" ref={pickerRef}>
        {/* Hidden single-row measurement strip decides when names overflow */}
        <div
          ref={legendMeasureRef}
          aria-hidden="true"
          className="pointer-events-none invisible absolute left-0 right-0 top-0 flex flex-nowrap gap-2 overflow-hidden whitespace-nowrap"
        >
          {traders.map((trader) => (
            <span
              key={trader.trader_id}
              className="inline-flex shrink-0 items-center gap-1.5 rounded-full px-3 py-1.5 text-xs"
            >
              <span className="h-2 w-2" />
              <span className="font-semibold">{trader.trader_name}</span>
              <span className="font-mono">+000.00 USDT</span>
            </span>
          ))}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2">
          {isCompactMode ? (
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="chart-legend-picker-trigger"
                aria-expanded={pickerOpen}
                onClick={() => setPickerOpen((prev) => !prev)}
                className="h-auto border-border bg-card px-3 py-1.5 text-xs font-semibold text-card-foreground hover:bg-accent/50"
              >
                <span>{t('workspace.chart.pickerLabel', language)}</span>
                <span className="rounded bg-accent px-1.5 py-0.5 font-mono text-[11px] text-accent-foreground">
                  {visiblePlottableCount}/{traders.length}
                </span>
                <ChevronDown className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
              </Button>
              {hiddenTraderIds.size > 0 && !allDataCurvesHidden ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={restoreAll}
                  className="h-auto border-border bg-card px-2.5 py-1.5 text-xs font-medium text-primary hover:bg-accent"
                >
                  {t('workspace.chart.restoreAll', language)}
                </Button>
              ) : null}
            </div>
          ) : (
            <div className="flex flex-wrap items-center gap-2">
              {traders.map((trader) => renderLegendChip(trader))}
              {hiddenTraderIds.size > 0 && !allDataCurvesHidden ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={restoreAll}
                  className="h-auto rounded-full border-primary/30 bg-accent px-3 py-1.5 text-xs font-semibold text-accent-foreground hover:bg-accent/80"
                >
                  {t('workspace.chart.restoreAll', language)}
                </Button>
              ) : null}
            </div>
          )}
        </div>

        {isCompactMode && pickerOpen ? (
          <div
            data-testid="chart-legend-picker-popover"
            className="absolute left-0 top-full z-30 mt-2 w-[min(340px,calc(100vw-2rem))] rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-lg"
          >
            <div className="relative mb-2">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 z-10 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
              <Input
                type="text"
                value={searchQuery}
                onChange={(event) => setSearchQuery(event.target.value)}
                placeholder={t('workspace.chart.searchPlaceholder', language)}
                className="h-8 rounded-md border-border bg-card py-1.5 pl-8 pr-2.5 text-xs text-foreground placeholder:text-muted-foreground"
              />
            </div>
            <div className="mb-2 flex items-center justify-between gap-2 text-xs">
              <Button
                type="button"
                variant="link"
                size="sm"
                onClick={restoreAll}
                className="h-auto p-0 font-semibold text-primary hover:underline"
              >
                {t('workspace.chart.restoreAll', language)}
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={hideAll}
                className="h-auto px-1.5 py-0.5 font-medium text-muted-foreground hover:text-foreground"
              >
                {t('workspace.chart.hideAll', language)}
              </Button>
            </div>
            <div className="max-h-64 space-y-1 overflow-y-auto">
              {filteredTraders.length === 0 ? (
                <div className="py-4 text-center text-xs text-muted-foreground">
                  {t('workspace.chart.noSearchMatch', language)}
                </div>
              ) : (
                filteredTraders.map((trader) => {
                  const series = seriesById.get(trader.trader_id)
                  const hasPoints = hasSeriesPoints(series)
                  const isHidden = hiddenTraderIds.has(trader.trader_id)
                  const color = getTraderColor(traders, trader.trader_id)
                  const showReturn =
                    series?.return !== undefined &&
                    series?.return !== null &&
                    Number.isFinite(series.return)
                  if (!hasPoints) {
                    const reason = noDataReason(series, language)
                    return (
                      <div
                        key={trader.trader_id}
                        data-testid={`chart-legend-nodata-${trader.trader_id}`}
                        className="flex items-center justify-between gap-2 rounded-lg bg-muted px-2.5 py-2 text-xs text-muted-foreground"
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            className="h-2.5 w-2.5 shrink-0 rounded-full opacity-60"
                            style={{ background: color }}
                            aria-hidden="true"
                          />
                          <div className="min-w-0">
                            <div className="truncate font-medium">
                              {trader.trader_name}
                            </div>
                            <div className="truncate text-[10px]">
                              {t('workspace.chart.noData', language)} · {reason}
                            </div>
                          </div>
                        </div>
                      </div>
                    )
                  }
                  const checked = !isHidden
                  return (
                    <label
                      key={trader.trader_id}
                      className="flex cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-xs transition-colors hover:bg-accent/60"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => toggleTrader(trader.trader_id)}
                          className="sr-only"
                        />
                        <span
                          className={`flex h-4 w-4 shrink-0 items-center justify-center rounded border ${
                            checked
                              ? 'border-primary bg-primary text-primary-foreground'
                              : 'border-border bg-card'
                          }`}
                          aria-hidden="true"
                        >
                          {checked ? <Check className="h-3 w-3" aria-hidden="true" /> : null}
                        </span>
                        <span
                          className="h-2.5 w-2.5 shrink-0 rounded-full"
                          style={{ background: color }}
                          aria-hidden="true"
                        />
                        <span className="truncate font-semibold text-foreground">
                          {trader.trader_name}
                        </span>
                      </div>
                      <div className="shrink-0 text-right font-mono">
                        <div
                          className="text-[11px] font-semibold"
                          style={{
                            color: netToneColor(series?.net),
                          }}
                        >
                          {formatUsdt(
                            series?.net,
                            t('workspace.summary.unknown', language)
                          )}
                        </div>
                        {showReturn ? (
                          <div className="text-[10px] text-muted-foreground">
                            {t('workspace.summary.returnRate', language, {
                              value: (series!.return! * 100).toFixed(2),
                            })}
                          </div>
                        ) : null}
                      </div>
                    </label>
                  )
                })
              )}
            </div>
          </div>
        ) : null}
      </div>

      {allPointCount === 0 ? (
        <div className="flex flex-col items-center justify-center rounded-lg bg-muted py-16 text-foreground">
          <div className="mb-4 flex h-16 w-16 items-center justify-center rounded-2xl bg-accent">
            <BarChart3 className="h-8 w-8 text-primary" aria-hidden="true" />
          </div>
          <div className="mb-1 text-base font-bold text-foreground">
            {t('noHistoricalData', language)}
          </div>
          <div className="max-w-xs text-center text-xs text-muted-foreground">
            {t('dataWillAppear', language)}
          </div>
        </div>
      ) : allDataCurvesHidden ? (
        <div className="flex flex-col items-center justify-center rounded-lg border border-dashed border-border bg-muted py-20 text-center text-foreground">
          <EyeOff className="mb-3 h-8 w-8 text-muted-foreground" aria-hidden="true" />
          <div className="text-sm font-semibold text-foreground">
            {t('workspace.chart.allHiddenTitle', language)}
          </div>
          <p className="mt-1 text-xs text-muted-foreground">
            {t('workspace.chart.allHiddenHint', language)}
          </p>
          <Button
            type="button"
            onClick={restoreAll}
            size="sm"
            className="mt-4 bg-primary text-xs text-primary-foreground hover:bg-primary/90"
          >
            {t('workspace.chart.restoreAll', language)}
          </Button>
        </div>
      ) : (
        <div className="relative overflow-hidden rounded-lg border border-border bg-card">
          <ResponsiveContainer width="100%" height={400}>
            <ComposedChart
              data={chartData}
              margin={{ top: 20, right: 20, left: 12, bottom: 20 }}
            >
              <CartesianGrid
                strokeDasharray="3 3"
                stroke="rgba(25,36,52, 0.10)"
                vertical={false}
              />
              <XAxis
                dataKey="ts"
                type="number"
                scale="time"
                domain={xDomain}
                stroke="rgba(25,36,52, 0.14)"
                tick={{ fill: '#707e92', fontSize: 10 }}
                tickLine={false}
                axisLine={{ stroke: 'rgba(25,36,52, 0.14)' }}
                tickFormatter={(value: number) =>
                  formatChartTime(new Date(value).toISOString(), selectedHours)
                }
                minTickGap={28}
              />
              <YAxis
                domain={yDomain}
                stroke="rgba(25,36,52, 0.14)"
                tick={{ fill: '#707e92', fontSize: 10 }}
                tickLine={false}
                axisLine={false}
                tickFormatter={(value: number) =>
                  `${value >= 0 ? '+' : ''}${Number(value).toFixed(2)}`
                }
                width={72}
              />
              <Tooltip
                content={({ active, payload, label }) => {
                  if (!active) return null
                  const rawTs =
                    typeof label === 'number'
                      ? label
                      : Number(
                          payload?.[0]?.payload?.ts ??
                            Date.parse(
                              String(payload?.[0]?.payload?.timestamp ?? '')
                            )
                        )
                  if (!Number.isFinite(rawTs)) return null
                  const row =
                    rowsByTs.get(rawTs) ??
                    (payload?.[0]?.payload as ChartRow | undefined)
                  if (!row) return null
                  const present = chartLines.filter(
                    (line) => row[line.key] !== undefined
                  )
                  if (present.length === 0) return null
                  return (
                    <div className="rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-lg">
                      <div className="mb-2 text-xs font-semibold text-foreground">
                        {formatRangeTimestamp(row.timestamp)}
                      </div>
                      <div className="space-y-1">
                        {present.map((line) => {
                          const value = Number(row[line.key])
                          return (
                            <div
                              key={line.key}
                              className="flex items-center justify-between gap-4 text-xs"
                            >
                              <span className="flex items-center gap-1.5">
                                <span
                                  className="h-2 w-2 rounded-full"
                                  style={{ background: line.color }}
                                />
                                <span>{line.traderName}</span>
                                {line.accountLabel ? (
                                  <span className="text-[10px] text-muted-foreground">
                                    · {line.accountLabel}
                                  </span>
                                ) : null}
                              </span>
                              <span
                                className="font-mono font-semibold"
                                style={{
                                  color: value >= 0 ? '#2E8B57' : '#D6433A',
                                }}
                              >
                                {formatUsdt(
                                  value.toFixed(6),
                                  t('workspace.summary.unknown', language)
                                )}
                              </span>
                            </div>
                          )
                        })}
                      </div>
                    </div>
                  )
                }}
              />
              <ReferenceLine
                y={0}
                stroke="rgba(25,36,52, 0.2)"
                strokeDasharray="8 4"
                strokeWidth={1}
              />
              {/* Pass each segment's own point array so another trader's
                  unaligned timestamps never punch holes into a continuous line. */}
              {chartLines.map((line) => (
                <Line
                  key={line.key}
                  data={line.points}
                  type="monotone"
                  dataKey="value"
                  stroke={line.color}
                  strokeWidth={2}
                  isAnimationActive={false}
                  dot={line.points.length <= 2 ? { r: 3 } : false}
                  activeDot={{ r: 5, stroke: '#f6f8fc', strokeWidth: 2 }}
                  name={line.traderName}
                  connectNulls={false}
                />
              ))}
            </ComposedChart>
          </ResponsiveContainer>
          <div className="border-t border-border px-3 py-1.5 text-[11px] text-muted-foreground">
            {t('workspace.chart.segmentSplitNote', language)}
          </div>
        </div>
      )}
    </div>
  )
}
