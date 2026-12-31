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
  loadAgentDraftTarget,
  persistAgentDraft,
  persistAgentMessages,
  persistAgentSessionVersion,
  clearAgentDraftTarget,
  persistAgentDraftTarget,
  prepareAgentMessagesForPersistence,
} from '../../lib/agentChatStorage'
import { api } from '../../lib/api'
import {
  isAgentApiError,
  isModelGateError,
  isPositionRefStaleError,
  isProposalTargetRequiredError,
  parseProposalWarnings,
  sanitizeProposalResult,
} from '../../lib/api/agent'
import { useAgentChatStore } from '../../stores/agentChatStore'
import type { AgentMessage, AgentTaskState } from '../../types/agent'
import { countGridCancelItems } from '../trader/stopResult'
import { canonicalPositionKey } from '../trader/handoverDisplay'
import type {
  ActionProposal,
  AIModel,
  AskNofxiPayload,
  MessageActionProposal,
  PositionDraftTarget,
  PositionRefIssue,
  ProposalOption,
  ProposalWarning,
  StopCancelItem,
  StopOperationStatus,
  WorkspaceFocusContext,
} from '../../types'
import {
  applyTaskEvent,
  applyTaskSnapshot,
  buildProposalResolvedPatch,
  applyTaskStreamStateToMessages,
  applyTaskTerminal,
  createTaskStreamState,
  isTerminalTaskState,
  nextMsgId,
  nowTimeLabel,
  type TaskStreamState,
  WRITE_TOOL_REFRESH_SCOPES,
} from './copilotStream'
import { formatProposalReason } from './proposalV2Labels'

export type ModelsState = 'loading' | 'error' | 'loaded'

const SELECTED_MODEL_STORAGE_PREFIX = 'nofxi:selectedModel:'
const DEFAULT_RECONNECT_DELAYS_MS = [200, 400, 800, 1600, 3200]
const DEFAULT_STOP_POLL_DELAYS_MS = [2000, 4000, 6000, 8000, 10000, 12000]
const STOP_OPERATION_STATUSES = new Set<string>([
  'succeeded',
  'failed',
  'pending',
  'severe',
])
const NON_RETRYABLE_SUBSCRIPTION_STATUSES = new Set([
  400, 401, 403, 404, 410, 413,
])

function classifyPositionRefError(
  err: unknown,
  hadPositionRef: boolean
): PositionRefIssue | null {
  if (isPositionRefStaleError(err)) {
    return { kind: 'stale', params: err.params }
  }
  if (!hadPositionRef || !isAgentApiError(err)) return null
  if (err.status === 404 && err.code === 'POSITION_REF_NOT_FOUND') {
    return { kind: 'not_found', params: err.params }
  }
  if (err.status === 400 && err.code === 'POSITION_REF_INVALID') {
    return { kind: 'invalid', params: err.params }
  }
  return null
}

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

function stampProposalMetadata(
  proposal: ActionProposal | MessageActionProposal,
  focusTraderId: string | undefined,
  clearEpoch: number
): MessageActionProposal {
  const existing = proposal as MessageActionProposal
  let boundTargetTraderId = existing.boundTargetTraderId
  if (!boundTargetTraderId) {
    const forkOpt = proposal.options.find(
      (opt) => opt.key === 'fork_for_trader'
    )
    if (
      forkOpt &&
      !forkOpt.target_trader_id &&
      proposal.affected_traders.length > 0
    ) {
      boundTargetTraderId =
        focusTraderId &&
        proposal.affected_traders.some((tr) => tr.trader_id === focusTraderId)
          ? focusTraderId
          : ''
    }
  }
  return {
    ...existing,
    ...(existing.clearEpoch === undefined ? { clearEpoch } : {}),
    ...(boundTargetTraderId ? { boundTargetTraderId } : {}),
  }
}

function readStopCancelItems(value: unknown): StopCancelItem[] | undefined {
  if (!Array.isArray(value)) return undefined
  return value.filter(
    (item): item is StopCancelItem =>
      typeof item === 'object' &&
      item !== null &&
      !Array.isArray(item) &&
      typeof (item as Record<string, unknown>).order_id === 'string' &&
      typeof (item as Record<string, unknown>).status === 'string'
  )
}

function buildStopOutcomePatch(params: {
  operationId?: string
  stage?: string
  warnings?: ProposalWarning[]
  result?: Record<string, unknown>
  fallbackTraderId?: string
}): {
  patch: Partial<MessageActionProposal>
  needsPolling: boolean
  traderId?: string
} | null {
  const { operationId, stage, warnings, result, fallbackTraderId } = params
  const cancelItems = readStopCancelItems(result?.cancel_items)
  const resultStatus =
    typeof result?.status === 'string' ? result.status : ''
  const rawStatus =
    stage && STOP_OPERATION_STATUSES.has(stage)
      ? stage
      : STOP_OPERATION_STATUSES.has(resultStatus)
        ? resultStatus
        : ''
  if (!rawStatus && !operationId && !cancelItems) {
    return null
  }
  const stopStatus = (rawStatus || 'succeeded') as StopOperationStatus
  const counts = countGridCancelItems(cancelItems)
  const traderId =
    (typeof result?.object_id === 'string' && result.object_id) ||
    fallbackTraderId

  let stopOutcomeKind: 'success' | 'warning' | 'error' = 'success'
  if (stopStatus === 'severe' || stopStatus === 'failed') {
    stopOutcomeKind = 'error'
  } else if (
    stopStatus === 'pending' ||
    counts.pending > 0 ||
    counts.failed > 0 ||
    result?.in_flight_cancel_risk === true
  ) {
    stopOutcomeKind = 'warning'
  }

  const needsPolling =
    (stopStatus === 'pending' ||
      stopStatus === 'severe' ||
      counts.pending > 0) &&
    Boolean(operationId && traderId)

  return {
    needsPolling,
    traderId,
    patch: {
      ...(operationId ? { operationId } : {}),
      stage: stopStatus,
      ...(result
        ? { resultPayload: sanitizeProposalResult(result) ?? {} }
        : {}),
      resolutionWarnings: warnings ?? [],
      stopOutcomeKind,
      stopPolling: needsPolling,
      ...(traderId ? { stopTargetTraderId: traderId } : {}),
      errorCode: undefined,
      reconcileRequired: false,
    },
  }
}

function patchStatusOrKeep(
  current: MessageActionProposal['status'] | undefined,
  fallback: MessageActionProposal['status']
): MessageActionProposal['status'] {
  return current ?? fallback
}

function upsertProposal(
  messages: AgentMessage[],
  proposal: ActionProposal | MessageActionProposal,
  hostMessageId?: string,
  meta?: { focusTraderId?: string; clearEpoch: number }
): AgentMessage[] {
  const stamped = meta
    ? stampProposalMetadata(proposal, meta.focusTraderId, meta.clearEpoch)
    : (proposal as MessageActionProposal)
  let upserted = false
  const next = messages.map((message) => {
    if (!message.proposals?.length) return message
    let changed = false
    const proposals = message.proposals.map((existing) => {
      if (existing.proposal_id !== stamped.proposal_id) return existing
      upserted = true
      changed = true
      const keepExistingResolution =
        existing.status !== 'pending' && stamped.status === 'pending'
      return {
        ...existing,
        ...stamped,
        ...(keepExistingResolution
          ? {
              status: existing.status,
              resolutionWarnings: existing.resolutionWarnings,
              errorCode: existing.errorCode,
              reasonParams: existing.reasonParams,
              reconcileRequired: existing.reconcileRequired,
              alreadyResolved: existing.alreadyResolved,
              code: existing.code,
              params: existing.params,
              operationId: existing.operationId,
              stage: existing.stage,
              resultPayload: existing.resultPayload,
              alreadyProcessed: existing.alreadyProcessed,
            }
          : {}),
        ...(existing.boundTargetTraderId
          ? { boundTargetTraderId: existing.boundTargetTraderId }
          : {}),
        ...(existing.clearEpoch !== undefined
          ? { clearEpoch: existing.clearEpoch }
          : {}),
      }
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
            proposals: [...(message.proposals ?? []), stamped],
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
      proposals: [stamped],
    },
  ]
}

// reconcileSessionProposals aligns local cards with authoritative server state
// for this session generation. Cards the server says are still pending remain
// actionable; locally cached pending cards that the server reports in a
// non-pending status get the server's status; locally pending cards absent from
// a reconciling server payload become non-actionable without inventing a
// specific terminal status.
function reconcileSessionProposals(
  messages: AgentMessage[],
  pending: ActionProposal[],
  recent: ActionProposal[] | undefined,
  clearedIds: Set<string>,
  preexistingIds: Set<string>,
  meta: { focusTraderId?: string; clearEpoch: number }
): AgentMessage[] {
  const supportsRecent = Array.isArray(recent)
  const serverById = new Map<string, ActionProposal>()
  for (const proposal of recent ?? []) {
    serverById.set(proposal.proposal_id, proposal)
  }
  for (const proposal of pending) {
    serverById.set(proposal.proposal_id, proposal)
  }

  let next = messages
  for (const proposal of pending) {
    if (clearedIds.has(proposal.proposal_id)) continue
    const taskHost = proposal.task_id
      ? next.find((message) => message.taskId === proposal.task_id)
      : undefined
    next = upsertProposal(next, proposal, taskHost?.id, meta)
  }

  return next.map((message) => {
    if (!message.proposals?.length) return message
    let changed = false
    const proposals = message.proposals.map((p) => {
      if (clearedIds.has(p.proposal_id)) return p
      if (p.clearEpoch !== undefined && p.clearEpoch < meta.clearEpoch) {
        return p
      }
      const sp = serverById.get(p.proposal_id)
      if (!sp) {
        if (
          p.status === 'pending' &&
          supportsRecent &&
          preexistingIds.has(p.proposal_id)
        ) {
          changed = true
          return {
            ...p,
            alreadyResolved: true,
            errorCode: 'PROPOSAL_ALREADY_RESOLVED',
            reasonParams: {},
            reconcileRequired: false,
          }
        }
        return p
      }
      if (
        sp.status === 'pending' &&
        (p.status !== 'pending' ||
          Boolean(p.alreadyResolved) ||
          Boolean(p.errorCode) ||
          Boolean(p.invalidated) ||
          Boolean(p.reconcileRequired))
      ) {
        return p
      }

      const stamped = stampProposalMetadata(
        sp,
        meta.focusTraderId,
        meta.clearEpoch
      )
      const merged: MessageActionProposal = {
        ...p,
        ...stamped,
        status: sp.status,
        code: sp.code,
        params: sp.params,
        resultPayload: sp.result,
        stage:
          typeof sp.result?.stage === 'string' ? sp.result.stage : undefined,
        operationId:
          typeof sp.result?.operation_id === 'string'
            ? sp.result.operation_id
            : undefined,
        ...(p.clearEpoch !== undefined ? { clearEpoch: p.clearEpoch } : {}),
        ...(p.boundTargetTraderId
          ? { boundTargetTraderId: p.boundTargetTraderId }
          : {}),
      }
      if (sp.status === 'failed') {
        merged.errorCode = sp.code || 'PROPOSAL_EXECUTION_FAILED'
        merged.reasonParams = sp.params || {}
        merged.reconcileRequired = false
        merged.alreadyResolved = false
        merged.stale = false
        merged.hasLocalError = false
        merged.recheckNotice = undefined
      } else if (sp.status === 'pending') {
        merged.alreadyResolved = false
        merged.errorCode = undefined
        merged.reasonParams = undefined
        merged.reconcileRequired = false
        merged.hasLocalError = false
        merged.recheckNotice = undefined
      } else {
        merged.alreadyResolved = false
        merged.errorCode = undefined
        merged.reasonParams = sp.params
        merged.reconcileRequired = false
        merged.stale = sp.status === 'superseded' ? p.stale ?? true : false
        merged.hasLocalError = false
        merged.recheckNotice = undefined
      }
      changed = true
      return merged
    })
    return changed ? { ...message, proposals } : message
  })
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
  if (!userId) return
  const { activeUserId, hydrated, messages } = useAgentChatStore.getState()
  if (!hydrated || activeUserId !== userId) return
  try {
    if (messages.length === 0) {
      const key = chatStorageKey(userId)
      if (
        key &&
        (clearEpoch === undefined ||
          clearEpoch === getAgentClearEpoch(window.localStorage, userId))
      ) {
        window.localStorage.removeItem(key)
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
  stopPollDelaysMs?: number[]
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
  stopPollDelaysMs = DEFAULT_STOP_POLL_DELAYS_MS,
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
  const [draftTarget, setDraftTargetState] =
    useState<PositionDraftTarget | null>(() => {
      try {
        return loadAgentDraftTarget(window.localStorage, effectiveUserId)
      } catch {
        return null
      }
    })
  const draftTargetRef = useRef<PositionDraftTarget | null>(null)
  draftTargetRef.current = draftTarget
  const [pendingConflictAsk, setPendingConflictAsk] =
    useState<AskNofxiPayload | null>(null)
  const pendingConflictAskRef = useRef<AskNofxiPayload | null>(null)
  const [positionRefIssue, setPositionRefIssue] =
    useState<PositionRefIssue | null>(null)
  const positionRefIssueRef = useRef<PositionRefIssue | null>(null)
  positionRefIssueRef.current = positionRefIssue
  const [sendFailed, setSendFailed] = useState(false)
  const [rebindLoading, setRebindLoading] = useState(false)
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
  const stopPollDelaysRef = useRef(stopPollDelaysMs)
  stopPollDelaysRef.current = stopPollDelaysMs
  const focusTraderIdRef = useRef(focusContext.trader_id)
  focusTraderIdRef.current = focusContext.trader_id
  const languageRef = useRef(language)
  languageRef.current = language

  // Monotonic fence bumped on user switch and clear so late responses cannot
  // write back into the new session or localStorage.
  const connectionEpochRef = useRef(0)
  const clearEpochRef = useRef(0)
  const sessionVersionRef = useRef<number | undefined>(undefined)
  const clearedTaskIdsRef = useRef<Set<string>>(new Set())
  const clearedProposalIdsRef = useRef<Set<string>>(new Set())
  const inFlightProposalIdsRef = useRef<Set<string>>(new Set())
  const recheckingIdsRef = useRef<Set<string>>(new Set())
  const activeTaskRef = useRef<{ taskId: string; botId: string } | null>(null)
  const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const stopPollTimersRef = useRef<Map<string, ReturnType<typeof setTimeout>>>(
    new Map()
  )

  const clearStopPollTimers = useCallback(() => {
    for (const timer of stopPollTimersRef.current.values()) {
      clearTimeout(timer)
    }
    stopPollTimersRef.current.clear()
  }, [])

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

  const pollStopOperation = useCallback(
    async (params: {
      proposalId: string
      traderId: string
      operationId: string
      attempt: number
      userId: string | undefined
      epoch: number
      clearEpoch: number
    }) => {
      const {
        proposalId,
        traderId,
        operationId,
        attempt,
        userId,
        epoch,
        clearEpoch,
      } = params
      const existing = stopPollTimersRef.current.get(proposalId)
      if (existing) {
        clearTimeout(existing)
        stopPollTimersRef.current.delete(proposalId)
      }
      if (
        !isCurrentContext(userId, epoch, clearEpoch) ||
        clearedProposalIdsRef.current.has(proposalId)
      ) {
        return
      }
      try {
        const op = await api.getStopOperation(traderId, operationId, true)
        if (
          !isCurrentContext(userId, epoch, clearEpoch) ||
          clearedProposalIdsRef.current.has(proposalId)
        ) {
          return
        }
        const computed = buildStopOutcomePatch({
          operationId: op.operation_id || operationId,
          stage: op.status,
          result: {
            object_id: traderId,
            status: op.status,
            cancel_items: op.cancel_items,
            reason: op.reason,
          },
          fallbackTraderId: traderId,
        })
        if (computed) {
          useAgentChatStore.getState().updateProposalState(proposalId, {
            ...computed.patch,
            stopPollAttempts: attempt + 1,
          })
          persistSnapshot(userId, clearEpoch)
          if (!computed.needsPolling) {
            void onRefreshScopesRef.current([
              'workspace_summary',
              'traders',
              'status',
              'positions',
              `trader:${traderId}`,
            ])
            return
          }
        }
      } catch {
        // Keep the original card pending and retry within the bounded schedule.
      }
      const delays = stopPollDelaysRef.current
      if (attempt < delays.length) {
        const timer = setTimeout(() => {
          void pollStopOperation({
            proposalId,
            traderId,
            operationId,
            attempt: attempt + 1,
            userId,
            epoch,
            clearEpoch,
          })
        }, delays[attempt])
        stopPollTimersRef.current.set(proposalId, timer)
      } else {
        useAgentChatStore
          .getState()
          .updateProposalState(proposalId, { stopPolling: false })
        persistSnapshot(userId, clearEpoch)
      }
    },
    [isCurrentContext]
  )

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
      existingClarifications?: AgentMessage['accountClarifications']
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
        existingClarifications,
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
        existingProposals,
        existingClarifications
      )
      let backfillInFlight = false
      let attempt = 0

      const commitState = () => {
        if (clearedTaskIdsRef.current.has(taskId)) return
        const filteredProposals = state.proposals
          .filter((p) => !clearedProposalIdsRef.current.has(p.proposal_id))
          .map((p) =>
            stampProposalMetadata(p, focusTraderIdRef.current, clearEpoch)
          )
        const guardedState =
          filteredProposals.length === state.proposals.length &&
          filteredProposals.every((p, idx) => p === state.proposals[idx])
            ? state
            : { ...state, proposals: filteredProposals }
        patchGuarded(
          (prev) =>
            applyTaskStreamStateToMessages(
              prev,
              botId,
              guardedState,
              nowTimeLabel()
            ),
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
                  if (
                    proposalId &&
                    !clearedProposalIdsRef.current.has(proposalId)
                  ) {
                    const resolvedSanitizedResult = sanitizeProposalResult(
                      resolved.result
                    )
                    const resolvedOpId =
                      typeof resolved.operation_id === 'string'
                        ? resolved.operation_id
                        : undefined
                    const resolvedStage =
                      typeof resolved.stage === 'string'
                        ? resolved.stage
                        : undefined
                    const resolvedWarnings = parseProposalWarnings(
                      resolved.warnings
                    )
                    const existingCard = useAgentChatStore
                      .getState()
                      .messages.flatMap((m) => m.proposals ?? [])
                      .find((p) => p.proposal_id === proposalId)
                    const basePatch = buildProposalResolvedPatch(resolved)
                    const isStopCard =
                      existingCard?.action_kind === 'trader.stop' ||
                      resolved.action_kind === 'trader.stop'
                    const stopPatch =
                      isStopCard && basePatch.status !== 'failed'
                        ? buildStopOutcomePatch({
                            operationId: resolvedOpId,
                            stage: resolvedStage,
                            warnings: resolvedWarnings,
                            result: resolvedSanitizedResult,
                            fallbackTraderId:
                              existingCard?.object_id ||
                              existingCard?.affected_traders?.[0]?.trader_id,
                          })
                        : null
                    const patch: Partial<MessageActionProposal> = {
                      ...basePatch,
                      ...(typeof resolved.option === 'string'
                        ? { resolvedOption: resolved.option }
                        : {}),
                      ...(stopPatch
                        ? {
                            ...stopPatch.patch,
                            status: patchStatusOrKeep(
                              basePatch.status,
                              'confirmed'
                            ),
                          }
                        : {}),
                    }
                    useAgentChatStore
                      .getState()
                      .updateProposalState(proposalId, patch)
                    if (
                      stopPatch?.needsPolling &&
                      stopPatch.traderId &&
                      resolvedOpId &&
                      !stopPollTimersRef.current.has(proposalId)
                    ) {
                      const delays = stopPollDelaysRef.current
                      const timer = setTimeout(() => {
                        void pollStopOperation({
                          proposalId,
                          traderId: stopPatch.traderId!,
                          operationId: resolvedOpId,
                          attempt: 0,
                          userId,
                          epoch,
                          clearEpoch,
                        })
                      }, delays[0])
                      stopPollTimersRef.current.set(proposalId, timer)
                    }
                    if (Array.isArray(resolved.refresh_scopes)) {
                      const scopes = resolved.refresh_scopes.filter(
                        (s): s is string =>
                          typeof s === 'string' && s.length > 0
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
                      ? {
                          ...m,
                          streaming: false,
                          errorText: formatProposalReason(
                            err.code,
                            err.params,
                            languageRef.current
                          ),
                        }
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
    [
      cancelReconnectTimer,
      isCurrentContext,
      patchGuarded,
      pollStopOperation,
      token,
    ]
  )

  // Hydrate strictly from the active user's storage key, then recover/resubscribe
  // from GET /api/agent/session without issuing any POST.
  useEffect(() => {
    if (!effectiveUserId) {
      const st = useAgentChatStore.getState()
      if (
        st.messages.length > 0 ||
        st.draftText !== '' ||
        st.activeUserId !== undefined ||
        st.hydrated ||
        st.streamController !== null ||
        st.loading
      ) {
        st.clearAllSessionMemory()
      }
      setDraftTargetState(null)
      pendingConflictAskRef.current = null
      setPendingConflictAsk(null)
      setPositionRefIssue(null)
      setSendFailed(false)
      setRebindLoading(false)
      connectionEpochRef.current += 1
      cancelReconnectTimer()
      clearStopPollTimers()
      setFocusDetached(false)
      setGuideRequested(false)
      activeTaskRef.current = null
      sessionVersionRef.current = undefined
      clearedTaskIdsRef.current.clear()
      clearedProposalIdsRef.current.clear()
      inFlightProposalIdsRef.current.clear()
      recheckingIdsRef.current.clear()
      return
    }
    if (activeUserId === effectiveUserId && historyHydrated) return
    connectionEpochRef.current += 1
    const epoch = connectionEpochRef.current
    cancelReconnectTimer()
    clearStopPollTimers()
    useAgentChatStore.getState().abortActiveStream()
    activeTaskRef.current = null
    clearedTaskIdsRef.current.clear()
    clearedProposalIdsRef.current.clear()
    inFlightProposalIdsRef.current.clear()
    recheckingIdsRef.current.clear()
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
    setDraftTargetState(
      loadAgentDraftTarget(window.localStorage, effectiveUserId)
    )
    pendingConflictAskRef.current = null
    setPendingConflictAsk(null)
    setPositionRefIssue(null)
    setSendFailed(false)

    if (!token) return
    const hydrateUserId = effectiveUserId
    // Snapshot cards that existed when the session request started: cards
    // arriving over SSE while the request is in flight are absent from the
    // response snapshot and must not be marked already-resolved by it.
    const preexistingIds = new Set<string>(
      loaded.messages.flatMap((m) => (m.proposals ?? []).map((p) => p.proposal_id))
    )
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
        if (
          Array.isArray(pendingProposals) ||
          Array.isArray(session.recent_proposals)
        ) {
          patchGuarded(
            (prev) =>
              reconcileSessionProposals(
                prev,
                pendingProposals ?? [],
                session.recent_proposals,
                clearedProposalIdsRef.current,
                preexistingIds,
                {
                  focusTraderId: focusTraderIdRef.current,
                  clearEpoch,
                }
              ),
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

        const existing = currentMessages.find(
          (m) => m.taskId === target.task_id
        )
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
              existingClarifications: existing.accountClarifications,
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
          patchGuarded(() => [placeholder], hydrateUserId, epoch, clearEpoch)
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
    clearStopPollTimers,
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
    if (!historyHydrated || !effectiveUserId || activeUserId !== effectiveUserId) {
      return
    }
    try {
      persistAgentDraftTarget(
        window.localStorage,
        effectiveUserId,
        draftTarget
      )
    } catch {
      return
    }
  }, [activeUserId, draftTarget, effectiveUserId, historyHydrated])

  useEffect(() => {
    if (prevFocusIdentityRef.current !== focusIdentity) {
      prevFocusIdentityRef.current = focusIdentity
      setFocusDetached(false)
    }
  }, [focusIdentity])

  useEffect(() => {
    const handlePageHide = () => {
      cancelReconnectTimer()
      clearStopPollTimers()
      useAgentChatStore.getState().abortActiveStream()
    }
    window.addEventListener('pagehide', handlePageHide)
    return () => {
      window.removeEventListener('pagehide', handlePageHide)
      cancelReconnectTimer()
      clearStopPollTimers()
    }
  }, [cancelReconnectTimer, clearStopPollTimers])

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
          formatProposalReason(
            isAgentApiError(err) && err.code
              ? err.code
              : 'PROPOSAL_INTERNAL_ERROR',
            isAgentApiError(err) ? err.params : undefined,
            languageRef.current
          )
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
    clearStopPollTimers()
    const store = useAgentChatStore.getState()
    if (activeTaskRef.current) {
      clearedTaskIdsRef.current.add(activeTaskRef.current.taskId)
      activeTaskRef.current = null
    }
    for (const m of store.messages) {
      if (m.taskId) clearedTaskIdsRef.current.add(m.taskId)
      if (m.proposals) {
        for (const p of m.proposals) {
          clearedProposalIdsRef.current.add(p.proposal_id)
        }
      }
    }
    store.abortActiveStream()
    store.setLoading(false)
    store.setMessages([])
    setDraftText('')
    draftTargetRef.current = null
    setDraftTargetState(null)
    pendingConflictAskRef.current = null
    setPendingConflictAsk(null)
    setPositionRefIssue(null)
    setSendFailed(false)
    try {
      clearAgentDraftTarget(window.localStorage, effectiveUserId)
    } catch {
      // Storage cleanup failure must not block in-memory clear.
    }
    try {
      const nextEpoch = clearAgentMessages(
        window.localStorage,
        effectiveUserId
      )
      clearEpochRef.current = Math.max(clearEpochRef.current, nextEpoch)
    } catch {
      clearEpochRef.current += 1
    }
    void clearBackendSession(effectiveUserId, epoch, clearEpochRef.current)
    onFocusInputRef.current?.()
  }, [
    cancelReconnectTimer,
    clearBackendSession,
    clearStopPollTimers,
    effectiveUserId,
    setDraftText,
  ])

  const sendMessage = useCallback(
    async (rawText: string, overrideFocus?: WorkspaceFocusContext) => {
      const text = rawText.trim()
      const store = useAgentChatStore.getState()
      if (!text || store.loading) return
    if (positionRefIssueRef.current) return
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
      setSendFailed(false)

      const currentDraftTarget = draftTargetRef.current
      const workspaceContext =
        currentDraftTarget && overrideFocus === undefined
          ? {
              view_mode: 'trader' as const,
              trader_id: currentDraftTarget.traderId,
              active_symbol: currentDraftTarget.symbol,
              position_ref: {
                position_side: currentDraftTarget.positionRef.position_side,
                lifecycle_id: currentDraftTarget.positionRef.lifecycle_id,
                revision: currentDraftTarget.positionRef.revision,
              },
            }
          : overrideFocus !== undefined
            ? overrideFocus
            : activeFocus
      const hadPositionRef = Boolean(
        workspaceContext &&
          'position_ref' in workspaceContext &&
          workspaceContext.position_ref
      )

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
            workspace_context: workspaceContext,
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
        if (isProposalTargetRequiredError(err)) {
          // Server intercepted a standalone confirm directive: do NOT retry
          // createAgentTask or call the model; refresh session to show real cards.
          const preexistingIds = new Set<string>(
            useAgentChatStore
              .getState()
              .messages.flatMap((m) =>
                (m.proposals ?? []).map((p) => p.proposal_id)
              )
          )
          patchGuarded(
            (prev) =>
              prev.map((m) =>
                m.id === botId
                  ? {
                      ...m,
                      text:
                        language === 'en'
                          ? 'Use the confirm or cancel buttons on a specific proposal card.'
                          : '请点击具体确认卡上的确认或取消按钮。',
                      streaming: false,
                      connectionState: 'interrupted',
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
          try {
            const session = await api.getAgentSession({ token })
            if (!isCurrentContext(streamUserId, epoch, clearEpoch)) return
            sessionVersionRef.current = session.session_version
            persistAgentSessionVersion(
              window.localStorage,
              streamUserId,
              session.session_version
            )
            if (
              Array.isArray(session.pending_proposals) ||
              Array.isArray(session.recent_proposals)
            ) {
              patchGuarded(
                (prev) =>
                  reconcileSessionProposals(
                    prev,
                    session.pending_proposals ?? [],
                    session.recent_proposals,
                    clearedProposalIdsRef.current,
                    preexistingIds,
                    {
                      focusTraderId: focusTraderIdRef.current,
                      clearEpoch,
                    }
                  ),
                streamUserId,
                epoch,
                clearEpoch
              )
            }
          } catch {
            // Session refresh is best-effort; existing local cards stay intact.
          }
          return
        }
        // Task was never created on the backend: remove optimistic user/bot
        // placeholders so no fake conversation turn is left behind.
        patchGuarded(
          (prev) =>
            prev.filter((m) => m.id !== userMsg.id && m.id !== botId),
          streamUserId,
          epoch,
          clearEpoch
        )
        useAgentChatStore.getState().setLoading(false)
        if (!useAgentChatStore.getState().draftText) {
          setDraftText(rawText)
        }
        const refIssue = classifyPositionRefError(err, hadPositionRef)
        if (refIssue) {
          setPositionRefIssue(refIssue)
          setSendFailed(false)
        } else if (isModelGateError(err)) {
          setGuideRequested(true)
          window.dispatchEvent(new CustomEvent('agent-config-refresh'))
          setSendFailed(false)
        } else {
          setSendFailed(true)
        }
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
      setDraftText,
      subscribeToTask,
      token,
    ]
  )

  const clearDraftTargetAndKeepDraft = useCallback(() => {
    draftTargetRef.current = null
    setDraftTargetState(null)
    setPositionRefIssue(null)
    setSendFailed(false)
    if (effectiveUserId) {
      try {
        clearAgentDraftTarget(window.localStorage, effectiveUserId)
      } catch {
        // Ignore storage removal failures; in-memory target is already cleared.
      }
    }
  }, [effectiveUserId])

  const rebindDraftTarget = useCallback(async (): Promise<
    'rebound' | 'not_found' | 'unavailable'
  > => {
    const target = draftTargetRef.current
    if (!target) return 'unavailable'
    setRebindLoading(true)
    try {
      const ctx = await api.getStartContext(target.traderId, true)
      if (draftTargetRef.current !== target) return 'unavailable'
      const wantedKey = canonicalPositionKey(target.symbol, target.side)
      const positions = Array.isArray(ctx?.positions) ? ctx.positions : []
      const match = positions.find((p) => {
        const contractKey = canonicalPositionKey(
          p.contract || p.symbol || '',
          p.side || ''
        )
        const symbolKey = canonicalPositionKey(
          p.symbol || '',
          p.side || ''
        )
        return contractKey === wantedKey || symbolKey === wantedKey
      })
      if (
        !match ||
        typeof match.lifecycle_id !== 'string' ||
        !match.lifecycle_id.trim() ||
        typeof match.revision !== 'number' ||
        !Number.isFinite(match.revision) ||
        match.revision <= 0
      ) {
        setPositionRefIssue((prev) => ({
          kind: 'not_found',
          params: prev?.params,
        }))
        return 'not_found'
      }
      const nextTarget: PositionDraftTarget = {
        ...target,
        symbol: target.symbol.trim().toUpperCase(),
        positionRef: {
          position_side: target.side,
          lifecycle_id: match.lifecycle_id,
          revision: match.revision,
        },
      }
      draftTargetRef.current = nextTarget
      setDraftTargetState(nextTarget)
      setPositionRefIssue(null)
      setSendFailed(false)
      try {
        persistAgentDraftTarget(
          window.localStorage,
          effectiveUserId,
          nextTarget
        )
      } catch {
        // State update already succeeded; storage write is best-effort.
      }
      onFocusInputRef.current?.()
      return 'rebound'
    } catch {
      return 'unavailable'
    } finally {
      setRebindLoading(false)
    }
  }, [effectiveUserId])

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

  const handleCheckStopOperation = useCallback(
    (proposal: MessageActionProposal) => {
      const traderId =
        proposal.stopTargetTraderId ||
        proposal.object_id ||
        proposal.affected_traders[0]?.trader_id
      if (!traderId || !proposal.operationId) return
      void pollStopOperation({
        proposalId: proposal.proposal_id,
        traderId,
        operationId: proposal.operationId,
        attempt: proposal.stopPollAttempts ?? 0,
        userId: effectiveUserId,
        epoch: connectionEpochRef.current,
        clearEpoch: clearEpochRef.current,
      })
    },
    [effectiveUserId, pollStopOperation]
  )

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

      const latestCard = useAgentChatStore
        .getState()
        .messages.flatMap((m) => m.proposals ?? [])
        .find((item) => item.proposal_id === proposal.proposal_id)
      const currentCard = latestCard ?? proposal

      if (
        currentCard.invalidated ||
        currentCard.reconcileRequired ||
        currentCard.status !== 'pending' ||
        currentCard.alreadyResolved ||
        proposal.invalidated ||
        proposal.reconcileRequired ||
        proposal.status !== 'pending' ||
        proposal.alreadyResolved ||
        !option.key ||
        clearedProposalIdsRef.current.has(proposal.proposal_id)
      ) {
        return
      }
      const storedClearEpoch = getAgentClearEpoch(
        window.localStorage,
        actionUserId
      )
      if (
        proposal.clearEpoch !== undefined &&
        proposal.clearEpoch < storedClearEpoch
      ) {
        applyProposalPatch({ invalidated: true })
        return
      }
      if (inFlightProposalIdsRef.current.has(proposal.proposal_id)) {
        return
      }
      inFlightProposalIdsRef.current.add(proposal.proposal_id)

      try {
        if (option.key === 'cancel') {
          const cancelSessionVersion =
            proposal.session_generation ?? sessionVersionRef.current ?? 0
          const res = await api.cancelAgentProposal(
            proposal.proposal_id,
            { session_version: cancelSessionVersion, lang: language },
            { token }
          )
          applyProposalPatch({
            status: res.status,
            resolvedOption: res.option || 'cancel',
            code: res.code,
            params: res.params,
            reasonParams: res.params,
            operationId: res.operation_id,
            stage: res.stage,
            resultPayload: res.result,
            resolutionWarnings: res.warnings,
            errorCode:
              res.status === 'failed'
                ? res.code || 'PROPOSAL_EXECUTION_FAILED'
                : undefined,
            reconcileRequired: false,
            alreadyResolved: false,
            hasLocalError: false,
            recheckNotice: undefined,
            rechecking: false,
          })
          return
        }

        const effectiveTargetTraderId =
          option.key === 'fork_for_trader'
            ? targetTraderId ||
              option.target_trader_id ||
              currentCard.boundTargetTraderId ||
              proposal.boundTargetTraderId
            : targetTraderId || option.target_trader_id
        if (option.key === 'fork_for_trader' && !effectiveTargetTraderId) {
          return
        }

        const res = await api.confirmAgentProposal(
          proposal.proposal_id,
          {
            session_version:
              proposal.session_generation ?? sessionVersionRef.current ?? 0,
            option: option.key,
            target_trader_id: effectiveTargetTraderId,
            lang: language,
          },
          { token }
        )
        const baseSuccessPatch: Partial<MessageActionProposal> = {
          status: res.status,
          resolvedOption: res.option || option.key,
          code: res.code,
          params: res.params,
          operationId: res.operation_id,
          stage: res.stage,
          resultPayload: res.result,
          resolutionWarnings: res.warnings,
          alreadyProcessed: res.already_processed === true,
          errorCode:
            res.status === 'failed'
              ? res.code || 'PROPOSAL_EXECUTION_FAILED'
              : undefined,
          reasonParams: res.status === 'failed' ? res.params || {} : undefined,
          reconcileRequired: false,
          alreadyResolved: false,
          hasLocalError: false,
          recheckNotice: undefined,
          rechecking: false,
        }
        const stopPatch =
          proposal.action_kind === 'trader.stop' && res.status !== 'failed'
            ? buildStopOutcomePatch({
                operationId: res.operation_id,
                stage: res.stage,
                warnings: res.warnings,
                result: res.result,
                fallbackTraderId:
                  proposal.object_id || proposal.affected_traders[0]?.trader_id,
              })
            : null
        applyProposalPatch(
          stopPatch
            ? {
                ...baseSuccessPatch,
                ...stopPatch.patch,
                status: res.status || 'confirmed',
              }
            : baseSuccessPatch
        )
        if (!isCurrentContext(actionUserId, epoch, clearEpoch)) return
        if (stopPatch?.needsPolling && stopPatch.traderId && res.operation_id) {
          const delays = stopPollDelaysRef.current
          const timer = setTimeout(() => {
            void pollStopOperation({
              proposalId: proposal.proposal_id,
              traderId: stopPatch.traderId!,
              operationId: res.operation_id!,
              attempt: 0,
              userId: actionUserId,
              epoch,
              clearEpoch,
            })
          }, delays[0])
          stopPollTimersRef.current.set(proposal.proposal_id, timer)
        }
        if (res.refresh_scopes && res.refresh_scopes.length > 0) {
          await onRefreshScopes(res.refresh_scopes)
        }
        window.dispatchEvent(new CustomEvent('agent-config-refresh'))
      } catch (err) {
        if (isAgentApiError(err)) {
          if (err.status === 400 && err.code === 'PROPOSAL_INVALID_OPTION') {
            applyProposalPatch({
              errorCode: 'PROPOSAL_INVALID_OPTION',
              reasonParams: err.params || {},
              reconcileRequired: false,
              hasLocalError: false,
            })
            return
          }
          if (err.status === 410 || err.code === 'PROPOSAL_EXPIRED') {
            applyProposalPatch({
              status: 'expired',
              errorCode: 'PROPOSAL_EXPIRED',
              reasonParams: {},
              reconcileRequired: false,
              hasLocalError: false,
            })
            return
          }
          if (err.status === 409 && err.code === 'PROPOSAL_STALE') {
            applyProposalPatch({
              status: 'superseded',
              stale: true,
              alreadyResolved: false,
              errorCode: 'PROPOSAL_STALE',
              reasonParams: {},
              reconcileRequired: false,
              hasLocalError: false,
            })
            const redisplayed = err.proposal
            if (
              redisplayed &&
              !clearedProposalIdsRef.current.has(redisplayed.proposal_id)
            ) {
              const hostMessageId = proposalHostMessageId(
                useAgentChatStore.getState().messages,
                proposal.proposal_id
              )
              patchGuarded(
                (prev) =>
                  upsertProposal(prev, redisplayed, hostMessageId, {
                    focusTraderId: focusTraderIdRef.current,
                    clearEpoch,
                  }),
                actionUserId,
                epoch,
                clearEpoch
              )
            }
            return
          }
          if (
            err.proposal?.status === 'failed' ||
            err.code === 'ACCOUNT_BUSY'
          ) {
            const mergedParams = {
              ...(err.params || {}),
              ...(err.proposal?.params || {}),
            }
            const code =
              err.proposal?.code || err.code || 'PROPOSAL_EXECUTION_FAILED'
            applyProposalPatch({
              status: 'failed',
              code,
              params: mergedParams,
              errorCode: code,
              reasonParams: mergedParams,
              ...(err.proposal?.result
                ? {
                    resultPayload: err.proposal.result,
                    stage:
                      typeof err.proposal.result.stage === 'string'
                        ? err.proposal.result.stage
                        : undefined,
                  }
                : {}),
              alreadyResolved: false,
              stale: false,
              reconcileRequired: false,
              hasLocalError: false,
              recheckNotice: undefined,
            })
            void Promise.resolve(
              onRefreshScopes([
                'workspace_summary',
                'traders',
                'strategies',
                'status',
                'account',
                'positions',
                'decisions',
              ])
            ).catch(() => {})
            window.dispatchEvent(new CustomEvent('agent-config-refresh'))
            return
          }
          if (err.code === 'PROPOSAL_EXECUTION_FAILED') {
            applyProposalPatch({
              code: 'PROPOSAL_EXECUTION_FAILED',
              errorCode: 'PROPOSAL_EXECUTION_FAILED',
              reasonParams: err.params || {},
              reconcileRequired: true,
              alreadyResolved: false,
              hasLocalError: false,
              recheckNotice: undefined,
              ...(err.operationId ? { operationId: err.operationId } : {}),
            })
            try {
              const session = await api.getAgentSession({ token })
              if (!isCurrentContext(actionUserId, epoch, clearEpoch)) return
              sessionVersionRef.current = session.session_version
              persistAgentSessionVersion(
                window.localStorage,
                actionUserId,
                session.session_version
              )
              if (
                Array.isArray(session.pending_proposals) ||
                Array.isArray(session.recent_proposals)
              ) {
                patchGuarded(
                  (prev) =>
                    reconcileSessionProposals(
                      prev,
                      session.pending_proposals ?? [],
                      session.recent_proposals,
                      clearedProposalIdsRef.current,
                      new Set(),
                      {
                        focusTraderId: focusTraderIdRef.current,
                        clearEpoch,
                      }
                    ),
                  actionUserId,
                  epoch,
                  clearEpoch
                )
              }
            } catch {
              // Best-effort reconcile: keep reconcileRequired lock on failure.
            }
            return
          }
          if (err.code === 'PROPOSAL_ALREADY_RESOLVED') {
            applyProposalPatch({
              alreadyResolved: true,
              errorCode: 'PROPOSAL_ALREADY_RESOLVED',
              reasonParams: {},
              reconcileRequired: false,
              hasLocalError: false,
            })
            return
          }
          if (err.code) {
            applyProposalPatch({
              errorCode: err.code,
              reasonParams: err.params || {},
              reconcileRequired: true,
              hasLocalError: false,
              ...(err.status === 404 || err.code === 'PROPOSAL_NOT_FOUND'
                ? { alreadyResolved: true }
                : {}),
            })
            return
          }
        }
        applyProposalPatch({
          hasLocalError: true,
          errorCode: undefined,
          code: undefined,
          reasonParams: {},
          reconcileRequired: true,
          alreadyResolved: false,
        })
      } finally {
        inFlightProposalIdsRef.current.delete(proposal.proposal_id)
      }
    },
    [
      effectiveUserId,
      isCurrentContext,
      language,
      onRefreshScopes,
      patchGuarded,
      pollStopOperation,
      token,
    ]
  )

  const handleRecheckProposal = useCallback(
    async (proposal: MessageActionProposal): Promise<void> => {
      const proposalId = proposal.proposal_id
      if (!proposalId) return
      const actionUserId = effectiveUserId
      const epoch = connectionEpochRef.current
      const clearEpoch = clearEpochRef.current
      if (
        recheckingIdsRef.current.has(proposalId) ||
        clearedProposalIdsRef.current.has(proposalId)
      ) {
        return
      }

      const applyPatch = (patch: Partial<MessageActionProposal>) => {
        if (
          !isCurrentContext(actionUserId, epoch, clearEpoch) ||
          clearEpochRef.current !== clearEpoch ||
          clearedProposalIdsRef.current.has(proposalId)
        ) {
          return
        }
        useAgentChatStore.getState().updateProposalState(proposalId, patch)
        persistSnapshot(actionUserId, clearEpoch)
      }

      recheckingIdsRef.current.add(proposalId)
      applyPatch({ rechecking: true, recheckNotice: undefined })
      try {
        const session = await api.getAgentSession({ token })
        if (
          !isCurrentContext(actionUserId, epoch, clearEpoch) ||
          clearEpochRef.current !== clearEpoch ||
          clearedProposalIdsRef.current.has(proposalId)
        ) {
          return
        }
        sessionVersionRef.current = session.session_version
        persistAgentSessionVersion(
          window.localStorage,
          actionUserId,
          session.session_version
        )
        const candidates = [
          ...(session.pending_proposals ?? []),
          ...(session.recent_proposals ?? []),
        ]
        const sp = candidates.find(
          (item) => item.proposal_id === proposalId
        )
        if (!sp) {
          applyPatch({
            rechecking: false,
            reconcileRequired: true,
            recheckNotice: 'not_found',
          })
          return
        }

        const serverFields: Partial<MessageActionProposal> = {
          ...sp,
          params: sp.params ?? {},
          resultPayload: sp.result,
          stage:
            typeof sp.result?.stage === 'string'
              ? sp.result.stage
              : undefined,
          operationId:
            typeof sp.result?.operation_id === 'string'
              ? sp.result.operation_id
              : undefined,
        }

        if (sp.status === 'pending') {
          const expMs = Date.parse(sp.expires_at || '')
          if (!Number.isFinite(expMs)) {
            applyPatch({
              rechecking: false,
              reconcileRequired: true,
              recheckNotice: 'not_found',
            })
            return
          }
          if (expMs <= Date.now()) {
            applyPatch({
              ...serverFields,
              status: 'expired',
              reconcileRequired: false,
              rechecking: false,
              errorCode: undefined,
              code: undefined,
              reasonParams: undefined,
              hasLocalError: false,
              recheckNotice: undefined,
              alreadyResolved: false,
            })
            return
          }
          applyPatch({
            ...serverFields,
            status: 'pending',
            reconcileRequired: false,
            rechecking: false,
            errorCode: undefined,
            code: undefined,
            reasonParams: undefined,
            hasLocalError: false,
            recheckNotice: undefined,
            alreadyResolved: false,
            stale: false,
          })
          return
        }

        const failed = sp.status === 'failed'
        applyPatch({
          ...serverFields,
          status: sp.status,
          code: sp.code,
          params: sp.params ?? {},
          reconcileRequired: false,
          rechecking: false,
          recheckNotice: undefined,
          hasLocalError: false,
          alreadyResolved: false,
          stale: sp.status === 'superseded',
          errorCode: failed
            ? sp.code || 'PROPOSAL_EXECUTION_FAILED'
            : undefined,
          reasonParams: failed ? sp.params || {} : undefined,
          resolutionWarnings: sp.warnings,
        })
      } catch {
        applyPatch({
          rechecking: false,
          reconcileRequired: true,
          recheckNotice: 'failed',
        })
      } finally {
        recheckingIdsRef.current.delete(proposalId)
        applyPatch({ rechecking: false })
      }
    },
    [effectiveUserId, isCurrentContext, token]
  )

  const applyAskDraft = useCallback(
    (ask: AskNofxiPayload) => {
      const nextTarget = ask.target ?? null
      draftTargetRef.current = nextTarget
      setDraftTargetState(nextTarget)
      setDraftText(ask.prompt)
      setFocusDetached(false)
      setPositionRefIssue(null)
      setSendFailed(false)
    },
    [setDraftText]
  )

  const resolveDraftConflict = useCallback(
    (choice: 'keep' | 'replace') => {
      const conflict = pendingConflictAskRef.current
      if (!conflict) return
      pendingConflictAskRef.current = null
      setPendingConflictAsk(null)
      if (choice === 'replace') {
        applyAskDraft(conflict)
      }
      requestAnimationFrame(() => onFocusInputRef.current?.())
    },
    [applyAskDraft]
  )

  useEffect(() => {
    if (!pendingAsk) {
      lastConsumedAskRef.current = null
      return
    }
    if (!historyHydrated || lastConsumedAskRef.current === pendingAsk) return
    lastConsumedAskRef.current = pendingAsk
    onConsumePendingAsk()
    if (draftText.trim()) {
      pendingConflictAskRef.current = pendingAsk
      setPendingConflictAsk(pendingAsk)
      return
    }
    applyAskDraft(pendingAsk)
    requestAnimationFrame(() => onFocusInputRef.current?.())
  }, [
    applyAskDraft,
    draftText,
    historyHydrated,
    onConsumePendingAsk,
    pendingAsk,
  ])

  return {
    token,
    messages,
    draftText,
    draftTarget,
    clearDraftTargetAndKeepDraft,
    pendingConflictAsk,
    resolveDraftConflict,
    positionRefIssue,
    sendError: sendFailed
      ? t('copilotShell.sendFailed', language)
      : null,
    rebindLoading,
    rebindDraftTarget,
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
    handleRecheckProposal,
    handleCheckStopOperation,
  }
}
