import { useCallback, useRef, useState, type ReactNode } from 'react'
import { ChevronDown, ChevronRight, Globe2, RefreshCw } from 'lucide-react'
import {
  dataApi,
  type ExchangeReserves,
  type FearGreed,
  type HotTopic,
  type LiquidationHotspot,
  type MacroContext,
  type MarketOverview,
  type MarketSymbol,
  type MentionBurst,
  type NewsItem,
  type Sentiment,
} from '../../lib/api/data'
import { t, type Language } from '../../i18n/translations'
import {
  MARKET_REFERENCE_KEYS,
  type MarketReference,
  type MarketReferenceExtra,
  type MarketReferenceKey,
  type MarketReferenceStatus,
  type RankingItem,
} from '../../types'
import { ChangeBoard, FundingBoard, VolumeBoard } from '../data/Boards'
import {
  FearGreedCard,
  LiquidationCard,
  MarketOverviewCard,
  NewsList,
  SentimentCard,
} from '../data/DataCards'
import { formatCompactNumber, formatIsoTime } from '../data/boardUtils'

interface MarketContextEditorProps {
  config: MarketReferenceKey[]
  onChange: (next: MarketReferenceKey[]) => void
  disabled?: boolean
  language: Language
}

// 市场参考：整段默认折叠，展开后十二项固定顺序。勾选才写配置；展开、刷新、收起只读详情。
export function MarketContextEditor({
  config,
  onChange,
  disabled,
  language,
}: MarketContextEditorProps) {
  const [sectionOpen, setSectionOpen] = useState(false)
  const [expandedKey, setExpandedKey] = useState<MarketReferenceKey | null>(
    null
  )
  const [detail, setDetail] = useState<MarketReference | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const sequenceRef = useRef(0)

  const load = useCallback(
    async (key: MarketReferenceKey) => {
      const sequence = ++sequenceRef.current
      setLoading(true)
      setError(null)
      setDetail(null)
      try {
        const result = await dataApi.getMarketReference(key)
        if (sequence !== sequenceRef.current) return
        setDetail(result)
      } catch (err) {
        if (sequence !== sequenceRef.current) return
        setError(
          err instanceof Error
            ? err.message
            : t('strategy.reference.loadFailed', language)
        )
      } finally {
        if (sequence === sequenceRef.current) setLoading(false)
      }
    },
    [language]
  )

  const toggleExpand = (key: MarketReferenceKey) => {
    if (expandedKey === key) {
      sequenceRef.current += 1
      setExpandedKey(null)
      setDetail(null)
      setError(null)
      setLoading(false)
      return
    }
    setExpandedKey(key)
    void load(key)
  }

  const toggleSelected = (key: MarketReferenceKey) => {
    if (disabled) return
    const next = config.includes(key)
      ? config.filter((item) => item !== key)
      : [...config, key]
    onChange(MARKET_REFERENCE_KEYS.filter((item) => next.includes(item)))
  }

  return (
    <div className="overflow-hidden rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter">
      <button
        type="button"
        onClick={() => setSectionOpen((prev) => !prev)}
        aria-expanded={sectionOpen}
        className="flex w-full items-center justify-between px-4 py-3 text-left transition-colors hover:bg-[var(--panel-bg-hover)]"
      >
        <div className="flex items-center gap-2">
          <Globe2 className="h-4 w-4 text-nofx-gold" />
          <span className="text-sm font-medium text-nofx-text">
            {t('strategy.reference.title', language)}
          </span>
        </div>
        {sectionOpen ? (
          <ChevronDown className="h-4 w-4 text-nofx-text-muted" />
        ) : (
          <ChevronRight className="h-4 w-4 text-nofx-text-muted" />
        )}
      </button>

      {sectionOpen && (
        <div
          id="market-reference-body"
          className="border-t border-[rgba(25,36,52,0.08)] px-4 py-4"
        >
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
              <p className="min-w-0 flex-1 text-xs leading-5 text-nofx-text-muted">
                {t('strategy.reference.desc', language)}
              </p>
              <span className="shrink-0 rounded-full bg-nofx-gold/10 px-2.5 py-0.5 text-[11px] font-medium text-nofx-gold">
                {t('strategy.reference.selected', language)} {config.length}/12
              </span>
            </div>

            <div className="divide-y divide-[rgba(25,36,52,0.08)] overflow-hidden rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter">
              {MARKET_REFERENCE_KEYS.map((key) => {
                const selected = config.includes(key)
                const expanded = expandedKey === key
                const label = t(`strategy.reference.item.${key}`, language)
                return (
                  <div key={key}>
                    <div
                      className={`flex items-center gap-3 px-3 py-2.5 transition-colors ${
                        selected
                          ? 'bg-nofx-gold/5'
                          : 'hover:bg-[var(--panel-bg-hover)]'
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={selected}
                        disabled={disabled}
                        onChange={() => toggleSelected(key)}
                        aria-label={label}
                        className="h-4 w-4 shrink-0 accent-nofx-gold disabled:cursor-not-allowed disabled:opacity-50"
                      />
                      <button
                        type="button"
                        onClick={() => toggleExpand(key)}
                        aria-expanded={expanded}
                        aria-label={`${expanded ? t('strategy.reference.collapse', language) : t('strategy.reference.expand', language)} ${label}`}
                        className="flex min-w-0 flex-1 items-center justify-between gap-3 text-left"
                      >
                        <span className="min-w-0">
                          <span className="block text-sm font-medium leading-5 text-nofx-text">
                            {label}
                          </span>
                          <span className="mt-0.5 block text-xs leading-5 text-nofx-text-muted">
                            {t(`strategy.reference.itemDesc.${key}`, language)}
                          </span>
                        </span>
                        <ChevronDown
                          className={`h-4 w-4 shrink-0 text-nofx-text-muted transition-transform ${expanded ? 'rotate-180 text-nofx-gold' : ''}`}
                        />
                      </button>
                    </div>

                    {expanded && (
                      <div className="min-w-0 px-3 pb-2.5 sm:ml-7">
                        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                          <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-[11px] leading-4 text-nofx-text-muted">
                            <span className="break-all">
                              {t('strategy.reference.source', language)}:{' '}
                              {detail?.source ?? '—'}
                            </span>
                            <span>
                              {t('strategy.reference.asOf', language)}:{' '}
                              {formatAsOf(detail?.as_of, language)}
                            </span>
                          </div>
                          <div className="flex shrink-0 items-center gap-2">
                            <StatusBadge
                              status={detail?.status}
                              language={language}
                            />
                            <button
                              type="button"
                              onClick={() => void load(key)}
                              disabled={loading}
                              className="inline-flex items-center gap-1 rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter px-2.5 py-1 text-xs font-medium text-nofx-text transition-colors hover:border-nofx-gold/40 hover:text-nofx-gold disabled:cursor-not-allowed disabled:opacity-45"
                            >
                              <RefreshCw
                                className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`}
                              />
                              {loading
                                ? t('strategy.reference.loading', language)
                                : t('strategy.reference.refresh', language)}
                            </button>
                          </div>
                        </div>

                        {loading ? (
                          <div className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter py-8 text-center text-xs text-nofx-text-muted">
                            {t('strategy.reference.loading', language)}
                          </div>
                        ) : error ? (
                          <div className="rounded-lg border border-nofx-danger/20 bg-nofx-danger/5 py-4 text-center text-xs text-nofx-danger">
                            {error}
                          </div>
                        ) : detail ? (
                          <ReferenceDetail
                            detail={detail}
                            language={language}
                          />
                        ) : null}
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

function ReferenceDetail({
  detail,
  language,
}: {
  detail: MarketReference
  language: Language
}) {
  const failed = detail.status === 'failed'
  const error = failed
    ? detail.extras?.error?.error || t('strategy.reference.failed', language)
    : null
  const lastSuccessAt = asDate(detail.as_of)

  switch (detail.key) {
    case 'gainers':
    case 'losers':
      return (
        <ChangeBoard
          symbols={toSymbols(detail.items)}
          loading={false}
          error={error}
          lastSuccessAt={lastSuccessAt}
          mode={detail.key === 'gainers' ? 'gainers' : 'losers'}
        />
      )
    case 'turnover':
      return (
        <VolumeBoard
          symbols={toSymbols(detail.items)}
          loading={false}
          error={error}
          lastSuccessAt={lastSuccessAt}
        />
      )
    case 'funding_positive':
    case 'funding_negative':
      return (
        <FundingBoard
          symbols={toSymbols(detail.items)}
          loading={false}
          error={error}
          lastSuccessAt={lastSuccessAt}
          mode={detail.key === 'funding_positive' ? 'positive' : 'negative'}
        />
      )
    case 'liquidations':
      return (
        <LiquidationCard
          data={{
            window_seconds: 1800,
            window_start: '',
            hotspots: detail.items as LiquidationHotspot[],
            count: detail.items.length,
            updated_at: detail.as_of ?? undefined,
          }}
          loading={false}
          error={error}
          lastSuccessAt={lastSuccessAt}
        />
      )
    case 'overview':
      return (
        <div className="space-y-3">
          <MarketOverviewCard
            data={detail.items[0] as MarketOverview}
            loading={false}
            error={error}
            lastSuccessAt={lastSuccessAt}
          />
          <ExtraBlock
            extra={detail.extras?.macro_calendar}
            title={t('strategy.reference.macroCalendar', language)}
            language={language}
          >
            <MacroSummary
              item={detail.extras?.macro_calendar?.items?.[0] as MacroContext}
              language={language}
            />
          </ExtraBlock>
          <ExtraBlock
            extra={detail.extras?.btc_reserve}
            title={t('strategy.reference.btcReserve', language)}
            language={language}
          >
            <ReserveSummary
              item={detail.extras?.btc_reserve?.items?.[0] as ExchangeReserves}
              language={language}
            />
          </ExtraBlock>
        </div>
      )
    case 'fear_greed':
      return (
        <FearGreedCard
          data={detail.items[0] as FearGreed}
          loading={false}
          error={error}
          lastSuccessAt={lastSuccessAt}
        />
      )
    case 'btc_social':
      return (
        <div className="space-y-3">
          <SentimentCard
            data={detail.items[0] as Sentiment}
            loading={false}
            error={error}
            lastSuccessAt={lastSuccessAt}
          />
          <ExtraBlock
            extra={detail.extras?.hot_topics}
            title={t('strategy.reference.hotTopics', language)}
            language={language}
          >
            <HotTopicsList
              items={(detail.extras?.hot_topics?.items ?? []) as HotTopic[]}
              language={language}
            />
          </ExtraBlock>
          <ExtraBlock
            extra={detail.extras?.mention_burst}
            title={t('strategy.reference.mentionBurst', language)}
            language={language}
          >
            <MentionBurstSummary
              item={detail.extras?.mention_burst?.items?.[0] as MentionBurst}
              language={language}
            />
          </ExtraBlock>
        </div>
      )
    case 'btc_news':
    case 'market_announcements':
    case 'gate_announcements':
      return (
        <div className="data-card">
          <NewsList
            heading={t(`strategy.reference.item.${detail.key}`, language)}
            items={detail.items as NewsItem[]}
          />
        </div>
      )
    default:
      return null
  }
}

function ExtraBlock({
  extra,
  title,
  language,
  children,
}: {
  extra?: MarketReferenceExtra
  title: string
  language: Language
  children: ReactNode
}) {
  if (!extra) return null
  return (
    <div className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter p-3">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <span className="text-xs font-semibold text-nofx-text">{title}</span>
        <StatusBadge status={extra.status} language={language} />
        <span className="text-[11px] text-nofx-text-muted">
          {t('strategy.reference.asOf', language)}:{' '}
          {formatAsOf(extra.as_of, language)}
        </span>
      </div>
      {extra.status === 'failed' ? (
        <p className="text-xs text-nofx-danger">
          {extra.error || t('strategy.reference.extraFailed', language)}
        </p>
      ) : (
        children
      )}
    </div>
  )
}

function StatusBadge({
  status,
  language,
}: {
  status?: MarketReferenceStatus
  language: Language
}) {
  if (!status) return null
  const label = t(`strategy.reference.status.${status}`, language)
  const tone =
    status === 'ok'
      ? 'bg-nofx-success/10 text-nofx-success'
      : status === 'failed'
        ? 'bg-nofx-danger/10 text-nofx-danger'
        : 'bg-nofx-gold/10 text-nofx-gold'
  return (
    <span
      className={`inline-flex shrink-0 items-center rounded-full px-2 py-0.5 text-[10px] font-medium ${tone}`}
    >
      {label}
    </span>
  )
}

function MacroSummary({
  item,
  language,
}: {
  item?: MacroContext
  language: Language
}) {
  if (!item) {
    return (
      <p className="text-xs text-nofx-text-muted">
        {t('strategy.reference.noItems', language)}
      </p>
    )
  }
  return (
    <div className="space-y-1.5 text-xs text-nofx-text-muted">
      {item.snapshot_time && (
        <div>
          {t('strategy.reference.snapshotTime', language)}:{' '}
          {formatIsoTime(item.snapshot_time)}
        </div>
      )}
      {(item.upcoming_events ?? []).slice(0, 3).map((event) => (
        <div
          key={`${event.event_name}-${event.event_date}`}
          className="flex flex-wrap items-center gap-2"
        >
          <span className="font-medium text-nofx-text">{event.event_name}</span>
          <span>
            {event.event_date}
            {event.event_time ? ` ${event.event_time}` : ''}
          </span>
          {event.imminent && (
            <span className="rounded-sm bg-nofx-gold/10 px-1.5 py-0.5 text-[10px] font-semibold text-nofx-gold">
              {t('strategy.reference.imminent', language)}
            </span>
          )}
        </div>
      ))}
    </div>
  )
}

function ReserveSummary({
  item,
  language,
}: {
  item?: ExchangeReserves
  language: Language
}) {
  if (!item) {
    return (
      <p className="text-xs text-nofx-text-muted">
        {t('strategy.reference.noItems', language)}
      </p>
    )
  }
  return (
    <div className="grid grid-cols-2 gap-3 text-xs sm:grid-cols-4">
      <Stat
        label={t('strategy.reference.reserveAmount', language)}
        value={formatCompactNumber(item.reserve_amount)}
      />
      <Stat label="24h" value={formatPercent(item.change_24h_pct)} />
      <Stat label="7d" value={formatPercent(item.change_7d_pct)} />
      <Stat label="30d" value={formatPercent(item.change_30d_pct)} />
    </div>
  )
}

function HotTopicsList({
  items,
  language,
}: {
  items: HotTopic[]
  language: Language
}) {
  if (items.length === 0) {
    return (
      <p className="text-xs text-nofx-text-muted">
        {t('strategy.reference.noHotTopics', language)}
      </p>
    )
  }
  return (
    <ul className="space-y-2">
      {items.map((topic, index) => (
        <li
          key={`${topic.topic_key || topic.summary}-${index}`}
          className="text-xs"
        >
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium text-nofx-text">{topic.summary}</span>
            {topic.direction && (
              <span className="rounded-sm bg-nofx-bg-deeper px-1.5 py-0.5 text-[10px] text-nofx-text-muted">
                {topic.direction}
              </span>
            )}
          </div>
          <div className="mt-0.5 text-[11px] text-nofx-text-muted">
            {t('strategy.reference.influence', language)}:{' '}
            {topic.influence_score?.toFixed(2) ?? '—'}
            {topic.post_count
              ? ` · ${t('strategy.reference.posts', language)}: ${topic.post_count}`
              : ''}
          </div>
        </li>
      ))}
    </ul>
  )
}

function MentionBurstSummary({
  item,
  language,
}: {
  item?: MentionBurst
  language: Language
}) {
  if (!item) {
    return (
      <p className="text-xs text-nofx-text-muted">
        {t('strategy.reference.noItems', language)}
      </p>
    )
  }
  return (
    <div className="grid grid-cols-2 gap-3 text-xs sm:grid-cols-4">
      <Stat
        label={t('strategy.reference.currentMentions', language)}
        value={String(item.current_mentions)}
      />
      <Stat
        label={t('strategy.reference.previousMentions', language)}
        value={String(item.previous_mentions)}
      />
      <Stat
        label={t('strategy.reference.growthRate', language)}
        value={formatPercent(item.growth_rate * 100)}
      />
      <Stat
        label={t('strategy.reference.burst', language)}
        value={
          item.is_burst
            ? t('strategy.reference.yes', language)
            : t('strategy.reference.no', language)
        }
      />
    </div>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="text-[11px] text-nofx-text-muted">{label}</div>
      <div className="mt-0.5 font-mono text-sm text-nofx-text">{value}</div>
    </div>
  )
}

function toSymbols(items: unknown[]): MarketSymbol[] {
  return items.map((item) => {
    const row = item as RankingItem
    return {
      symbol: row.contract,
      display: row.contract,
      name: row.name,
      category: 'crypto',
      exchange: 'gate',
      change_24h_pct: row.change_24h_pct ?? undefined,
      mark_price: row.mark_price ?? undefined,
      volume_24h: row.volume_24h ?? undefined,
      funding_rate: row.funding_rate ?? undefined,
    }
  })
}

function asDate(iso: string | null): Date | null {
  if (!iso) return null
  const date = new Date(iso)
  return Number.isNaN(date.getTime()) ? null : date
}

function formatAsOf(
  iso: string | null | undefined,
  language: Language
): string {
  if (!iso) return t('strategy.reference.unknownTime', language)
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) {
    return t('strategy.reference.unknownTime', language)
  }
  return date.toLocaleString(language === 'zh' ? 'zh-CN' : 'en-US')
}

function formatPercent(value?: number): string {
  if (value === undefined || value === null || Number.isNaN(value)) return '—'
  return `${value >= 0 ? '+' : ''}${value.toFixed(2)}%`
}
