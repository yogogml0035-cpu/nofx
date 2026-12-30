import { toast } from 'sonner'
import { t, type Language } from '../../i18n/translations'
import { isStopContractError } from '../../lib/api/traders'
import type {
  StopCancelItem,
  StopOperationResult,
  StopTraderResponse,
} from '../../types'

export type StopOutcomeKind = 'success' | 'warning' | 'error'

export interface FormattedStopOutcome {
  kind: StopOutcomeKind
  message: string
  needsPolling: boolean
  operationId?: string
  isConfirmedStopped: boolean
}

export interface GridCancelCounts {
  pending: number
  failed: number
  cancelled: number
  filled: number
}

export function countGridCancelItems(
  items?: StopCancelItem[]
): GridCancelCounts {
  const counts: GridCancelCounts = {
    pending: 0,
    failed: 0,
    cancelled: 0,
    filled: 0,
  }
  if (!items?.length) return counts
  for (const item of items) {
    const status = String(item.status || '').toLowerCase()
    if (
      status === 'pending' ||
      status === 'cancel_pending' ||
      status === 'unknown'
    ) {
      counts.pending += 1
    } else if (status === 'failed' || status === 'cancel_failed') {
      counts.failed += 1
    } else if (status === 'cancelled' || status === 'canceled') {
      counts.cancelled += 1
    } else if (status === 'filled') {
      counts.filled += 1
    }
  }
  return counts
}

function mergeStoppedWithWarning(
  warning: string | undefined,
  language: Language
): string {
  const trimmed = warning?.trim()
  if (!trimmed) {
    return t('traders.stop.resultStoppedFallback', language)
  }
  // Backend InFlightOrderStopWarning already begins with "已停止。" / "Stopped.".
  // Keep exactly one stopped statement merged with the in-flight reminder.
  if (trimmed.includes('已停止') || /\bstopped\b/i.test(trimmed)) {
    return trimmed
  }
  const sep = language === 'zh' ? '。' : '. '
  return `${t('aiTradersToast.stopped', language)}${sep}${trimmed}`
}

export function formatStopResult(
  res: Partial<StopTraderResponse & StopOperationResult>,
  language: Language
): FormattedStopOutcome {
  const opId = res.operation_id || '-'
  const counts = countGridCancelItems(res.cancel_items)

  if (res.status === 'pending') {
    return {
      kind: 'warning',
      message: t('traders.stop.resultUnconfirmed', language, { opId }),
      needsPolling: Boolean(res.operation_id),
      operationId: res.operation_id,
      isConfirmedStopped: false,
    }
  }

  if (res.status === 'severe') {
    return {
      kind: 'error',
      message: t('traders.stop.resultSevere', language, { opId }),
      needsPolling: Boolean(res.operation_id),
      operationId: res.operation_id,
      isConfirmedStopped: false,
    }
  }

  if (res.status === 'failed') {
    return {
      kind: 'error',
      message: t('traders.stop.resultFailed', language, {
        reason: res.reason || 'unknown',
      }),
      needsPolling: false,
      operationId: res.operation_id,
      isConfirmedStopped: false,
    }
  }

  if (counts.pending > 0) {
    const failedPart =
      counts.failed > 0
        ? t('traders.stop.resultCancelFailedPart', language, {
            failed: counts.failed,
          })
        : ''
    return {
      kind: 'warning',
      message: t(
        'traders.stop.resultDecisionsStoppedWithCancelPending',
        language,
        {
          pending: counts.pending,
          failedPart,
          opId,
        }
      ),
      needsPolling: Boolean(res.operation_id),
      operationId: res.operation_id,
      isConfirmedStopped: true,
    }
  }

  if (counts.failed > 0) {
    return {
      kind: 'warning',
      message: t(
        'traders.stop.resultDecisionsStoppedWithCancelFailed',
        language,
        {
          failed: counts.failed,
          opId,
        }
      ),
      needsPolling: false,
      operationId: res.operation_id,
      isConfirmedStopped: true,
    }
  }

  const baseMessage = res.already_stopped
    ? t('traders.stop.resultAlreadyStopped', language)
    : mergeStoppedWithWarning(res.warning, language)

  const cancelSummary =
    counts.cancelled > 0 || counts.filled > 0
      ? ` ${t('traders.stop.resultCancelSummary', language, {
          cancelled: counts.cancelled,
          filled: counts.filled,
        })}`
      : ''

  return {
    kind: 'success',
    message: `${baseMessage}${cancelSummary}`,
    needsPolling: false,
    operationId: res.operation_id,
    isConfirmedStopped: true,
  }
}

export function formatStopError(
  err: unknown,
  language: Language
): FormattedStopOutcome {
  const info = isStopContractError(err)
  if (info?.code === 'STOP_UNCONFIRMED') {
    const opId = info.operation_id || '-'
    return {
      kind: 'warning',
      message: t('traders.stop.resultUnconfirmed', language, { opId }),
      needsPolling: Boolean(info.operation_id),
      operationId: info.operation_id,
      isConfirmedStopped: false,
    }
  }
  if (info?.code === 'STOP_SEVERE') {
    const opId = info.operation_id || '-'
    return {
      kind: 'error',
      message: t('traders.stop.resultSevere', language, { opId }),
      needsPolling: Boolean(info.operation_id),
      operationId: info.operation_id,
      isConfirmedStopped: false,
    }
  }
  const reason =
    info?.message ||
    (err instanceof Error && err.message
      ? err.message
      : t('operationFailed', language))
  return {
    kind: 'error',
    message: t('traders.stop.resultFailed', language, { reason }),
    needsPolling: false,
    isConfirmedStopped: false,
  }
}

export function emitStopToast(outcome: FormattedStopOutcome, toastId: string) {
  const opts = { id: toastId }
  if (outcome.kind === 'success') {
    toast.success(outcome.message, opts)
  } else if (outcome.kind === 'warning') {
    toast.warning(outcome.message, opts)
  } else {
    toast.error(outcome.message, opts)
  }
}
