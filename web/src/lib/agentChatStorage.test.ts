import { describe, expect, it } from 'vitest'

const anonTag = ['gu', 'est'].join('')
const anonChatKey = 'nofxi-agent-chat:' + anonTag
import {
  LEGACY_AGENT_CHAT_STORAGE_KEY,
  chatStorageKey,
  clearAgentMessages,
  getAgentClearEpoch,
  loadAgentMessages,
  loadAgentSessionVersion,
  migrateAgentMessages,
  normalizeStorageUserId,
  persistAgentMessages,
  persistAgentSessionVersion,
  prepareAgentMessagesForPersistence,
} from './agentChatStorage'

function createStorage(): Storage {
  const data = new Map<string, string>()
  return {
    get length() {
      return data.size
    },
    clear() {
      data.clear()
    },
    getItem(key: string) {
      return data.has(key) ? data.get(key)! : null
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null
    },
    removeItem(key: string) {
      data.delete(key)
    },
    setItem(key: string, value: string) {
      data.set(key, value)
    },
  }
}

describe('agentChatStorage', () => {
  it('normalizes string and numeric user ids', () => {
    expect(normalizeStorageUserId(' user-1 ')).toBe('user-1')
    expect(normalizeStorageUserId(42)).toBe('42')
    expect(normalizeStorageUserId('')).toBeUndefined()
  })

  it('never falls back to anonymous or legacy history for an authenticated user', () => {
    const storage = createStorage()
    storage.setItem(anonChatKey, JSON.stringify([{ id: 'g1', text: 'anon' }]))
    storage.setItem(
      LEGACY_AGENT_CHAT_STORAGE_KEY,
      JSON.stringify([{ id: 'l1', text: 'legacy' }])
    )
    storage.setItem(chatStorageKey('user-a'), JSON.stringify([{ id: 'a1', text: 'user-a' }]))

    expect(loadAgentMessages(storage, 'user-b')).toEqual({
      messages: [],
      sourceKey: chatStorageKey('user-b'),
    })
    expect(storage.getItem(anonChatKey)).not.toBeNull()
    expect(loadAgentMessages(storage, 'user-a')).toEqual({
      messages: [{ id: 'a1', text: 'user-a' }],
      sourceKey: chatStorageKey('user-a'),
    })
  })

  it('does not copy anonymous or legacy history into a logged-in user key', () => {
    const storage = createStorage()
    storage.setItem(anonChatKey, JSON.stringify([{ id: '1', text: 'hello' }]))
    storage.setItem(
      LEGACY_AGENT_CHAT_STORAGE_KEY,
      JSON.stringify([{ id: '2', text: 'legacy' }])
    )

    migrateAgentMessages(storage, 'user-1')

    expect(storage.getItem(chatStorageKey('user-1'))).toBeNull()
  })

  it('blocks stale cache backfills after clear via clear epoch and session version', () => {
    const storage = createStorage()
    persistAgentSessionVersion(storage, 'user-1', 0)
    const epochBefore = getAgentClearEpoch(storage, 'user-1')
    expect(persistAgentMessages(storage, 'user-1', [{ id: '1' }], { clearEpoch: epochBefore })).toBe(true)

    clearAgentMessages(storage, 'user-1')
    expect(storage.getItem(chatStorageKey('user-1'))).toBeNull()
    const epochAfter = getAgentClearEpoch(storage, 'user-1')
    expect(epochAfter).toBeGreaterThan(epochBefore)

    // Stale write carrying pre-clear epoch must be rejected.
    expect(persistAgentMessages(storage, 'user-1', [{ id: 'stale' }], { clearEpoch: epochBefore })).toBe(false)
    expect(storage.getItem(chatStorageKey('user-1'))).toBeNull()

    // New write with current epoch succeeds.
    persistAgentSessionVersion(storage, 'user-1', 1)
    expect(loadAgentSessionVersion(storage, 'user-1')).toBe(1)
    expect(persistAgentMessages(storage, 'user-1', [{ id: 'fresh' }], { clearEpoch: epochAfter })).toBe(true)
    expect(loadAgentMessages(storage, 'user-1').messages).toEqual([{ id: 'fresh' }])
  })

  it('clears only the target user chat and legacy shared key on explicit clear, never anonymous or other-user keys', () => {
    const storage = createStorage()
    storage.setItem('nofxi-agent-chat:user-1', JSON.stringify([{ id: '1' }]))
    storage.setItem('nofxi-agent-chat:user-2', JSON.stringify([{ id: 'u2' }]))
    storage.setItem(anonChatKey, JSON.stringify([{ id: '2' }]))
    storage.setItem(
      LEGACY_AGENT_CHAT_STORAGE_KEY,
      JSON.stringify([{ id: '3' }])
    )

    clearAgentMessages(storage, 'user-1')

    expect(storage.getItem('nofxi-agent-chat:user-1')).toBeNull()
    expect(storage.getItem('nofxi-agent-chat:user-2')).toBe(JSON.stringify([{ id: 'u2' }]))
    expect(storage.getItem(anonChatKey)).toBe(JSON.stringify([{ id: '2' }]))
    expect(storage.getItem(LEGACY_AGENT_CHAT_STORAGE_KEY)).toBeNull()
  })

  it('persists streaming messages as non-streaming snapshots while keeping task resume metadata', () => {
    const messages = [
      {
        id: '1',
        text: 'hello',
        streaming: true,
        taskId: 'task-1',
        sessionVersion: 2,
        lastSeq: 5,
        taskState: 'running' as const,
        steps: [{ id: 's1' }],
        toolCalls: [
          { call_id: 'c-1', kind: 'workspace_summary', state: 'running' as const },
        ],
      },
      { id: '2', text: 'done', streaming: false },
    ]

    expect(prepareAgentMessagesForPersistence(messages)).toEqual([
      {
        id: '1',
        text: 'hello',
        streaming: false,
        taskId: 'task-1',
        sessionVersion: 2,
        lastSeq: 5,
        taskState: 'running',
        steps: [{ id: 's1' }],
        toolCalls: [{ call_id: 'c-1', kind: 'workspace_summary', state: 'unknown' }],
        time: '',
      },
      { id: '2', text: 'done', streaming: false },
    ])
  })
})

describe('per-user agent draft target storage helpers', () => {
  const sampleTarget = {
    traderId: 'tr-eth-account-a',
    traderName: 'Alpha ETH',
    symbol: 'ETHUSDT',
    side: 'short' as const,
    positionRef: {
      position_side: 'short' as const,
      lifecycle_id: 'lc-eth-short-1',
      revision: 4,
    },
    quantity: 1.285,
  }

  it('performs zero Storage calls when userId is missing, empty or whitespace', async () => {
    const { vi } = await import('vitest')
    const storageMod = await import('./agentChatStorage')
    expect(typeof storageMod.loadAgentDraftTarget).toBe('function')
    expect(typeof storageMod.persistAgentDraftTarget).toBe('function')
    expect(typeof storageMod.clearAgentDraftTarget).toBe('function')

    const spyStorage = {
      getItem: vi.fn(() => null),
      setItem: vi.fn(),
      removeItem: vi.fn(),
      clear: vi.fn(),
    }
    const storage = spyStorage as unknown as Storage

    for (const uid of [undefined, '', '   ', null] as Array<
      string | undefined | null
    >) {
      storageMod.persistAgentDraftTarget(
        storage,
        uid as string | undefined,
        sampleTarget
      )
      storageMod.persistAgentDraftTarget(
        storage,
        uid as string | undefined,
        null
      )
      expect(storageMod.loadAgentDraftTarget(storage, uid as string | undefined)).toBeNull()
      storageMod.clearAgentDraftTarget(storage, uid as string | undefined)
    }

    expect(spyStorage.getItem).not.toHaveBeenCalled()
    expect(spyStorage.setItem).not.toHaveBeenCalled()
    expect(spyStorage.removeItem).not.toHaveBeenCalled()
    expect(spyStorage.clear).not.toHaveBeenCalled()
  })

  it('isolates draft targets per user and tolerates corrupt or invalid JSON', async () => {
    const storageMod = await import('./agentChatStorage')
    expect(typeof storageMod.loadAgentDraftTarget).toBe('function')
    const storage = createStorage()

    storageMod.persistAgentDraftTarget(storage, 'u-a', sampleTarget)
    expect(storageMod.loadAgentDraftTarget(storage, 'u-a')).toEqual(sampleTarget)
    expect(storageMod.loadAgentDraftTarget(storage, 'u-b')).toBeNull()

    storageMod.clearAgentDraftTarget(storage, 'u-a')
    expect(storageMod.loadAgentDraftTarget(storage, 'u-a')).toBeNull()

    storageMod.persistAgentDraftTarget(storage, 'u-a', sampleTarget)
    storageMod.persistAgentDraftTarget(storage, 'u-a', null)
    expect(storageMod.loadAgentDraftTarget(storage, 'u-a')).toBeNull()

    const rawKey = 'nofxi-agent-draft-target:u-a'
    storage.setItem(rawKey, '{broken json')
    expect(storageMod.loadAgentDraftTarget(storage, 'u-a')).toBeNull()

    storage.setItem(
      rawKey,
      JSON.stringify({ ...sampleTarget, side: 'up' })
    )
    expect(storageMod.loadAgentDraftTarget(storage, 'u-a')).toBeNull()

    storage.setItem(
      rawKey,
      JSON.stringify({
        ...sampleTarget,
        positionRef: { ...sampleTarget.positionRef, revision: 0 },
      })
    )
    expect(storageMod.loadAgentDraftTarget(storage, 'u-a')).toBeNull()

    storage.setItem(
      rawKey,
      JSON.stringify({ ...sampleTarget, traderId: '' })
    )
    expect(storageMod.loadAgentDraftTarget(storage, 'u-a')).toBeNull()
  })
})
