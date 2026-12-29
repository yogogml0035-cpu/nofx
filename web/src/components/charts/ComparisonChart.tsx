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
import { BarChart3, TrendingUp } from 'lucide-react'
import { api } from '../../lib/api'
import { getTraderColor } from '../../utils/traderColors'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import type { WorkspaceTraderContributionSeries } from '../../types'

const TIME_PERIODS = [
  { key: '1d', hours: 24 },
  { key: '3d', hours: 72 },
  { key: '7d', hours: 168 },
  { key: '30d', hours: 720 },
  { key: 'all', hours: 0 },
] as const

interface ComparisonChartProps {
  traders: Array<{ trader_id: string; trader_name: string }>
}

interface ChartLine {
  key: string
  traderId: string
  traderName: string
  color: string
}

type ChartRow = {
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

function formatUsdt(raw: string | null | undefined, unknownLabel: string) {
  if (raw === null || raw === undefined || raw === '') return unknownLabel
  const value = Number(raw)
  if (!Number.isFinite(value)) return unknownLabel
  return `${value >= 0 ? '+' : ''}${value.toFixed(2)} USDT`
}

export function ComparisonChart({ traders }: ComparisonChartProps) {
  const { language } = useLanguage()
  const [selectedPeriod, setSelectedPeriod] = useState('7d')
  const selectedHours =
    TIME_PERIODS.find((period) => period.key === selectedPeriod)?.hours ?? 0
  const traderIds = useMemo(
    () => traders.map((trader) => trader.trader_id),
    [traders]
  )
  const tradersKey = useMemo(() => [...traderIds].sort().join(','), [traderIds])
  const cursorRef = useRef<{
    hours: number
    to?: string
    revision?: number
  }>({ hours: selectedHours })

  useEffect(() => {
    cursorRef.current = { hours: selectedHours }
  }, [selectedHours])

  const {
    data: batch,
    isLoading,
    error,
    mutate,
  } = useSWR(
    traders.length > 0
      ? `workspace-contributions-${tradersKey}-${selectedHours}`
      : null,
    async () => {
      const cursor =
        cursorRef.current.hours === selectedHours
          ? cursorRef.current
          : { hours: selectedHours }
      const data = await api.getWorkspaceEquityHistoryBatch(
        traderIds,
        selectedHours,
        cursor.to,
        cursor.revision
      )
      // A 409 is retried inside the API client with the complete new revision.
      // Save its cutoff/revision so the next refresh never sends an older one.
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

  const traderSeries = useMemo(
    () =>
      traders.map(
        (trader) => batch?.traders?.[trader.trader_id] as
          | WorkspaceTraderContributionSeries
          | undefined
      ),
    [batch, traders]
  )

  const { chartData, chartLines } = useMemo(() => {
    const rows = new Map<string, ChartRow>()
    const lines: ChartLine[] = []
    traderSeries.forEach((series, traderIndex) => {
      const trader = traders[traderIndex]
      if (!series) return
      series.segments.forEach((segment, segmentIndex) => {
        const dataKey = `${trader.trader_id}__segment_${segmentIndex}`
        lines.push({
          key: dataKey,
          traderId: trader.trader_id,
          traderName: trader.trader_name,
          color: getTraderColor(traders, trader.trader_id),
        })
        segment.points.forEach((point) => {
          const date = new Date(point.timestamp)
          if (Number.isNaN(date.getTime())) return
          const timestamp = date.toISOString()
          let row = rows.get(timestamp)
          if (!row) {
            row = {
              timestamp,
              time: formatChartTime(timestamp, selectedHours),
            }
            rows.set(timestamp, row)
          }
          row[dataKey] = Number(point.net)
        })
      })
    })
    return {
      chartData: Array.from(rows.values()).sort(
        (a, b) => Date.parse(a.timestamp) - Date.parse(b.timestamp)
      ),
      chartLines: lines,
    }
  }, [selectedHours, traderSeries, traders])

  if (isLoading) {
    return (
      <div className="flex flex-col items-center justify-center py-20">
        <div
          className="relative h-16 w-16 animate-spin rounded-full border-4 border-t-transparent"
          style={{ borderColor: '#295be8', borderTopColor: 'transparent' }}
        >
          <TrendingUp
            className="absolute left-1/2 top-1/2 h-6 w-6 -translate-x-1/2 -translate-y-1/2"
            style={{ color: '#295be8' }}
          />
        </div>
        <div
          className="mt-4 text-sm font-medium"
          style={{ color: '#707e92' }}
        >
          {t('loadingChartData', language) || 'Loading chart data...'}
        </div>
      </div>
    )
  }

  if (error) {
    return (
      <div className="flex flex-col items-center justify-center py-20 text-center">
        <div className="text-sm font-medium text-nofx-danger">
          {t('workspace.summary.loadFailed', language)}
        </div>
        <button
          type="button"
          className="mt-3 rounded-lg border border-[var(--line)] px-3 py-1.5 text-xs font-semibold"
          onClick={() => void mutate()}
        >
          {t('workspace.summary.retry', language)}
        </button>
      </div>
    )
  }

  if (chartData.length === 0) {
    return (
      <div className="flex flex-col items-center justify-center py-20">
        <div className="mb-4 flex h-20 w-20 items-center justify-center rounded-2xl bg-[rgba(41,91,232,0.1)]">
          <BarChart3
            className="h-10 w-10"
            style={{ color: '#295be8', opacity: 0.6 }}
          />
        </div>
        <div
          className="mb-2 text-lg font-bold"
          style={{ color: '#192434' }}
        >
          {t('noHistoricalData', language)}
        </div>
        <div
          className="max-w-xs text-center text-sm"
          style={{ color: '#707e92' }}
        >
          {t('dataWillAppear', language)}
        </div>
      </div>
    )
  }

  const latestByTrader = new Map(
    traders.map((trader, index) => [
      trader.trader_id,
      traderSeries[index],
    ])
  )

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-1">
          {TIME_PERIODS.map((period) => (
            <button
              key={period.key}
              type="button"
              onClick={() => setSelectedPeriod(period.key)}
              className="rounded-lg px-3 py-1.5 text-xs font-medium transition-all"
              style={{
                background:
                  selectedPeriod === period.key
                    ? 'rgba(41,91,232, 0.15)'
                    : 'rgba(25,36,52, 0.04)',
                color:
                  selectedPeriod === period.key ? '#295be8' : '#707e92',
                border: `1px solid ${
                  selectedPeriod === period.key
                    ? 'rgba(41,91,232, 0.4)'
                    : 'rgba(25,36,52, 0.14)'
                }`,
              }}
            >
              {t(`comparisonChart.${period.key}`, language)}
            </button>
          ))}
        </div>
        {batch && !batch.complete ? (
          <span className="text-[11px] font-medium text-amber-700">
            {t('workspace.summary.incomplete', language)}
          </span>
        ) : null}
      </div>

      <div className="flex flex-wrap gap-2">
        {traders.map((trader) => {
          const series = latestByTrader.get(trader.trader_id)
          return (
            <div
              key={trader.trader_id}
              className="flex items-center gap-2 rounded-full border border-[var(--line)] bg-white px-3 py-1.5 text-xs"
            >
              <span
                className="h-2 w-2 rounded-full"
                style={{
                  background: getTraderColor(traders, trader.trader_id),
                }}
              />
              <span className="max-w-[120px] truncate font-semibold">
                {trader.trader_name}
              </span>
              <span
                className="font-mono font-semibold"
                style={{
                  color:
                    series?.net && Number(series.net) >= 0
                      ? '#2E8B57'
                      : '#D6433A',
                }}
              >
                {formatUsdt(
                  series?.net,
                  t('workspace.summary.unknown', language)
                )}
              </span>
              {series?.return !== undefined ? (
                <span className="font-mono text-[10px] text-nofx-text-muted">
                  {t('workspace.summary.returnRate', language, {
                    value: (series.return * 100).toFixed(2),
                  })}
                </span>
              ) : null}
              {series?.gaps?.length ? (
                <span
                  className="text-[10px] font-semibold text-amber-700"
                  title={series.gaps
                    .map((gap) => gap.message || gap.code)
                    .join(', ')}
                >
                  {t('workspace.summary.gapCount', language, {
                    count: series.gaps.length,
                  })}
                </span>
              ) : null}
            </div>
          )
        })}
      </div>

      <div className="relative overflow-hidden rounded-xl bg-[#f6f8fc]">
        <ResponsiveContainer width="100%" height={420}>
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
              dataKey="time"
              stroke="rgba(25,36,52, 0.14)"
              tick={{ fill: '#707e92', fontSize: 10 }}
              tickLine={false}
              axisLine={{ stroke: 'rgba(25,36,52, 0.14)' }}
              interval={Math.max(Math.floor(chartData.length / 8), 1)}
            />
            <YAxis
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
              content={({ active, payload }) => {
                if (!active || !payload?.length) return null
                const row = payload[0].payload as ChartRow
                const present = chartLines.filter(
                  (line) => row[line.key] !== undefined
                )
                return (
                  <div className="rounded-lg border border-[var(--line)] bg-white/95 p-3 shadow-lg">
                    <div className="mb-2 text-xs font-semibold text-nofx-text-main">
                      {new Date(row.timestamp).toLocaleString()}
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
                              {line.traderName}
                            </span>
                            <span
                              className="font-mono font-semibold"
                              style={{
                                color:
                                  value >= 0 ? '#2E8B57' : '#D6433A',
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
            {chartLines.map((line) => (
              <Line
                key={line.key}
                type="monotone"
                dataKey={line.key}
                stroke={line.color}
                strokeWidth={2}
                dot={chartData.length <= 3 ? { r: 3 } : false}
                activeDot={{ r: 5, stroke: '#f6f8fc', strokeWidth: 2 }}
                name={line.traderName}
                connectNulls={false}
              />
            ))}
          </ComposedChart>
        </ResponsiveContainer>
      </div>

    </div>
  )
}
