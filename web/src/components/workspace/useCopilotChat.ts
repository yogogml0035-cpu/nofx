import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useAuth } from '../../contexts/AuthContext'
import { t, type Language } from '../../i18n/translations'
import {
  chatStorageKey,
  clearAgentMessages,
  getStoredAuthUserId,
  loadAgentDraft,
  loadAgentMessages,
  migrateAgentMessages,
  persistAgentDraft,
  persistAgentMessages,
  prepareAgentMessagesForPersistence,
} from '../../lib/agentChatStorage'
import { api } from '../../lib/api'
import { isAgentProposalError } from '../../lib/api/agent'
import { useAgentChatStore } from '../../stores/agentChatStore'
import type { AgentMessage } from '../../types/agent'
import type {
  AskNofxiPayload,
  MessageActionProposal,
  ProposalExecutionResult,
  ProposalOption,
  WorkspaceFocusContext,
} from '../../types'
import {
  applyAbortToMessage,
  applyErrorToMessage,
  applyStopToStreamingMessages,
  applyStreamEventToMessages,
  finalizeStreamingMessage,
  isMutatingAgentTool,
  mergeStreamText,
  nextMsgId,
  nowTimeLabel,
  WRITE_TOOL_REFRESH_SCOPES,
} from './copilotStream'

function persistSnapshot(userId?: string) {
  const { activeUserId, hydrated, messages } = useAgentChatStore.getState()
  if (!hydrated || activeUserId !== userId) return
  try {
    if (messages.length === 0) {
      window.localStorage.removeItem(chatStorageKey(userId))
      return
    }
    const persistable = prepareAgentMessagesForPersistence(messages).slice(-100)
    persistAgentMessages(window.localStorage, userId, persistable)
  } catch {
    return
  }
}

function patchMessagesForUser(
  updater: (prev: AgentMessage[]) => AgentMessage[],
  userId?: string
) {
  if (useAgentChatStore.getState().activeUserId !== userId) return
  useAgentChatStore.getState().updateMessages(updater)
  persistSnapshot(userId)
}

export interface UseCopilotChatParams {
  focusContext: WorkspaceFocusContext
  pendingAsk: AskNofxiPayload | null
  onConsumePendingAsk: () => void
  onRefreshScopes: (scopes: string[]) => Promise<void> | void
  language: Language
  onFocusInput?: () => void
}

export function useCopilotChat({
  focusContext,
  pendingAsk,
  onConsumePendingAsk,
  onRefreshScopes,
  language,
  onFocusInput,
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
  const focusIdentity = `${focusContext.view_mode}:${focusContext.trader_id ?? ''}`
  const prevFocusIdentityRef = useRef(focusIdentity)
  const lastConsumedAskRef = useRef<AskNofxiPayload | null>(null)
  const onFocusInputRef = useRef(onFocusInput)
  onFocusInputRef.current = onFocusInput

  useEffect(() => {
    setStorageUserId(user?.id || getStoredAuthUserId())
  }, [user?.id])

  useEffect(() => {
    if (!user?.id) return
    migrateAgentMessages(window.localStorage, user.id)
  }, [user?.id])

  useEffect(() => {
    if (activeUserId === effectiveUserId && historyHydrated) return
    useAgentChatStore.getState().abortActiveStream()
    resetForUser(
      effectiveUserId,
      loadAgentMessages<AgentMessage>(window.localStorage, effectiveUserId)
        .messages
    )
    setDraftText(loadAgentDraft(window.localStorage, effectiveUserId))
  }, [
    activeUserId,
    effectiveUserId,
    historyHydrated,
    resetForUser,
    setDraftText,
  ])

  useEffect(() => {
    if (!historyHydrated || activeUserId !== effectiveUserId) return
    persistSnapshot(effectiveUserId)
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
    const handlePageHide = () =>
      useAgentChatStore.getState().abortActiveStream()
    window.addEventListener('pagehide', handlePageHide)
    return () => window.removeEventListener('pagehide', handlePageHide)
  }, [])

  const activeFocus = useMemo<WorkspaceFocusContext | undefined>(
    () => (focusDetached ? undefined : focusContext),
    [focusContext, focusDetached]
  )

  const sendMessage = useCallback(
    async (rawText: string, overrideFocus?: WorkspaceFocusContext) => {
      const text = rawText.trim()
      const store = useAgentChatStore.getState()
      if (!text || store.loading) return

      const streamUserId = effectiveUserId
      const userMsg: AgentMessage = {
        id: nextMsgId(),
        role: 'user',
        text,
        time: nowTimeLabel(),
      }
      const botId = nextMsgId()
      const initialMessages: AgentMessage[] =
        text === '/clear'
          ? [
              userMsg,
              { id: botId, role: 'bot', text: '', time: '', streaming: true },
            ]
          : [
              ...store.messages,
              userMsg,
              { id: botId, role: 'bot', text: '', time: '', streaming: true },
            ]

      store.setMessages(initialMessages)
      persistSnapshot(streamUserId)
      store.setLoading(true)

      if (text === '/clear') {
        try {
          clearAgentMessages(window.localStorage, streamUserId)
          store.setDraftText('')
        } catch {
          void 0
        }
      }

      store.abortActiveStream()
      const controller = new AbortController()
      useAgentChatStore.getState().setStreamController(controller)

      let finalText = ''
      let stepCounter = 0
      let ranMutatingTool = false

      const handleProposalResolvedFromStream = (
        res: ProposalExecutionResult
      ) => {
        if (useAgentChatStore.getState().activeUserId !== streamUserId) return
        useAgentChatStore.getState().updateProposalState(res.proposal_id, {
          status: res.status,
          resolutionMessage: res.message,
          resolutionWarnings: res.warnings,
          resolvedOption: res.option,
          errorMessage: undefined,
        })
        persistSnapshot(streamUserId)
        void onRefreshScopes(res.refresh_scopes ?? [])
      }

      try {
        await api.streamAgentChat({
          message: text,
          lang: language,
          token,
          workspaceContext:
            overrideFocus !== undefined ? overrideFocus : activeFocus,
          signal: controller.signal,
          onProposalResolved: handleProposalResolvedFromStream,
          onEvent: (event) => {
            if (useAgentChatStore.getState().activeUserId !== streamUserId) {
              return
            }
            if (event.type === 'action_proposal_resolved') return
            if (event.type === 'error') {
              throw new Error(event.message)
            }
            if (event.type === 'tool' && isMutatingAgentTool(event.name)) {
              ranMutatingTool = true
            }
            if (event.type === 'delta') {
              finalText = mergeStreamText(finalText, event.text)
            }
            if (event.type === 'step_start') {
              stepCounter += 1
            }
            patchMessagesForUser(
              (prev) =>
                applyStreamEventToMessages(prev, event, {
                  botId,
                  finalText,
                  stepCounter,
                  timeLabel: nowTimeLabel(),
                }),
              streamUserId
            )
          },
        })

        if (useAgentChatStore.getState().activeUserId !== streamUserId) return
        patchMessagesForUser(
          (prev) =>
            finalizeStreamingMessage(
              prev,
              botId,
              finalText,
              t('workspace.copilotNoResponse', language),
              nowTimeLabel()
            ),
          streamUserId
        )
        if (ranMutatingTool) {
          void onRefreshScopes(WRITE_TOOL_REFRESH_SCOPES)
        }
        window.dispatchEvent(new CustomEvent('agent-preferences-refresh'))
        window.dispatchEvent(new CustomEvent('agent-config-refresh'))
      } catch (err) {
        if (useAgentChatStore.getState().activeUserId !== streamUserId) return
        if (err instanceof Error && err.name === 'AbortError') {
          patchMessagesForUser(
            (prev) => applyAbortToMessage(prev, botId, nowTimeLabel()),
            streamUserId
          )
        } else {
          const message =
            err instanceof Error && err.message
              ? err.message
              : t('operationFailed', language)
          patchMessagesForUser(
            (prev) => applyErrorToMessage(prev, botId, message, nowTimeLabel()),
            streamUserId
          )
        }
      } finally {
        const currentStore = useAgentChatStore.getState()
        if (currentStore.streamController === controller) {
          currentStore.setStreamController(null)
        }
        if (currentStore.activeUserId === streamUserId) {
          currentStore.setLoading(false)
          onFocusInputRef.current?.()
        }
      }
    },
    [activeFocus, effectiveUserId, language, onRefreshScopes, token]
  )

  const handleStopStream = useCallback(() => {
    const stoppedText = t('workspace.copilotStopped', language)
    patchMessagesForUser(
      (prev) => applyStopToStreamingMessages(prev, stoppedText, nowTimeLabel()),
      effectiveUserId
    )
    useAgentChatStore.getState().abortActiveStream()
    useAgentChatStore.getState().setLoading(false)
    onFocusInputRef.current?.()
  }, [effectiveUserId, language])

  const handleClearChat = useCallback(() => {
    const store = useAgentChatStore.getState()
    store.abortActiveStream()
    store.setLoading(false)
    store.setMessages([])
    setDraftText('')
    try {
      clearAgentMessages(window.localStorage, effectiveUserId)
    } catch {
      void 0
    }
    void api.clearAgentSession(language, { token }).catch(() => undefined)
    onFocusInputRef.current?.()
  }, [effectiveUserId, language, setDraftText, token])

  const handleResolveProposal = useCallback(
    async (
      proposal: MessageActionProposal,
      option: ProposalOption,
      targetTraderId?: string
    ) => {
      const actionUserId = effectiveUserId
      const applyProposalPatch = (patch: Partial<MessageActionProposal>) => {
        if (useAgentChatStore.getState().activeUserId !== actionUserId) return
        useAgentChatStore
          .getState()
          .updateProposalState(proposal.proposal_id, patch)
        persistSnapshot(actionUserId)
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
          errorMessage: undefined,
        })
        if (useAgentChatStore.getState().activeUserId !== actionUserId) return
        if (res.refresh_scopes && res.refresh_scopes.length > 0) {
          await onRefreshScopes(res.refresh_scopes)
        }
        window.dispatchEvent(new CustomEvent('agent-config-refresh'))
      } catch (err) {
        if (isAgentProposalError(err)) {
          if (err.status === 410 || err.code === 'PROPOSAL_EXPIRED') {
            applyProposalPatch({
              status: 'expired',
              resolutionMessage: t('workspace.proposalExpiredError', language),
              errorMessage: undefined,
            })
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
    [effectiveUserId, language, onRefreshScopes, token]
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
    if (pendingAsk.autoSend) {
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
    sendMessage,
    handleStopStream,
    handleClearChat,
    handleResolveProposal,
  }
}
