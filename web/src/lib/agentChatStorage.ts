import type { PositionDraftTarget } from '../types/workspace'

export const LEGACY_AGENT_CHAT_STORAGE_KEY = 'nofxi-agent-chat'
const SESSION_VERSION_STORAGE_PREFIX = 'nofxi-agent-session-version:'
const CLEAR_EPOCH_STORAGE_PREFIX = 'nofxi-agent-clear-epoch:'

export function normalizeStorageUserId(value: unknown): string | undefined {
  if (typeof value === 'string') {
    const trimmed = value.trim()
    return trimmed || undefined
  }
  if (typeof value === 'number' && Number.isFinite(value)) {
    return String(value)
  }
  return undefined
}

export function chatStorageKey(userId?: string): string | undefined {
  const uid = normalizeStorageUserId(userId)
  return uid ? `nofxi-agent-chat:${uid}` : undefined
}

export function chatDraftStorageKey(userId?: string): string | undefined {
  const uid = normalizeStorageUserId(userId)
  return uid ? `nofxi-agent-chat-draft:${uid}` : undefined
}

export function sessionVersionStorageKey(
  userId?: string
): string | undefined {
  const uid = normalizeStorageUserId(userId)
  return uid ? `${SESSION_VERSION_STORAGE_PREFIX}${uid}` : undefined
}

export function clearEpochStorageKey(userId?: string): string | undefined {
  const uid = normalizeStorageUserId(userId)
  return uid ? `${CLEAR_EPOCH_STORAGE_PREFIX}${uid}` : undefined
}

export function getStoredAuthUserId(
  storage?: Storage
): string | undefined {
  try {
    const s = storage ?? window.localStorage
    const raw = s.getItem('auth_user')
    if (!raw) return undefined
    const parsed = JSON.parse(raw)
    return normalizeStorageUserId(parsed?.id)
  } catch {
    return undefined
  }
}

function loadMessagesFromKey<T>(storage: Storage, key: string): T[] {
  try {
    const raw = storage.getItem(key)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed : []
  } catch {
    return []
  }
}

// Each user only reads their own storage key. Without a user id there is no
// storage read or write at all (zero anonymous shared key fallback).
export function loadAgentMessages<T>(storage: Storage, userId?: string) {
  const key = chatStorageKey(userId)
  if (!key) return { messages: [] as T[], sourceKey: '' }
  return { messages: loadMessagesFromKey<T>(storage, key), sourceKey: key }
}

export function getAgentClearEpoch(storage: Storage, userId?: string): number {
  const key = clearEpochStorageKey(userId)
  if (!key) return 0
  try {
    const raw = storage.getItem(key)
    if (!raw) return 0
    const parsed = Number.parseInt(raw, 10)
    return Number.isFinite(parsed) && parsed >= 0 ? parsed : 0
  } catch {
    return 0
  }
}

export function persistAgentMessages<T>(
  storage: Storage,
  userId: string | undefined,
  messages: T[],
  options?: { clearEpoch?: number }
): boolean {
  const key = chatStorageKey(userId)
  if (!key) return false
  if (
    options?.clearEpoch !== undefined &&
    options.clearEpoch !== getAgentClearEpoch(storage, userId)
  ) {
    return false
  }
  storage.setItem(key, JSON.stringify(messages))
  return true
}

export function loadAgentSessionVersion(
  storage: Storage,
  userId?: string
): number | undefined {
  const key = sessionVersionStorageKey(userId)
  if (!key) return undefined
  try {
    const raw = storage.getItem(key)
    if (raw === null || raw === '') return undefined
    const parsed = Number.parseInt(raw, 10)
    return Number.isFinite(parsed) && parsed >= 0 ? parsed : undefined
  } catch {
    return undefined
  }
}

export function persistAgentSessionVersion(
  storage: Storage,
  userId: string | undefined,
  sessionVersion: number
) {
  const key = sessionVersionStorageKey(userId)
  if (!key) return
  if (!Number.isFinite(sessionVersion) || sessionVersion < 0) return
  storage.setItem(key, String(sessionVersion))
}

export function loadAgentDraft(storage: Storage, userId?: string): string {
  const key = chatDraftStorageKey(userId)
  if (!key) return ''
  try {
    return storage.getItem(key) || ''
  } catch {
    return ''
  }
}

export function persistAgentDraft(
  storage: Storage,
  userId: string | undefined,
  draft: string
) {
  const key = chatDraftStorageKey(userId)
  if (!key) return
  storage.setItem(key, draft)
}

export function clearAgentDraft(storage: Storage, userId?: string) {
  const key = chatDraftStorageKey(userId)
  if (!key) return
  storage.removeItem(key)
}

export function prepareAgentMessagesForPersistence<
  T extends {
    streaming?: boolean
    text?: string
    steps?: unknown[]
    toolCalls?: Array<{
      state?: string
    }>
    time?: string
  },
>(messages: T[]): T[] {
  return messages.map((message) => {
    const hasRunningTool = message.toolCalls?.some(
      (call) => call.state === 'running'
    )
    if (!message.streaming && !hasRunningTool) {
      return message
    }
    return {
      ...message,
      streaming: false,
      time: message.time || '',
      ...(message.toolCalls
        ? {
            toolCalls: message.toolCalls.map((call) =>
              call.state === 'running' ? { ...call, state: 'unknown' } : call
            ) as T['toolCalls'],
          }
        : {}),
    }
  })
}

// Cross-key history migration is retired so one account's cache never leaks
// into another account or an anonymous shared namespace.
export function migrateAgentMessages(_storage: Storage, _userId?: string) {
  return
}

export function clearAgentMessages(storage: Storage, userId?: string): number {
  const chatKey = chatStorageKey(userId)
  const epochKey = clearEpochStorageKey(userId)
  if (!chatKey || !epochKey) return 0
  const nextEpoch = getAgentClearEpoch(storage, userId) + 1
  storage.setItem(epochKey, String(nextEpoch))
  storage.removeItem(chatKey)
  storage.removeItem(LEGACY_AGENT_CHAT_STORAGE_KEY)
  clearAgentDraft(storage, userId)
  return nextEpoch
}

const DRAFT_TARGET_STORAGE_PREFIX = 'nofxi-agent-draft-target:'

export function draftTargetStorageKey(
  userId?: string | null
): string | undefined {
  const uid = normalizeStorageUserId(userId)
  return uid ? `${DRAFT_TARGET_STORAGE_PREFIX}${uid}` : undefined
}

function isValidDraftTarget(value: unknown): value is PositionDraftTarget {
  if (typeof value !== 'object' || value === null) return false
  const record = value as Record<string, unknown>
  if (typeof record.traderId !== 'string' || !record.traderId.trim()) return false
  if (typeof record.symbol !== 'string' || !record.symbol.trim()) return false
  if (record.side !== 'long' && record.side !== 'short') return false
  const ref = record.positionRef
  if (typeof ref !== 'object' || ref === null) return false
  const refRecord = ref as Record<string, unknown>
  if (refRecord.position_side !== 'long' && refRecord.position_side !== 'short') {
    return false
  }
  if (
    typeof refRecord.lifecycle_id !== 'string' ||
    !refRecord.lifecycle_id.trim()
  ) {
    return false
  }
  if (
    typeof refRecord.revision !== 'number' ||
    !Number.isInteger(refRecord.revision) ||
    refRecord.revision <= 0
  ) {
    return false
  }
  if (
    record.quantity !== undefined &&
    typeof record.quantity !== 'string' &&
    typeof record.quantity !== 'number'
  ) {
    return false
  }
  return true
}

export function loadAgentDraftTarget(
  storage: Storage,
  userId?: string | null
): PositionDraftTarget | null {
  const key = draftTargetStorageKey(userId)
  if (!key) return null
  try {
    const raw = storage.getItem(key)
    if (!raw) return null
    const parsed: unknown = JSON.parse(raw)
    if (!isValidDraftTarget(parsed)) return null
    return {
      traderId: parsed.traderId,
      ...(typeof parsed.traderName === 'string' && parsed.traderName
        ? { traderName: parsed.traderName }
        : {}),
      symbol: parsed.symbol,
      side: parsed.side,
      positionRef: {
        position_side: parsed.positionRef.position_side,
        lifecycle_id: parsed.positionRef.lifecycle_id,
        revision: parsed.positionRef.revision,
      },
      ...(parsed.quantity !== undefined ? { quantity: parsed.quantity } : {}),
    }
  } catch {
    return null
  }
}

export function persistAgentDraftTarget(
  storage: Storage,
  userId: string | undefined | null,
  target: PositionDraftTarget | null
): void {
  const key = draftTargetStorageKey(userId)
  if (!key) return
  if (!target) {
    storage.removeItem(key)
    return
  }
  storage.setItem(key, JSON.stringify(target))
}

export function clearAgentDraftTarget(
  storage: Storage,
  userId?: string | null
): void {
  const key = draftTargetStorageKey(userId)
  if (!key) return
  storage.removeItem(key)
}
