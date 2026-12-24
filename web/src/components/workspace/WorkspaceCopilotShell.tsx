import { useEffect, useState } from 'react'
import { Sparkles, X } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { WorkspaceCopilotSlotProps } from '../../types'

interface WorkspaceCopilotShellProps extends WorkspaceCopilotSlotProps {
  language: Language
}

export function WorkspaceCopilotShell({
  onOpenChange,
  focusContext,
  pendingAsk,
  onConsumePendingAsk,
  language,
}: WorkspaceCopilotShellProps) {
  const [queuedPrompt, setQueuedPrompt] = useState<string | null>(null)

  useEffect(() => {
    if (!pendingAsk) return
    setQueuedPrompt(pendingAsk.prompt)
    onConsumePendingAsk()
  }, [pendingAsk, onConsumePendingAsk])

  return (
    <div
      data-testid="workspace-copilot-shell"
      className="flex h-full min-h-0 flex-col bg-white"
    >
      <div className="flex items-center justify-between gap-2 border-b border-[var(--line)] px-4 py-3">
        <div className="flex min-w-0 items-center gap-2">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-[#edf2ff] text-[#295be8]">
            <Sparkles className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <div className="text-sm font-semibold text-nofx-text-main">
              {t('workspace.copilotTitle', language)}
            </div>
            <div className="truncate text-[11px] text-nofx-text-muted">
              {t('workspace.copilotSubtitle', language)}
            </div>
          </div>
        </div>
        <button
          type="button"
          onClick={() => onOpenChange(false)}
          aria-label={t('workspace.closeCopilot', language)}
          className="rounded-md p-1.5 text-nofx-text-muted transition-colors hover:bg-[#f4f7fc] hover:text-nofx-text-main"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      <div className="flex flex-1 flex-col gap-3 overflow-y-auto p-4">
        <div
          data-testid="copilot-focus-summary"
          className="rounded-xl border border-[var(--line)] bg-[#f8fafd] p-3"
        >
          <div className="text-[11px] font-semibold uppercase tracking-wide text-nofx-text-muted">
            {t('workspace.copilotFocusLabel', language)}
          </div>
          <div className="mt-2 flex flex-wrap gap-1.5 text-xs">
            <span className="rounded-md border border-[#c8d7fc] bg-[#edf2ff] px-2 py-0.5 font-semibold text-[#295be8]">
              {focusContext.view_mode === 'overview'
                ? t('workspace.copilotScopeOverview', language)
                : t('workspace.copilotScopeTrader', language)}
            </span>
            {focusContext.trader_name && (
              <span className="rounded-md border border-[var(--line)] bg-white px-2 py-0.5 font-medium text-nofx-text-main">
                {focusContext.trader_name}
              </span>
            )}
            {focusContext.strategy_name && (
              <span className="rounded-md border border-[var(--line)] bg-white px-2 py-0.5 text-nofx-text-muted">
                {focusContext.strategy_name}
              </span>
            )}
            {focusContext.active_symbol && (
              <span className="rounded-md border border-[var(--line)] bg-white px-2 py-0.5 font-mono font-semibold text-nofx-text-main">
                {focusContext.active_symbol}
              </span>
            )}
          </div>
        </div>

        {queuedPrompt ? (
          <div
            data-testid="copilot-queued-prompt"
            className="rounded-xl border border-[#c8d7fc] bg-[#f4f7ff] p-3 text-xs"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="font-semibold text-[#295be8]">
                {t('workspace.copilotPendingPrompt', language)}
              </span>
              <button
                type="button"
                onClick={() => setQueuedPrompt(null)}
                className="text-[11px] font-medium text-nofx-text-muted hover:text-nofx-text-main"
              >
                {t('workspace.copilotClearPrompt', language)}
              </button>
            </div>
            <p className="mt-1.5 leading-relaxed text-nofx-text-main">
              {queuedPrompt}
            </p>
          </div>
        ) : (
          <div className="rounded-xl border border-dashed border-[var(--line)] p-4 text-xs leading-relaxed text-nofx-text-muted">
            {t('workspace.copilotReady', language)}
          </div>
        )}
      </div>
    </div>
  )
}
