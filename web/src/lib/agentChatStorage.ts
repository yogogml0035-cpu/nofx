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

export function chatStorageKey(userId?: string) {
  return `nofxi-agent-chat:${userId || 'guest'}`
}

export function chatDraftStorageKey(userId?: string) {
  return `nofxi-agent-chat-draft:${userId || 'guest'}`
}

export function sessionVersionStorageKey(userId?: string) {
  return `${SESSION_VERSION_STORAGE_PREFIX}${userId || 'guest'}`
}

export function clearEpochStorageKey(userId?: string) {
  return `${CLEAR_EPOCH_STORAGE_PREFIX}${userId || 'guest'}`
}

export function getStoredAuthUserId(storage: Storage = window.localStorage) {
  try {
    const raw = storage.getItem('auth_user')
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

// Each user only reads their own storage key; never fall back to guest or the
// legacy shared key so account switches cannot leak or backfill history.
export function loadAgentMessages<T>(storage: Storage, userId?: string) {
  const key = chatStorageKey(userId)
  return { messages: loadMessagesFromKey<T>(storage, key), sourceKey: key }
}

export function getAgentClearEpoch(storage: Storage, userId?: string): number {
  try {
    const raw = storage.getItem(clearEpochStorageKey(userId))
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
  if (
    options?.clearEpoch !== undefined &&
    options.clearEpoch !== getAgentClearEpoch(storage, userId)
  ) {
    return false
  }
  storage.setItem(chatStorageKey(userId), JSON.stringify(messages))
  return true
}

export function loadAgentSessionVersion(
  storage: Storage,
  userId?: string
): number | undefined {
  try {
    const raw = storage.getItem(sessionVersionStorageKey(userId))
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
  if (!Number.isFinite(sessionVersion) || sessionVersion < 0) return
  storage.setItem(sessionVersionStorageKey(userId), String(sessionVersion))
}

export function loadAgentDraft(storage: Storage, userId?: string) {
  try {
    return storage.getItem(chatDraftStorageKey(userId)) || ''
  } catch {
    return ''
  }
}

export function persistAgentDraft(
  storage: Storage,
  userId: string | undefined,
  draft: string
) {
  storage.setItem(chatDraftStorageKey(userId), draft)
}

export function clearAgentDraft(storage: Storage, userId?: string) {
  storage.removeItem(chatDraftStorageKey(userId))
  if (!userId) {
    storage.removeItem(chatDraftStorageKey('guest'))
  }
}

export function prepareAgentMessagesForPersistence<
  T extends {
    streaming?: boolean
    text?: string
    steps?: unknown[]
    toolCalls?: Array<{
      name: string
      status: 'running' | 'completed'
      count?: number
    }>
    time?: string
  },
>(messages: T[]): T[] {
  return messages.map((message) => {
    const hasRunningTool = message.toolCalls?.some(
      (call) => call.status === 'running'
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
              call.status === 'running'
                ? { ...call, status: 'completed' as const }
                : call
            ),
          }
        : {}),
    }
  })
}

// Legacy migration from guest/shared keys is retired so another user's cached
// thread can never be copied into a signed-in account.
export function migrateAgentMessages(_storage: Storage, _userId?: string) {
  return
}

export function clearAgentMessages(storage: Storage, userId?: string) {
  const nextEpoch = getAgentClearEpoch(storage, userId) + 1
  storage.setItem(clearEpochStorageKey(userId), String(nextEpoch))
  storage.removeItem(chatStorageKey(userId))
  storage.removeItem(chatStorageKey('guest'))
  storage.removeItem(LEGACY_AGENT_CHAT_STORAGE_KEY)
  clearAgentDraft(storage, userId)
  return nextEpoch
}
