import { t, type Language } from '../i18n/translations'
import { ApiError } from './httpClient'

export interface ForceWriteFailureToast {
  title: string
}

type SafeModelErrorFields = {
  codes: string[]
  stoppedTraders?: number
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function nonNegativeInt(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isInteger(value) && value >= 0
    ? value
    : undefined
}

function parseSafeModelErrorFields(error: unknown): SafeModelErrorFields {
  let details: Record<string, unknown> = {}
  if (error instanceof ApiError) {
    if (isRecord(error.details)) details = error.details
  } else if (isRecord(error)) {
    details = isRecord(error.details) ? error.details : error
  }

  const warning = isRecord(details.warning) ? details.warning : undefined
  const codes: string[] = []
  if (typeof details.code === 'string' && details.code) codes.push(details.code)
  if (warning && typeof warning.code === 'string' && warning.code) {
    codes.push(warning.code)
  }

  const params = isRecord(details.params) ? details.params : undefined
  const warningParams =
    warning && isRecord(warning.params) ? warning.params : undefined
  const stoppedTraders =
    nonNegativeInt(details.stopped_traders) ??
    nonNegativeInt(params?.stopped_traders) ??
    nonNegativeInt(warningParams?.stopped_traders)
  return { codes, stoppedTraders }
}

export function describeModelErrorCode(
  code: string,
  language: Language,
  params?: { stopped_traders?: number }
): string | null {
  const count = nonNegativeInt(params?.stopped_traders)
  switch (code) {
    case 'REASONING_EFFORT_UNSUPPORTED':
      return t('modelError.reasoningEffortUnsupported', language)
    case 'MODEL_REQUEST_REJECTED':
      return t('modelError.modelRequestRejected', language)
    case 'MODEL_AUTH_FAILED':
      return t('modelError.modelAuthFailed', language)
    case 'MODEL_RATE_LIMITED':
      return t('modelError.modelRateLimited', language)
    case 'MODEL_UPSTREAM_TIMEOUT':
      return t('modelError.modelUpstreamTimeout', language)
    case 'MODEL_UPSTREAM_UNAVAILABLE':
      return t('modelError.modelUpstreamUnavailable', language)
    case 'MODEL_FORCED_STOP_APPLIED':
      return count !== undefined
        ? t('modelCapability.forceSuccess', language, { count })
        : t('settings.modelSaved', language)
    case 'MODEL_FORCED_STOP_WRITE_FAILED':
    case 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS':
      return count !== undefined
        ? t('modelCapability.writeFailedAfterStop', language, { count })
        : t('modelCapability.forceApplyFailed', language)
    case 'MODEL_STOP_FAILED':
      return t('modelCapability.stopFailed', language)
    case 'MODEL_CAPABILITY_CONFLICT':
      return t('modelCapability.conflict', language)
    case 'MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS':
      return t('modelCapability.affectsRunning', language)
    default:
      return null
  }
}

function firstKnownReason(
  fields: SafeModelErrorFields,
  language: Language
): string | null {
  const noticeParams =
    fields.stoppedTraders !== undefined
      ? { stopped_traders: fields.stoppedTraders }
      : undefined
  for (const code of fields.codes) {
    const mapped = describeModelErrorCode(code, language, noticeParams)
    if (mapped !== null) return mapped
  }
  return null
}

export function describeForceWriteFailure(
  error: unknown,
  language: Language
): ForceWriteFailureToast {
  const reason = firstKnownReason(parseSafeModelErrorFields(error), language)
  return {
    title: reason ?? t('modelCapability.forceApplyFailed', language),
  }
}

export function describeModelConfigError(
  error: unknown,
  language: Language
): string {
  return (
    firstKnownReason(parseSafeModelErrorFields(error), language) ??
    t('settings.modelSaveFailed', language)
  )
}

const SAFE_ERROR_CODE_RE = /^[A-Z][A-Z0-9_]{1,63}$/
const SAFE_OPERATION_ID_RE = /^[A-Za-z0-9_-]{1,128}$/

export function extractSafeModelErrorDetails(error: unknown): {
  code?: string
  operationId?: string
} {
  let details: Record<string, unknown> = {}
  if (error instanceof ApiError) {
    if (isRecord(error.details)) details = error.details
  } else if (isRecord(error)) {
    details = isRecord(error.details) ? error.details : error
  }
  const warning = isRecord(details.warning) ? details.warning : undefined
  const code = [details.code, warning?.code, details.error_key].find(
    (value): value is string =>
      typeof value === 'string' && SAFE_ERROR_CODE_RE.test(value)
  )
  const operationId =
    typeof details.operation_id === 'string' &&
    SAFE_OPERATION_ID_RE.test(details.operation_id)
      ? details.operation_id
      : undefined
  return {
    ...(code ? { code } : {}),
    ...(operationId ? { operationId } : {}),
  }
}
