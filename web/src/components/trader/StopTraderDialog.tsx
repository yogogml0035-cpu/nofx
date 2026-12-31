import { useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, Loader2, RefreshCw, ShieldAlert } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import { api } from '../../lib/api'
import { newClientRequestId } from '../../lib/api/traders'
import type { StopContextResponse } from '../../types'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from '../ui/alert-dialog'
import { Button } from '@/components/ui/button'
import {
  emitStopToast,
  formatStopError,
  formatStopResult,
  type StopOutcomeKind,
} from './stopResult'

interface StopTraderDialogProps {
  isOpen: boolean
  traderName: string
  context: StopContextResponse | null
  contextLoadFailed?: boolean
  language: Language
  isSubmitting: boolean
  onConfirm: () => void
  onCancel: () => void
}

export interface StopPreviewListProps {
  context: StopContextResponse | null
  contextLoadFailed?: boolean
  language: Language
  compact?: boolean
}

export function StopPreviewList({
  context,
  contextLoadFailed,
  language,
  compact = false,
}: StopPreviewListProps) {
  const gridScope = context?.grid_cancel_scope ?? null
  const gridOrderIds = Array.isArray(
    gridScope?.cancel_own_unfilled_risk_increasing_order_ids
  )
    ? gridScope.cancel_own_unfilled_risk_increasing_order_ids
    : null
  const emergencyActions = (context?.emergency_actions ?? []).filter(
    (action) => action.authorized
  )
  const itemClass = compact
    ? 'rounded-lg border border-border bg-muted px-2.5 py-1.5'
    : 'rounded-lg border border-border bg-muted px-3 py-2'

  return (
    <div
      className={compact ? 'space-y-1.5 text-[11px]' : 'space-y-2.5 text-xs'}
    >
      {contextLoadFailed ? (
        <div className="rounded-lg border border-amber-500/35 bg-amber-500/12 px-2.5 py-1.5 text-foreground">
          {t('traders.stop.contextLoadFailed', language)}
        </div>
      ) : null}

      <ul
        className={`${compact ? 'space-y-1.5' : 'space-y-2.5'} text-foreground`}
      >
        <li className={itemClass}>
          <div className="font-semibold text-foreground">
            {t('traders.stop.inFlightLabel', language)}
          </div>
          <p className="mt-0.5 break-words text-foreground">
            {t('traders.stop.inFlightBody', language)}
          </p>
        </li>

        <li className={itemClass}>
          <div className="flex items-center gap-1.5 font-semibold text-foreground">
            <ShieldAlert className="h-3.5 w-3.5 shrink-0 text-foreground" aria-hidden="true" />
            <span>{t('traders.stop.emergencyLabel', language)}</span>
          </div>
          {emergencyActions.length > 0 ? (
            <ul className="mt-1 list-disc space-y-1 pl-4 text-foreground">
              {emergencyActions.map((action, idx) => (
                <li key={`${action.kind}-${idx}`} className="break-words">
                  {action.description}
                </li>
              ))}
            </ul>
          ) : (
            <p className="mt-0.5 break-words text-foreground">
              {t('traders.stop.emergencyNone', language)}
            </p>
          )}
        </li>

        <li className={itemClass}>
          <div className="font-semibold text-foreground">
            {t('traders.stop.gridLabel', language)}
          </div>
          {gridScope ? (
            <div className="mt-0.5 space-y-1 text-foreground">
              {gridScope.analysis_only ? (
                <p className="break-words font-medium text-foreground">
                  {t('traders.stop.gridAnalysisOnly', language)}
                </p>
              ) : null}
              {gridOrderIds === null ? (
                !gridScope.analysis_only ? (
                  <p className="break-words">
                    {t('traders.stop.gridGenericBody', language)}
                  </p>
                ) : null
              ) : gridOrderIds.length > 0 ? (
                <>
                  <p className="break-words">
                    {t('traders.stop.gridCountBody', language, {
                      count: gridOrderIds.length,
                    })}
                  </p>
                  <div className="max-h-24 overflow-y-auto break-all rounded border border-border bg-card px-2 py-1 font-mono text-[10.5px] text-foreground">
                    {gridOrderIds.join(', ')}
                  </div>
                </>
              ) : !gridScope.analysis_only ? (
                <p className="break-words">
                  {t('traders.stop.gridZeroBody', language)}
                </p>
              ) : null}
            </div>
          ) : (
          <p className="mt-0.5 break-words text-foreground">
              {t('traders.stop.gridGenericBody', language)}
            </p>
          )}
        </li>

        <li className={itemClass}>
          <div className="font-semibold text-foreground">
            {t('traders.stop.positionsLabel', language)}
          </div>
          <p className="mt-0.5 break-words text-foreground">
            {t('traders.stop.positionsBody', language)}
          </p>
        </li>
      </ul>

      <p className="break-words text-[11px] text-muted-foreground">
        {t('traders.stop.cancelChangesNothing', language)}
      </p>
    </div>
  )
}

export function StopTraderDialog({
  isOpen,
  traderName,
  context,
  contextLoadFailed,
  language,
  isSubmitting,
  onConfirm,
  onCancel,
}: StopTraderDialogProps) {
  const returnFocusRef = useRef<HTMLElement | null>(null)

  return (
    <AlertDialog
      open={isOpen}
      onOpenChange={(open) => {
        if (!open && !isSubmitting) onCancel()
      }}
    >
      <AlertDialogContent
        data-testid="stop-trader-dialog"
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
          if (isSubmitting) e.preventDefault()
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
        className="max-h-[85vh] w-[calc(100vw-24px)] max-w-lg overflow-y-auto border border-border bg-card p-5 text-card-foreground sm:p-6"
      >
        <div className="space-y-3 text-left">
          <div className="flex items-start gap-2.5">
            <div className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-amber-500/12 text-foreground">
              <AlertTriangle className="h-4 w-4" aria-hidden="true" />
            </div>
            <div className="min-w-0">
              <AlertDialogTitle className="text-base font-semibold text-foreground">
                {t('traders.stop.confirmTitle', language, {
                  name: traderName,
                })}
              </AlertDialogTitle>
              <AlertDialogDescription className="mt-0.5 text-xs text-muted-foreground">
                {t('traders.stop.confirmSubtitle', language)}
              </AlertDialogDescription>
            </div>
          </div>

          <StopPreviewList
            context={context}
            contextLoadFailed={contextLoadFailed}
            language={language}
          />
        </div>

        <AlertDialogFooter className="mt-2 flex-col-reverse gap-2 sm:flex-row sm:justify-end sm:space-x-0">
          <AlertDialogCancel
            type="button"
            disabled={isSubmitting}
            className="mt-0 h-9 border-border bg-card px-4 text-xs font-semibold text-foreground hover:bg-accent"
          >
            {t('traders.stop.cancelBtn', language)}
          </AlertDialogCancel>
          <Button
            type="button"
            variant="destructive"
            disabled={isSubmitting}
            aria-busy={isSubmitting}
            onClick={onConfirm}
            className="h-9 gap-1.5 px-4 text-xs font-semibold"
          >
            {isSubmitting ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : null}
            {isSubmitting
              ? t('traders.stop.submitting', language)
              : t('traders.stop.confirmOk', language)}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

export interface PendingStopNotice {
  traderId: string
  traderName: string
  operationId: string
  toastId: string
  kind: StopOutcomeKind
  message: string
  attempts: number
}

interface PendingStopBannerProps {
  items: PendingStopNotice[]
  language: Language
  onCheckNow: (operationId: string) => void
  onDismiss: (operationId: string) => void
}

export function PendingStopBanner({
  items,
  language,
  onCheckNow,
  onDismiss,
}: PendingStopBannerProps) {
  if (items.length === 0) return null
  return (
    <div
      data-testid="pending-stop-banner"
      className="space-y-2"
      role="status"
      aria-live="polite"
    >
      {items.map((item) => (
        <div
          key={item.operationId}
          className={`flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-2.5 text-xs ${
            item.kind === 'error'
              ? 'border-nofx-danger/30 bg-nofx-danger/8 text-nofx-danger'
              : 'border-amber-500/35 bg-amber-500/10 text-amber-900'
          }`}
        >
          <div className="min-w-0 flex-1 space-y-0.5">
            <div className="flex flex-wrap items-center gap-2 font-semibold">
              <span>
                {t('traders.stop.pendingBannerTitle', language)} ·{' '}
                {item.traderName}
              </span>
              <span className="font-mono text-[11px] opacity-80">
                {t('traders.stop.pendingBannerOp', language, {
                  opId: item.operationId,
                })}
              </span>
            </div>
            <p className="break-words">{item.message}</p>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              onClick={() => onCheckNow(item.operationId)}
              className="inline-flex items-center gap-1 rounded-lg border border-current/25 bg-white/80 px-2.5 py-1 text-xs font-semibold hover:bg-white"
            >
              <RefreshCw className="h-3 w-3" />
              {t('traders.stop.pendingBannerRefresh', language)}
            </button>
            <button
              type="button"
              onClick={() => onDismiss(item.operationId)}
              className="rounded-lg px-2 py-1 text-xs font-medium opacity-75 hover:opacity-100"
            >
              {t('traders.stop.pendingBannerDismiss', language)}
            </button>
          </div>
        </div>
      ))}
    </div>
  )
}

interface StopDialogState {
  traderId: string
  traderName: string
  context: StopContextResponse | null
  contextLoadFailed: boolean
}

const POLL_DELAYS_MS = [2000, 4000, 6000, 8000, 10000, 12000]

export function useStopTraderFlow({
  language,
  onAfterStop,
}: {
  language: Language
  onAfterStop: (traderId: string) => Promise<void> | void
}) {
  const [dialogState, setDialogState] = useState<StopDialogState | null>(null)
  const [submittingTraderId, setSubmittingTraderId] = useState<string | null>(
    null
  )
  const [pendingOps, setPendingOps] = useState<PendingStopNotice[]>([])
  const openingRef = useRef(new Set<string>())
  const confirmingRef = useRef(false)
  const timersRef = useRef(new Map<string, ReturnType<typeof setTimeout>>())
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    const timers = timersRef.current
    return () => {
      mountedRef.current = false
      for (const timer of timers.values()) clearTimeout(timer)
      timers.clear()
    }
  }, [])

  const pollOperation = useCallback(
    async (
      traderId: string,
      traderName: string,
      operationId: string,
      toastId: string,
      attempt: number
    ) => {
      const existing = timersRef.current.get(operationId)
      if (existing) {
        clearTimeout(existing)
        timersRef.current.delete(operationId)
      }
      try {
        const op = await api.getStopOperation(traderId, operationId, true)
        if (!mountedRef.current) return
        const outcome = formatStopResult(op, language)
        emitStopToast(outcome, toastId)
        if (!outcome.needsPolling) {
          setPendingOps((prev) =>
            prev.filter((item) => item.operationId !== operationId)
          )
          await onAfterStop(traderId)
          return
        }
        setPendingOps((prev) =>
          prev.map((item) =>
            item.operationId === operationId
              ? {
                  ...item,
                  kind: outcome.kind,
                  message: outcome.message,
                  attempts: attempt + 1,
                }
              : item
          )
        )
        if (attempt < POLL_DELAYS_MS.length) {
          const timer = setTimeout(() => {
            void pollOperation(
              traderId,
              traderName,
              operationId,
              toastId,
              attempt + 1
            )
          }, POLL_DELAYS_MS[attempt])
          timersRef.current.set(operationId, timer)
        }
      } catch {
        if (!mountedRef.current) return
        if (attempt < POLL_DELAYS_MS.length) {
          const timer = setTimeout(() => {
            void pollOperation(
              traderId,
              traderName,
              operationId,
              toastId,
              attempt + 1
            )
          }, POLL_DELAYS_MS[attempt])
          timersRef.current.set(operationId, timer)
        }
      }
    },
    [language, onAfterStop]
  )

  const requestStop = useCallback(
    async (traderId: string, traderName: string) => {
      if (openingRef.current.has(traderId) || confirmingRef.current) return
      openingRef.current.add(traderId)
      try {
        let context: StopContextResponse | null = null
        let contextLoadFailed = false
        try {
          context = await api.getStopContext(traderId, true)
        } catch {
          contextLoadFailed = true
        }
        if (!mountedRef.current) return
        setDialogState({
          traderId,
          traderName,
          context,
          contextLoadFailed,
        })
      } finally {
        openingRef.current.delete(traderId)
      }
    },
    []
  )

  const cancelStop = useCallback(() => {
    if (confirmingRef.current) return
    // Cancelling strictly closes the dialog with zero stop or cancel requests.
    setDialogState(null)
  }, [])

  const confirmStop = useCallback(async () => {
    if (!dialogState || confirmingRef.current) return
    confirmingRef.current = true
    const { traderId, traderName, context } = dialogState
    const requestId = context?.operation_id || newClientRequestId('stop')
    const toastId = `stop-op-${requestId}`
    setSubmittingTraderId(traderId)

    try {
      const payload =
        context?.run_id !== undefined && context.run_id > 0
          ? { request_id: requestId, run_id: context.run_id }
          : { request_id: requestId }
      const stopped = await api.stopTrader(traderId, payload)
      if (!mountedRef.current) return
      const outcome = formatStopResult(stopped, language)
      emitStopToast(outcome, toastId)
      setDialogState(null)

      if (outcome.needsPolling && outcome.operationId) {
        const opId = outcome.operationId
        setPendingOps((prev) => [
          ...prev.filter((item) => item.operationId !== opId),
          {
            traderId,
            traderName,
            operationId: opId,
            toastId,
            kind: outcome.kind,
            message: outcome.message,
            attempts: 0,
          },
        ])
        const timer = setTimeout(() => {
          void pollOperation(traderId, traderName, opId, toastId, 0)
        }, POLL_DELAYS_MS[0])
        timersRef.current.set(opId, timer)
      }
      if (outcome.isConfirmedStopped) {
        await onAfterStop(traderId)
      }
    } catch (err) {
      if (!mountedRef.current) return
      const outcome = formatStopError(err, language)
      emitStopToast(outcome, toastId)
      setDialogState(null)
      if (outcome.needsPolling && outcome.operationId) {
        const opId = outcome.operationId
        setPendingOps((prev) => [
          ...prev.filter((item) => item.operationId !== opId),
          {
            traderId,
            traderName,
            operationId: opId,
            toastId,
            kind: outcome.kind,
            message: outcome.message,
            attempts: 0,
          },
        ])
        const timer = setTimeout(() => {
          void pollOperation(traderId, traderName, opId, toastId, 0)
        }, POLL_DELAYS_MS[0])
        timersRef.current.set(opId, timer)
      }
    } finally {
      confirmingRef.current = false
      if (mountedRef.current) setSubmittingTraderId(null)
    }
  }, [dialogState, language, onAfterStop, pollOperation])

  const checkPendingNow = useCallback(
    (operationId: string) => {
      const target = pendingOps.find((item) => item.operationId === operationId)
      if (!target) return
      void pollOperation(
        target.traderId,
        target.traderName,
        target.operationId,
        target.toastId,
        target.attempts
      )
    },
    [pendingOps, pollOperation]
  )

  const dismissPending = useCallback((operationId: string) => {
    const timer = timersRef.current.get(operationId)
    if (timer) {
      clearTimeout(timer)
      timersRef.current.delete(operationId)
    }
    setPendingOps((prev) =>
      prev.filter((item) => item.operationId !== operationId)
    )
  }, [])

  return {
    dialogState,
    submittingTraderId,
    pendingOps,
    requestStop,
    cancelStop,
    confirmStop,
    checkPendingNow,
    dismissPending,
  }
}
