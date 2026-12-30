import { Focus, Globe, X } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { WorkspaceFocusContext } from '../../types'

interface CopilotFocusBarProps {
  focusContext: WorkspaceFocusContext
  focusDetached: boolean
  language: Language
  onDetachFocus: () => void
  onRestoreFocus: () => void
}

function focusLabel(
  focusContext: WorkspaceFocusContext,
  language: Language
): string {
  if (focusContext.view_mode === 'overview') {
    return (
      focusContext.active_symbol ||
      t('workspace.copilotScopeOverview', language)
    )
  }
  const parts = [
    focusContext.trader_name,
    focusContext.strategy_name,
    focusContext.active_symbol,
  ].filter(Boolean)
  return parts.length > 0
    ? parts.join(' · ')
    : t('workspace.copilotScopeTrader', language)
}

export function CopilotFocusBar({
  focusContext,
  focusDetached,
  language,
  onDetachFocus,
  onRestoreFocus,
}: CopilotFocusBarProps) {
  const label = focusDetached
    ? t('workspace.copilotFocusDetached', language)
    : focusLabel(focusContext, language)
  const Icon =
    focusDetached || focusContext.view_mode === 'overview' ? Globe : Focus

  return (
    <div
      data-testid="copilot-focus-bar"
      role="group"
      aria-label={label}
      className="flex h-8 shrink-0 items-center gap-1.5 rounded-t-[11px] border-b border-[#e3eaf6] px-2.5 text-[11px] text-nofx-text-main"
    >
      <Icon className="h-3.5 w-3.5 shrink-0 text-[#295be8]" />
      <span className="min-w-0 flex-1 truncate" title={label}>
        {label}
      </span>
      {focusDetached ? (
        <button
          type="button"
          onClick={onRestoreFocus}
          className="shrink-0 rounded px-1.5 py-0.5 font-semibold text-[#295be8] transition-colors hover:bg-[#e4ebfb]"
        >
          {t('workspace.copilotRestoreFocus', language)}
        </button>
      ) : (
        <button
          type="button"
          onClick={onDetachFocus}
          aria-label={t('workspace.copilotDetachFocus', language)}
          title={t('workspace.copilotDetachFocus', language)}
          className="shrink-0 rounded p-0.5 text-nofx-text-muted transition-colors hover:bg-white hover:text-nofx-text-main"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      )}
    </div>
  )
}
