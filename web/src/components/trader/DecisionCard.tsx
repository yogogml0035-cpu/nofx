import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { MessageSquareText, X } from 'lucide-react'
import type { DecisionAction, DecisionRecord } from '../../types'
import { t, type Language } from '../../i18n/translations'

interface DecisionCardProps {
  decision: DecisionRecord
  language: Language
  onSymbolClick?: (symbol: string) => void
  onAskNofxi?: (decision: DecisionRecord) => void
}

type DecisionCycleKind = 'wait' | 'acted' | 'partial_failed' | 'failed'

function classifyDecisionCycle(decision: DecisionRecord): DecisionCycleKind {
  const fromSummary = decision.harness_summary?.decision_kind
  if (fromSummary) return fromSummary
  if (!decision.success) return 'failed'
  const actions = decision.decisions || []
  if (actions.length === 0) return 'wait'
  const failedCount = actions.filter((a) => !a.success).length
  const succeededCount = actions.filter((a) => a.success).length
  if (failedCount > 0 && succeededCount > 0) return 'partial_failed'
  if (failedCount > 0) return 'failed'
  const hasRealAction = actions.some(
    (a) => a.action !== 'wait' && a.action !== 'hold'
  )
  return hasRealAction ? 'acted' : 'wait'
}

const CYCLE_BADGE_STYLES: Record<
  DecisionCycleKind,
  { color: string; bg: string; border: string; key: string }
> = {
  wait: {
    color: '#475569',
    bg: 'rgba(100, 116, 139, 0.12)',
    border: 'rgba(100, 116, 139, 0.28)',
    key: 'decisionCard.waitDone',
  },
  acted: {
    color: '#2E8B57',
    bg: 'rgba(46, 139, 87, 0.12)',
    border: 'rgba(46, 139, 87, 0.3)',
    key: 'decisionCard.executed',
  },
  partial_failed: {
    color: '#B45309',
    bg: 'rgba(217, 119, 6, 0.12)',
    border: 'rgba(217, 119, 6, 0.3)',
    key: 'decisionCard.partialFailed',
  },
  failed: {
    color: '#D6433A',
    bg: 'rgba(214, 67, 58, 0.12)',
    border: 'rgba(214, 67, 58, 0.3)',
    key: 'decisionCard.failed',
  },
}

const ACTION_CONFIG: Record<
  string,
  { color: string; bg: string; icon: string; label: string }
> = {
  open_long: {
    color: '#2E8B57',
    bg: 'rgba(46, 139, 87, 0.12)',
    icon: '📈',
    label: 'LONG',
  },
  open_short: {
    color: '#D6433A',
    bg: 'rgba(214, 67, 58, 0.12)',
    icon: '📉',
    label: 'SHORT',
  },
  close_long: {
    color: '#295be8',
    bg: 'rgba(41,91,232, 0.12)',
    icon: '💰',
    label: 'CLOSE',
  },
  close_short: {
    color: '#295be8',
    bg: 'rgba(41,91,232, 0.12)',
    icon: '💰',
    label: 'CLOSE',
  },
  close_long_partial: {
    color: '#295be8',
    bg: 'rgba(41,91,232, 0.12)',
    icon: '✂️',
    label: 'PARTIAL',
  },
  close_short_partial: {
    color: '#295be8',
    bg: 'rgba(41,91,232, 0.12)',
    icon: '✂️',
    label: 'PARTIAL',
  },
  update_stop_loss: {
    color: '#D6433A',
    bg: 'rgba(214, 67, 58, 0.12)',
    icon: '🛡️',
    label: 'UPDATE SL',
  },
  update_take_profit: {
    color: '#2E8B57',
    bg: 'rgba(46, 139, 87, 0.12)',
    icon: '🎯',
    label: 'UPDATE TP',
  },
  hold: {
    color: '#64748b',
    bg: 'rgba(100, 116, 139, 0.12)',
    icon: '⏸️',
    label: 'HOLD',
  },
  wait: {
    color: '#64748b',
    bg: 'rgba(100, 116, 139, 0.12)',
    icon: '⏳',
    label: 'WAIT',
  },
}

function formatPrice(price: number | undefined): string {
  if (!price || price === 0) return '-'
  if (price >= 1000) return price.toFixed(2)
  if (price >= 1) return price.toFixed(4)
  return price.toFixed(6)
}

function ActionSummaryRow({
  action,
  language,
  onSymbolClick,
}: {
  action: DecisionAction
  language: Language
  onSymbolClick?: (symbol: string) => void
}) {
  const config = ACTION_CONFIG[action.action] || ACTION_CONFIG.wait
  const isOpen = action.action.includes('open')
  const isProtectionUpdate =
    action.action === 'update_stop_loss' ||
    action.action === 'update_take_profit'
  const protectionPrice =
    action.action === 'update_stop_loss' ? action.stop_loss : action.take_profit

  return (
    <div
      className="rounded-md p-2.5 text-xs"
      style={{
        background: '#f8fafc',
        border: `1px solid ${config.color}33`,
      }}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <span>{config.icon}</span>
          <span
            className="cursor-pointer font-mono font-semibold text-nofx-text-main hover:underline"
            onClick={() => onSymbolClick?.(action.symbol)}
            title={t('viewChart', language)}
          >
            {action.symbol.replace('USDT', '')}
          </span>
          <span
            className="rounded-sm px-1.5 py-0.5 text-[10px] font-bold uppercase tracking-wider"
            style={{
              background: config.bg,
              color: config.color,
              border: `1px solid ${config.color}44`,
            }}
          >
            {config.label}
          </span>
          {action.action.includes('partial') &&
            action.close_percent !== undefined && (
              <span
                className="rounded-sm px-1.5 py-0.5 text-[10px] font-semibold"
                style={{ background: `${config.color}22`, color: config.color }}
              >
                {action.close_percent}%
              </span>
            )}
        </div>
        <span
          className="h-2 w-2 shrink-0 rounded-full"
          style={{ background: action.success ? '#2E8B57' : '#D6433A' }}
        />
      </div>

      {isOpen && (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11px]">
          <span className="text-nofx-text-muted">
            {t('entryPrice', language)} {formatPrice(action.price)}
          </span>
          <span style={{ color: '#D6433A' }}>
            {t('stopLoss', language)} {formatPrice(action.stop_loss)}
          </span>
          <span style={{ color: '#2E8B57' }}>
            {t('takeProfit', language)} {formatPrice(action.take_profit)}
          </span>
          {action.leverage > 0 && (
            <span className="text-nofx-gold">{action.leverage}x</span>
          )}
        </div>
      )}

      {isProtectionUpdate && (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 font-mono text-[11px]">
          <span className="text-nofx-text-muted">
            {action.action === 'update_stop_loss'
              ? t('stopLoss', language)
              : t('takeProfit', language)}
          </span>
          <span style={{ color: config.color }} className="font-semibold">
            {formatPrice(protectionPrice)}
          </span>
          {action.protection_result &&
            (() => {
              const protStyleMap = {
                applied: {
                  bg: 'rgba(46,139,87,0.12)',
                  color: '#2E8B57',
                  key: 'protectionApplied',
                },
                unchanged: {
                  bg: 'rgba(41,91,232,0.12)',
                  color: '#295be8',
                  key: 'protectionUnchanged',
                },
                pending: {
                  bg: 'rgba(41,91,232,0.12)',
                  color: '#295be8',
                  key: 'protectionPending',
                },
                rejected: {
                  bg: 'rgba(214,67,58,0.12)',
                  color: '#D6433A',
                  key: 'protectionRejected',
                },
              } as const
              const style =
                protStyleMap[
                  action.protection_status as keyof typeof protStyleMap
                ] ?? protStyleMap.rejected
              return (
                <span
                  className="rounded-sm px-1.5 py-0.5 text-[10px] font-semibold"
                  style={{ background: style.bg, color: style.color }}
                >
                  {t(style.key, language)}
                </span>
              )
            })()}
          {action.protection_old_price !== undefined &&
            action.protection_new_price !== undefined && (
              <span className="text-nofx-text-muted">
                {formatPrice(action.protection_old_price)} →{' '}
                {formatPrice(action.protection_new_price)}
              </span>
            )}
        </div>
      )}

      {action.order_id_string && (
        <div className="mt-1 font-mono text-[10px] text-nofx-text-muted">
          {t('orderTradeId', language)}: {action.order_id_string}
        </div>
      )}

      {action.reasoning && (
        <div className="mt-1 line-clamp-2 text-[11px] text-nofx-text-muted">
          {action.reasoning}
        </div>
      )}

      {action.error && (
        <div className="mt-1 wrap-break-word text-[11px] text-nofx-danger">
          {action.error}
        </div>
      )}
    </div>
  )
}

function DrawerTextBlock({
  title,
  text,
  filename,
  language,
}: {
  title: string
  text: string
  filename: string
  language: Language
}) {
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
    } catch (err) {
      console.error('Failed to copy:', err)
    }
  }
  const download = () => {
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(url)
  }

  return (
    <section className="space-y-1.5">
      <div className="flex items-center justify-between">
        <h4 className="text-xs font-semibold uppercase tracking-wide text-nofx-text-main">
          {title}
        </h4>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={copy}
            className="rounded border border-[rgba(25,36,52,0.14)] px-2 py-0.5 text-[10px] text-nofx-text-muted hover:bg-black/5"
            title={t('decisionCard.copyToClipboard', language)}
          >
            {t('decisionCard.copy', language)}
          </button>
          <button
            type="button"
            onClick={download}
            className="rounded border border-[rgba(25,36,52,0.14)] px-2 py-0.5 text-[10px] text-nofx-text-muted hover:bg-black/5"
            title={t('decisionCard.downloadAsFile', language)}
          >
            {t('decisionCard.save', language)}
          </button>
        </div>
      </div>
      <pre className="max-h-72 overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-[rgba(25,36,52,0.12)] bg-[#edf1f7] p-3 font-mono text-[11px] text-nofx-text-main">
        {text}
      </pre>
    </section>
  )
}

export function DecisionCard({
  decision,
  language,
  onSymbolClick,
  onAskNofxi,
}: DecisionCardProps) {
  const [drawerOpen, setDrawerOpen] = useState(false)
  const kind = classifyDecisionCycle(decision)
  const badge = CYCLE_BADGE_STYLES[kind]
  const summary = decision.harness_summary
  const toolTrace = decision.tool_trace || []
  const hasAuditDetail = Boolean(
    decision.system_prompt ||
    decision.input_prompt ||
    decision.cot_trace ||
    decision.raw_response ||
    decision.decision_json ||
    toolTrace.length > 0 ||
    (decision.execution_log && decision.execution_log.length > 0)
  )

  useEffect(() => {
    if (!drawerOpen) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setDrawerOpen(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [drawerOpen])

  const rawOutput = decision.raw_response || decision.decision_json || ''

  return (
    <div
      className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-white p-3 transition-colors hover:border-[rgba(41,91,232,0.3)]"
      data-decision-kind={kind}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <span className="font-mono text-xs font-bold text-nofx-text-main">
              {t('cycle', language)} #{decision.cycle_number}
            </span>
            <span
              className="rounded-full px-2 py-0.5 text-[10px] font-bold tracking-wide"
              style={{
                background: badge.bg,
                color: badge.color,
                border: `1px solid ${badge.border}`,
              }}
            >
              {t(badge.key, language)}
            </span>
          </div>
          <div className="mt-0.5 text-[10px] text-nofx-text-muted">
            {new Date(decision.timestamp).toLocaleString()}
            {summary
              ? ` · ${summary.rounds}r/${summary.tool_calls}t · ${summary.total_tokens} tok`
              : ''}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {onAskNofxi && (
            <button
              type="button"
              onClick={() => onAskNofxi(decision)}
              className="inline-flex items-center gap-1 rounded border border-[rgba(25,36,52,0.14)] bg-white px-2 py-1 text-[10px] font-semibold text-nofx-text-muted transition-colors hover:border-[#295be8]/40 hover:bg-[#f4f7ff] hover:text-[#295be8]"
            >
              <MessageSquareText className="h-3 w-3" />
              {t('workspace.askNofxi', language)}
            </button>
          )}
          {hasAuditDetail && (
            <button
              type="button"
              onClick={() => setDrawerOpen(true)}
              className="shrink-0 rounded border border-[rgba(41,91,232,0.28)] bg-[#f4f7ff] px-2 py-1 text-[10px] font-semibold text-[#295be8] hover:bg-[#e8eeff]"
            >
              {t('decisionCard.details', language)}
            </button>
          )}
        </div>
      </div>

      {decision.decisions && decision.decisions.length > 0 && (
        <div className="mt-2.5 space-y-2">
          {decision.decisions.map((action, index) => (
            <ActionSummaryRow
              key={`${action.symbol}-${index}`}
              action={action}
              language={language}
              onSymbolClick={onSymbolClick}
            />
          ))}
        </div>
      )}

      {decision.error_message && (
        <div className="mt-2 wrap-break-word rounded-md border border-nofx-danger/30 bg-nofx-danger/10 p-2 text-[11px] text-nofx-danger">
          {decision.error_message}
        </div>
      )}

      {drawerOpen &&
        createPortal(
          <div
            className="fixed inset-0 z-50 flex justify-end bg-black/30"
            onClick={() => setDrawerOpen(false)}
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label={`${t('cycle', language)} #${decision.cycle_number}`}
              className="flex h-full w-full max-w-2xl flex-col bg-white shadow-2xl"
              onClick={(e) => e.stopPropagation()}
            >
              <div className="flex items-center justify-between border-b border-[rgba(25,36,52,0.14)] px-5 py-3">
                <div>
                  <div className="flex items-center gap-2">
                    <h3 className="text-sm font-bold text-nofx-text-main">
                      {t('cycle', language)} #{decision.cycle_number}
                    </h3>
                    <span
                      className="rounded-full px-2 py-0.5 text-[10px] font-bold"
                      style={{
                        background: badge.bg,
                        color: badge.color,
                        border: `1px solid ${badge.border}`,
                      }}
                    >
                      {t(badge.key, language)}
                    </span>
                  </div>
                  <div className="text-[11px] text-nofx-text-muted">
                    {new Date(decision.timestamp).toLocaleString()}
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setDrawerOpen(false)}
                  aria-label={t('decisionCard.closeDrawer', language)}
                  className="rounded p-1 text-nofx-text-muted hover:bg-black/5 hover:text-nofx-text-main"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              <div className="flex-1 space-y-5 overflow-y-auto p-5">
                {decision.error_message && (
                  <div className="rounded-md border border-nofx-danger/30 bg-nofx-danger/10 p-3 text-xs text-nofx-danger">
                    {decision.error_message}
                  </div>
                )}

                {summary && (
                  <section className="rounded-md border border-[rgba(25,36,52,0.12)] bg-[#f8fafc] p-3 font-mono text-[11px] text-nofx-text-main">
                    <div className="mb-1 text-[10px] font-bold uppercase text-nofx-text-muted">
                      {t('decisionCard.harnessSummary', language)}
                    </div>
                    <div className="flex flex-wrap gap-x-4 gap-y-1">
                      <span>rounds={summary.rounds}</span>
                      <span>tools={summary.tool_calls}</span>
                      <span>in={summary.prompt_tokens}</span>
                      <span>out={summary.completion_tokens}</span>
                      <span>cached={summary.cached_tokens}</span>
                      <span>chars={summary.compact_input_chars}</span>
                      <span>{summary.duration_ms}ms</span>
                      {summary.budget_stop_reason && (
                        <span className="text-nofx-gold">
                          stop={summary.budget_stop_reason}
                        </span>
                      )}
                    </div>
                  </section>
                )}

                {toolTrace.length > 0 && (
                  <section className="space-y-2">
                    <h4 className="text-xs font-semibold uppercase tracking-wide text-nofx-text-main">
                      {t('decisionCard.toolTrace', language)} (
                      {toolTrace.length})
                    </h4>
                    <div className="space-y-2">
                      {toolTrace.map((trace, i) => (
                        <div
                          key={`${trace.tool_call_id}-${i}`}
                          className="rounded-md border border-[rgba(25,36,52,0.12)] bg-[#f8fafc] p-2.5 font-mono text-[11px]"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="font-semibold text-[#295be8]">
                              r{trace.round} · {trace.tool_name}
                            </span>
                            <span className="text-[10px] text-nofx-text-muted">
                              {trace.duration_ms}ms
                              {trace.truncated ? ' · truncated' : ''}
                            </span>
                          </div>
                          {trace.arguments && (
                            <div className="mt-1 break-all text-[10px] text-nofx-text-muted">
                              args: {trace.arguments}
                            </div>
                          )}
                          <div className="mt-1 whitespace-pre-wrap break-words text-[10px] text-nofx-text-main">
                            {trace.result_summary}
                          </div>
                          {trace.error && (
                            <div className="mt-1 text-[10px] text-nofx-danger">
                              error: {trace.error}
                            </div>
                          )}
                        </div>
                      ))}
                    </div>
                  </section>
                )}

                {decision.system_prompt && (
                  <DrawerTextBlock
                    title={t('systemPrompt', language)}
                    text={decision.system_prompt}
                    filename={`system-prompt-cycle-${decision.cycle_number}.txt`}
                    language={language}
                  />
                )}

                {decision.input_prompt && (
                  <DrawerTextBlock
                    title={t('userPrompt', language)}
                    text={decision.input_prompt}
                    filename={`user-prompt-cycle-${decision.cycle_number}.txt`}
                    language={language}
                  />
                )}

                {decision.cot_trace && (
                  <DrawerTextBlock
                    title={t('aiThinking', language)}
                    text={decision.cot_trace}
                    filename={`cot-cycle-${decision.cycle_number}.txt`}
                    language={language}
                  />
                )}

                {rawOutput && (
                  <DrawerTextBlock
                    title={t('decisionCard.rawResponse', language)}
                    text={rawOutput}
                    filename={`raw-response-cycle-${decision.cycle_number}.txt`}
                    language={language}
                  />
                )}

                {decision.execution_log &&
                  decision.execution_log.length > 0 && (
                    <DrawerTextBlock
                      title={t('decisionCard.executionLog', language)}
                      text={decision.execution_log.join('\n')}
                      filename={`execution-log-cycle-${decision.cycle_number}.txt`}
                      language={language}
                    />
                  )}
              </div>
            </div>
          </div>,
          document.body
        )}
    </div>
  )
}
