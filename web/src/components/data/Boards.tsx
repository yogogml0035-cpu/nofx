import type { ReactNode } from 'react'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import type { MarketSymbol } from '../../lib/api/data'
import {
  formatCompactNumber,
  formatFundingRate,
} from './boardUtils'
import { BoardTable } from './BoardTable'

function ChangeCell({ pct }: { pct: number | undefined }) {
  if (pct === undefined) return '—'
  return (
    <span
      className={`font-semibold ${pct >= 0 ? 'text-nofx-success' : 'text-nofx-danger'}`}
    >
      {`${pct >= 0 ? '+' : ''}${pct.toFixed(2)}%`}
    </span>
  )
}

function RateCell({ rate }: { rate: number | undefined }) {
  const text = formatFundingRate(rate)
  if (!rate) return text
  return (
    <span
      className={`font-semibold ${rate > 0 ? 'text-nofx-success' : 'text-nofx-danger'}`}
    >
      {text}
    </span>
  )
}

export type ChangeBoardMode = 'gainers' | 'losers'
export type FundingBoardMode = 'positive' | 'negative'

// ===== 涨跌幅榜（调用方提供最终顺序；详情接口已在服务端排序并截断）=====
export function ChangeBoard({
  symbols,
  loading,
  error,
  lastSuccessAt,
  mode,
  actions,
  scrollable = true,
}: {
  symbols?: MarketSymbol[]
  loading: boolean
  error: string | null
  lastSuccessAt: Date | null
  mode: ChangeBoardMode
  actions?: ReactNode
  scrollable?: boolean
}) {
  const { language } = useLanguage()

  const rows = (symbols ?? []).map((s) => ({
    symbol: s.display || s.symbol,
    price: s.mark_price
      ? s.mark_price.toLocaleString(undefined, { maximumFractionDigits: 6 })
      : '—',
    change: <ChangeCell pct={s.change_24h_pct} />,
    volume: formatCompactNumber(s.volume_24h),
  }))

  return (
    <BoardTable
      title={
        mode === 'gainers'
          ? t('dataPage.gainersTop20', language)
          : t('dataPage.losersTop20', language)
      }
      loading={loading}
      error={error}
      lastSuccessAt={lastSuccessAt}
      actions={actions}
      scrollable={scrollable}
      help={{
        desc: t('dataPage.helpChangesDesc', language),
        signal: t('dataPage.helpChangesSignal', language),
      }}
      columns={[
        { key: 'symbol', label: t('dataPage.symbol', language) },
        {
          key: 'price',
          label: t('dataPage.lastPrice', language),
          align: 'right',
        },
        { key: 'change', label: '24h', align: 'right' },
        {
          key: 'volume',
          label: t('dataPage.volume', language),
          align: 'right',
        },
      ]}
      rows={rows}
      emptyText={t('dataPage.noSymbolData', language)}
    />
  )
}

// ===== 成交额榜（调用方提供最终顺序）=====
export function VolumeBoard({
  symbols,
  loading,
  error,
  lastSuccessAt,
  scrollable = true,
}: {
  symbols?: MarketSymbol[]
  loading: boolean
  error: string | null
  lastSuccessAt: Date | null
  scrollable?: boolean
}) {
  const { language } = useLanguage()

  const rows = (symbols ?? []).map((s) => ({
    symbol: s.display || s.symbol,
    price: s.mark_price
      ? s.mark_price.toLocaleString(undefined, { maximumFractionDigits: 6 })
      : '—',
    volume: formatCompactNumber(s.volume_24h),
    change: <ChangeCell pct={s.change_24h_pct} />,
  }))

  return (
    <BoardTable
      title={t('dataPage.volumeTop20', language)}
      loading={loading}
      error={error}
      lastSuccessAt={lastSuccessAt}
      scrollable={scrollable}
      help={{
        desc: t('dataPage.helpVolumeDesc', language),
        signal: t('dataPage.helpVolumeSignal', language),
      }}
      columns={[
        { key: 'symbol', label: t('dataPage.symbol', language) },
        {
          key: 'price',
          label: t('dataPage.lastPrice', language),
          align: 'right',
        },
        {
          key: 'volume',
          label: '24h ' + t('dataPage.volume', language),
          align: 'right',
        },
        { key: 'change', label: '24h', align: 'right' },
      ]}
      rows={rows}
      emptyText={t('dataPage.noSymbolData', language)}
    />
  )
}

// ===== 资金费率榜（调用方提供已过滤、已排序的最终顺序）=====
export function FundingBoard({
  symbols,
  loading,
  error,
  lastSuccessAt,
  mode,
  actions,
  scrollable = true,
}: {
  symbols?: MarketSymbol[]
  loading: boolean
  error: string | null
  lastSuccessAt: Date | null
  mode: FundingBoardMode
  actions?: ReactNode
  scrollable?: boolean
}) {
  const { language } = useLanguage()

  const rows = (symbols ?? []).map((s) => ({
    symbol: s.display || s.symbol,
    rate: <RateCell rate={s.funding_rate} />,
    price: s.mark_price
      ? s.mark_price.toLocaleString(undefined, { maximumFractionDigits: 6 })
      : '—',
  }))

  return (
    <BoardTable
      title={
        mode === 'positive'
          ? t('dataPage.fundingPositiveTop20', language)
          : t('dataPage.fundingNegativeTop20', language)
      }
      loading={loading}
      error={error}
      lastSuccessAt={lastSuccessAt}
      actions={actions}
      scrollable={scrollable}
      help={{
        desc: t('dataPage.helpFundingDesc', language),
        signal: t('dataPage.helpFundingSignal', language),
      }}
      columns={[
        { key: 'symbol', label: t('dataPage.symbol', language) },
        {
          key: 'rate',
          label: t('dataPage.fundingPer8h', language),
          align: 'right',
        },
        {
          key: 'price',
          label: t('dataPage.lastPrice', language),
          align: 'right',
        },
      ]}
      rows={rows}
      emptyText={t('dataPage.noRateInDirection', language)}
    />
  )
}
