import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from 'react'
import { useNavigate } from 'react-router-dom'
import {
  Bookmark,
  Loader2,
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
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { SheetTitle } from '@/components/ui/sheet'
import { renderMessageContent } from '../agent/MessageRenderer'
import { UserPreferencesPanel } from '../agent/UserPreferencesPanel'
import {
  ActionProposalCard,
  AccountClarificationCard,
} from './ActionProposalCard'
import { CopilotFocusBar } from './CopilotFocusBar'
import { ToolTraceBar } from './ToolTraceBar'
import {
  useCopilotChat,
  type ModelsState,
  type UseCopilotChatParams,
} from './useCopilotChat'

export interface WorkspaceCopilotPanelProps extends WorkspaceCopilotSlotProps {
  language: Language
  models: AIModel[]
  modelsState: ModelsState
  onRetryModels: () => void
  variant?: 'desktop' | 'sheet'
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
        className="flex items-center gap-2 border-b border-border bg-muted px-3 py-2 text-xs text-foreground"
      >
        <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-primary" aria-hidden="true" />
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
      className="flex items-start gap-2 border-b border-border bg-muted px-3 py-2 text-xs text-foreground"
    >
      <TriangleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0 text-foreground" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p>{hint}</p>
        <div className="mt-1.5 flex flex-wrap gap-1.5">
          <Button
            type="button"
            size="sm"
            onClick={() => navigate(`${ROUTES.settings}?tab=models`)}
          >
            {t('workspace.copilotGoConfigureModels', language)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={onRetry}
            className="border-border bg-card text-foreground"
          >
            {state === 'error'
              ? t('workspace.copilotRetry', language)
              : t('workspace.copilotRecheckModels', language)}
          </Button>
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

export type CopilotChatHandle = ReturnType<typeof useCopilotChat>

export interface CopilotChatContextValue {
  chat: CopilotChatHandle
  inputRef: RefObject<ChatInputHandle>
}

export const CopilotChatContext =
  createContext<CopilotChatContextValue | null>(null)

export interface CopilotChatProviderProps extends UseCopilotChatParams {
  inputRef?: RefObject<ChatInputHandle>
  children: ReactNode
}

export function CopilotChatProvider({
  children,
  inputRef: externalInputRef,
  ...params
}: CopilotChatProviderProps) {
  const internalInputRef = useRef<ChatInputHandle>(null)
  const inputRef = externalInputRef ?? internalInputRef
  const chat = useCopilotChat({
    ...params,
    onFocusInput:
      params.onFocusInput ?? (() => inputRef.current?.focus()),
  })

  return (
    <CopilotChatContext.Provider value={{ chat, inputRef }}>
      {children}
    </CopilotChatContext.Provider>
  )
}

function WorkspaceCopilotPanelView({
  open,
  onOpenChange,
  focusContext,
  hasTraders = true,
  language,
  modelsState,
  onRetryModels,
  variant = 'desktop',
  chat,
  inputRef,
}: WorkspaceCopilotPanelProps & {
  chat: CopilotChatHandle
  inputRef: RefObject<ChatInputHandle>
}) {
  const [preferencesOpen, setPreferencesOpen] = useState(false)

  const messagesContainerRef = useRef<HTMLDivElement>(null)
  const stickToBottomRef = useRef(true)
  const chatInputRef = inputRef
  const preferencesBtnRef = useRef<HTMLButtonElement>(null)
  const prevOpenRef = useRef(open)

  const {
    token,
    messages,
    draftText,
    draftTarget,
    clearDraftTargetAndKeepDraft,
    pendingConflictAsk,
    resolveDraftConflict,
    positionRefIssue,
    sendError,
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
    retryClear,
    handleResolveProposal,
    handleCheckStopOperation,
  } = chat

  const quickPrompts = useMemo(
    () =>
      getQuickPrompts(
        quickPromptMode(hasTraders, focusDetached, focusContext),
        language
      ),
    [focusContext, focusDetached, hasTraders, language]
  )
  const canSend = selectedModelId !== undefined && !positionRefIssue
  const cardFocusContext: WorkspaceFocusContext = focusDetached
    ? { view_mode: 'overview' }
    : focusContext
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
    const el = messagesContainerRef.current
    if (!el || !stickToBottomRef.current) return
    el.scrollTop = el.scrollHeight
  }, [messages, loading])

  const handleMessagesScroll = () => {
    const el = messagesContainerRef.current
    if (!el) return
    stickToBottomRef.current =
      el.scrollHeight - el.scrollTop - el.clientHeight <= 48
  }

  return (
    <>
    <div
      data-testid="workspace-copilot-inner"
      className="relative flex h-full min-h-0 flex-col bg-card text-card-foreground"
    >
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-3.5 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          {variant === 'sheet' ? (
            <SheetTitle className="text-sm font-semibold leading-tight text-foreground">
              {t('workspace.copilotTitle', language)}
            </SheetTitle>
          ) : (
            <h2 className="text-sm font-semibold leading-tight text-foreground">
              {t('workspace.copilotTitle', language)}
            </h2>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Popover open={preferencesOpen} onOpenChange={setPreferencesOpen}>
            <PopoverTrigger asChild>
              <Button
                ref={preferencesBtnRef}
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t('workspace.copilotPreferences', language)}
                title={t('workspace.copilotPreferences', language)}
                className="h-8 w-8 shrink-0 text-muted-foreground hover:text-foreground"
              >
                <Bookmark className="h-4 w-4" aria-hidden="true" />
              </Button>
            </PopoverTrigger>
            <PopoverContent
              side="bottom"
              align="end"
              sideOffset={6}
              collisionPadding={12}
              aria-label={t('workspace.copilotPreferences', language)}
              data-testid="copilot-preferences-popover"
              className="z-[60] max-h-[min(70dvh,32rem)] w-[min(360px,calc(100vw-24px))] overflow-y-auto rounded-xl border-border bg-popover p-2 text-popover-foreground shadow-md"
              onCloseAutoFocus={(e) => {
                e.preventDefault()
                preferencesBtnRef.current?.focus()
              }}
              onFocusOutside={(e) => e.preventDefault()}
            >
              <div className="mb-1.5 flex items-center justify-between px-1">
                <span className="text-xs font-semibold text-foreground">
                  {t('workspace.copilotPreferences', language)}
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  onClick={() => setPreferencesOpen(false)}
                  aria-label={t('workspace.copilotClosePreferences', language)}
                  className="h-6 w-6 text-muted-foreground hover:text-foreground"
                >
                  <X className="h-3.5 w-3.5" aria-hidden="true" />
                </Button>
              </div>
              <UserPreferencesPanel token={token} language={language} />
            </PopoverContent>
          </Popover>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={handleClearChat}
            aria-label={t('workspace.copilotClearChat', language)}
            title={t('workspace.copilotClearChat', language)}
            className="h-8 w-8 shrink-0 text-muted-foreground hover:text-foreground"
          >
            <Trash2 className="h-4 w-4" aria-hidden="true" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => onOpenChange(false)}
            aria-label={t('workspace.closeCopilot', language)}
            title={t('workspace.closeCopilot', language)}
            className="h-8 w-8 shrink-0 text-muted-foreground hover:text-foreground"
          >
            <X className="h-4 w-4" aria-hidden="true" />
          </Button>
        </div>
      </div>

      {clearFailure && (
        <div
          role="alert"
          data-testid="copilot-clear-error"
          className="flex shrink-0 items-center justify-between gap-2 border-b border-border bg-muted px-3.5 py-1.5 text-[11px] text-foreground"
        >
          <span className="min-w-0 truncate" title={clearFailure}>
            {clearFailure}
          </span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={retryClear}
            className="h-6 shrink-0 border-border bg-card px-1.5 text-[11px] text-foreground"
          >
            {t('workspace.copilotRetry', language)}
          </Button>
        </div>
      )}

      {positionRefIssue && (
        <div
          data-testid="position-ref-issue-banner"
          role="alert"
          className="shrink-0 border-b border-border bg-muted px-3 py-2 text-xs text-foreground"
        >
          <p>
            {positionRefIssue.kind === 'stale'
              ? t('copilotShell.positionStaleTitle', language)
              : positionRefIssue.kind === 'not_found'
                ? t('copilotShell.positionMissingTitle', language)
                : t('copilotShell.positionInvalidTitle', language)}
          </p>
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={rebindLoading}
              aria-busy={rebindLoading}
              onClick={() => void rebindDraftTarget()}
              className="border-border bg-card text-foreground"
            >
              {rebindLoading
                ? t('copilotShell.rebindingTarget', language)
                : t('copilotShell.rebindTarget', language)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={clearDraftTargetAndKeepDraft}
              className="border-border bg-card text-foreground"
            >
              {t('copilotShell.clearTarget', language)}
            </Button>
          </div>
        </div>
      )}

      {sendError && !positionRefIssue && (
        <div
          data-testid="copilot-send-error"
          role="alert"
          className="shrink-0 border-b border-border bg-muted px-3 py-2 text-xs text-foreground"
        >
          {sendError}
        </div>
      )}

      <div
        ref={messagesContainerRef}
        onScroll={handleMessagesScroll}
        data-testid="copilot-messages-scroll"
        className="min-h-0 flex-1 overflow-y-auto px-3.5 py-3"
      >
        {messages.length === 0 ? (
          <div className="flex min-h-full flex-col items-center px-2 py-3 text-center">
            <div className="my-auto flex flex-col items-center">
              <div className="text-sm font-semibold text-foreground">
                {t('workspace.copilotEmptyTitle', language)}
              </div>
              <p className="mt-1 max-w-[280px] text-xs leading-relaxed text-muted-foreground">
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
                    onClick={() => {
                      stickToBottomRef.current = true
                      void sendMessage(item.prompt)
                    }}
                    className="rounded-lg border border-border bg-card px-2.5 py-1 text-[11px] font-medium text-foreground transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    {item.label}
                  </button>
                ))}
              </div>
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
                      <span className="ml-px inline-block h-[14px] w-0.5 animate-pulse rounded-sm bg-primary align-text-bottom" />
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
                          focusContext={cardFocusContext}
                          language={language}
                          onResolve={handleResolveProposal}
                          onCheckStopOperation={handleCheckStopOperation}
                          onRecheckProposal={chat.handleRecheckProposal}
                        />
                      ))}
                    {m.cancelPending && (
                      <div
                        role="status"
                        data-testid="copilot-cancel-pending"
                        className="mt-1.5 flex items-center gap-1.5 rounded-md border border-border bg-muted px-2 py-1 text-xs text-foreground"
                      >
                        <Loader2
                          className="h-3 w-3 shrink-0 animate-spin"
                          aria-hidden="true"
                        />
                        <span>
                          {t('workspace.copilotCancelPending', language)}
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
                          className="mt-1.5 rounded-md border border-border bg-muted px-2 py-1 text-xs text-foreground"
                        >
                          {formatTerminalReason(m.terminalReason, language) ||
                            t('workspace.copilotInterrupted', language)}
                        </div>
                      )}
                    {!m.cancelPending && m.taskState === 'failed' && (
                      <div
                        role="alert"
                        data-testid="copilot-task-failed"
                        className="mt-1.5 rounded-md border border-border bg-muted px-2 py-1 text-xs text-foreground"
                      >
                        {t('workspace.copilotTaskFailed', language, {
                          reason:
                            formatTerminalReason(m.terminalReason, language) ||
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
          </div>
        )}
      </div>

      <ChatInput
        ref={chatInputRef}
        language={language}
        loading={loading}
        value={draftText}
        onChange={setDraftText}
        onSend={(msg) => {
          stickToBottomRef.current = true
          void sendMessage(msg)
        }}
        onStop={handleStopStream}
        locked={locked}
        canSend={canSend}
        header={
          <>
            <CopilotFocusBar
              focusContext={focusContext}
              focusDetached={focusDetached}
              language={language}
              onDetachFocus={() => setFocusDetached(true)}
              onRestoreFocus={() => setFocusDetached(false)}
            />
            {draftTarget && (
              <div
                data-testid="copilot-draft-target"
                className="flex min-h-8 shrink-0 items-center gap-1.5 border-b border-border bg-muted px-2.5 py-1 text-[11px] text-foreground"
              >
                <span className="min-w-0 flex-1 break-words">
                  {t('copilotShell.draftTargetLabel', language, {
                    target: `${draftTarget.traderName?.trim() || t('copilotShell.targetFallbackLabel', language)} · ${draftTarget.symbol} ${
                      draftTarget.side === 'long'
                        ? t('copilotShell.sideLong', language)
                        : t('copilotShell.sideShort', language)
                    }`,
                  })}
                </span>
                <button
                  type="button"
                  aria-label={t('copilotShell.clearTargetAria', language)}
                  onClick={clearDraftTargetAndKeepDraft}
                  className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-foreground hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring"
                >
                  <X className="h-3 w-3" aria-hidden="true" />
                  {t('copilotShell.clearTarget', language)}
                </button>
              </div>
            )}
          </>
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
    <AlertDialog
      open={pendingConflictAsk !== null}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) resolveDraftConflict('keep')
      }}
    >
      <AlertDialogContent
        className="w-[calc(100vw-2rem)] max-w-md rounded-xl border-border sm:rounded-xl"
        onCloseAutoFocus={(e) => {
          e.preventDefault()
          chatInputRef.current?.focus()
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle className="text-base">
            {t('copilotShell.conflictTitle', language)}
          </AlertDialogTitle>
          <AlertDialogDescription className="text-foreground">
            {t('copilotShell.conflictDesc', language)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter className="gap-2 sm:gap-2">
          <AlertDialogCancel
            type="button"
            onClick={() => resolveDraftConflict('keep')}
          >
            {t('copilotShell.keepDraft', language)}
          </AlertDialogCancel>
          <AlertDialogAction
            type="button"
            onClick={() => resolveDraftConflict('replace')}
          >
            {t('copilotShell.replaceDraft', language)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
    </>
  )
}

function StandaloneCopilotPanel(props: WorkspaceCopilotPanelProps) {
  const inputRef = useRef<ChatInputHandle>(null)
  const chat = useCopilotChat({
    focusContext: props.focusContext,
    pendingAsk: props.pendingAsk,
    onConsumePendingAsk: props.onConsumePendingAsk,
    onRefreshScopes: props.onRefreshScopes,
    language: props.language,
    models: props.models,
    modelsState: props.modelsState,
    onFocusInput: () => inputRef.current?.focus(),
  })
  return (
    <WorkspaceCopilotPanelView
      {...props}
      chat={chat}
      inputRef={inputRef}
    />
  )
}

export function WorkspaceCopilotPanel(props: WorkspaceCopilotPanelProps) {
  const context = useContext(CopilotChatContext)
  if (context) {
    return (
      <WorkspaceCopilotPanelView
        {...props}
        chat={context.chat}
        inputRef={context.inputRef}
      />
    )
  }
  return <StandaloneCopilotPanel {...props} />
}
