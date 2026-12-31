import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  Clock,
  Loader2,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  X,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import { isStateChangedError, newClientRequestId } from '../../lib/api/traders'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import type {
  HandoverChoice,
  StartConfirmDecision,
  StartConfirmRequest,
  StartContextPosition,
  StartContextResponse,
} from '../../types'
import { formatPrice, formatQuantity } from '../../utils/format'
import { formatMoment } from './positionDisplay'
import {
  defaultUiChoiceForPosition,
  driftReasonLabel,
  isActiveNoTouch,
  isManualOnly,
  originLabel,
  restrictionLabel,
  type HandoverUiChoice,
} from './handoverDisplay'

interface StartHandoverModalProps {
  isOpen: boolean
  traderName: string
  context: StartContextResponse
  language: Language
  isRunning?: boolean
  initialChoiceByLifecycle?: Record<string, HandoverChoice>
  onConfirm: (
    request: StartConfirmRequest,
    reviewedContext: StartContextResponse
  ) => Promise<void>
  onRefreshContext: () => Promise<StartContextResponse>
  onClose: () => void
}

function buildInitialChoices(
  context: StartContextResponse,
  overrides?: Record<string, HandoverChoice>
): Record<string, HandoverUiChoice> {
  const map: Record<string, HandoverUiChoice> = {}
  for (const pos of context.positions) {
    map[pos.lifecycle_id] = defaultUiChoiceForPosition(
      pos,
      overrides?.[pos.lifecycle_id]
    )
  }
  return map
}

function protectionToneClass(pos: StartContextPosition): string {
  if (!pos.protection.readable || pos.protection.status === 'unreadable') {
    return 'bg-destructive/10 text-foreground border-destructive/25'
  }
  if (!pos.protection.coverage_valid) {
    return 'bg-amber-500/12 text-foreground border-amber-500/30'
  }
  if (pos.protection.status === 'both_active') {
    return 'bg-secondary text-secondary-foreground border-border'
  }
  return 'bg-accent text-accent-foreground border-primary/20'
}

function protectionStatusLabel(pos: StartContextPosition, language: Language): string {
  switch (pos.protection.status) {
    case 'both_active':
      return t('currentPositionFields.bothActive', language)
    case 'sl_only':
      return t('currentPositionFields.slOnly', language)
    case 'tp_only':
      return t('currentPositionFields.tpOnly', language)
    case 'missing':
      return t('currentPositionFields.missing', language)
    case 'unreadable':
      return t('currentPositionFields.unreadable', language)
    case 'not_captured':
      return t('currentPositionFields.notCaptured', language)
    default:
      return t('currentPositionFields.unreadable', language)
  }
}

function optionLabel(
  choice: HandoverUiChoice,
  pos: StartContextPosition,
  language: Language
): string {
  switch (choice) {
    case 'keep_restriction':
      return t('workspace.positions.choiceKeepRestriction', language, {
        time:
          pos.restriction.until > 0
            ? formatMoment(pos.restriction.until, language)
            : '—',
      })
    case 'take_over':
      return t('workspace.positions.choiceTakeOver', language)
    case 'manual_only':
      return t('workspace.positions.choiceManualOnly', language)
    case 'add_protection':
      return t('workspace.positions.choiceAddProtection', language)
    case 'close':
      return t('workspace.positions.choiceClose', language)
    default:
      return choice
  }
}

function formatNotional(value: number): string {
  return Number.isFinite(value) ? String(Number(value.toFixed(2))) : '--'
}

export function StartHandoverModal({
  isOpen,
  traderName,
  context: initialContext,
  language,
  isRunning,
  initialChoiceByLifecycle,
  onConfirm,
  onRefreshContext,
  onClose,
}: StartHandoverModalProps) {
  const [context, setContext] = useState<StartContextResponse>(initialContext)
  const [choices, setChoices] = useState<Record<string, HandoverUiChoice>>(() =>
    buildInitialChoices(initialContext, initialChoiceByLifecycle)
  )
  const [stopLosses, setStopLosses] = useState<Record<string, string>>({})
  const [stateChangedReason, setStateChangedReason] = useState<string | null>(
    null
  )
  const [errorMessage, setErrorMessage] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [nowMs, setNowMs] = useState(() => Date.now())
  const submittingRef = useRef(false)
  const refreshingRef = useRef(false)
  const returnFocusRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    setContext(initialContext)
    setChoices(buildInitialChoices(initialContext, initialChoiceByLifecycle))
    setStopLosses({})
    setStateChangedReason(null)
    setErrorMessage(null)
    setNowMs(Date.now())
  }, [initialContext, initialChoiceByLifecycle])

  useEffect(() => {
    if (!isOpen) return
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [isOpen])

  const secondsLeft = Math.max(
    0,
    Math.ceil((context.expires_at - nowMs) / 1000)
  )
  const isExpired = context.expires_at > 0 && nowMs >= context.expires_at

  const validationError = useMemo(() => {
    for (const pos of context.positions) {
      const choice = choices[pos.lifecycle_id]
      if (!choice) {
        return t('workspace.positions.pendingChoiceLabel', language)
      }
      if (choice === 'add_protection') {
        const parsed = Number(stopLosses[pos.lifecycle_id] ?? '')
        if (!Number.isFinite(parsed) || parsed <= 0) {
          return t('workspace.positions.stopLossRequired', language)
        }
      }
    }
    return null
  }, [choices, context.positions, language, stopLosses])

  const handleRefresh = useCallback(async () => {
    if (refreshingRef.current) return
    refreshingRef.current = true
    setRefreshing(true)
    setErrorMessage(null)
    try {
      const fresh = await onRefreshContext()
      setContext(fresh)
      setChoices(buildInitialChoices(fresh, initialChoiceByLifecycle))
      setStopLosses({})
      setNowMs(Date.now())
    } catch (err) {
      setErrorMessage(t('workspace.positions.refreshFailed', language))
    } finally {
      refreshingRef.current = false
      setRefreshing(false)
    }
  }, [initialChoiceByLifecycle, language, onRefreshContext])

  const handleSubmit = useCallback(async () => {
    if (
      submittingRef.current ||
      refreshingRef.current ||
      isExpired ||
      validationError
    ) {
      return
    }
    submittingRef.current = true
    setSubmitting(true)
    setErrorMessage(null)

    const decisions: StartConfirmDecision[] = []
    for (const pos of context.positions) {
      const selected = choices[pos.lifecycle_id]
      // Omit keep_restriction so the backend preserves active timed no_touch
      // and its deadline instead of rewriting it to permanent manual_only.
      if (!selected || selected === 'keep_restriction') continue
      if (selected === 'add_protection') {
        decisions.push({
          lifecycle_id: pos.lifecycle_id,
          choice: 'add_protection',
          stop_loss: Number(stopLosses[pos.lifecycle_id]),
        })
      } else {
        decisions.push({
          lifecycle_id: pos.lifecycle_id,
          choice: selected,
        })
      }
    }

    const request: StartConfirmRequest = {
      request_id: newClientRequestId('start'),
      context_id: context.context_id,
      decisions,
    }

    try {
      await onConfirm(request, context)
    } catch (err) {
      const stateChanged = isStateChangedError(err)
      if (stateChanged) {
        setStateChangedReason(stateChanged.reason)
        await handleRefresh()
      } else {
        setErrorMessage(t('operationFailed', language))
      }
    } finally {
      submittingRef.current = false
      setSubmitting(false)
    }
  }, [
    choices,
    context,
    handleRefresh,
    isExpired,
    language,
    onConfirm,
    stopLosses,
    validationError,
  ])

  const bySymbolEntries = Object.entries(context.risk.by_symbol ?? {})

  return (
    <Dialog
      open={isOpen}
      onOpenChange={(open) => {
        if (!open && !submitting) onClose()
      }}
    >
      <DialogContent
        data-testid="start-handover-modal"
        onOpenAutoFocus={() => {
          const active = document.activeElement
          returnFocusRef.current =
            active instanceof HTMLElement &&
            active !== document.body &&
            active !== document.documentElement
              ? active
              : null
        }}
        onEscapeKeyDown={(e) => {
          if (submitting) e.preventDefault()
        }}
        onCloseAutoFocus={(e) => {
          const el = returnFocusRef.current
          if (
            el &&
            el !== document.body &&
            el !== document.documentElement &&
            el.isConnected
          ) {
            e.preventDefault()
            el.focus()
          }
        }}
        className="flex max-h-[92vh] w-[calc(100vw-24px)] max-w-3xl flex-col overflow-hidden gap-0 border border-border bg-card p-0 text-card-foreground [&>button:last-of-type]:hidden"
      >
        <div className="flex shrink-0 items-start justify-between gap-3 border-b border-border px-4 py-3 sm:px-5 sm:py-4">
          <div className="min-w-0">
            <DialogTitle className="text-base font-semibold text-foreground sm:text-lg">
              {t('workspace.positions.modalTitle', language)}
            </DialogTitle>
            <DialogDescription className="mt-1 break-words text-xs text-muted-foreground">
              {t('workspace.positions.modalSubtitle', language, {
                trader: traderName,
              })}
            </DialogDescription>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => {
              if (!submitting) onClose()
            }}
            disabled={submitting}
            aria-label={t('traderConfigView.close', language)}
            className="h-8 w-8 shrink-0 text-muted-foreground hover:text-foreground"
          >
            <X className="h-4 w-4" aria-hidden="true" />
          </Button>
        </div>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3 sm:px-5 sm:py-4">
          {isRunning && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-foreground"
            >
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
              <span>{t('workspace.positions.runningWarning', language)}</span>
            </div>
          )}

          {stateChangedReason && (
            <div
              role="alert"
              data-testid="handover-state-changed-banner"
              className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2.5 text-xs text-foreground"
            >
              <div className="min-w-0 space-y-0.5">
                <div className="font-semibold">
                  {t('workspace.positions.stateChangedTitle', language)}
                </div>
                <div>{driftReasonLabel(stateChangedReason, language)}</div>
              </div>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void handleRefresh()}
                disabled={refreshing}
                className="h-auto shrink-0 border-border bg-card px-2.5 py-1 text-xs font-semibold text-foreground"
              >
                <RefreshCw
                  className={`h-3 w-3 ${refreshing ? 'animate-spin' : ''}`}
                  aria-hidden="true"
                />
                {t('workspace.positions.refreshContext', language)}
              </Button>
            </div>
          )}

          {isExpired && (
            <div
              role="alert"
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-foreground"
            >
              <span>{t('workspace.positions.expiredBanner', language)}</span>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void handleRefresh()}
                disabled={refreshing}
                className="h-auto border-border bg-card px-2.5 py-1 text-xs font-semibold text-foreground"
              >
                <RefreshCw
                  className={`h-3 w-3 ${refreshing ? 'animate-spin' : ''}`}
                  aria-hidden="true"
                />
                {t('workspace.positions.refreshContext', language)}
              </Button>
            </div>
          )}

          {errorMessage && (
            <div
              role="alert"
              className="rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2 text-xs font-medium text-foreground"
            >
              {errorMessage}
            </div>
          )}

          <div className="grid grid-cols-1 gap-2 rounded-lg border border-border bg-muted p-3 text-xs sm:grid-cols-3">
            <div className="min-w-0">
              <div className="text-[11px] text-muted-foreground">
                {t('workspace.positions.strategyVersion', language)}
              </div>
              <div className="mt-0.5 break-words font-mono font-semibold text-foreground">
                {context.strategy.id} · v{context.strategy.version}
              </div>
            </div>
            <div className="min-w-0">
              <div className="text-[11px] text-muted-foreground">
                {t('workspace.positions.contextId', language)}
              </div>
              <div className="mt-0.5 break-all font-mono text-foreground">
                {context.context_id.slice(0, 12)}
              </div>
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-1 text-[11px] text-muted-foreground">
                <Clock className="h-3 w-3" aria-hidden="true" />
                <span>
                  {t('workspace.positions.expiresAt', language, {
                    time: formatMoment(context.expires_at, language),
                  })}
                </span>
              </div>
              <div
                className="mt-0.5 font-mono font-semibold text-foreground"
              >
                {t('workspace.positions.secondsLeft', language, {
                  seconds: secondsLeft,
                })}
              </div>
            </div>
          </div>

          <section className="rounded-lg border border-border bg-card p-3 text-xs">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-semibold text-foreground">
                {t('workspace.positions.riskSummary', language)}
              </span>
              <div className="flex flex-wrap items-center gap-1.5">
                <span
                  className={`rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                    context.risk.exposure_known
                      ? 'bg-secondary text-secondary-foreground'
                      : 'bg-destructive/10 text-foreground'
                  }`}
                >
                  {context.risk.exposure_known
                    ? t('workspace.positions.exposureKnown', language)
                    : t('workspace.positions.exposureUnknown', language)}
                </span>
                <span
                  className={`rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                    context.risk.add_risk_allowed
                      ? 'bg-secondary text-secondary-foreground'
                      : 'bg-destructive/10 text-foreground'
                  }`}
                >
                  {context.risk.add_risk_allowed
                    ? t('workspace.positions.addRiskAllowed', language)
                    : t('workspace.positions.addRiskBlocked', language)}
                </span>
              </div>
            </div>

            {!context.risk.exposure_known && (
              <p className="mt-1.5 font-medium text-foreground">
                {context.risk.blocked_reason ||
                  t('workspace.positions.exposureUnknownReason', language)}
              </p>
            )}

            <div className="mt-2 grid grid-cols-1 gap-2 sm:grid-cols-3">
              <div>
                <span className="text-muted-foreground">
                  {t('workspace.positions.positionNotional', language)}:{' '}
                </span>
                <span className="font-mono font-semibold text-foreground">
                  {formatNotional(context.risk.position_notional)}
                </span>
              </div>
              <div>
                <span className="text-muted-foreground">
                  {t('workspace.positions.pendingNotional', language)}:{' '}
                </span>
                <span className="font-mono font-semibold text-foreground">
                  {formatNotional(context.risk.pending_worst_case_notional)}
                </span>
              </div>
              <div>
                <span className="text-muted-foreground">
                  {t('workspace.positions.totalNotional', language)}:{' '}
                </span>
                <span className="font-mono font-semibold text-foreground">
                  {formatNotional(context.risk.total_notional)}
                </span>
              </div>
            </div>

            {bySymbolEntries.length > 0 && (
              <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                <span>{t('workspace.positions.bySymbol', language)}:</span>
                {bySymbolEntries.map(([symbol, amount]) => (
                  <span
                    key={symbol}
                    className="rounded bg-muted px-1.5 py-0.5 font-mono text-foreground"
                  >
                    {symbol} {formatNotional(amount)}
                  </span>
                ))}
              </div>
            )}
          </section>

          <section className="space-y-2.5">
            <h3 className="text-xs font-semibold text-foreground">
              {t('workspace.positions.allPositionsTitle', language, {
                count: context.positions.length,
              })}
            </h3>

            {context.positions.map((pos) => {
              const isLong = pos.side.toLowerCase() === 'long'
              const activeNoTouch = isActiveNoTouch(pos)
              const manualOnly = isManualOnly(pos)
              const selected = choices[pos.lifecycle_id] ?? ''
              const needsAction =
                !pos.protection.coverage_valid &&
                pos.handover.default === '' &&
                !activeNoTouch &&
                !manualOnly

              const uiOptions: HandoverUiChoice[] = activeNoTouch
                ? ['keep_restriction', 'manual_only']
                : pos.handover.choices

              return (
                <div
                  key={pos.lifecycle_id}
                  data-testid={`handover-pos-${pos.lifecycle_id}`}
                  className="space-y-2.5 rounded-lg border border-border bg-card p-3 text-xs"
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-mono text-sm font-semibold text-foreground">
                        {pos.symbol}
                      </span>
                      <span
                        className={`rounded px-1.5 py-0.5 text-[10px] font-bold uppercase ${
                          isLong
                            ? 'bg-secondary text-secondary-foreground'
                            : 'bg-muted text-foreground'
                        }`}
                      >
                        {t(isLong ? 'long' : 'short', language)}
                      </span>
                      <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                        {originLabel(pos, language)}
                      </span>
                      {manualOnly && (
                        <span className="rounded bg-secondary px-1.5 py-0.5 text-[11px] font-semibold text-secondary-foreground">
                          {restrictionLabel(pos, language)}
                        </span>
                      )}
                      {pos.restriction.type === 'no_touch' && (
                        <span
                          className={`rounded px-1.5 py-0.5 text-[11px] font-semibold ${
                            activeNoTouch
                              ? 'bg-accent text-accent-foreground'
                              : 'bg-muted text-muted-foreground'
                          }`}
                        >
                          {restrictionLabel(pos, language)}
                        </span>
                      )}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-muted-foreground">
                      <span>
                        {t('workspace.positions.quantity', language)}:{' '}
                        <strong className="text-foreground">
                          {formatQuantity(pos.quantity)}
                        </strong>
                      </span>
                      <span>
                        {t('workspace.positions.entryPrice', language)}:{' '}
                        <strong className="text-foreground">
                          {formatPrice(pos.entry_price)}
                        </strong>
                      </span>
                      <span>
                        {t('workspace.positions.markPrice', language)}:{' '}
                        <strong className="text-foreground">
                          {formatPrice(pos.mark_price)}
                        </strong>
                      </span>
                    </div>
                  </div>

                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    <div
                      className={`rounded border px-2.5 py-1.5 text-[11px] ${protectionToneClass(pos)}`}
                    >
                      <div className="flex items-center gap-1 font-semibold">
                        {pos.protection.coverage_valid ? (
                          <ShieldCheck className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                        ) : (
                          <ShieldAlert className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                        )}
                        <span>
                          {t('workspace.positions.protectionLabel', language)}:{' '}
                          {protectionStatusLabel(pos, language)}
                        </span>
                      </div>
                      <div className="mt-0.5 font-mono">
                        SL {pos.protection.stop_loss > 0 ? pos.protection.stop_loss : '—'} · TP{' '}
                        {pos.protection.take_profit > 0 ? pos.protection.take_profit : '—'} ·{' '}
                        {pos.protection.readable
                          ? t('workspace.positions.protectionReadable', language)
                          : t('workspace.positions.protectionUnreadable', language)}
                      </div>
                      {pos.protection.reason && (
                        <div className="mt-0.5 break-words">
                          {pos.protection.reason}
                        </div>
                      )}
                    </div>

                    <div className="rounded border border-border bg-muted px-2.5 py-1.5 text-[11px] text-foreground">
                      <div className="font-semibold text-foreground">
                        {t('workspace.positions.permissionsLabel', language)}
                      </div>
                      <div className="mt-0.5 flex flex-wrap gap-1.5">
                        {pos.permissions.visible && (
                          <span className="rounded bg-card px-1.5 py-0.5 text-foreground">
                            {t('workspace.positions.permVisible', language)}
                          </span>
                        )}
                        <span
                          className={`rounded px-1.5 py-0.5 ${
                            pos.permissions.manage
                              ? 'bg-secondary text-secondary-foreground'
                              : 'bg-amber-500/12 text-foreground'
                          }`}
                        >
                          {pos.permissions.manage
                            ? t('workspace.positions.permManage', language)
                            : t('workspace.positions.permManageBlocked', language)}
                        </span>
                        <span
                          className={`rounded px-1.5 py-0.5 ${
                            pos.permissions.add_risk
                              ? 'bg-secondary text-secondary-foreground'
                              : 'bg-destructive/10 text-foreground'
                          }`}
                        >
                          {pos.permissions.add_risk
                            ? t('workspace.positions.permAddRisk', language)
                            : t('workspace.positions.permAddRiskBlocked', language)}
                        </span>
                        {!pos.exposure_known && (
                          <span className="rounded bg-destructive/10 px-1.5 py-0.5 font-semibold text-foreground">
                            {t('workspace.positions.badgeExposureUnknown', language)}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  <div className="rounded border border-border bg-muted px-2.5 py-1.5 text-[11px]">
                    <div className="flex flex-wrap items-center gap-2 font-semibold text-foreground">
                      <span>
                        {t('workspace.positions.pendingOrdersLabel', language, {
                          count: pos.pending_orders.length,
                        })}
                      </span>
                      {pos.conflict_pending && (
                        <span className="rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] text-foreground">
                          {t('workspace.positions.conflictPending', language)}
                        </span>
                      )}
                    </div>
                    {pos.pending_orders.length === 0 ? (
                      <div className="mt-0.5 text-muted-foreground">
                        {t('workspace.positions.noPendingOrders', language)}
                      </div>
                    ) : (
                      <div className="mt-1 space-y-1 font-mono text-muted-foreground">
                        {pos.pending_orders.map((order) => (
                          <div
                            key={order.order_id}
                            className="flex flex-wrap items-center gap-x-2 gap-y-0.5 break-all"
                          >
                            <span className="text-foreground">
                              {order.order_id}
                            </span>
                            <span>
                              {order.side} {order.type}
                            </span>
                            <span>
                              qty={formatQuantity(order.quantity)} @{' '}
                              {order.price > 0
                                ? formatPrice(order.price)
                                : formatPrice(order.stop_price)}
                            </span>
                            {order.reduce_only && (
                              <span className="font-semibold text-foreground">
                                {t('workspace.positions.reduceOnly', language)}
                              </span>
                            )}
                            <span>
                              {t('workspace.positions.worstCase', language)}:{' '}
                              {formatNotional(order.worst_case_exposure)}
                            </span>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>

                  {activeNoTouch && (
                    <p className="text-[11px] text-accent-foreground">
                      {t('workspace.positions.restrictionKeepHint', language)}
                    </p>
                  )}

                  {needsAction && (
                    <p className="font-semibold text-foreground">
                      {t('workspace.positions.pendingChoiceLabel', language)}
                    </p>
                  )}

                  <div className="flex flex-wrap gap-2">
                    {uiOptions.map((choice) => (
                      <label
                        key={choice}
                        className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs transition-colors ${
                          selected === choice
                            ? 'border-primary bg-accent font-semibold text-accent-foreground'
                            : 'border-border bg-card text-foreground hover:bg-muted'
                        }`}
                      >
                        <input
                          type="radio"
                          name={`choice-${pos.lifecycle_id}`}
                          value={choice}
                          checked={selected === choice}
                          onChange={() =>
                            setChoices((prev) => ({
                              ...prev,
                              [pos.lifecycle_id]: choice,
                            }))
                          }
                          className="accent-primary"
                        />
                        <span>{optionLabel(choice, pos, language)}</span>
                      </label>
                    ))}
                  </div>

                  {selected === 'add_protection' && (
                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      <label
                        htmlFor={`stop-loss-${pos.lifecycle_id}`}
                        className="text-xs font-medium text-foreground"
                      >
                        {t('workspace.positions.stopLossInputLabel', language)}
                      </label>
                      <Input
                        id={`stop-loss-${pos.lifecycle_id}`}
                        type="number"
                        min="0"
                        step="any"
                        value={stopLosses[pos.lifecycle_id] ?? ''}
                        onChange={(e) =>
                          setStopLosses((prev) => ({
                            ...prev,
                            [pos.lifecycle_id]: e.target.value,
                          }))
                        }
                        onKeyDown={(e) => {
                          if (
                            e.nativeEvent.isComposing ||
                            e.keyCode === 229
                          ) {
                            return
                          }
                          if (e.key === 'Enter') {
                            e.preventDefault()
                            void handleSubmit()
                          }
                        }}
                        placeholder={t(
                          'workspace.positions.stopLossPlaceholder',
                          language
                        )}
                        className="w-full max-w-[220px] border-input bg-card font-mono text-xs text-foreground"
                      />
                    </div>
                  )}
                </div>
              )
            })}
          </section>
        </div>

        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-t border-border bg-muted/50 px-4 py-3 sm:px-5">
          <div className="text-xs font-medium text-foreground">
            {validationError && !isExpired ? validationError : ''}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={onClose}
              disabled={submitting}
              className="border-border text-xs font-semibold"
            >
              {t('workspace.positions.cancel', language)}
            </Button>
            <Button
              type="button"
              size="sm"
              onClick={() => void handleSubmit()}
              disabled={
                submitting || refreshing || isExpired || Boolean(validationError)
              }
              aria-busy={submitting}
              className="gap-1.5 text-xs font-semibold"
            >
              {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
              {submitting
                ? t('workspace.positions.submitting', language)
                : t('workspace.positions.confirmStart', language)}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}
