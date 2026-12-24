import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Bookmark, Sparkles, Trash2, X } from 'lucide-react'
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
import type { AgentMessage, AgentStep } from '../../types/agent'
import type {
  AgentToolCallTrace,
  MessageActionProposal,
  ProposalOption,
  WorkspaceCopilotSlotProps,
  WorkspaceFocusContext,
} from '../../types'
import { ChatInput, type ChatInputHandle } from '../agent/ChatInput'
import { renderMessageContent } from '../agent/MessageRenderer'
import { UserPreferencesPanel } from '../agent/UserPreferencesPanel'
import { ActionProposalCard } from './ActionProposalCard'
import { ToolTraceBar } from './ToolTraceBar'

export interface WorkspaceCopilotPanelProps extends WorkspaceCopilotSlotProps {
  language: Language
}

interface QuickPromptItem {
  label: string
  prompt: string
}

let msgIdCounter = 0
let activeStreamAbortController: AbortController | null = null

function nextMsgId(): string {
  return `msg-${Date.now()}-${++msgIdCounter}`
}

function nowTimeLabel(): string {
  return new Date().toLocaleTimeString([], {
    hour: '2-digit',
    minute: '2-digit',
  })
}

function mergeStreamText(current: string, incoming: string): string {
  if (!incoming) return current
  if (!current) return incoming
  if (incoming === current) return current
  if (incoming.startsWith(current)) return incoming
  if (current.startsWith(incoming)) return current
  return current + incoming
}

function persistSnapshot(userId?: string) {
  const { hydrated, messages } = useAgentChatStore.getState()
  if (!hydrated) return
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

function patchMessages(
  updater: (prev: AgentMessage[]) => AgentMessage[],
  userId?: string
) {
  useAgentChatStore.getState().updateMessages(updater)
  persistSnapshot(userId)
}

function abortActiveStream() {
  activeStreamAbortController?.abort()
  activeStreamAbortController = null
}

function appendToolCall(
  existing: AgentToolCallTrace[] | undefined,
  toolName: string
): AgentToolCallTrace[] {
  const prev = existing ?? []
  const last = prev[prev.length - 1]
  if (last && last.name === toolName) {
    return prev.map((item, idx) =>
      idx === prev.length - 1
        ? { ...item, status: 'running', count: (item.count ?? 1) + 1 }
        : { ...item, status: 'completed' }
    )
  }
  return [
    ...prev.map((item) =>
      item.status === 'running'
        ? { ...item, status: 'completed' as const }
        : item
    ),
    { name: toolName, status: 'running', count: 1 },
  ]
}

function completeToolCalls(
  existing: AgentToolCallTrace[] | undefined
): AgentToolCallTrace[] | undefined {
  if (!existing || existing.length === 0) return existing
  return existing.map((item) =>
    item.status === 'running' ? { ...item, status: 'completed' as const } : item
  )
}

function appendStep(
  existing: AgentStep[] | undefined,
  step: AgentStep
): AgentStep[] {
  const prev = existing ?? []
  const index = prev.findIndex((item) => item.id === step.id)
  if (index === -1) return [...prev, step]
  return prev.map((item, idx) => (idx === index ? { ...item, ...step } : item))
}

function parsePlanSteps(data: string): AgentStep[] {
  const text = data.replace(/^🗺️\s*(Plan|计划):\s*/i, '').trim()
  if (!text) return []
  return text.split(/\s*->\s*/).map((part, idx) => ({
    id: `action-${idx + 1}`,
    label: part.replace(/^\d+\./, '').trim() || `Step ${idx + 1}`,
    status: 'pending',
  }))
}

function parseStepEvent(data: string, fallbackIndex: number): AgentStep {
  const match =
    data.match(/Step\s+(\d+)\/(\d+):\s+(.+)$/i) ||
    data.match(/步骤\s+(\d+)\/(\d+):\s+(.+)$/)
  if (match) {
    return {
      id: `action-${match[1]}`,
      label: match[3].trim(),
      status: 'running',
      detail: data,
    }
  }
  return {
    id: `step-${fallbackIndex}`,
    label: data,
    status: 'running',
    detail: data,
  }
}

function markLatestRunningStepCompleted(
  existing: AgentStep[] | undefined,
  detail: string
): AgentStep[] {
  const prev = existing ?? []
  for (let i = prev.length - 1; i >= 0; i -= 1) {
    if (prev[i].status === 'running') {
      return prev.map((step, idx) =>
        idx === i ? { ...step, status: 'completed', detail } : step
      )
    }
  }
  return prev
}

function getQuickPrompts(
  isTraderFocused: boolean,
  language: Language
): QuickPromptItem[] {
  if (isTraderFocused) {
    return [
      {
        label: t('workspace.quickPromptAnalyzeLabel', language),
        prompt: t('workspace.quickPromptAnalyzePrompt', language),
      },
      {
        label: t('workspace.quickPromptWhyNoOrderLabel', language),
        prompt: t('workspace.quickPromptWhyNoOrderPrompt', language),
      },
      {
        label: t('workspace.quickPromptProtectionLabel', language),
        prompt: t('workspace.quickPromptProtectionPrompt', language),
      },
      {
        label: t('workspace.quickPromptTuneStrategyLabel', language),
        prompt: t('workspace.quickPromptTuneStrategyPrompt', language),
      },
    ]
  }
  return [
    {
      label: t('workspace.quickPromptCompareLabel', language),
      prompt: t('workspace.quickPromptComparePrompt', language),
    },
    {
      label: t('workspace.quickPromptAlertsLabel', language),
      prompt: t('workspace.quickPromptAlertsPrompt', language),
    },
    {
      label: t('workspace.quickPromptExposureLabel', language),
      prompt: t('workspace.quickPromptExposurePrompt', language),
    },
    {
      label: t('workspace.quickPromptOptimizeLabel', language),
      prompt: t('workspace.quickPromptOptimizePrompt', language),
    },
  ]
}

export function WorkspaceCopilotPanel({
  open,
  onOpenChange,
  focusContext,
  pendingAsk,
  onConsumePendingAsk,
  onRefreshScopes,
  language,
}: WorkspaceCopilotPanelProps) {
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
  const [askFocusPatch, setAskFocusPatch] =
    useState<Partial<WorkspaceFocusContext> | null>(null)
  const [preferencesOpen, setPreferencesOpen] = useState(false)
  const focusIdentity = `${focusContext.view_mode}:${focusContext.trader_id ?? ''}`
  const prevFocusIdentityRef = useRef(focusIdentity)

  const messagesEndRef = useRef<HTMLDivElement>(null)
  const chatInputRef = useRef<ChatInputHandle>(null)
  const preferencesPopoverRef = useRef<HTMLDivElement>(null)
  const preferencesBtnRef = useRef<HTMLButtonElement>(null)
  const prevOpenRef = useRef(open)
  const lastConsumedAskRef =
    useRef<WorkspaceCopilotSlotProps['pendingAsk']>(null)

  useEffect(() => {
    setStorageUserId(user?.id || getStoredAuthUserId())
  }, [user?.id])

  useEffect(() => {
    if (!user?.id) return
    migrateAgentMessages(window.localStorage, user.id)
  }, [user?.id])

  useEffect(() => {
    if (activeUserId === effectiveUserId && historyHydrated) return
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
    if (!historyHydrated) return
    persistSnapshot(effectiveUserId)
  }, [effectiveUserId, historyHydrated, messages])

  useEffect(() => {
    if (!historyHydrated) return
    try {
      persistAgentDraft(window.localStorage, effectiveUserId, draftText)
    } catch {
      return
    }
  }, [draftText, effectiveUserId, historyHydrated])

  useEffect(() => {
    if (prevFocusIdentityRef.current !== focusIdentity) {
      prevFocusIdentityRef.current = focusIdentity
      setFocusDetached(false)
      setAskFocusPatch(null)
    }
  }, [focusIdentity])

  useEffect(() => {
    if (open && !prevOpenRef.current) {
      chatInputRef.current?.focus()
    }
    prevOpenRef.current = open
  }, [open])

  useEffect(() => {
    messagesEndRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [messages])

  useEffect(() => {
    if (!preferencesOpen) return
    const handleMouseDown = (event: MouseEvent) => {
      const target = event.target
      if (!(target instanceof Node)) return
      if (
        preferencesPopoverRef.current?.contains(target) ||
        preferencesBtnRef.current?.contains(target)
      ) {
        return
      }
      setPreferencesOpen(false)
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        setPreferencesOpen(false)
      }
    }
    document.addEventListener('mousedown', handleMouseDown)
    window.addEventListener('keydown', handleKeyDown, true)
    return () => {
      document.removeEventListener('mousedown', handleMouseDown)
      window.removeEventListener('keydown', handleKeyDown, true)
    }
  }, [preferencesOpen])

  useEffect(() => {
    const handlePageHide = () => abortActiveStream()
    window.addEventListener('pagehide', handlePageHide)
    return () => window.removeEventListener('pagehide', handlePageHide)
  }, [])

  const mergedFocus = useMemo<WorkspaceFocusContext>(
    () =>
      askFocusPatch ? { ...focusContext, ...askFocusPatch } : focusContext,
    [askFocusPatch, focusContext]
  )

  const activeFocus = useMemo<WorkspaceFocusContext | undefined>(
    () => (focusDetached ? undefined : mergedFocus),
    [focusDetached, mergedFocus]
  )

  const isTraderFocused =
    !focusDetached &&
    mergedFocus.view_mode === 'trader' &&
    Boolean(mergedFocus.trader_id)

  const quickPrompts = useMemo(
    () => getQuickPrompts(isTraderFocused, language),
    [isTraderFocused, language]
  )

  const sendMessage = useCallback(
    async (rawText: string, overrideFocus?: WorkspaceFocusContext) => {
      const text = rawText.trim()
      if (!text || useAgentChatStore.getState().loading) return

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
              ...useAgentChatStore.getState().messages,
              userMsg,
              { id: botId, role: 'bot', text: '', time: '', streaming: true },
            ]

      useAgentChatStore.getState().setMessages(initialMessages)
      persistSnapshot(effectiveUserId)
      useAgentChatStore.getState().setLoading(true)

      if (text === '/clear') {
        try {
          clearAgentMessages(window.localStorage, effectiveUserId)
          useAgentChatStore.getState().setDraftText('')
        } catch {
          void 0
        }
      }

      abortActiveStream()
      const controller = new AbortController()
      activeStreamAbortController = controller

      let finalText = ''
      let stepCounter = 0

      try {
        await api.streamAgentChat({
          message: text,
          lang: language,
          token,
          workspaceContext:
            overrideFocus !== undefined ? overrideFocus : activeFocus,
          signal: controller.signal,
          onEvent: (event) => {
            switch (event.type) {
              case 'tool':
                patchMessages(
                  (prev) =>
                    prev.map((m) =>
                      m.id === botId
                        ? {
                            ...m,
                            toolCalls: appendToolCall(m.toolCalls, event.name),
                            time: nowTimeLabel(),
                          }
                        : m
                    ),
                  effectiveUserId
                )
                break
              case 'action_proposal':
                patchMessages(
                  (prev) =>
                    prev.map((m) => {
                      if (m.id !== botId) return m
                      const prevProposals = m.proposals ?? []
                      const exists = prevProposals.some(
                        (p) => p.proposal_id === event.proposal.proposal_id
                      )
                      return {
                        ...m,
                        toolCalls: completeToolCalls(m.toolCalls),
                        proposals: exists
                          ? prevProposals
                          : [...prevProposals, event.proposal],
                        time: nowTimeLabel(),
                      }
                    }),
                  effectiveUserId
                )
                break
              case 'delta':
                finalText = mergeStreamText(finalText, event.text)
                patchMessages(
                  (prev) =>
                    prev.map((m) =>
                      m.id === botId
                        ? {
                            ...m,
                            text: finalText,
                            toolCalls: completeToolCalls(m.toolCalls),
                            time: nowTimeLabel(),
                          }
                        : m
                    ),
                  effectiveUserId
                )
                break
              case 'plan': {
                const parsedSteps = parsePlanSteps(event.text)
                if (parsedSteps.length === 0) break
                patchMessages(
                  (prev) =>
                    prev.map((m) =>
                      m.id === botId
                        ? { ...m, steps: parsedSteps, time: nowTimeLabel() }
                        : m
                    ),
                  effectiveUserId
                )
                break
              }
              case 'step_start':
                stepCounter += 1
                patchMessages(
                  (prev) =>
                    prev.map((m) =>
                      m.id === botId
                        ? {
                            ...m,
                            steps: appendStep(
                              m.steps,
                              parseStepEvent(event.text, stepCounter)
                            ),
                            time: nowTimeLabel(),
                          }
                        : m
                    ),
                  effectiveUserId
                )
                break
              case 'step_complete':
                patchMessages(
                  (prev) =>
                    prev.map((m) =>
                      m.id === botId
                        ? {
                            ...m,
                            steps: markLatestRunningStepCompleted(
                              m.steps,
                              event.text
                            ),
                            time: nowTimeLabel(),
                          }
                        : m
                    ),
                  effectiveUserId
                )
                break
              case 'replan':
                patchMessages(
                  (prev) =>
                    prev.map((m) =>
                      m.id === botId
                        ? {
                            ...m,
                            steps: appendStep(m.steps, {
                              id: `replan-${Date.now()}`,
                              label: event.text,
                              status: 'replanned',
                              detail: event.text,
                            }),
                            time: nowTimeLabel(),
                          }
                        : m
                    ),
                  effectiveUserId
                )
                break
              case 'done':
                patchMessages(
                  (prev) =>
                    prev.map((m) =>
                      m.id === botId
                        ? {
                            ...m,
                            text: finalText || m.text || event.text,
                            toolCalls: completeToolCalls(m.toolCalls),
                            streaming: false,
                            time: nowTimeLabel(),
                          }
                        : m
                    ),
                  effectiveUserId
                )
                break
              case 'error':
                throw new Error(event.message)
            }
          },
        })

        patchMessages(
          (prev) =>
            prev.map((m) =>
              m.id === botId && m.streaming
                ? {
                    ...m,
                    text:
                      finalText ||
                      m.text ||
                      (m.proposals && m.proposals.length > 0
                        ? ''
                        : t('workspace.copilotNoResponse', language)),
                    toolCalls: completeToolCalls(m.toolCalls),
                    streaming: false,
                    time: nowTimeLabel(),
                  }
                : m
            ),
          effectiveUserId
        )
        window.dispatchEvent(new CustomEvent('agent-preferences-refresh'))
        window.dispatchEvent(new CustomEvent('agent-config-refresh'))
      } catch (err) {
        if (err instanceof Error && err.name === 'AbortError') {
          patchMessages(
            (prev) =>
              prev.map((m) =>
                m.id === botId
                  ? {
                      ...m,
                      toolCalls: completeToolCalls(m.toolCalls),
                      streaming: false,
                      time: m.time || nowTimeLabel(),
                    }
                  : m
              ),
            effectiveUserId
          )
        } else {
          const message =
            err instanceof Error && err.message
              ? err.message
              : t('operationFailed', language)
          patchMessages(
            (prev) =>
              prev.map((m) =>
                m.id === botId
                  ? {
                      ...m,
                      text: `⚠️ Error: ${message}`,
                      toolCalls: completeToolCalls(m.toolCalls),
                      streaming: false,
                      time: nowTimeLabel(),
                    }
                  : m
              ),
            effectiveUserId
          )
        }
      } finally {
        if (activeStreamAbortController === controller) {
          activeStreamAbortController = null
        }
        useAgentChatStore.getState().setLoading(false)
        chatInputRef.current?.focus()
      }
    },
    [activeFocus, effectiveUserId, language, token]
  )

  const handleStopStream = useCallback(() => {
    const stoppedText = t('workspace.copilotStopped', language)
    patchMessages(
      (prev) =>
        prev.map((m) => {
          if (m.role !== 'bot' || !m.streaming) return m
          const nextText = m.text.trim()
            ? `${m.text.trimEnd()}\n\n${stoppedText}`
            : stoppedText
          return {
            ...m,
            text: nextText,
            toolCalls: completeToolCalls(m.toolCalls),
            streaming: false,
            time: m.time || nowTimeLabel(),
          }
        }),
      effectiveUserId
    )
    abortActiveStream()
    useAgentChatStore.getState().setLoading(false)
    chatInputRef.current?.focus()
  }, [effectiveUserId, language])

  const handleClearChat = useCallback(() => {
    abortActiveStream()
    useAgentChatStore.getState().setLoading(false)
    useAgentChatStore.getState().setMessages([])
    setDraftText('')
    try {
      clearAgentMessages(window.localStorage, effectiveUserId)
    } catch {
      void 0
    }
    void api.clearAgentSession(language, { token }).catch(() => undefined)
    chatInputRef.current?.focus()
  }, [effectiveUserId, language, setDraftText, token])

  const handleResolveProposal = useCallback(
    async (
      proposal: MessageActionProposal,
      option: ProposalOption,
      targetTraderId?: string
    ) => {
      const applyProposalPatch = (patch: Partial<MessageActionProposal>) => {
        useAgentChatStore
          .getState()
          .updateProposalState(proposal.proposal_id, patch)
        persistSnapshot(effectiveUserId)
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
    const nextFocus: WorkspaceFocusContext = pendingAsk.focus
      ? { ...focusContext, ...pendingAsk.focus }
      : focusContext
    if (pendingAsk.focus) {
      setAskFocusPatch(pendingAsk.focus)
    }
    onConsumePendingAsk()
    if (pendingAsk.autoSend) {
      void sendMessage(pendingAsk.prompt, nextFocus)
      return
    }
    setDraftText(pendingAsk.prompt)
    requestAnimationFrame(() => chatInputRef.current?.focus())
  }, [
    focusContext,
    historyHydrated,
    onConsumePendingAsk,
    pendingAsk,
    sendMessage,
    setDraftText,
  ])

  return (
    <div
      data-testid="workspace-copilot-inner"
      className="relative flex h-full min-h-0 flex-col bg-white"
    >
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-[var(--line)] px-3.5 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-[#edf2ff] text-[#295be8]">
            <Sparkles className="h-3.5 w-3.5" />
          </div>
          <div className="min-w-0">
            <div className="text-sm font-semibold leading-tight text-nofx-text-main">
              {t('workspace.copilotTitle', language)}
            </div>
            <div className="truncate text-[11px] text-nofx-text-muted">
              {t('workspace.copilotSubtitle', language)}
            </div>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <button
            ref={preferencesBtnRef}
            type="button"
            onClick={() => setPreferencesOpen((prev) => !prev)}
            aria-expanded={preferencesOpen}
            aria-label={t('workspace.copilotPreferences', language)}
            title={t('workspace.copilotPreferences', language)}
            className={`rounded-md p-1.5 transition-colors ${
              preferencesOpen
                ? 'bg-[#edf2ff] text-[#295be8]'
                : 'text-nofx-text-muted hover:bg-[#f4f7fc] hover:text-nofx-text-main'
            }`}
          >
            <Bookmark className="h-4 w-4" />
          </button>
          <button
            type="button"
            onClick={handleClearChat}
            aria-label={t('workspace.copilotClearChat', language)}
            title={t('workspace.copilotClearChat', language)}
            className="rounded-md p-1.5 text-nofx-text-muted transition-colors hover:bg-[#f4f7fc] hover:text-nofx-danger"
          >
            <Trash2 className="h-4 w-4" />
          </button>
          <button
            type="button"
            onClick={() => onOpenChange(false)}
            aria-label={t('workspace.closeCopilot', language)}
            title={t('workspace.closeCopilot', language)}
            className="rounded-md p-1.5 text-nofx-text-muted transition-colors hover:bg-[#f4f7fc] hover:text-nofx-text-main"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      {preferencesOpen && (
        <div
          ref={preferencesPopoverRef}
          data-testid="copilot-preferences-popover"
          className="absolute inset-x-3 top-[54px] z-20 max-h-[calc(100%-70px)] overflow-y-auto rounded-xl border border-[var(--line)] bg-white p-2 shadow-lg"
        >
          <div className="mb-1.5 flex items-center justify-between px-1">
            <span className="text-xs font-semibold text-nofx-text-main">
              {t('workspace.copilotPreferences', language)}
            </span>
            <button
              type="button"
              onClick={() => setPreferencesOpen(false)}
              aria-label={t('workspace.copilotClosePreferences', language)}
              className="rounded p-0.5 text-nofx-text-muted hover:bg-[#f4f7fc] hover:text-nofx-text-main"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
          <UserPreferencesPanel token={token} language={language} />
        </div>
      )}

      <div className="min-h-0 flex-1 overflow-y-auto px-3.5 py-3">
        {messages.length === 0 ? (
          <div className="flex h-full min-h-[180px] flex-col items-center justify-center px-2 text-center">
            <div className="mb-2.5 flex h-10 w-10 items-center justify-center rounded-xl border border-[#dae4ff] bg-[#edf2ff] text-[#295be8]">
              <Sparkles className="h-4 w-4" />
            </div>
            <div className="text-sm font-semibold text-nofx-text-main">
              {t('workspace.copilotEmptyTitle', language)}
            </div>
            <p className="mt-1 max-w-[280px] text-xs leading-relaxed text-nofx-text-muted">
              {t('workspace.copilotEmptyDesc', language)}
            </p>
          </div>
        ) : (
          <div className="space-y-4">
            {messages.map((m) => (
              <div
                key={m.id}
                className={`flex flex-col ${
                  m.role === 'user' ? 'items-end' : 'items-start'
                }`}
              >
                {m.role === 'user' ? (
                  <div className="max-w-[88%] whitespace-pre-wrap break-words rounded-xl rounded-tr-sm border border-[#dae4ff] bg-[#edf2ff] px-3 py-2 text-[13px] leading-relaxed text-[#192434]">
                    {m.text}
                  </div>
                ) : (
                  <div className="w-full min-w-0 text-[13px] leading-relaxed text-nofx-text-main">
                    <ToolTraceBar
                      toolCalls={m.toolCalls}
                      steps={m.steps}
                      streaming={m.streaming}
                      language={language}
                    />
                    {m.text && renderMessageContent(m.text)}
                    {m.streaming &&
                      m.text === '' &&
                      !(m.proposals && m.proposals.length > 0) && (
                        <div className="flex gap-1 py-1.5">
                          <span className="agent-typing-dot animate-bounce" />
                          <span
                            className="agent-typing-dot animate-bounce"
                            style={{ animationDelay: '150ms' }}
                          />
                          <span
                            className="agent-typing-dot animate-bounce"
                            style={{ animationDelay: '300ms' }}
                          />
                        </div>
                      )}
                    {m.streaming && m.text !== '' && (
                      <span className="ml-px inline-block h-[14px] w-0.5 animate-pulse rounded-sm bg-nofx-gold align-text-bottom" />
                    )}
                    {m.proposals &&
                      m.proposals.map((proposal) => (
                        <ActionProposalCard
                          key={proposal.proposal_id}
                          proposal={proposal}
                          focusContext={mergedFocus}
                          language={language}
                          onResolve={handleResolveProposal}
                        />
                      ))}
                  </div>
                )}
                {m.time && !m.streaming && (
                  <div className="mt-1 text-[10px] text-nofx-text-muted">
                    {m.role === 'bot' ? `NOFXi · ${m.time}` : m.time}
                  </div>
                )}
              </div>
            ))}
            <div ref={messagesEndRef} />
          </div>
        )}
      </div>

      <div
        data-testid="copilot-focus-bar"
        className="shrink-0 space-y-2 border-t border-[var(--line)] bg-[#f8fafd] px-3 py-2"
      >
        {focusDetached ? (
          <div className="flex items-center justify-between gap-2 text-[11px]">
            <span className="truncate text-nofx-text-muted">
              {t('workspace.copilotFocusDetached', language)}
            </span>
            <button
              type="button"
              onClick={() => setFocusDetached(false)}
              className="shrink-0 font-semibold text-[#295be8] hover:underline"
            >
              {t('workspace.copilotRestoreFocus', language)}
            </button>
          </div>
        ) : (
          <div className="flex items-center justify-between gap-1.5">
            <div className="flex min-w-0 flex-wrap items-center gap-1 text-[11px]">
              <span className="rounded-md border border-[#c8d7fc] bg-[#edf2ff] px-1.5 py-0.5 font-semibold text-[#295be8]">
                {mergedFocus.view_mode === 'overview'
                  ? t('workspace.copilotScopeOverview', language)
                  : t('workspace.copilotScopeTrader', language)}
              </span>
              {mergedFocus.trader_name && (
                <span className="max-w-[120px] truncate rounded-md border border-[var(--line)] bg-white px-1.5 py-0.5 font-medium text-nofx-text-main">
                  {mergedFocus.trader_name}
                </span>
              )}
              {mergedFocus.strategy_name && (
                <span className="max-w-[110px] truncate rounded-md border border-[var(--line)] bg-white px-1.5 py-0.5 text-nofx-text-muted">
                  {mergedFocus.strategy_name}
                </span>
              )}
              {mergedFocus.active_symbol && (
                <span className="rounded-md border border-[var(--line)] bg-white px-1.5 py-0.5 font-mono font-semibold text-nofx-text-main">
                  {mergedFocus.active_symbol}
                </span>
              )}
            </div>
            <button
              type="button"
              onClick={() => setFocusDetached(true)}
              aria-label={t('workspace.copilotDetachFocus', language)}
              title={t('workspace.copilotDetachFocus', language)}
              className="shrink-0 rounded p-0.5 text-nofx-text-muted transition-colors hover:bg-white hover:text-nofx-text-main"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        <div
          data-testid="copilot-quick-prompts"
          className="no-scrollbar flex items-center gap-1.5 overflow-x-auto pb-0.5"
        >
          {quickPrompts.map((item) => (
            <button
              key={item.label}
              type="button"
              disabled={loading}
              onClick={() => void sendMessage(item.prompt)}
              className="shrink-0 whitespace-nowrap rounded-lg border border-[var(--line)] bg-white px-2.5 py-1 text-[11px] font-medium text-nofx-text-main transition-colors hover:border-[#c8d7fc] hover:bg-[#edf2ff] hover:text-[#295be8] disabled:cursor-not-allowed disabled:opacity-50"
            >
              {item.label}
            </button>
          ))}
        </div>
      </div>

      <ChatInput
        ref={chatInputRef}
        language={language}
        loading={loading}
        value={draftText}
        onChange={setDraftText}
        onSend={(msg) => void sendMessage(msg)}
        onStop={handleStopStream}
      />
    </div>
  )
}
