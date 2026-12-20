import { t, type Language } from '../i18n/translations'
import { ApiError } from './httpClient'

// ForceWriteFailureToast is the exact message shown when the explicit force
// model write failed. The backend already stopped affected traders before the
// write, so the warning (localized) is more important than the generic message;
// keep the raw error as a secondary description (A5-05).
export interface ForceWriteFailureToast {
  title: string
  description?: string
}

export function describeForceWriteFailure(
  error: unknown,
  language: Language
): ForceWriteFailureToast {
  const details = error instanceof ApiError ? error.details : undefined
  const backendWarning =
    typeof details?.warning === 'string' && details.warning.trim()
      ? details.warning.trim()
      : ''
  const stoppedTraders =
    typeof details?.stopped_traders === 'number' ? details.stopped_traders : 0
  const warning =
    backendWarning ||
    (details?.code === 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS'
      ? t('modelCapability.writeFailedAfterStop', language, {
          count: stoppedTraders,
        })
      : '')
  const rawMessage =
    error instanceof Error && error.message ? error.message : ''
  if (warning) {
    return {
      title: warning,
      ...(rawMessage ? { description: rawMessage } : {}),
    }
  }
  return {
    title: rawMessage || t('modelCapability.forceApplyFailed', language),
  }
}
