import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useAuth } from '../../contexts/AuthContext'
import { t, type Language } from '../../i18n/translations'
import {
  chatStorageKey,
  clearAgentMessages,
  getAgentClearEpoch,
  getStoredAuthUserId,
  loadAgentDraft,
  loadAgentMessages,
  loadAgentSessionVersion,
  persistAgentDraft,
  persistAgentMessages,
  persistAgentSessionVersion,
  prepareAgentMessagesForPersistence,
} from '../../lib/agentChatStorage'
import { api } from '../../lib/api'
import { isAgentApiError, isModelGateError } from '../../lib/api/agent'
import { useAgentChatStore } from '../../stores/agentChatStore'
import type { AgentMessage, AgentTaskState } from '../../types/agent'
import type {
  ActionProposal,
  AIModel,
  AskNofxiPayload,
  MessageActionProposal,
  ProposalOption,
  WorkspaceFocusContext,
} from '../../types'
import {
  applyTaskEvent,
  applyTaskSnapshot,
  applyTaskStreamStateToMessages,
  applyTaskTerminal,
  createTaskStreamState,
  isTerminalTaskState,
  nextMsgId,
  nowTimeLabel,
  type TaskStreamState,
  WRITE_TOOL_REFRESH_SCOPES,
} from './copilotStream'

export type ModelsState = 'loading' | 'error' | 'loaded'

const SELECTED_MODEL_STORAGE_PREFIX = 'nofxi:selectedModel:'
const DEFAULT_RECONNECT_DELAYS_MS = [200, 400, 800, 1600, 3200]
const NON_RETRYABLE_SUBSCRIPTION_STATUSES = new Set([
  400, 401, 403, 404, 410, 413,
])

function readStoredModelId(userId?: string): string | undefined {
  if (!userId) return undefined
  try {
    return (
      window.localStorage.getItem(
        `${SELECTED_MODEL_STORAGE_PREFIX}${userId}`
      ) || undefined
    )
  } catch {
    return undefined
  }
}

function makeRequestId(): string {
  if (
    typeof crypto !== 'undefined' &&
    typeof crypto.randomUUID === 'function'
  ) {
    return crypto.randomUUID()
  }
  return `req-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

function lastBotMessageId(messages: AgentMessage[]): string | undefined {
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    if (messages[i].role === 'bot') return messages[i].id
  }
  return undefined
}

function upsertProposal(
  messages: AgentMessage[],
  proposal: ActionProposal,
  hostMessageId?: string
): AgentMessage[] {
  let upserted = false
  const next = messages.map((message) => {
    if (!message.proposals?.length) return message
    let changed = false
    const proposals = message.proposals.map((existing) => {
      if (existing.proposal_id !== proposal.proposal_id) return existing
      upserted = true
      changed = true
      return { ...existing, ...proposal }
    })
    return changed ? { ...message, proposals } : message
  })
  if (upserted) return next

  const hostId =
    hostMessageId && next.some((message) => message.id === hostMessageId)
      ? hostMessageId
      : lastBotMessageId(next)
  if (hostId) {
    return next.map((message) =>
      message.id === hostId
        ? {
            ...message,
            proposals: [...(message.proposals ?? []), proposal],
          }
        : message
    )
  }
  return [
    ...next,
    {
      id: nextMsgId(),
      role: 'bot',
      text: '',
      time: nowTimeLabel(),
      proposals: [proposal],
    },
  ]
}

function restorePendingProposals(
  messages: AgentMessage[],
  pending: ActionProposal[]
): AgentMessage[] {
  let next = messages
  for (const proposal of pending) {
    const taskHost = proposal.task_id
      ? next.find((message) => message.taskId === proposal.task_id)
      : undefined
    next = upsertProposal(next, proposal, taskHost?.id)
  }
  return next
}

function proposalHostMessageId(
  messages: AgentMessage[],
  proposalId: string
): string | undefined {
  return messages.find((message) =>
    message.proposals?.some((proposal) => proposal.proposal_id === proposalId)
  )?.id
}

// Plain code-unit order keeps the fallback identical across browser locales.
function compareModels(a: AIModel, b: AIModel): number {
  if (a.name !== b.name) return a.name < b.name ? -1 : 1
  if (a.id !== b.id) return a.id < b.id ? -1 : 1
  return 0
}

function persistSnapshot(userId?: string, clearEpoch?: number) {
  const { activeUserId, hydrated, messages } = useAgentChatStore.getState()
  if (!hydrated || activeUserId !== userId) return
  try {
    if (messages.length === 0) {
      if (
        clearEpoch === undefined ||
        clearEpoch === getAgentClearEpoch(window.localStorage, userId)
      ) {
        window.localStorage.removeItem(chatStorageKey(userId))
      }
      return
    }
    const persistable = prepareAgentMessagesForPersistence(messages).slice(-100)
    persistAgentMessages(window.localStorage, userId, persistable, {
      clearEpoch,
    })
  } catch {
    return
  }
}

export interface UseCopilotChatParams {
  focusContext: WorkspaceFocusContext
  pendingAsk: AskNofxiPayload | null
  onConsumePendingAsk: () => void
  onRefreshScopes: (scopes: string[]) => Promise<void> | void
  language: Language
  onFocusInput?: () => void
  models: AIModel[]
  modelsState: ModelsState
  reconnectDelaysMs?: number[]
}

export function useCopilotChat({
  focusContext,
  pendingAsk,
  onConsumePendingAsk,
  onRefreshScopes,
  language,
  onFocusInput,
  models,
  modelsState,
  reconnectDelaysMs = DEFAULT_RECONNECT_DELAYS_MS,
}: UseCopilotChatParams) {
  const { token, user } = useAuth()
  const [storageUserId, setStorageUserId] = useState<string | undefined>(() =>
    getStoredAuthUserId()
  )
  const effectiveUserId = user?.id || storageUserId

  const messages = useAgentChatStore((state) => state.messages)
  const draftText = useAgentChatStore((state) => state.draftText)
  const loading = useAgentChatStore((state) => state.loading)
  const historyHydrated = useAgentChatStore((state) => state.hydrated)
  const activeUserId = useAgentChatStore((state) => state.activeUserId)
  const resetForUser = useAgentChatStore((state) => state.resetForUser)
  const setDraftText = useAgentChatStore((state) => state.setDraftText)

  const [focusDetached, setFocusDetached] = useState(false)
  const [guideRequested, setGuideRequested] = useState(false)
  const [clearError, setClearError] = useState<string | undefined>()
  const focusIdentity = `${focusContext.view_mode}:${focusContext.trader_id ?? ''}`
  const prevFocusIdentityRef = useRef(focusIdentity)
  const lastConsumedAskRef = useRef<AskNofxiPayload | null>(null)
  const onFocusInputRef = useRef(onFocusInput)
  onFocusInputRef.current = onFocusInput
  const onRefreshScopesRef = useRef(onRefreshScopes)
  onRefreshScopesRef.current = onRefreshScopes
  const reconnectDelaysRef = useRef(reconnectDelaysMs)
  reconnectDelaysRef.current = reconnectDelaysMs

  // Monotonic fence bumped on user switch and clear so late responses cannot
  // write back into the new session or localStorage.
  const connectionEpochRef = useRef(0)
  const clearEpochRef = useRef(0)
  const sessionVersionRef = useRef<number | undefined>(undefined)
  const clearedTaskIdsRef = useRef<Set<string>>(new Set())
  const activeTaskRef = useRef<{ taskId: string; botId: string } | null>(null)
  const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  const cancelReconnectTimer = useCallback(() => {
    if (reconnectTimerRef.current !== null) {
      clearTimeout(reconnectTimerRef.current)
      reconnectTimerRef.current = null
    }
  }, [])

  const isCurrentContext = useCallback(
    (userId: string | undefined, epoch: number, clearEpoch: number) =>
      connectionEpochRef.current === epoch &&
      clearEpochRef.current === clearEpoch &&
      useAgentChatStore.getState().activeUserId === userId,
    []
  )

  const patchGuarded = useCallback(
    (
      updater: (prev: AgentMessage[]) => AgentMessage[],
      userId: string | undefined,
      epoch: number,
      clearEpoch: number
    ) => {
      if (!isCurrentContext(userId, epoch, clearEpoch)) return
      useAgentChatStore.getState().updateMessages(updater)
      persistSnapshot(userId, clearEpoch)
    },
    [isCurrentContext]
  )

  useEffect(() => {
    setStorageUserId(user?.id || getStoredAuthUserId())
  }, [user?.id])

  // usable is absent on older payloads: fail closed, exactly like the backend gate.
  const usableModels = useMemo(
    () => models.filter((m) => m.usable === true).sort(compareModels),
    [models]
  )
  const [chosenModelId, setChosenModelId] = useState<string | undefined>(() =>
    readStoredModelId(effectiveUserId)
  )

  useEffect(() => {
    setChosenModelId(readStoredModelId(effectiveUserId))
    setClearError(undefined)
  }, [effectiveUserId])

  const selectedModelId = useMemo(
    () =>
      chosenModelId && usableModels.some((m) => m.id === chosenModelId)
        ? chosenModelId
        : usableModels[0]?.id,
    [chosenModelId, usableModels]
  )
  // sendMessage reads this at call time so a stale callback still sends the current choice.
  const selectedModelIdRef = useRef(selectedModelId)
  selectedModelIdRef.current = selectedModelId

  const noUsableModel = usableModels.length === 0
  const locked = modelsState === 'loaded' && noUsableModel
  const showModelGuide =
    locked || guideRequested || (noUsableModel && modelsState === 'error')

  useEffect(() => {
    if (!noUsableModel) setGuideRequested(false)
  }, [noUsableModel, selectedModelId])

  const subscribeToTask = useCallback(
    (params: {
      taskId: string
      sessionVersion: number
      botId: string
      userId: string | undefined
      epoch: number
      clearEpoch: number
      initialLastSeq?: number
      initialText?: string
      existingTools?: AgentMessage['toolCalls']
      existingProposals?: AgentMessage['proposals']
    }) => {
      const {
        taskId,
        sessionVersion,
        botId,
        userId,
        epoch,
        clearEpoch,
        initialLastSeq = 0,
        initialText = '',
        existingTools,
        existingProposals,
      } = params
      if (
        !isCurrentContext(userId, epoch, clearEpoch) ||
        clearedTaskIdsRef.current.has(taskId)
      ) {
        return
      }

      cancelReconnectTimer()
      useAgentChatStore.getState().abortActiveStream()
      const controller = new AbortController()
      useAgentChatStore.getState().setStreamController(controller)
      activeTaskRef.current = { taskId, botId }
      useAgentChatStore.getState().setLoading(true)

      let state: TaskStreamState = createTaskStreamState(
        taskId,
        sessionVersion,
        initialLastSeq,
        initialText,
        existingTools,
        existingProposals
      )
      let backfillInFlight = false
      let attempt = 0

      const commitState = () => {
        if (clearedTaskIdsRef.current.has(taskId)) return
        patchGuarded(
          (prev) =>
            applyTaskStreamStateToMessages(prev, botId, state, nowTimeLabel()),
          userId,
          epoch,
          clearEpoch
        )
      }

      const finishTask = () => {
        cancelReconnectTimer()
        const currentStore = useAgentChatStore.getState()
        if (currentStore.streamController === controller) {
          currentStore.setStreamController(null)
        }
        if (activeTaskRef.current?.taskId === taskId) {
          activeTaskRef.current = null
        }
        if (isCurrentContext(userId, epoch, clearEpoch)) {
          currentStore.setLoading(false)
          if (state.ranMutatingTool) {
            void onRefreshScopesRef.current(WRITE_TOOL_REFRESH_SCOPES)
          }
          window.dispatchEvent(new CustomEvent('agent-preferences-refresh'))
          window.dispatchEvent(new CustomEvent('agent-config-refresh'))
          onFocusInputRef.current?.()
        }
      }

      const removeClearedTask = () => {
        clearedTaskIdsRef.current.add(taskId)
        patchGuarded(
          (prev) => prev.filter((m) => m.taskId !== taskId && m.id !== botId),
          userId,
          epoch,
          clearEpoch
        )
        const currentStore = useAgentChatStore.getState()
        if (currentStore.streamController === controller) {
          currentStore.setStreamController(null)
        }
        if (activeTaskRef.current?.taskId === taskId) {
          activeTaskRef.current = null
        }
        if (isCurrentContext(userId, epoch, clearEpoch)) {
          currentStore.setLoading(false)
        }
      }

      const triggerBackfill = () => {
        if (
          backfillInFlight ||
          controller.signal.aborted ||
          !isCurrentContext(userId, epoch, clearEpoch) ||
          clearedTaskIdsRef.current.has(taskId)
        ) {
          return
        }
        backfillInFlight = true
        void api
          .getAgentTaskEvents(
            taskId,
            { after: state.lastContiguousSeq },
            { token, signal: controller.signal }
          )
          .then((res) => {
            if (
              controller.signal.aborted ||
              !isCurrentContext(userId, epoch, clearEpoch) ||
              clearedTaskIdsRef.current.has(taskId)
            ) {
              return
            }
            if (res.snapshot && res.snapshot_seq > state.lastContiguousSeq) {
              state = applyTaskSnapshot(state, {
                type: 'snapshot',
                task_id: res.task_id,
                session_version: res.session_version,
                seq: res.snapshot_seq,
                state: res.state,
                terminal_reason: res.terminal_reason,
                terminal_committed_at: res.terminal_committed_at,
                snapshot: res.snapshot,
              })
            }
            for (const ev of res.events) {
              state = applyTaskEvent(state, ev, res.session_version)
            }
            if (
              res.state === 'completed' ||
              res.state === 'failed' ||
              res.state === 'interrupted' ||
              res.state === 'cancelled'
            ) {
              state = applyTaskTerminal(state, {
                type: 'terminal',
                task_id: res.task_id,
                session_version: res.session_version,
                seq: res.last_seq,
                state: res.state,
                terminal_reason: res.terminal_reason,
                terminal_committed_at: res.terminal_committed_at,
              })
            }
            commitState()
            if (state.terminalState) {
              controller.abort()
              finishTask()
            }
          })
          .catch(() => {
            // Reconnect handles unrecovered gaps.
          })
          .finally(() => {
            backfillInFlight = false
          })
      }

      const runAttempt = async () => {
        if (
          controller.signal.aborted ||
          !isCurrentContext(userId, epoch, clearEpoch) ||
          clearedTaskIdsRef.current.has(taskId)
        ) {
          return
        }

        let sessionExpired = false
        try {
          await api.subscribeAgentTaskEvents({
            taskId,
            lastEventId: state.lastContiguousSeq,
            token,
            signal: controller.signal,
            onFrame: (frame) => {
              if (
                controller.signal.aborted ||
                !isCurrentContext(userId, epoch, clearEpoch) ||
                clearedTaskIdsRef.current.has(taskId)
              ) {
                return
              }
              if (frame.type === 'session_expired') {
                sessionExpired = true
                removeClearedTask()
                return
              }
              const prevSeq = state.lastContiguousSeq
              if (frame.type === 'snapshot') {
                state = applyTaskSnapshot(state, frame)
                if (state.lastContiguousSeq > prevSeq) attempt = 0
                commitState()
                return
              }
              if (frame.type === 'terminal') {
                state = applyTaskTerminal(state, frame)
                commitState()
                if (state.needsBackfill) {
                  triggerBackfill()
                }
                return
              }
              state = applyTaskEvent(state, frame.event, frame.session_version)
              if (state.lastContiguousSeq > prevSeq) attempt = 0
              if (
                frame.event.type === 'action_proposal_resolved' &&
                state.lastContiguousSeq > prevSeq
              ) {
                try {
                  const resolved = JSON.parse(frame.event.payload) as Record<
                    string,
                    unknown
                  >
                  const proposalId =
                    typeof resolved.proposal_id === 'string'
                      ? resolved.proposal_id.trim()
                      : ''
                  if (proposalId) {
                    useAgentChatStore
                      .getState()
                      .updateProposalState(proposalId, {
                        status:
                          resolved.status === 'confirmed' ||
                          resolved.status === 'cancelled' ||
                          resolved.status === 'expired'
                            ? resolved.status
                            : 'confirmed',
                        resolvedOption:
                          typeof resolved.option === 'string'
                            ? resolved.option
                            : undefined,
                        resolutionMessage:
                          typeof resolved.message === 'string'
                            ? resolved.message
                            : undefined,
                        resolutionWarnings: Array.isArray(resolved.warnings)
                          ? resolved.warnings.filter(
                              (w): w is string => typeof w === 'string'
                            )
                          : undefined,
                        errorMessage: undefined,
                      })
                    if (Array.isArray(resolved.refresh_scopes)) {
                      const scopes = resolved.refresh_scopes.filter(
                        (s): s is string => typeof s === 'string' && s.length > 0
                      )
                      if (scopes.length > 0) {
                        void onRefreshScopesRef.current(scopes)
                      }
                    }
                  }
                } catch {
                  // Malformed resolution payload is ignored safely.
                }
              }
              commitState()
              if (state.needsBackfill) {
                triggerBackfill()
              }
            },
          })

          if (sessionExpired || clearedTaskIdsRef.current.has(taskId)) return
          if (state.terminalState) {
            finishTask()
            return
          }
          // Mid-reply EOF without a terminal frame must reconnect, never succeed.
          if (
            controller.signal.aborted ||
            !isCurrentContext(userId, epoch, clearEpoch)
          ) {
            return
          }
          scheduleReconnect()
        } catch (err) {
          if (
            sessionExpired ||
            controller.signal.aborted ||
            !isCurrentContext(userId, epoch, clearEpoch) ||
            clearedTaskIdsRef.current.has(taskId)
          ) {
            return
          }
          if (isAgentApiError(err)) {
            if (err.status === 410 || err.code === 'SESSION_EXPIRED') {
              removeClearedTask()
              return
            }
            if (NON_RETRYABLE_SUBSCRIPTION_STATUSES.has(err.status)) {
              state = {
                ...state,
                connectionState: 'interrupted',
                needsBackfill: false,
              }
              patchGuarded(
                (prev) =>
                  applyTaskStreamStateToMessages(
                    prev,
                    botId,
                    state,
                    nowTimeLabel()
                  ).map((m) =>
                    m.id === botId
                      ? { ...m, streaming: false, errorText: err.message }
                      : m
                  ),
                userId,
                epoch,
                clearEpoch
              )
              finishTask()
              return
            }
          }
          scheduleReconnect()
        }
      }

      const scheduleReconnect = () => {
        const delays = reconnectDelaysRef.current
        if (attempt >= delays.length) {
          state = {
            ...state,
            connectionState: 'interrupted',
            needsBackfill: false,
          }
          patchGuarded(
            (prev) =>
              applyTaskStreamStateToMessages(
                prev,
                botId,
                state,
                nowTimeLabel()
              ).map((m) => (m.id === botId ? { ...m, streaming: false } : m)),
            userId,
            epoch,
            clearEpoch
          )
          finishTask()
          return
        }
        const delayMs = delays[attempt]
        attempt += 1
        state = {
          ...state,
          connectionState: state.cancelPending
            ? 'cancel_pending'
            : 'reconnecting',
        }
        commitState()
        reconnectTimerRef.current = setTimeout(() => {
          reconnectTimerRef.current = null
          void runAttempt()
        }, delayMs)
      }

      void runAttempt()
    },
    [cancelReconnectTimer, isCurrentContext, patchGuarded, token]
  )

  // Hydrate strictly from the active user's storage key, then recover/resubscribe
  // from GET /api/agent/session without issuing any POST.
  useEffect(() => {
    if (activeUserId === effectiveUserId && historyHydrated) return
    connectionEpochRef.current += 1
    const epoch = connectionEpochRef.current
    cancelReconnectTimer()
    useAgentChatStore.getState().abortActiveStream()
    activeTaskRef.current = null
    clearedTaskIdsRef.current.clear()
    sessionVersionRef.current = loadAgentSessionVersion(
      window.localStorage,
      effectiveUserId
    )
    const clearEpoch = getAgentClearEpoch(window.localStorage, effectiveUserId)
    clearEpochRef.current = clearEpoch

    const loaded = loadAgentMessages<AgentMessage>(
      window.localStorage,
      effectiveUserId
    )
    resetForUser(effectiveUserId, loaded.messages)
    setDraftText(loadAgentDraft(window.localStorage, effectiveUserId))

    if (!token || !effectiveUserId) return
    const hydrateUserId = effectiveUserId
    void api
      .getAgentSession({ token })
      .then((session) => {
        if (!isCurrentContext(hydrateUserId, epoch, clearEpoch)) return
        sessionVersionRef.current = session.session_version
        persistAgentSessionVersion(
          window.localStorage,
          hydrateUserId,
          session.session_version
        )
        const pendingProposals = session.pending_proposals
        if (pendingProposals && pendingProposals.length > 0) {
          patchGuarded(
            (prev) => restorePendingProposals(prev, pendingProposals),
            hydrateUserId,
            epoch,
            clearEpoch
          )
        }
        const currentMessages = useAgentChatStore.getState().messages
        const activeRemote = session.tasks.find(
          (task) => task.state === 'queued' || task.state === 'running'
        )
        const target = activeRemote ?? session.tasks[0]
        if (!target || clearedTaskIdsRef.current.has(target.task_id)) return

        const existing = currentMessages.find((m) => m.taskId === target.task_id)
        if (existing) {
          const needsSync =
            !isTerminalTaskState(target.state) ||
            !isTerminalTaskState(existing.taskState) ||
            !existing.completedAt
          if (needsSync) {
            subscribeToTask({
              taskId: target.task_id,
              sessionVersion: session.session_version,
              botId: existing.id,
              userId: hydrateUserId,
              epoch,
              clearEpoch,
              initialLastSeq: existing.lastSeq ?? 0,
              initialText: existing.text,
              existingTools: existing.toolCalls,
              existingProposals: existing.proposals,
            })
          }
          return
        }

        // Local cache missing/lost: rebuild the latest task from server snapshot.
        if (currentMessages.length === 0) {
          const botId = nextMsgId()
          const placeholder: AgentMessage = {
            id: botId,
            role: 'bot',
            text: '',
            time: '',
            streaming: !isTerminalTaskState(target.state),
            taskId: target.task_id,
            sessionVersion: session.session_version,
            lastSeq: 0,
            taskState: target.state,
            terminalReason: target.terminal_reason,
            completedAt: target.terminal_committed_at,
            connectionState: 'connecting',
          }
          patchGuarded(
            () => [placeholder],
            hydrateUserId,
            epoch,
            clearEpoch
          )
          subscribeToTask({
            taskId: target.task_id,
            sessionVersion: session.session_version,
            botId,
            userId: hydrateUserId,
            epoch,
            clearEpoch,
            initialLastSeq: 0,
          })
        }
      })
      .catch(() => {
        // Session bootstrap failure is non-fatal during initial mount.
      })
  }, [
    activeUserId,
    cancelReconnectTimer,
    effectiveUserId,
    historyHydrated,
    isCurrentContext,
    patchGuarded,
    resetForUser,
    setDraftText,
    subscribeToTask,
    token,
  ])

  useEffect(() => {
    if (!historyHydrated || activeUserId !== effectiveUserId) return
    persistSnapshot(effectiveUserId, clearEpochRef.current)
  }, [activeUserId, effectiveUserId, historyHydrated, messages])

  useEffect(() => {
    if (!historyHydrated || activeUserId !== effectiveUserId) return
    try {
      persistAgentDraft(window.localStorage, effectiveUserId, draftText)
    } catch {
      return
    }
  }, [activeUserId, draftText, effectiveUserId, historyHydrated])

  useEffect(() => {
    if (prevFocusIdentityRef.current !== focusIdentity) {
      prevFocusIdentityRef.current = focusIdentity
      setFocusDetached(false)
    }
  }, [focusIdentity])

  useEffect(() => {
    const handlePageHide = () => {
      cancelReconnectTimer()
      useAgentChatStore.getState().abortActiveStream()
    }
    window.addEventListener('pagehide', handlePageHide)
    return () => {
      window.removeEventListener('pagehide', handlePageHide)
      cancelReconnectTimer()
    }
  }, [cancelReconnectTimer])

  const activeFocus = useMemo<WorkspaceFocusContext | undefined>(
    () => (focusDetached ? undefined : focusContext),
    [focusContext, focusDetached]
  )

  const selectModel = useCallback(
    (modelId: string) => {
      setChosenModelId(modelId)
      if (!effectiveUserId) return
      try {
        window.localStorage.setItem(
          `${SELECTED_MODEL_STORAGE_PREFIX}${effectiveUserId}`,
          modelId
        )
      } catch {
        void 0
      }
    },
    [effectiveUserId]
  )

  const clearBackendSession = useCallback(
    async (userId: string | undefined, epoch: number, clearEpoch: number) => {
      setClearError(undefined)
      try {
        let sessionVersion = sessionVersionRef.current
        if (sessionVersion === undefined) {
          const session = await api.getAgentSession({ token })
          if (!isCurrentContext(userId, epoch, clearEpoch)) return
          sessionVersion = session.session_version
          sessionVersionRef.current = sessionVersion
          persistAgentSessionVersion(
            window.localStorage,
            userId,
            sessionVersion
          )
        }
        const res = await api.clearAgentSession(language, sessionVersion, {
          token,
        })
        if (!isCurrentContext(userId, epoch, clearEpoch)) return
        if (res && typeof res.session_version === 'number') {
          sessionVersionRef.current = res.session_version
          persistAgentSessionVersion(
            window.localStorage,
            userId,
            res.session_version
          )
        }
      } catch (err) {
        if (!isCurrentContext(userId, epoch, clearEpoch)) return
        setClearError(
          err instanceof Error && err.message
            ? err.message
            : t('operationFailed', language)
        )
        if (isAgentApiError(err) && err.status === 409) {
          try {
            const latest = await api.getAgentSession({ token })
            if (!isCurrentContext(userId, epoch, clearEpoch)) return
            sessionVersionRef.current = latest.session_version
            persistAgentSessionVersion(
              window.localStorage,
              userId,
              latest.session_version
            )
          } catch {
            // Keep the 409 error visible even if refreshing session version fails.
          }
        }
      }
    },
    [isCurrentContext, language, token]
  )

  const handleClearChat = useCallback(() => {
    connectionEpochRef.current += 1
    const epoch = connectionEpochRef.current
    cancelReconnectTimer()
    const store = useAgentChatStore.getState()
    if (activeTaskRef.current) {
      clearedTaskIdsRef.current.add(activeTaskRef.current.taskId)
      activeTaskRef.current = null
    }
    for (const m of store.messages) {
      if (m.taskId) clearedTaskIdsRef.current.add(m.taskId)
    }
    store.abortActiveStream()
    store.setLoading(false)
    store.setMessages([])
    setDraftText('')
    try {
      clearEpochRef.current = clearAgentMessages(
        window.localStorage,
        effectiveUserId
      )
    } catch {
      clearEpochRef.current += 1
    }
    void clearBackendSession(effectiveUserId, epoch, clearEpochRef.current)
    onFocusInputRef.current?.()
  }, [cancelReconnectTimer, clearBackendSession, effectiveUserId, setDraftText])

  const sendMessage = useCallback(
    async (rawText: string, overrideFocus?: WorkspaceFocusContext) => {
      const text = rawText.trim()
      const store = useAgentChatStore.getState()
      if (!text || store.loading) return
      if (text === '/clear') {
        handleClearChat()
        return
      }
      const modelId = selectedModelIdRef.current
      if (!modelId) {
        setGuideRequested(true)
        return
      }

      const streamUserId = effectiveUserId
      const epoch = connectionEpochRef.current
      const clearEpoch = clearEpochRef.current
      const userMsg: AgentMessage = {
        id: nextMsgId(),
        role: 'user',
        text,
        time: nowTimeLabel(),
      }
      const botId = nextMsgId()
      const initialMessages: AgentMessage[] = [
        ...store.messages,
        userMsg,
        {
          id: botId,
          role: 'bot',
          text: '',
          time: '',
          streaming: true,
          taskState: 'queued',
          connectionState: 'connecting',
        },
      ]

      store.setMessages(initialMessages)
      persistSnapshot(streamUserId, clearEpoch)
      store.setLoading(true)

      try {
        let sessionVersion = sessionVersionRef.current
        if (sessionVersion === undefined) {
          const session = await api.getAgentSession({ token })
          if (!isCurrentContext(streamUserId, epoch, clearEpoch)) return
          sessionVersion = session.session_version
          sessionVersionRef.current = sessionVersion
          persistAgentSessionVersion(
            window.localStorage,
            streamUserId,
            sessionVersion
          )
        }

        const created = await api.createAgentTask(
          {
            request_id: makeRequestId(),
            message: text,
            lang: language,
            session_version: sessionVersion,
            model_id: modelId,
            workspace_context:
              overrideFocus !== undefined ? overrideFocus : activeFocus,
          },
          { token }
        )
        if (!isCurrentContext(streamUserId, epoch, clearEpoch)) return
        sessionVersionRef.current = created.session_version
        persistAgentSessionVersion(
          window.localStorage,
          streamUserId,
          created.session_version
        )
        patchGuarded(
          (prev) =>
            prev.map((m) =>
              m.id === botId
                ? {
                    ...m,
                    taskId: created.task_id,
                    sessionVersion: created.session_version,
                    taskState: created.state,
                    lastSeq: 0,
                  }
                : m
            ),
          streamUserId,
          epoch,
          clearEpoch
        )
        subscribeToTask({
          taskId: created.task_id,
          sessionVersion: created.session_version,
          botId,
          userId: streamUserId,
          epoch,
          clearEpoch,
          initialLastSeq: 0,
        })
      } catch (err) {
        if (!isCurrentContext(streamUserId, epoch, clearEpoch)) return
        if (isModelGateError(err)) {
          setGuideRequested(true)
          window.dispatchEvent(new CustomEvent('agent-config-refresh'))
        }
        const message =
          err instanceof Error && err.message
            ? err.message
            : t('operationFailed', language)
        patchGuarded(
          (prev) =>
            prev.map((m) =>
              m.id === botId
                ? {
                    ...m,
                    text: `⚠️ Error: ${message}`,
                    streaming: false,
                    connectionState: 'interrupted',
                    errorText: message,
                    time: nowTimeLabel(),
                  }
                : m
            ),
          streamUserId,
          epoch,
          clearEpoch
        )
        useAgentChatStore.getState().setLoading(false)
        onFocusInputRef.current?.()
      }
    },
    [
      activeFocus,
      effectiveUserId,
      handleClearChat,
      isCurrentContext,
      language,
      patchGuarded,
      subscribeToTask,
      token,
    ]
  )

  const handleStopStream = useCallback(() => {
    const active = activeTaskRef.current
    const userId = effectiveUserId
    const epoch = connectionEpochRef.current
    const clearEpoch = clearEpochRef.current
    if (!active) {
      useAgentChatStore.getState().abortActiveStream()
      useAgentChatStore.getState().setLoading(false)
      onFocusInputRef.current?.()
      return
    }

    // Never mark stopped locally before the server acknowledges or seals cancel.
    patchGuarded(
      (prev) =>
        prev.map((m) =>
          m.id === active.botId
            ? {
                ...m,
                cancelPending: true,
                connectionState: 'cancel_pending',
                errorText: undefined,
              }
            : m
        ),
      userId,
      epoch,
      clearEpoch
    )

    void api
      .cancelAgentTask(active.taskId, { token })
      .then((res) => {
        if (
          !isCurrentContext(userId, epoch, clearEpoch) ||
          clearedTaskIdsRef.current.has(active.taskId)
        ) {
          return
        }
        if (res.already_terminal) {
          const terminalState: AgentTaskState = res.state
          patchGuarded(
            (prev) =>
              prev.map((m) =>
                m.id === active.botId
                  ? {
                      ...m,
                      taskState: terminalState,
                      cancelPending: false,
                      connectionState: 'terminal',
                      streaming: false,
                    }
                  : m
              ),
            userId,
            epoch,
            clearEpoch
          )
          useAgentChatStore.getState().abortActiveStream()
          useAgentChatStore.getState().setLoading(false)
          activeTaskRef.current = null
        }
      })
      .catch(() => {
        if (
          !isCurrentContext(userId, epoch, clearEpoch) ||
          clearedTaskIdsRef.current.has(active.taskId)
        ) {
          return
        }
        patchGuarded(
          (prev) =>
            prev.map((m) =>
              m.id === active.botId
                ? {
                    ...m,
                    cancelPending: true,
                    connectionState: 'cancel_pending',
                    errorText: t('workspace.copilotCancelOffline', language),
                  }
                : m
            ),
          userId,
          epoch,
          clearEpoch
        )
      })
  }, [effectiveUserId, isCurrentContext, language, patchGuarded, token])

  const handleResolveProposal = useCallback(
    async (
      proposal: MessageActionProposal,
      option: ProposalOption,
      targetTraderId?: string
    ) => {
      const actionUserId = effectiveUserId
      const epoch = connectionEpochRef.current
      const clearEpoch = clearEpochRef.current
      const applyProposalPatch = (patch: Partial<MessageActionProposal>) => {
        if (!isCurrentContext(actionUserId, epoch, clearEpoch)) return
        useAgentChatStore
          .getState()
          .updateProposalState(proposal.proposal_id, patch)
        persistSnapshot(actionUserId, clearEpoch)
      }

      try {
        if (option.key === 'cancel') {
          const res = await api.cancelAgentProposal(
            proposal.proposal_id,
            { lang: language },
            { token }
          )
          applyProposalPatch({
            status: res.status || 'cancelled',
            resolvedOption: 'cancel',
            resolutionMessage: res.message,
            errorMessage: undefined,
          })
          return
        }

        const res = await api.confirmAgentProposal(
          proposal.proposal_id,
          {
            option: option.key,
            target_trader_id: targetTraderId || option.target_trader_id,
            lang: language,
          },
          { token }
        )
        applyProposalPatch({
          status: res.status || 'confirmed',
          resolvedOption: res.option || option.key,
          resolutionMessage: res.message,
          resolutionWarnings: res.warnings,
          alreadyProcessed: res.already_processed === true,
          errorMessage: undefined,
        })
        if (!isCurrentContext(actionUserId, epoch, clearEpoch)) return
        if (res.refresh_scopes && res.refresh_scopes.length > 0) {
          await onRefreshScopes(res.refresh_scopes)
        }
        window.dispatchEvent(new CustomEvent('agent-config-refresh'))
      } catch (err) {
        if (isAgentApiError(err)) {
          if (err.status === 410 || err.code === 'PROPOSAL_EXPIRED') {
            applyProposalPatch({
              status: 'expired',
              resolutionMessage: t('workspace.proposalExpiredError', language),
              errorMessage: undefined,
            })
            return
          }
          if (err.status === 409 && err.code === 'PROPOSAL_STALE') {
            // The server marks the old row superseded; a refreshed card may
            // ride along when the user can still read the object.
            applyProposalPatch({
              status: 'superseded',
              stale: true,
              alreadyResolved: false,
              resolutionMessage: t('workspace.proposalStaleError', language),
              errorMessage: undefined,
            })
            const redisplayed = err.proposal
            if (redisplayed) {
              const hostMessageId = proposalHostMessageId(
                useAgentChatStore.getState().messages,
                proposal.proposal_id
              )
              patchGuarded(
                (prev) => upsertProposal(prev, redisplayed, hostMessageId),
                actionUserId,
                epoch,
                clearEpoch
              )
            }
            return
          }
          if (err.status === 409 || err.code === 'PROPOSAL_ALREADY_RESOLVED') {
            applyProposalPatch({
              alreadyResolved: true,
              resolutionMessage: t(
                'workspace.proposalAlreadyResolvedError',
                language
              ),
              errorMessage: undefined,
            })
            return
          }
          if (err.status === 403 || err.code === 'PROPOSAL_FORBIDDEN') {
            applyProposalPatch({
              errorMessage: t('workspace.proposalForbiddenError', language),
            })
            return
          }
          if (err.status === 404 || err.code === 'PROPOSAL_NOT_FOUND') {
            applyProposalPatch({
              status: 'expired',
              resolutionMessage: t('workspace.proposalNotFoundError', language),
              errorMessage: undefined,
            })
            return
          }
        }
        const message =
          err instanceof Error && err.message
            ? err.message
            : t('operationFailed', language)
        applyProposalPatch({ errorMessage: message })
      }
    },
    [
      effectiveUserId,
      isCurrentContext,
      language,
      onRefreshScopes,
      patchGuarded,
      token,
    ]
  )

  useEffect(() => {
    if (!pendingAsk) {
      lastConsumedAskRef.current = null
      return
    }
    if (!historyHydrated || lastConsumedAskRef.current === pendingAsk) return
    lastConsumedAskRef.current = pendingAsk
    setFocusDetached(false)
    onConsumePendingAsk()
    if (pendingAsk.autoSend && selectedModelIdRef.current) {
      void sendMessage(pendingAsk.prompt, focusContext)
      return
    }
    setDraftText(pendingAsk.prompt)
    requestAnimationFrame(() => onFocusInputRef.current?.())
  }, [
    focusContext,
    historyHydrated,
    onConsumePendingAsk,
    pendingAsk,
    sendMessage,
    setDraftText,
  ])

  return {
    token,
    messages,
    draftText,
    loading,
    focusDetached,
    setFocusDetached,
    setDraftText,
    usableModels,
    selectedModelId,
    selectModel,
    locked,
    showModelGuide,
    sendMessage,
    handleStopStream,
    handleClearChat,
    clearError,
    retryClear: () => {
      void clearBackendSession(
        effectiveUserId,
        connectionEpochRef.current,
        clearEpochRef.current
      )
    },
    handleResolveProposal,
  }
}
