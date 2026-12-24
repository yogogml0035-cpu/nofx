import { useMemo } from 'react'
import { X } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { WorkspaceFocusContext } from '../../types'

interface QuickPromptItem {
  label: string
  prompt: string
}

interface CopilotFocusBarProps {
  focusContext: WorkspaceFocusContext
  focusDetached: boolean
  hasTraders: boolean
  loading: boolean
  language: Language
  onDetachFocus: () => void
  onRestoreFocus: () => void
  onSelectPrompt: (prompt: string) => void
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

export function CopilotFocusBar({
  focusContext,
  focusDetached,
  hasTraders,
  loading,
  language,
  onDetachFocus,
  onRestoreFocus,
  onSelectPrompt,
}: CopilotFocusBarProps) {
  const promptMode: 'onboarding' | 'trader' | 'overview' = !hasTraders
    ? 'onboarding'
    : !focusDetached &&
        focusContext.view_mode === 'trader' &&
        Boolean(focusContext.trader_id)
      ? 'trader'
      : 'overview'

  const quickPrompts = useMemo(
    () => getQuickPrompts(promptMode, language),
    [language, promptMode]
  )

  return (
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
            onClick={onRestoreFocus}
            className="shrink-0 font-semibold text-[#295be8] hover:underline"
          >
            {t('workspace.copilotRestoreFocus', language)}
          </button>
        </div>
      ) : (
        <div className="flex items-center justify-between gap-1.5">
          <div className="flex min-w-0 flex-wrap items-center gap-1 text-[11px]">
            <span className="rounded-md border border-[#c8d7fc] bg-[#edf2ff] px-1.5 py-0.5 font-semibold text-[#295be8]">
              {focusContext.view_mode === 'overview'
                ? t('workspace.copilotScopeOverview', language)
                : t('workspace.copilotScopeTrader', language)}
            </span>
            {focusContext.trader_name && (
              <span className="max-w-[120px] truncate rounded-md border border-[var(--line)] bg-white px-1.5 py-0.5 font-medium text-nofx-text-main">
                {focusContext.trader_name}
              </span>
            )}
            {focusContext.strategy_name && (
              <span className="max-w-[110px] truncate rounded-md border border-[var(--line)] bg-white px-1.5 py-0.5 text-nofx-text-muted">
                {focusContext.strategy_name}
              </span>
            )}
            {focusContext.active_symbol && (
              <span className="rounded-md border border-[var(--line)] bg-white px-1.5 py-0.5 font-mono font-semibold text-nofx-text-main">
                {focusContext.active_symbol}
              </span>
            )}
          </div>
          <button
            type="button"
            onClick={onDetachFocus}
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
        className="flex flex-wrap items-center gap-1.5"
      >
        {quickPrompts.map((item) => (
          <button
            key={item.label}
            type="button"
            disabled={loading}
            onClick={() => onSelectPrompt(item.prompt)}
            className="rounded-lg border border-[var(--line)] bg-white px-2.5 py-1 text-[11px] font-medium text-nofx-text-main transition-colors hover:border-[#c8d7fc] hover:bg-[#edf2ff] hover:text-[#295be8] disabled:cursor-not-allowed disabled:opacity-50"
          >
            {item.label}
          </button>
        ))}
      </div>
    </div>
  )
}
