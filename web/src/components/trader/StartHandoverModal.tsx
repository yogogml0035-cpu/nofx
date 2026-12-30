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
    return 'bg-nofx-danger/10 text-nofx-danger border-nofx-danger/25'
  }
  if (!pos.protection.coverage_valid) {
    return 'bg-amber-500/12 text-amber-800 border-amber-500/30'
  }
  if (pos.protection.status === 'both_active') {
    return 'bg-nofx-success/10 text-nofx-success border-nofx-success/25'
  }
  return 'bg-[#edf2ff] text-[#295be8] border-[#c8d7fc]'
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

  useEffect(() => {
    if (!isOpen) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.isComposing || event.keyCode === 229) return
      if (event.key === 'Escape') {
        event.preventDefault()
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [isOpen, onClose])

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
      setErrorMessage(
        err instanceof Error && err.message
          ? `${t('workspace.positions.refreshFailed', language)} (${err.message})`
          : t('workspace.positions.refreshFailed', language)
      )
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
        setErrorMessage(
          err instanceof Error && err.message
            ? err.message
            : t('operationFailed', language)
        )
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

  if (!isOpen) return null

  const bySymbolEntries = Object.entries(context.risk.by_symbol ?? {})

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-[#192434]/50 p-2 sm:p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="start-handover-modal-title"
      data-testid="start-handover-modal"
    >
      <div className="flex max-h-[92vh] w-full max-w-3xl flex-col overflow-hidden rounded-xl border border-[var(--line)] bg-white shadow-2xl">
        <div className="flex items-start justify-between gap-3 border-b border-[var(--line)] px-4 py-3 sm:px-5 sm:py-4">
          <div className="min-w-0">
            <h2
              id="start-handover-modal-title"
              className="text-base font-semibold text-nofx-text-main sm:text-lg"
            >
              {t('workspace.positions.modalTitle', language)}
            </h2>
            <p className="mt-1 text-xs text-nofx-text-muted">
              {t('workspace.positions.modalSubtitle', language, {
                trader: traderName,
              })}
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label={t('workspace.positions.cancel', language)}
            className="shrink-0 rounded-md p-1 text-nofx-text-muted hover:bg-[#f4f7fc] hover:text-nofx-text-main"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3 sm:px-5 sm:py-4">
          {isRunning && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-amber-900"
            >
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <span>{t('workspace.positions.runningWarning', language)}</span>
            </div>
          )}

          {stateChangedReason && (
            <div
              role="alert"
              data-testid="handover-state-changed-banner"
              className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-nofx-danger/35 bg-nofx-danger/10 px-3 py-2.5 text-xs text-nofx-danger"
            >
              <div className="min-w-0 space-y-0.5">
                <div className="font-semibold">
                  {t('workspace.positions.stateChangedTitle', language)}
                </div>
                <div>{driftReasonLabel(stateChangedReason, language)}</div>
              </div>
              <button
                type="button"
                onClick={() => void handleRefresh()}
                disabled={refreshing}
                className="inline-flex shrink-0 items-center gap-1 rounded border border-nofx-danger/40 bg-white px-2.5 py-1 font-semibold text-nofx-danger hover:bg-nofx-danger/5 disabled:opacity-60"
              >
                <RefreshCw
                  className={`h-3 w-3 ${refreshing ? 'animate-spin' : ''}`}
                />
                {t('workspace.positions.refreshContext', language)}
              </button>
            </div>
          )}

          {isExpired && (
            <div
              role="alert"
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-900"
            >
              <span>{t('workspace.positions.expiredBanner', language)}</span>
              <button
                type="button"
                onClick={() => void handleRefresh()}
                disabled={refreshing}
                className="inline-flex items-center gap-1 rounded border border-amber-600/30 bg-white px-2.5 py-1 font-semibold text-amber-900 hover:bg-amber-50 disabled:opacity-60"
              >
                <RefreshCw
                  className={`h-3 w-3 ${refreshing ? 'animate-spin' : ''}`}
                />
                {t('workspace.positions.refreshContext', language)}
              </button>
            </div>
          )}

          {errorMessage && (
            <div
              role="alert"
              className="rounded-lg border border-nofx-danger/35 bg-nofx-danger/10 px-3 py-2 text-xs text-nofx-danger"
            >
              {errorMessage}
            </div>
          )}

          <div className="grid grid-cols-1 gap-2 rounded-lg border border-[var(--line)] bg-[#f8fafd] p-3 text-xs sm:grid-cols-3">
            <div className="min-w-0">
              <div className="text-[11px] text-nofx-text-muted">
                {t('workspace.positions.strategyVersion', language)}
              </div>
              <div className="mt-0.5 truncate font-mono font-semibold text-nofx-text-main">
                {context.strategy.id} · v{context.strategy.version}
              </div>
            </div>
            <div className="min-w-0">
              <div className="text-[11px] text-nofx-text-muted">
                {t('workspace.positions.contextId', language)}
              </div>
              <div
                className="mt-0.5 truncate font-mono text-nofx-text-main"
                title={context.context_id}
              >
                {context.context_id.slice(0, 12)}
              </div>
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-1 text-[11px] text-nofx-text-muted">
                <Clock className="h-3 w-3" />
                <span>
                  {t('workspace.positions.expiresAt', language, {
                    time: formatMoment(context.expires_at, language),
                  })}
                </span>
              </div>
              <div
                className={`mt-0.5 font-mono font-semibold ${
                  isExpired ? 'text-nofx-danger' : 'text-nofx-text-main'
                }`}
              >
                {t('workspace.positions.secondsLeft', language, {
                  seconds: secondsLeft,
                })}
              </div>
            </div>
          </div>

          <section className="rounded-lg border border-[var(--line)] bg-white p-3 text-xs">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-semibold text-nofx-text-main">
                {t('workspace.positions.riskSummary', language)}
              </span>
              <div className="flex flex-wrap items-center gap-1.5">
                <span
                  className={`rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                    context.risk.exposure_known
                      ? 'bg-nofx-success/10 text-nofx-success'
                      : 'bg-nofx-danger/10 text-nofx-danger'
                  }`}
                >
                  {context.risk.exposure_known
                    ? t('workspace.positions.exposureKnown', language)
                    : t('workspace.positions.exposureUnknown', language)}
                </span>
                <span
                  className={`rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                    context.risk.add_risk_allowed
                      ? 'bg-nofx-success/10 text-nofx-success'
                      : 'bg-nofx-danger/10 text-nofx-danger'
                  }`}
                >
                  {context.risk.add_risk_allowed
                    ? t('workspace.positions.addRiskAllowed', language)
                    : t('workspace.positions.addRiskBlocked', language)}
                </span>
              </div>
            </div>

            {!context.risk.exposure_known && (
              <p className="mt-1.5 text-nofx-danger">
                {context.risk.blocked_reason ||
                  t('workspace.positions.exposureUnknownReason', language)}
              </p>
            )}

            <div className="mt-2 grid grid-cols-1 gap-2 sm:grid-cols-3">
              <div>
                <span className="text-nofx-text-muted">
                  {t('workspace.positions.positionNotional', language)}:{' '}
                </span>
                <span className="font-mono font-semibold text-nofx-text-main">
                  {formatNotional(context.risk.position_notional)}
                </span>
              </div>
              <div>
                <span className="text-nofx-text-muted">
                  {t('workspace.positions.pendingNotional', language)}:{' '}
                </span>
                <span className="font-mono font-semibold text-nofx-text-main">
                  {formatNotional(context.risk.pending_worst_case_notional)}
                </span>
              </div>
              <div>
                <span className="text-nofx-text-muted">
                  {t('workspace.positions.totalNotional', language)}:{' '}
                </span>
                <span className="font-mono font-semibold text-nofx-text-main">
                  {formatNotional(context.risk.total_notional)}
                </span>
              </div>
            </div>

            {bySymbolEntries.length > 0 && (
              <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px] text-nofx-text-muted">
                <span>{t('workspace.positions.bySymbol', language)}:</span>
                {bySymbolEntries.map(([symbol, amount]) => (
                  <span
                    key={symbol}
                    className="rounded bg-[#f4f7fc] px-1.5 py-0.5 font-mono text-nofx-text-main"
                  >
                    {symbol} {formatNotional(amount)}
                  </span>
                ))}
              </div>
            )}
          </section>

          <section className="space-y-2.5">
            <h3 className="text-xs font-semibold text-nofx-text-main">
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
                  className="space-y-2.5 rounded-lg border border-[var(--line)] bg-white p-3 text-xs"
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-mono text-sm font-semibold text-nofx-text-main">
                        {pos.symbol}
                      </span>
                      <span
                        className={`rounded px-1.5 py-0.5 text-[10px] font-bold uppercase ${
                          isLong
                            ? 'bg-nofx-success/10 text-nofx-success'
                            : 'bg-nofx-danger/10 text-nofx-danger'
                        }`}
                      >
                        {t(isLong ? 'long' : 'short', language)}
                      </span>
                      <span className="rounded bg-[#f4f7fc] px-1.5 py-0.5 text-[11px] text-nofx-text-muted">
                        {originLabel(pos, language)}
                      </span>
                      {manualOnly && (
                        <span className="rounded bg-slate-200 px-1.5 py-0.5 text-[11px] font-semibold text-slate-800">
                          {restrictionLabel(pos, language)}
                        </span>
                      )}
                      {pos.restriction.type === 'no_touch' && (
                        <span
                          className={`rounded px-1.5 py-0.5 text-[11px] font-semibold ${
                            activeNoTouch
                              ? 'bg-indigo-100 text-indigo-800'
                              : 'bg-[#edf1f7] text-nofx-text-muted'
                          }`}
                        >
                          {restrictionLabel(pos, language)}
                        </span>
                      )}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-nofx-text-muted">
                      <span>
                        {t('workspace.positions.quantity', language)}:{' '}
                        <strong className="text-nofx-text-main">
                          {formatQuantity(pos.quantity)}
                        </strong>
                      </span>
                      <span>
                        {t('workspace.positions.entryPrice', language)}:{' '}
                        <strong className="text-nofx-text-main">
                          {formatPrice(pos.entry_price)}
                        </strong>
                      </span>
                      <span>
                        {t('workspace.positions.markPrice', language)}:{' '}
                        <strong className="text-nofx-text-main">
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
                          <ShieldCheck className="h-3.5 w-3.5 shrink-0" />
                        ) : (
                          <ShieldAlert className="h-3.5 w-3.5 shrink-0" />
                        )}
                        <span>
                          {t('workspace.positions.protectionLabel', language)}:{' '}
                          {pos.protection.status}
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

                    <div className="rounded border border-[var(--line)] bg-[#f8fafd] px-2.5 py-1.5 text-[11px] text-nofx-text-muted">
                      <div className="font-semibold text-nofx-text-main">
                        {t('workspace.positions.permissionsLabel', language)}
                      </div>
                      <div className="mt-0.5 flex flex-wrap gap-1.5">
                        {pos.permissions.visible && (
                          <span className="rounded bg-white px-1.5 py-0.5 text-nofx-text-main">
                            {t('workspace.positions.permVisible', language)}
                          </span>
                        )}
                        <span
                          className={`rounded px-1.5 py-0.5 ${
                            pos.permissions.manage
                              ? 'bg-nofx-success/10 text-nofx-success'
                              : 'bg-amber-500/12 text-amber-800'
                          }`}
                        >
                          {pos.permissions.manage
                            ? t('workspace.positions.permManage', language)
                            : t('workspace.positions.permManageBlocked', language)}
                        </span>
                        <span
                          className={`rounded px-1.5 py-0.5 ${
                            pos.permissions.add_risk
                              ? 'bg-nofx-success/10 text-nofx-success'
                              : 'bg-nofx-danger/10 text-nofx-danger'
                          }`}
                        >
                          {pos.permissions.add_risk
                            ? t('workspace.positions.permAddRisk', language)
                            : t('workspace.positions.permAddRiskBlocked', language)}
                        </span>
                        {!pos.exposure_known && (
                          <span className="rounded bg-nofx-danger/10 px-1.5 py-0.5 font-semibold text-nofx-danger">
                            {t('workspace.positions.badgeExposureUnknown', language)}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  <div className="rounded border border-[var(--line)] bg-[#f8fafd] px-2.5 py-1.5 text-[11px]">
                    <div className="flex flex-wrap items-center gap-2 font-semibold text-nofx-text-main">
                      <span>
                        {t('workspace.positions.pendingOrdersLabel', language, {
                          count: pos.pending_orders.length,
                        })}
                      </span>
                      {pos.conflict_pending && (
                        <span className="rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] text-amber-800">
                          {t('workspace.positions.conflictPending', language)}
                        </span>
                      )}
                    </div>
                    {pos.pending_orders.length === 0 ? (
                      <div className="mt-0.5 text-nofx-text-muted">
                        {t('workspace.positions.noPendingOrders', language)}
                      </div>
                    ) : (
                      <div className="mt-1 space-y-1 font-mono text-nofx-text-muted">
                        {pos.pending_orders.map((order) => (
                          <div
                            key={order.order_id}
                            className="flex flex-wrap items-center gap-x-2 gap-y-0.5 break-all"
                          >
                            <span className="text-nofx-text-main">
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
                              <span className="text-nofx-success">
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
                    <p className="text-[11px] text-indigo-800">
                      {t('workspace.positions.restrictionKeepHint', language)}
                    </p>
                  )}

                  {needsAction && (
                    <p className="font-semibold text-amber-800">
                      {t('workspace.positions.pendingChoiceLabel', language)}
                    </p>
                  )}

                  <div className="flex flex-wrap gap-2">
                    {uiOptions.map((choice) => (
                      <label
                        key={choice}
                        className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs transition-colors ${
                          selected === choice
                            ? 'border-[#295be8] bg-[#edf2ff] font-semibold text-[#295be8]'
                            : 'border-[var(--line)] bg-white text-nofx-text-main hover:bg-[#f4f7fc]'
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
                          className="accent-[#295be8]"
                        />
                        <span>{optionLabel(choice, pos, language)}</span>
                      </label>
                    ))}
                  </div>

                  {selected === 'add_protection' && (
                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      <label
                        htmlFor={`stop-loss-${pos.lifecycle_id}`}
                        className="text-xs font-medium text-nofx-text-main"
                      >
                        {t('workspace.positions.stopLossInputLabel', language)}
                      </label>
                      <input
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
                        className="w-full max-w-[220px] rounded-md border border-[var(--line)] bg-white px-2.5 py-1.5 font-mono text-xs text-nofx-text-main focus:border-[#295be8] focus:outline-none"
                      />
                    </div>
                  )}
                </div>
              )
            })}
          </section>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] bg-[#f8fafd] px-4 py-3 sm:px-5">
          <div className="text-[11px] text-amber-800">
            {validationError && !isExpired ? validationError : ''}
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="rounded-lg border border-[var(--line)] bg-white px-3.5 py-2 text-xs font-semibold text-nofx-text-main hover:bg-[#f4f7fc]"
            >
              {t('workspace.positions.cancel', language)}
            </button>
            <button
              type="button"
              onClick={() => void handleSubmit()}
              disabled={
                submitting || refreshing || isExpired || Boolean(validationError)
              }
              aria-busy={submitting}
              className="inline-flex items-center gap-1.5 rounded-lg bg-[#295be8] px-4 py-2 text-xs font-semibold text-white hover:bg-[#204bc4] disabled:cursor-not-allowed disabled:opacity-50"
            >
              {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {submitting
                ? t('workspace.positions.submitting', language)
                : t('workspace.positions.confirmStart', language)}
            </button>
          </div>
        </div>
      </div>
    </div>
  )
}
