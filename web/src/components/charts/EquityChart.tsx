import {
  LineChart,
  Line,
  XAxis,
  YAxis,
  CartesianGrid,
  Tooltip,
  ResponsiveContainer,
  ReferenceLine,
} from 'recharts'
import useSWR from 'swr'
import { api } from '../../lib/api'
import { useLanguage } from '../../contexts/LanguageContext'
import { useAuth } from '../../contexts/AuthContext'
import { t } from '../../i18n/translations'
import {
  AlertTriangle,
  BarChart3,
  TrendingUp as ArrowUp,
  TrendingDown as ArrowDown,
} from 'lucide-react'
import type { WorkspaceEquityHistoryBatchResponse } from '../../types'

interface EquityChartProps {
  traderId?: string
  embedded?: boolean // 嵌入模式（不显示外层卡片）
}

type ChartRow = {
  timestamp: string
  time: string
} & Record<string, string | number | undefined>

export function EquityChart({ traderId, embedded = false }: EquityChartProps) {
  const { language } = useLanguage()
  const { user, token } = useAuth()

  const {
    data: batch,
    error,
    isLoading,
  } = useSWR<WorkspaceEquityHistoryBatchResponse>(
    user && token && traderId ? `equity-history-${traderId}` : null,
    () => api.getWorkspaceEquityHistoryBatch([traderId!], 0),
    {
      refreshInterval: 30000, // 30秒刷新（历史数据更新频率较低）
      revalidateOnFocus: false,
      dedupingInterval: 20000,
    }
  )

  const { data: account } = useSWR(
    user && token && traderId ? `account-${traderId}` : null,
    () => api.getAccount(traderId, true),
    {
      refreshInterval: 15000, // 15秒刷新（配合后端缓存）
      revalidateOnFocus: false,
      dedupingInterval: 10000,
    }
  )

  const series = traderId ? batch?.traders?.[traderId] : undefined
  const segments = series?.segments ?? []
  const rows = new Map<string, ChartRow>()
  const segmentKeys: string[] = []
  segments.forEach((segment, segmentIndex) => {
    const key = `segment_${segmentIndex}`
    segmentKeys.push(key)
    segment.points.forEach((point) => {
      const date = new Date(point.timestamp)
      const value = Number(point.net)
      if (Number.isNaN(date.getTime()) || !Number.isFinite(value)) return
      const timestamp = date.toISOString()
      let row = rows.get(timestamp)
      if (!row) {
        row = {
          timestamp,
          time: date.toLocaleString('zh-CN', {
            month: '2-digit',
            day: '2-digit',
            hour: '2-digit',
            minute: '2-digit',
          }),
        }
        rows.set(timestamp, row)
      }
      row[key] = value
    })
  })
  const chartData = Array.from(rows.values()).sort(
    (a, b) => Date.parse(a.timestamp) - Date.parse(b.timestamp)
  )
  const pointCount = segments.reduce(
    (total, segment) => total + segment.points.length,
    0
  )

  const equityText =
    typeof account?.total_equity === 'number' &&
    Number.isFinite(account.total_equity)
      ? account.total_equity.toFixed(2)
      : '--'
  const returnPct =
    typeof series?.return === 'number' && Number.isFinite(series.return)
      ? series.return * 100
      : null

  const cardClass =
    'rounded-lg border border-border bg-card text-card-foreground'

  // Loading state - show skeleton
  if (isLoading) {
    return (
      <div
        className={
          embedded
            ? 'flex h-full min-h-0 flex-col p-6'
            : `${cardClass} p-6`
        }
      >
        {!embedded && (
          <h3 className="mb-6 text-lg font-semibold text-card-foreground">
            {t('accountEquityCurve', language)}
          </h3>
        )}
        <div
          className={
            embedded ? 'flex-1 min-h-0' : undefined
          }
        >
          <div
            className={
              embedded
                ? 'animate-pulse rounded bg-muted h-full min-h-64 w-full'
                : 'animate-pulse rounded bg-muted h-64 w-full'
            }
          ></div>
        </div>
      </div>
    )
  }

  if (error) {
    return (
      <div
        className={
          embedded
            ? 'flex h-full min-h-0 items-center justify-center p-6'
            : `${cardClass} p-6`
        }
      >
        <div
          role="alert"
          className="flex items-center gap-3 rounded-md border border-border bg-muted p-4 text-foreground"
        >
          <AlertTriangle className="h-5 w-5 shrink-0" aria-hidden="true" />
          <div className="font-semibold text-sm">
            {t('loadingError', language)}
          </div>
        </div>
      </div>
    )
  }

  if (chartData.length === 0) {
    return (
      <div
        className={
          embedded
            ? 'flex h-full min-h-0 flex-col items-center justify-center p-6'
            : `${cardClass} p-6`
        }
      >
        {!embedded && (
          <h3 className="mb-6 text-lg font-semibold text-card-foreground">
            {t('accountEquityCurve', language)}
          </h3>
        )}
        <div className="py-16 text-center text-muted-foreground">
          <div className="mb-4 flex justify-center opacity-50">
            <BarChart3 className="h-16 w-16" aria-hidden="true" />
          </div>
          <div className="text-lg font-semibold mb-2">
            {t('noHistoricalData', language)}
          </div>
          <div className="text-sm">{t('dataWillAppear', language)}</div>
        </div>
      </div>
    )
  }

  const rawNet = series?.net
  const parsedNet = rawNet == null ? null : Number(rawNet)
  const currentNet =
    parsedNet !== null && Number.isFinite(parsedNet) ? parsedNet : null
  const isProfit = currentNet === null || currentNet >= 0

  // 计算Y轴范围
  const calculateYDomain = () => {
    const values = chartData.flatMap((row) =>
      segmentKeys
        .map((key) => row[key])
        .filter((value): value is number => typeof value === 'number')
    )
    const minVal = Math.min(0, ...values)
    const maxVal = Math.max(0, ...values)
    const range = maxVal - minVal
    const padding = Math.max(range * 0.15, range === 0 ? 1 : range * 0.05)
    return [Math.floor(minVal - padding), Math.ceil(maxVal + padding)]
  }

  // 自定义Tooltip - Binance Style
  const CustomTooltip = ({ active, payload }: any) => {
    if (!active || !payload?.length) return null
    const data = payload[0].payload as ChartRow
    const present = segmentKeys
      .map((key) => data[key])
      .filter((value): value is number => typeof value === 'number')
    if (present.length === 0) return null
    return (
      <div
        className="rounded p-3 shadow-xl"
        style={{
          background: '#ffffff',
          border: '1px solid rgba(25,36,52, 0.14)',
        }}
      >
        <div className="mb-1 text-xs text-muted-foreground">
          {new Date(data.timestamp).toLocaleString()}
        </div>
        <div className="mono text-sm font-bold text-foreground">
          {present[present.length - 1] >= 0 ? '+' : ''}
          {present[present.length - 1].toFixed(2)} USDT
        </div>
      </div>
    )
  }

  const yDomain = calculateYDomain()
  const yDecimals = yDomain[1] - yDomain[0] <= 6 ? 1 : 0

  return (
    <div
      className={
        embedded
          ? 'flex h-full min-h-0 flex-col p-3 sm:p-5'
          : `${cardClass} p-3 sm:p-5`
      }
    >
      {/* Header */}
      <div className="flex shrink-0 flex-col gap-3 sm:flex-row sm:items-center sm:justify-between mb-4">
        <div className="flex-1">
          {!embedded && (
            <h3 className="mb-2 text-base font-bold text-card-foreground sm:text-lg">
              {t('accountEquityCurve', language)}
            </h3>
          )}
          <div className="flex flex-col sm:flex-row sm:items-baseline gap-2 sm:gap-4">
            <span className="mono text-2xl font-bold text-foreground sm:text-3xl">
              <span data-testid="equity-total-value">{equityText}</span>
              <span className="ml-1 text-base text-muted-foreground sm:text-lg">
                USDT
              </span>
            </span>
            <div className="flex items-center gap-2 flex-wrap">
              <span
                className="mono flex items-center gap-1 rounded border border-border px-2 py-1 text-sm font-bold text-foreground sm:px-3 sm:text-lg"
                style={{
                  background: isProfit
                    ? 'rgba(46, 139, 87, 0.1)'
                    : 'rgba(214, 67, 58, 0.1)',
                }}
              >
                {isProfit ? (
                  <ArrowUp className="h-4 w-4" aria-hidden="true" />
                ) : (
                  <ArrowDown className="h-4 w-4" aria-hidden="true" />
                )}
                {currentNet === null
                  ? '--'
                  : `${isProfit ? '+' : ''}${currentNet.toFixed(2)} USDT`}
              </span>
              {returnPct !== null ? (
                <span className="mono text-xs text-muted-foreground sm:text-sm">
                  ({returnPct >= 0 ? '+' : ''}
                  {returnPct.toFixed(2)}%)
                </span>
              ) : null}
            </div>
          </div>
        </div>
      </div>

      {/* Chart */}
      <div
        className={
          embedded
            ? 'my-2 h-[220px] lg:h-auto lg:min-h-[220px] lg:flex-1 overflow-hidden rounded-lg relative'
            : 'my-2 overflow-hidden rounded-lg relative'
        }
      >
        {/* NOFX Watermark */}
        <div className="pointer-events-none absolute right-[15px] top-[15px] z-10 font-mono text-xl font-bold text-primary/15">
          NOFX
        </div>
        <ResponsiveContainer width="100%" height={embedded ? '100%' : 280}>
          <LineChart
            data={chartData}
            margin={{ top: 10, right: 20, left: 5, bottom: 30 }}
          >
            <CartesianGrid
              strokeDasharray="3 3"
              stroke="rgba(25,36,52, 0.14)"
            />
            <XAxis
              dataKey="time"
              stroke="#707e92"
              tick={{ fill: '#707e92', fontSize: 11 }}
              tickLine={{ stroke: 'rgba(25,36,52, 0.14)' }}
              interval={Math.floor(chartData.length / 10)}
              angle={-15}
              textAnchor="end"
              height={60}
            />
            <YAxis
              stroke="#707e92"
              tick={{ fill: '#707e92', fontSize: 12 }}
              tickLine={{ stroke: 'rgba(25,36,52, 0.14)' }}
              domain={yDomain}
              tickFormatter={(value) => `$${Number(value).toFixed(yDecimals)}`}
            />
            <Tooltip content={<CustomTooltip />} />
            <ReferenceLine
              y={0}
              stroke="rgba(25,36,52, 0.2)"
              strokeDasharray="3 3"
              label={{
                value: '0',
                position: 'insideTopRight',
                fill: '#707e92',
                fontSize: 12,
              }}
            />
            {segmentKeys.map((key) => (
              <Line
                key={key}
                type="monotone"
                dataKey={key}
                stroke="#295be8"
                strokeWidth={3}
                dot={
                  pointCount > 50 ? false : { fill: '#295be8', r: 3 }
                }
                activeDot={{
                  r: 6,
                  fill: '#295be8',
                  stroke: '#f6f8fc',
                  strokeWidth: 2,
                }}
                connectNulls={false}
              />
            ))}
          </LineChart>
        </ResponsiveContainer>
      </div>

      {/* Footer Stats */}
      <div
        className="mt-3 shrink-0 grid grid-cols-2 sm:grid-cols-4 gap-2 sm:gap-3 pt-3"
        style={{ borderTop: '1px solid rgba(25,36,52, 0.14)' }}
      >
        <div className="rounded bg-muted p-2">
          <div className="mb-1 text-xs text-muted-foreground">
            {t('totalPnL', language)}
          </div>
          <div className="mono text-xs font-bold text-foreground sm:text-sm">
            {currentNet === null
              ? '--'
              : `${isProfit ? '+' : ''}${currentNet.toFixed(2)} USDT`}
          </div>
        </div>
        <div className="rounded bg-muted p-2">
          <div className="mb-1 text-xs text-muted-foreground">
            {t('currentEquity', language)}
          </div>
          <div className="mono text-xs font-bold text-foreground sm:text-sm">
            {equityText} {equityText !== '--' ? 'USDT' : ''}
          </div>
        </div>
        <div className="rounded bg-muted p-2">
          <div className="mb-1 text-xs text-muted-foreground">
            {t('historicalCycles', language)}
          </div>
          <div className="mono text-xs font-bold text-foreground sm:text-sm">
            {pointCount} {t('cycles', language)}
          </div>
        </div>
        <div className="rounded bg-muted p-2">
          <div className="mb-1 text-xs text-muted-foreground">
            {t('displayRange', language)}
          </div>
          <div className="mono text-xs font-bold text-foreground sm:text-sm">
            {t('allData', language)}
          </div>
        </div>
      </div>
    </div>
  )
}
