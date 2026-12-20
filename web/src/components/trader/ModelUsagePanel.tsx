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
      <div className="p-6 text-sm" style={{ color: '#707e92' }}>
        {t('modelUsage.loading', language)}
      </div>
    )
  }

  if (error) {
    return (
      <div
        className="rounded-xl p-4 text-sm"
        style={{
          background: 'rgba(214, 67, 58, 0.08)',
          border: '1px solid rgba(214, 67, 58, 0.3)',
          color: '#d6433a',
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
    <div
      className="rounded-xl p-4 space-y-4"
      data-testid="model-usage-panel"
      style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-xl font-bold flex items-center gap-2 text-nofx-text-main">
            <span className="text-nofx-gold">◈</span>{' '}
            {t('modelUsage.title', language)}
          </h2>
          <p className="text-xs mt-1" style={{ color: '#707e92' }}>
            {t('modelUsage.desc', language)}
          </p>
        </div>
        <span
          className="text-xs px-2 py-1 rounded"
          style={{
            background: '#f6f8fc',
            color: '#192434',
            border: '1px solid #e3e8f1',
          }}
        >
          {summary.currency}
        </span>
      </div>

      <div className="grid grid-cols-2 md:grid-cols-5 gap-3">
        <div
          className="rounded-xl p-3"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
        >
          <div className="text-xs" style={{ color: '#707e92' }}>
            {t('modelUsage.totalCharges', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {formatSmallAmount(summary.totalUSD)} {summary.currency}
          </div>
          <div className="text-[10px]" style={{ color: '#295be8' }}>
            {sourceText(summary.source)}
          </div>
        </div>
        <div
          className="rounded-xl p-3"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
        >
          <div className="text-xs" style={{ color: '#707e92' }}>
            {t('modelUsage.usageCalls', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {summary.records}
          </div>
          <div className="text-[10px]" style={{ color: '#707e92' }}>
            {t('modelUsage.recorded', language)}: {summary.recorded}
          </div>
        </div>
        <div
          className="rounded-xl p-3"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
        >
          <div className="text-xs" style={{ color: '#707e92' }}>
            {t('modelUsage.attempts', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {summary.attempts}
          </div>
        </div>
        <div
          className="rounded-xl p-3"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
        >
          <div className="text-xs" style={{ color: '#707e92' }}>
            {t('modelUsage.unrecorded', language)}
          </div>
          <div
            className="font-mono font-bold"
            style={{ color: summary.unrecorded > 0 ? '#295be8' : '#192434' }}
          >
            {summary.unrecorded}
          </div>
        </div>
        <div
          className="rounded-xl p-3"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
        >
          <div className="text-xs" style={{ color: '#707e92' }}>
            {t('modelUsage.charges', language)}
          </div>
          <div className="font-mono font-bold text-nofx-text-main">
            {chargeRows.length}
          </div>
          <div className="text-[10px]" style={{ color: '#295be8' }}>
            {sourceText(summary.source)}
          </div>
        </div>
      </div>

      {usageRows.length === 0 &&
      chargeRows.length === 0 &&
      attemptRows.length === 0 ? (
        <div
          className="rounded-xl p-6 text-sm"
          style={{
            background: '#f6f8fc',
            border: '1px solid #e3e8f1',
            color: '#707e92',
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
          className="rounded-xl overflow-x-auto"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
        >
          <table className="w-full text-xs nofx-panel-table">
            <thead>
              <tr style={{ background: '#f6f8fc', color: '#707e92' }}>
                <th className="text-left">
                  {t('modelUsage.startedAt', language)}
                </th>
                <th className="text-left">
                  {t('modelUsage.decision', language)} /{' '}
                  {t('modelUsage.cycle', language)}
                </th>
                <th className="text-left">{t('modelUsage.model', language)}</th>
                <th className="text-left">
                  {t('modelUsage.result', language)}
                </th>
                <th className="text-right">
                  {t('modelUsage.tokens', language)}
                </th>
                <th className="text-left">
                  {t('modelUsage.usageSource', language)}
                </th>
                <th className="text-left">
                  {t('modelUsage.requestId', language)}
                </th>
                <th className="text-right">
                  {t('modelUsage.duration', language)}
                </th>
              </tr>
            </thead>
            <tbody>
              {usageRows.map((row) => (
                <tr
                  key={row.id}
                  style={{ borderTop: '1px solid #e3e8f1', color: '#192434' }}
                >
                  <td className="font-mono">{timestamp(row.started_at)}</td>
                  <td className="font-mono">
                    {row.decision_id ? `#${row.decision_id}` : '—'} /{' '}
                    {row.cycle_number || '—'}
                  </td>
                  <td>
                    {row.model || '—'}{' '}
                    <span style={{ color: '#707e92' }}>
                      ({row.provider || '—'})
                    </span>
                  </td>
                  <td>
                    <span
                      style={{
                        color: row.result === 'success' ? '#2e8b57' : '#d6433a',
                      }}
                    >
                      {row.result || '—'}
                    </span>
                    {row.error_message ? (
                      <div className="text-[10px]" style={{ color: '#d6433a' }}>
                        {row.error_message}
                      </div>
                    ) : null}
                  </td>
                  <td className="text-right font-mono">
                    {row.usage_present
                      ? row.total_tokens
                      : t('modelUsage.notRecorded', language)}
                  </td>
                  <td>{usageSourceText(row.usage_source)}</td>
                  <td className="font-mono text-[10px]">
                    {row.request_id || '—'}
                  </td>
                  <td className="text-right font-mono">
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
          className="rounded-xl"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
        >
          <summary
            className="cursor-pointer px-3 py-2 text-sm text-nofx-text-main"
            style={{ borderBottom: '1px solid #e3e8f1' }}
          >
            {t('modelUsage.attempts', language)} ({attemptRows.length})
          </summary>
          <div className="overflow-x-auto">
            <table className="w-full text-xs nofx-panel-table">
              <thead>
                <tr style={{ background: '#f6f8fc', color: '#707e92' }}>
                  <th className="text-left">
                    {t('modelUsage.call', language)}
                  </th>
                  <th className="text-left">
                    {t('modelUsage.attempt', language)}
                  </th>
                  <th className="text-left">
                    {t('modelUsage.startedAt', language)}
                  </th>
                  <th className="text-left">
                    {t('modelUsage.result', language)}
                  </th>
                  <th className="text-right">
                    {t('modelUsage.tokens', language)}
                  </th>
                  <th className="text-left">
                    {t('modelUsage.usageSource', language)}
                  </th>
                  <th className="text-right">
                    {t('modelUsage.duration', language)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {attemptRows.slice(0, 50).map((row) => (
                  <tr
                    key={row.id}
                    style={{ borderTop: '1px solid #e3e8f1', color: '#192434' }}
                  >
                    <td className="font-mono text-[10px]">
                      {row.call_id || '—'}
                    </td>
                    <td className="font-mono">{row.attempt ?? '—'}</td>
                    <td className="font-mono">{timestamp(row.started_at)}</td>
                    <td>
                      <span
                        style={{
                          color:
                            row.result === 'success'
                              ? '#2e8b57'
                              : row.result === 'timeout'
                                ? '#295be8'
                                : '#d6433a',
                        }}
                      >
                        {row.result || '—'}
                      </span>
                      {row.error_message ? (
                        <div
                          className="text-[10px]"
                          style={{ color: '#d6433a' }}
                        >
                          {row.error_message}
                        </div>
                      ) : null}
                    </td>
                    <td className="text-right font-mono">
                      {row.usage_present
                        ? row.total_tokens
                        : t('modelUsage.notRecorded', language)}
                    </td>
                    <td>{usageSourceText(row.usage_source)}</td>
                    <td className="text-right font-mono">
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
          className="rounded-xl"
          style={{ background: '#ffffff', border: '1px solid #e3e8f1' }}
          open
        >
          <summary
            className="cursor-pointer px-3 py-2 text-sm text-nofx-text-main"
            style={{ borderBottom: '1px solid #e3e8f1' }}
          >
            {t('modelUsage.charges', language)} ({chargeRows.length})
          </summary>
          <div className="overflow-x-auto">
            <table className="w-full text-xs nofx-panel-table">
              <thead>
                <tr style={{ background: '#f6f8fc', color: '#707e92' }}>
                  <th className="text-left">
                    {t('modelUsage.startedAt', language)}
                  </th>
                  <th className="text-left">
                    {t('modelUsage.model', language)}
                  </th>
                  <th className="text-right">
                    {t('modelUsage.totalCharges', language)}
                  </th>
                  <th className="text-left">
                    {t('modelUsage.source', language)}
                  </th>
                  <th className="text-left">
                    {t('modelUsage.pricingRule', language)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {chargeRows.slice(0, 50).map((row) => (
                  <tr
                    key={row.id}
                    style={{ borderTop: '1px solid #e3e8f1', color: '#192434' }}
                  >
                    <td className="font-mono">{timestamp(row.created_at)}</td>
                    <td>
                      {row.model}{' '}
                      <span style={{ color: '#707e92' }}>({row.provider})</span>
                    </td>
                    <td className="text-right font-mono">
                      {formatSmallAmount(row.cost_usd)} {summary.currency}
                    </td>
                    <td style={{ color: '#295be8' }}>
                      {sourceText(row.source)}
                    </td>
                    <td className="text-[10px]" style={{ color: '#707e92' }}>
                      {row.pricing_rule || '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </details>
      )}

      <div className="text-[10px]" style={{ color: '#707e92' }}>
        {t('modelUsage.usageNote', language)}
      </div>
    </div>
  )
}
