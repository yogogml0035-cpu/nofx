import { useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import {
  Bookmark,
  Loader2,
  Sparkles,
  Trash2,
  TriangleAlert,
  X,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import { describeModelErrorCode } from '../../lib/modelConfigErrors'
import { ROUTES } from '../../router/paths'
import type {
  AIModel,
  WorkspaceCopilotSlotProps,
  WorkspaceFocusContext,
} from '../../types'
import { ChatInput, type ChatInputHandle } from '../agent/ChatInput'
import { renderMessageContent } from '../agent/MessageRenderer'
import { UserPreferencesPanel } from '../agent/UserPreferencesPanel'
import {
  ActionProposalCard,
  AccountClarificationCard,
} from './ActionProposalCard'
import { CopilotFocusBar } from './CopilotFocusBar'
import { ToolTraceBar } from './ToolTraceBar'
import { useCopilotChat, type ModelsState } from './useCopilotChat'

export interface WorkspaceCopilotPanelProps extends WorkspaceCopilotSlotProps {
  language: Language
  models: AIModel[]
  modelsState: ModelsState
  onRetryModels: () => void
}

interface QuickPromptItem {
  label: string
  prompt: string
}

function quickPromptMode(
  hasTraders: boolean,
  focusDetached: boolean,
  focusContext: WorkspaceFocusContext
): 'onboarding' | 'trader' | 'overview' {
  if (!hasTraders) return 'onboarding'
  if (
    !focusDetached &&
    focusContext.view_mode === 'trader' &&
    Boolean(focusContext.trader_id)
  ) {
    return 'trader'
  }
  return 'overview'
}

function getQuickPrompts(
  mode: 'onboarding' | 'trader' | 'overview',
  language: Language
): QuickPromptItem[] {
  if (mode === 'onboarding') {
    return [
      {
        label: t('workspace.quickPromptOnboardSetupLabel', language),
        prompt: t('workspace.quickPromptOnboardSetupPrompt', language),
      },
      {
        label: t('workspace.quickPromptOnboardConfigLabel', language),
        prompt: t('workspace.quickPromptOnboardConfigPrompt', language),
      },
      {
        label: t('workspace.quickPromptOnboardStrategyLabel', language),
        prompt: t('workspace.quickPromptOnboardStrategyPrompt', language),
      },
    ]
  }
  if (mode === 'trader') {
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

function ModelGuide({
  state,
  locked,
  language,
  onRetry,
}: {
  state: ModelsState
  locked: boolean
  language: Language
  onRetry: () => void
}) {
  const navigate = useNavigate()
  if (state === 'loading') {
    return (
      <div
        data-testid="copilot-model-guide"
        role="status"
        className="flex items-center gap-2 border-b border-[#e3eaf6] px-3 py-2 text-xs text-nofx-text-muted"
      >
        <Loader2 className="h-3.5 w-3.5 animate-spin text-[#295be8]" />
        {t('workspace.copilotModelsLoading', language)}
      </div>
    )
  }
  const hint =
    state === 'error'
      ? t('workspace.copilotModelsErrorHint', language)
      : locked
        ? t('workspace.copilotModelLockHint', language)
        : t('workspace.copilotModelUnavailableHint', language)
  return (
    <div
      data-testid="copilot-model-guide"
      role="status"
      className="flex items-start gap-2 border-b border-[#f1dfb8] bg-[#fffaf0] px-3 py-2 text-xs text-[#7a4f0a]"
    >
      <TriangleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[#b7791f]" />
      <div className="min-w-0 flex-1">
        <p>{hint}</p>
        <div className="mt-1.5 flex flex-wrap gap-1.5">
          <button
            type="button"
            onClick={() => navigate(`${ROUTES.settings}?tab=models`)}
            className="rounded-md bg-[#295be8] px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-[#204bc4]"
          >
            {t('workspace.copilotGoConfigureModels', language)}
          </button>
          <button
            type="button"
            onClick={onRetry}
            className="rounded-md border border-[var(--line)] bg-white px-2.5 py-1 text-[11px] font-semibold text-nofx-text-main hover:bg-[#f4f7fc]"
          >
            {state === 'error'
              ? t('workspace.copilotRetry', language)
              : t('workspace.copilotRecheckModels', language)}
          </button>
        </div>
      </div>
    </div>
  )
}

function formatTerminalReason(
  reason: string | undefined,
  language: Language
): string {
  switch (reason) {
    case 'deadline_exceeded':
      return t('workspace.copilotReasonDeadline', language)
    case 'event_retention_age':
      return t('workspace.copilotReasonRetentionAge', language)
    case 'event_retention_bytes':
      return t('workspace.copilotReasonRetentionBytes', language)
    case 'stream_incomplete':
      return t('workspace.copilotReasonStreamIncomplete', language)
    case 'acceptance_unknown':
      return t('workspace.copilotReasonAcceptanceUnknown', language)
    default:
      return describeModelErrorCode(reason || '', language) || ''
  }
}

export function WorkspaceCopilotPanel({
  open,
  onOpenChange,
  focusContext,
  hasTraders = true,
  pendingAsk,
  onConsumePendingAsk,
  onRefreshScopes,
  language,
  models,
  modelsState,
  onRetryModels,
}: WorkspaceCopilotPanelProps) {
  const [preferencesOpen, setPreferencesOpen] = useState(false)

  const messagesEndRef = useRef<HTMLDivElement>(null)
  const chatInputRef = useRef<ChatInputHandle>(null)
  const preferencesPopoverRef = useRef<HTMLDivElement>(null)
  const preferencesBtnRef = useRef<HTMLButtonElement>(null)
  const prevOpenRef = useRef(open)

  const {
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
    retryClear,
    handleResolveProposal,
    handleCheckStopOperation,
  } = useCopilotChat({
    focusContext,
    pendingAsk,
    onConsumePendingAsk,
    onRefreshScopes,
    language,
    models,
    modelsState,
    onFocusInput: () => chatInputRef.current?.focus(),
  })

  const quickPrompts = useMemo(
    () =>
      getQuickPrompts(
        quickPromptMode(hasTraders, focusDetached, focusContext),
        language
      ),
    [focusContext, focusDetached, hasTraders, language]
  )
  const canSend = selectedModelId !== undefined
  const clearFailure = clearError
    ? t('workspace.copilotClearFailed', language, { message: clearError })
    : undefined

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
        event.preventDefault()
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

      {clearFailure && (
        <div
          role="alert"
          data-testid="copilot-clear-error"
          className="flex shrink-0 items-center justify-between gap-2 border-b border-[#f3d3cf] bg-[#fdf1f0] px-3.5 py-1.5 text-[11px] text-[#a53128]"
        >
          <span className="min-w-0 truncate" title={clearFailure}>
            {clearFailure}
          </span>
          <button
            type="button"
            onClick={retryClear}
            className="shrink-0 rounded px-1.5 py-0.5 font-semibold hover:bg-[#f8dcd9]"
          >
            {t('workspace.copilotRetry', language)}
          </button>
        </div>
      )}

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
            <div
              data-testid="copilot-quick-prompts"
              className="mt-4 flex flex-wrap items-center justify-center gap-1.5"
            >
              {quickPrompts.map((item) => (
                <button
                  key={item.label}
                  type="button"
                  disabled={loading || !canSend}
                  onClick={() => void sendMessage(item.prompt)}
                  className="rounded-lg border border-[var(--line)] bg-white px-2.5 py-1 text-[11px] font-medium text-nofx-text-main transition-colors hover:border-[#c8d7fc] hover:bg-[#edf2ff] hover:text-[#295be8] disabled:cursor-not-allowed disabled:opacity-50"
                >
                  {item.label}
                </button>
              ))}
            </div>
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
                    {m.accountClarifications &&
                      m.accountClarifications.map((clarification, idx) => (
                        <AccountClarificationCard
                          key={`${m.id}-clarify-${idx}`}
                          clarification={clarification}
                          language={language}
                        />
                      ))}
                    {m.proposals &&
                      m.proposals.map((proposal) => (
                        <ActionProposalCard
                          key={proposal.proposal_id}
                          proposal={proposal}
                          focusContext={focusContext}
                          language={language}
                          onResolve={handleResolveProposal}
                          onCheckStopOperation={handleCheckStopOperation}
                        />
                      ))}
                    {m.cancelPending && (
                      <div
                        role="status"
                        data-testid="copilot-cancel-pending"
                        className="mt-1.5 flex items-center gap-1.5 rounded-md border border-[#f1dfb8] bg-[#fffaf0] px-2 py-1 text-[11px] text-[#7a4f0a]"
                      >
                        <Loader2 className="h-3 w-3 shrink-0 animate-spin" />
                        <span>
                          {m.errorText ||
                            t('workspace.copilotCancelPending', language)}
                        </span>
                      </div>
                    )}
                    {!m.cancelPending &&
                      m.connectionState === 'reconnecting' && (
                        <div
                          role="status"
                          data-testid="copilot-reconnecting"
                          className="mt-1.5 flex items-center gap-1.5 rounded-md border border-[#f1dfb8] bg-[#fffaf0] px-2 py-1 text-[11px] text-[#7a4f0a]"
                        >
                          <Loader2 className="h-3 w-3 shrink-0 animate-spin" />
                          <span>
                            {t('workspace.copilotReconnecting', language)}
                          </span>
                        </div>
                      )}
                    {!m.cancelPending &&
                      (m.connectionState === 'interrupted' ||
                        m.taskState === 'interrupted') && (
                        <div
                          role="alert"
                          data-testid="copilot-interrupted"
                          className="mt-1.5 rounded-md border border-[#f3d3cf] bg-[#fdf1f0] px-2 py-1 text-[11px] text-[#a53128]"
                        >
                          {m.errorText ||
                            formatTerminalReason(m.terminalReason, language) ||
                            t('workspace.copilotInterrupted', language)}
                        </div>
                      )}
                    {!m.cancelPending && m.taskState === 'failed' && (
                      <div
                        role="alert"
                        data-testid="copilot-task-failed"
                        className="mt-1.5 rounded-md border border-[#f3d3cf] bg-[#fdf1f0] px-2 py-1 text-[11px] text-[#a53128]"
                      >
                        {t('workspace.copilotTaskFailed', language, {
                          reason:
                            formatTerminalReason(m.terminalReason, language) ||
                            m.errorText ||
                            t('operationFailed', language),
                        })}
                      </div>
                    )}
                    {!m.cancelPending && m.taskState === 'cancelled' && (
                      <div
                        data-testid="copilot-task-cancelled"
                        className="mt-1 text-[11px] text-nofx-text-muted"
                      >
                        {t('workspace.copilotStopped', language)}
                      </div>
                    )}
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

      <ChatInput
        ref={chatInputRef}
        language={language}
        loading={loading}
        value={draftText}
        onChange={setDraftText}
        onSend={(msg) => void sendMessage(msg)}
        onStop={handleStopStream}
        locked={locked}
        canSend={canSend}
        header={
          <CopilotFocusBar
            focusContext={focusContext}
            focusDetached={focusDetached}
            language={language}
            onDetachFocus={() => setFocusDetached(true)}
            onRestoreFocus={() => setFocusDetached(false)}
          />
        }
        notice={
          showModelGuide ? (
            <ModelGuide
              state={modelsState}
              locked={locked}
              language={language}
              onRetry={onRetryModels}
            />
          ) : undefined
        }
        modelPicker={{
          models: usableModels,
          selectedModelId,
          onSelect: selectModel,
          state: modelsState,
        }}
      />
    </div>
  )
}
