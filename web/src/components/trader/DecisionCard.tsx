import { useState } from 'react'
import { MessageSquareText } from 'lucide-react'
import type { DecisionAction, DecisionRecord } from '../../types'
import { t, type Language } from '../../i18n/translations'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'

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
  { className: string; key: string }
> = {
  wait: {
    className: 'border-border bg-muted text-muted-foreground',
    key: 'decisionCard.waitDone',
  },
  acted: {
    className: 'border-primary/25 bg-secondary text-secondary-foreground',
    key: 'decisionCard.executed',
  },
  partial_failed: {
    className: 'border-amber-500/40 bg-amber-500/15 text-foreground',
    key: 'decisionCard.partialFailed',
  },
  failed: {
    className: 'border-destructive/35 bg-destructive/10 text-foreground',
    key: 'decisionCard.failed',
  },
}

const ACTION_CONFIG: Record<
  string,
  { badgeClass: string; icon: string; label: string }
> = {
  open_long: {
    badgeClass: 'border-primary/25 bg-secondary text-secondary-foreground',
    icon: '📈',
    label: 'LONG',
  },
  open_short: {
    badgeClass: 'border-border bg-muted text-foreground',
    icon: '📉',
    label: 'SHORT',
  },
  close_long: {
    badgeClass: 'border-primary/20 bg-accent text-accent-foreground',
    icon: '💰',
    label: 'CLOSE',
  },
  close_short: {
    badgeClass: 'border-primary/20 bg-accent text-accent-foreground',
    icon: '💰',
    label: 'CLOSE',
  },
  close_long_partial: {
    badgeClass: 'border-primary/20 bg-accent text-accent-foreground',
    icon: '✂️',
    label: 'PARTIAL',
  },
  close_short_partial: {
    badgeClass: 'border-primary/20 bg-accent text-accent-foreground',
    icon: '✂️',
    label: 'PARTIAL',
  },
  update_stop_loss: {
    badgeClass: 'border-destructive/25 bg-destructive/10 text-foreground',
    icon: '🛡️',
    label: 'UPDATE SL',
  },
  update_take_profit: {
    badgeClass: 'border-primary/25 bg-secondary text-secondary-foreground',
    icon: '🎯',
    label: 'UPDATE TP',
  },
  hold: {
    badgeClass: 'border-border bg-muted text-muted-foreground',
    icon: '⏸️',
    label: 'HOLD',
  },
  wait: {
    badgeClass: 'border-border bg-muted text-muted-foreground',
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
    <div className="rounded-md border border-border bg-muted/50 p-2.5 text-xs text-foreground">
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <span aria-hidden="true">{config.icon}</span>
          <button
            type="button"
            className="font-mono font-semibold text-primary hover:underline"
            onClick={() => onSymbolClick?.(action.symbol)}
            title={t('viewChart', language)}
          >
            {action.symbol.replace('USDT', '')}
          </button>
          <span
            className={`rounded-sm border px-1.5 py-0.5 text-[10px] font-bold uppercase tracking-wider ${config.badgeClass}`}
          >
            {config.label}
          </span>
          {action.action.includes('partial') &&
            action.close_percent !== undefined && (
              <span
                className="rounded-sm bg-accent px-1.5 py-0.5 text-[10px] font-semibold text-accent-foreground"
              >
                {action.close_percent}%
              </span>
            )}
        </div>
        <span
          className={`h-2 w-2 shrink-0 rounded-full ${action.success ? 'bg-success' : 'bg-destructive'}`}
          aria-hidden="true"
        />
      </div>

      {isOpen && (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11px]">
          <span className="text-muted-foreground">
            {t('entryPrice', language)} {formatPrice(action.price)}
          </span>
          <span className="text-foreground">
            {t('stopLoss', language)} {formatPrice(action.stop_loss)}
          </span>
          <span className="text-foreground">
            {t('takeProfit', language)} {formatPrice(action.take_profit)}
          </span>
          {action.leverage > 0 && (
            <span className="text-primary">{action.leverage}x</span>
          )}
        </div>
      )}

      {isProtectionUpdate && (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 font-mono text-[11px]">
          <span className="text-muted-foreground">
            {action.action === 'update_stop_loss'
              ? t('stopLoss', language)
              : t('takeProfit', language)}
          </span>
          <span className="font-semibold text-foreground">
            {formatPrice(protectionPrice)}
          </span>
          {action.protection_result &&
            (() => {
              const protStyleMap = {
                applied: {
                  className: 'bg-secondary text-secondary-foreground',
                  key: 'protectionApplied',
                },
                unchanged: {
                  className: 'bg-accent text-accent-foreground',
                  key: 'protectionUnchanged',
                },
                pending: {
                  className: 'bg-accent text-accent-foreground',
                  key: 'protectionPending',
                },
                rejected: {
                  className: 'bg-destructive/10 text-foreground',
                  key: 'protectionRejected',
                },
              } as const
              const style =
                protStyleMap[
                  action.protection_status as keyof typeof protStyleMap
                ] ?? protStyleMap.rejected
              return (
                <span
                  className={`rounded-sm px-1.5 py-0.5 text-[10px] font-semibold ${style.className}`}
                >
                  {t(style.key, language)}
                </span>
              )
            })()}
          {action.protection_old_price !== undefined &&
            action.protection_new_price !== undefined && (
              <span className="text-muted-foreground">
                {formatPrice(action.protection_old_price)} →{' '}
                {formatPrice(action.protection_new_price)}
              </span>
            )}
        </div>
      )}

      {action.order_id_string && (
        <div className="mt-1 font-mono text-[10px] text-muted-foreground">
          {t('orderTradeId', language)}: {action.order_id_string}
        </div>
      )}

      {action.reasoning && (
        <div className="mt-1 line-clamp-2 text-[11px] text-muted-foreground">
          {action.reasoning}
        </div>
      )}

      {action.error && (
        <div className="mt-1 rounded border border-destructive/25 bg-destructive/10 p-1.5 text-[11px] font-medium text-foreground break-words">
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
        <h4 className="text-xs font-semibold uppercase tracking-wide text-foreground">
          {title}
        </h4>
        <div className="flex items-center gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={copy}
            className="h-6 border-border px-2 text-[10px] text-muted-foreground hover:text-foreground"
            title={t('decisionCard.copyToClipboard', language)}
          >
            {t('decisionCard.copy', language)}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={download}
            className="h-6 border-border px-2 text-[10px] text-muted-foreground hover:text-foreground"
            title={t('decisionCard.downloadAsFile', language)}
          >
            {t('decisionCard.save', language)}
          </Button>
        </div>
      </div>
      <pre className="max-h-72 overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-border bg-muted p-3 font-mono text-[11px] text-foreground">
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

  const rawOutput = decision.raw_response || decision.decision_json || ''

  return (
    <Dialog open={drawerOpen} onOpenChange={setDrawerOpen}>
      <div
        className="rounded-lg border border-border bg-card p-3 text-card-foreground transition-colors hover:border-primary/30"
        data-decision-kind={kind}
      >
        <div className="flex items-center justify-between gap-2">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-xs font-bold text-foreground">
                {t('cycle', language)} #{decision.cycle_number}
              </span>
              <span
                className={`rounded-full border px-2 py-0.5 text-[10px] font-bold tracking-wide ${badge.className}`}
              >
                {t(badge.key, language)}
              </span>
            </div>
            <div className="mt-0.5 text-[10px] text-muted-foreground">
              {new Date(decision.timestamp).toLocaleString()}
              {summary
                ? ` · ${summary.rounds}r/${summary.tool_calls}t · ${summary.total_tokens} tok`
                : ''}
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {onAskNofxi && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => onAskNofxi(decision)}
                className="h-7 gap-1 border-border bg-card px-2 text-[10px] font-semibold text-foreground hover:bg-accent hover:text-accent-foreground"
              >
                <MessageSquareText className="h-3 w-3" aria-hidden="true" />
                {t('workspace.askNofxi', language)}
              </Button>
            )}
            {hasAuditDetail && (
              <DialogTrigger asChild>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-7 shrink-0 border-primary/30 bg-accent px-2 text-[10px] font-semibold text-accent-foreground hover:bg-accent/80"
                >
                  {t('decisionCard.details', language)}
                </Button>
              </DialogTrigger>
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
          <div className="mt-2 rounded-md border border-destructive/25 bg-destructive/10 p-2 text-[11px] font-medium text-foreground break-words">
            {decision.error_message}
          </div>
        )}
      </div>

      <DialogContent className="flex max-h-[90vh] w-[calc(100vw-24px)] max-w-2xl flex-col overflow-hidden gap-0 border border-border bg-card p-0 text-card-foreground [&>button:last-of-type]:hidden sm:rounded-lg">
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b border-border px-4 py-3 sm:px-5">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <DialogTitle className="text-sm font-bold text-foreground">
                {t('cycle', language)} #{decision.cycle_number}
              </DialogTitle>
              <span
                className={`rounded-full border px-2 py-0.5 text-[10px] font-bold ${badge.className}`}
              >
                {t(badge.key, language)}
              </span>
            </div>
            <DialogDescription className="mt-1 text-xs text-muted-foreground">
              {new Date(decision.timestamp).toLocaleString()}
            </DialogDescription>
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setDrawerOpen(false)}
            className="shrink-0 border-border text-xs"
          >
            {t('decisionCard.closeDrawer', language)}
          </Button>
        </div>

        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto p-4 sm:p-5">
          {decision.error_message && (
            <div className="rounded-md border border-destructive/25 bg-destructive/10 p-3 text-xs font-medium text-foreground break-words">
              {decision.error_message}
            </div>
          )}

          {summary && (
            <section className="rounded-md border border-border bg-muted p-3 font-mono text-[11px] text-foreground">
              <div className="mb-1 text-[10px] font-bold uppercase text-muted-foreground">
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
                  <span className="text-foreground">
                    stop={summary.budget_stop_reason}
                  </span>
                )}
              </div>
            </section>
          )}

          {toolTrace.length > 0 && (
            <section className="space-y-2">
              <h4 className="text-xs font-semibold uppercase tracking-wide text-foreground">
                {t('decisionCard.toolTrace', language)} ({toolTrace.length})
              </h4>
              <div className="space-y-2">
                {toolTrace.map((trace, i) => (
                  <div
                    key={`${trace.tool_call_id}-${i}`}
                    className="rounded-md border border-border bg-muted p-2.5 font-mono text-[11px]"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="font-semibold text-primary">
                        r{trace.round} · {trace.tool_name}
                      </span>
                      <span className="text-[10px] text-muted-foreground">
                        {trace.duration_ms}ms
                        {trace.truncated ? ' · truncated' : ''}
                      </span>
                    </div>
                    {trace.arguments && (
                      <div className="mt-1 break-all text-[10px] text-muted-foreground">
                        args: {trace.arguments}
                      </div>
                    )}
                    <div className="mt-1 whitespace-pre-wrap break-words text-[10px] text-foreground">
                      {trace.result_summary}
                    </div>
                    {trace.error && (
                      <div className="mt-1 break-words text-[10px] font-medium text-foreground">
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
      </DialogContent>
    </Dialog>
  )
}
