import { useEffect, useMemo, useState } from 'react'
import { api } from '../../lib/api'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import { formatMoment, formatSmallAmount } from './positionDisplay'
import type {
  AICharge,
  AIUsageAttempt,
  AIUsageResponse,
  AIUsageRecord,
} from '../../types'

interface ModelUsagePanelProps {
  traderId: string
}

// Item #31 / C2.1 R5：/api/ai-usage 的页面消费组件。
// 展示实际 usage、逐 attempt、费用与来源标签；provider 未返回用量时明确显示“未记录”，
// 不把 0 当成真实用量，也不把固定估价冒充 provider 账单。
export function ModelUsagePanel({ traderId }: ModelUsagePanelProps) {
  const { language } = useLanguage()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [data, setData] = useState<AIUsageResponse | null>(null)

  useEffect(() => {
    let active = true
    const load = async () => {
      try {
        setLoading(true)
        setError(null)
        const response = await api.getAIUsage(traderId, 50, 'all', true)
        if (active) setData(response)
      } catch (err) {
        if (active)
          setError(
            err instanceof Error ? err.message : t('modelUsage.error', language)
          )
      } finally {
        if (active) setLoading(false)
      }
    }
    if (traderId) load()
    return () => {
      active = false
    }
    // language only affects labels; data is trader-scoped.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [traderId])

  const summary = useMemo(() => {
    const records = data?.usage_records || []
    const attempts = data?.usage_attempts || []
    const unrecorded = records.filter((r) => !r.usage_present).length
    return {
      records: records.length,
      attempts: attempts.length,
      unrecorded,
      recorded: records.length - unrecorded,
      totalUSD: data?.charges_total_usd || 0,
      currency: data?.currency || 'USD',
      source: data?.charges_source || 'unavailable',
      charges: data?.charges || [],
    }
  }, [data])

  if (loading) {
    return (
      <div className="p-6 text-sm" style={{ color: '#848E9C' }}>
        {t('modelUsage.loading', language)}
      </div>
    )
  }

  if (error) {
    return (
      <div
        className="rounded-lg p-4 text-sm"
        style={{
          background: 'rgba(246, 70, 93, 0.1)',
          border: '1px solid rgba(246, 70, 93, 0.3)',
          color: '#F6465D',
        }}
      >
        {error}
      </div>
    )
  }

  const sourceText = (source?: string) => {
    switch (source) {
      case 'estimate':
        return t('modelUsage.estimate', language)
      case 'bill':
        return t('modelUsage.bill', language)
      case 'provider':
        return t('modelUsage.providerSource', language)
      case 'unavailable':
      default:
        return t('modelUsage.unavailable', language)
    }
  }

  const usageSourceText = (source?: string) =>
    source === 'provider'
      ? t('modelUsage.providerSource', language)
      : t('modelUsage.notRecorded', language)

  const timestamp = (value?: string) =>
    value ? formatMoment(new Date(value).getTime(), language) : '—'

  const usageRows: AIUsageRecord[] = data?.usage_records || []
  const attemptRows: AIUsageAttempt[] = data?.usage_attempts || []
  const chargeRows: AICharge[] = data?.charges || []

  return (
    <div className="space-y-4" data-testid="model-usage-panel">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-lg font-bold flex items-center gap-2 text-nofx-text-main uppercase tracking-wide">
            <span className="text-blue-500">◈</span>{' '}
            {t('modelUsage.title', language)}
          </h2>
          <p className="text-xs mt-1" style={{ color: '#848E9C' }}>
            {t('modelUsage.desc', language)}
          </p>
        </div>
        <span
          className="text-xs px-2 py-1 rounded"
          style={{ background: '#2B3139', color: '#EAECEF' }}
        >
          {summary.currency}
        </span>
      </div>

      <div className="grid grid-cols-2 md:grid-cols-5 gap-3">
        <div
          className="rounded-lg p-3"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
        >
          <div className="text-xs" style={{ color: '#848E9C' }}>
            {t('modelUsage.totalCharges', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {formatSmallAmount(summary.totalUSD)} {summary.currency}
          </div>
          <div className="text-[10px]" style={{ color: '#F0B90B' }}>
            {sourceText(summary.source)}
          </div>
        </div>
        <div
          className="rounded-lg p-3"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
        >
          <div className="text-xs" style={{ color: '#848E9C' }}>
            {t('modelUsage.usageCalls', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {summary.records}
          </div>
          <div className="text-[10px]" style={{ color: '#848E9C' }}>
            {t('modelUsage.recorded', language)}: {summary.recorded}
          </div>
        </div>
        <div
          className="rounded-lg p-3"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
        >
          <div className="text-xs" style={{ color: '#848E9C' }}>
            {t('modelUsage.attempts', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {summary.attempts}
          </div>
        </div>
        <div
          className="rounded-lg p-3"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
        >
          <div className="text-xs" style={{ color: '#848E9C' }}>
            {t('modelUsage.unrecorded', language)}
          </div>
          <div
            className="font-mono font-bold"
            style={{ color: summary.unrecorded > 0 ? '#F0B90B' : '#EAECEF' }}
          >
            {summary.unrecorded}
          </div>
        </div>
        <div
          className="rounded-lg p-3"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
        >
          <div className="text-xs" style={{ color: '#848E9C' }}>
            {t('modelUsage.charges', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {chargeRows.length}
          </div>
          <div className="text-[10px]" style={{ color: '#F0B90B' }}>
            {sourceText(summary.source)}
          </div>
        </div>
      </div>

      {usageRows.length === 0 &&
      chargeRows.length === 0 &&
      attemptRows.length === 0 ? (
        <div
          className="rounded-lg p-6 text-sm"
          style={{
            background: '#181C21',
            border: '1px solid #2B3139',
            color: '#848E9C',
          }}
        >
          <div className="font-semibold text-nofx-text-main">
            {t('modelUsage.empty', language)}
          </div>
          <div className="mt-1">{t('modelUsage.emptyHelp', language)}</div>
        </div>
      ) : null}

      {usageRows.length > 0 && (
        <div
          className="rounded-lg overflow-x-auto"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
        >
          <table className="w-full text-xs">
            <thead>
              <tr style={{ background: '#0B0E11', color: '#848E9C' }}>
                <th className="py-2 px-3 text-left">
                  {t('modelUsage.startedAt', language)}
                </th>
                <th className="py-2 px-3 text-left">
                  {t('modelUsage.decision', language)} /{' '}
                  {t('modelUsage.cycle', language)}
                </th>
                <th className="py-2 px-3 text-left">
                  {t('modelUsage.model', language)}
                </th>
                <th className="py-2 px-3 text-left">
                  {t('modelUsage.result', language)}
                </th>
                <th className="py-2 px-3 text-right">
                  {t('modelUsage.tokens', language)}
                </th>
                <th className="py-2 px-3 text-left">
                  {t('modelUsage.usageSource', language)}
                </th>
                <th className="py-2 px-3 text-left">
                  {t('modelUsage.requestId', language)}
                </th>
                <th className="py-2 px-3 text-right">
                  {t('modelUsage.duration', language)}
                </th>
              </tr>
            </thead>
            <tbody>
              {usageRows.map((row) => (
                <tr
                  key={row.id}
                  style={{ borderTop: '1px solid #2B3139', color: '#EAECEF' }}
                >
                  <td className="py-2 px-3 font-mono">
                    {timestamp(row.started_at)}
                  </td>
                  <td className="py-2 px-3 font-mono">
                    {row.decision_id ? `#${row.decision_id}` : '—'} /{' '}
                    {row.cycle_number || '—'}
                  </td>
                  <td className="py-2 px-3">
                    {row.model || '—'}{' '}
                    <span style={{ color: '#848E9C' }}>
                      ({row.provider || '—'})
                    </span>
                  </td>
                  <td className="py-2 px-3">
                    <span
                      style={{
                        color: row.result === 'success' ? '#0ECB81' : '#F6465D',
                      }}
                    >
                      {row.result || '—'}
                    </span>
                    {row.error_message ? (
                      <div className="text-[10px]" style={{ color: '#F6465D' }}>
                        {row.error_message}
                      </div>
                    ) : null}
                  </td>
                  <td className="py-2 px-3 text-right font-mono">
                    {row.usage_present
                      ? row.total_tokens
                      : t('modelUsage.notRecorded', language)}
                  </td>
                  <td className="py-2 px-3">
                    {usageSourceText(row.usage_source)}
                  </td>
                  <td className="py-2 px-3 font-mono text-[10px]">
                    {row.request_id || '—'}
                  </td>
                  <td className="py-2 px-3 text-right font-mono">
                    {row.duration_ms ?? '—'} ms
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {attemptRows.length > 0 && (
        <details
          className="rounded-lg"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
        >
          <summary className="cursor-pointer px-3 py-2 text-sm text-nofx-text-main">
            {t('modelUsage.attempts', language)} ({attemptRows.length})
          </summary>
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead>
                <tr style={{ background: '#0B0E11', color: '#848E9C' }}>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.call', language)}
                  </th>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.attempt', language)}
                  </th>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.startedAt', language)}
                  </th>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.result', language)}
                  </th>
                  <th className="py-2 px-3 text-right">
                    {t('modelUsage.tokens', language)}
                  </th>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.usageSource', language)}
                  </th>
                  <th className="py-2 px-3 text-right">
                    {t('modelUsage.duration', language)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {attemptRows.slice(0, 50).map((row) => (
                  <tr
                    key={row.id}
                    style={{ borderTop: '1px solid #2B3139', color: '#EAECEF' }}
                  >
                    <td className="py-2 px-3 font-mono text-[10px]">
                      {row.call_id || '—'}
                    </td>
                    <td className="py-2 px-3 font-mono">
                      {row.attempt ?? '—'}
                    </td>
                    <td className="py-2 px-3 font-mono">
                      {timestamp(row.started_at)}
                    </td>
                    <td className="py-2 px-3">
                      <span
                        style={{
                          color:
                            row.result === 'success'
                              ? '#0ECB81'
                              : row.result === 'timeout'
                                ? '#F0B90B'
                                : '#F6465D',
                        }}
                      >
                        {row.result || '—'}
                      </span>
                      {row.error_message ? (
                        <div
                          className="text-[10px]"
                          style={{ color: '#F6465D' }}
                        >
                          {row.error_message}
                        </div>
                      ) : null}
                    </td>
                    <td className="py-2 px-3 text-right font-mono">
                      {row.usage_present
                        ? row.total_tokens
                        : t('modelUsage.notRecorded', language)}
                    </td>
                    <td className="py-2 px-3">
                      {usageSourceText(row.usage_source)}
                    </td>
                    <td className="py-2 px-3 text-right font-mono">
                      {row.duration_ms ?? '—'} ms
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </details>
      )}

      {chargeRows.length > 0 && (
        <details
          className="rounded-lg"
          style={{ background: '#1E2329', border: '1px solid #2B3139' }}
          open
        >
          <summary className="cursor-pointer px-3 py-2 text-sm text-nofx-text-main">
            {t('modelUsage.charges', language)} ({chargeRows.length})
          </summary>
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead>
                <tr style={{ background: '#0B0E11', color: '#848E9C' }}>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.startedAt', language)}
                  </th>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.model', language)}
                  </th>
                  <th className="py-2 px-3 text-right">
                    {t('modelUsage.totalCharges', language)}
                  </th>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.source', language)}
                  </th>
                  <th className="py-2 px-3 text-left">
                    {t('modelUsage.pricingRule', language)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {chargeRows.slice(0, 50).map((row) => (
                  <tr
                    key={row.id}
                    style={{ borderTop: '1px solid #2B3139', color: '#EAECEF' }}
                  >
                    <td className="py-2 px-3 font-mono">
                      {timestamp(row.created_at)}
                    </td>
                    <td className="py-2 px-3">
                      {row.model}{' '}
                      <span style={{ color: '#848E9C' }}>({row.provider})</span>
                    </td>
                    <td className="py-2 px-3 text-right font-mono">
                      {formatSmallAmount(row.cost_usd)} {summary.currency}
                    </td>
                    <td className="py-2 px-3" style={{ color: '#F0B90B' }}>
                      {sourceText(row.source)}
                    </td>
                    <td
                      className="py-2 px-3 text-[10px]"
                      style={{ color: '#848E9C' }}
                    >
                      {row.pricing_rule || '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </details>
      )}

      <div className="text-[10px]" style={{ color: '#848E9C' }}>
        {t('modelUsage.usageNote', language)}
      </div>
    </div>
  )
}
