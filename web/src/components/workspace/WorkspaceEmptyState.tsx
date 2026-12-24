import { Bot, MessageSquareText, Plus, Settings } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'

interface WorkspaceEmptyStateProps {
  language: Language
  onCreateTrader: () => void
  onAskNofxi: () => void
  onGoToConfig: () => void
}

export function WorkspaceEmptyState({
  language,
  onCreateTrader,
  onAskNofxi,
  onGoToConfig,
}: WorkspaceEmptyStateProps) {
  return (
    <div className="flex min-h-[60vh] items-center justify-center p-4">
      <div className="nofx-workspace-card w-full max-w-lg p-8 text-center">
        <div className="mx-auto mb-5 flex h-14 w-14 items-center justify-center rounded-2xl bg-[#edf2ff] text-[#295be8]">
          <Bot className="h-7 w-7" />
        </div>
        <h1 className="text-xl font-semibold tracking-tight text-nofx-text-main">
          {t('workspace.emptyTitle', language)}
        </h1>
        <p className="mx-auto mt-2 max-w-md text-sm leading-relaxed text-nofx-text-muted">
          {t('workspace.emptyDescription', language)}
        </p>

        <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
          <button
            type="button"
            onClick={onCreateTrader}
            className="inline-flex items-center gap-2 rounded-lg bg-[#295be8] px-4 py-2.5 text-sm font-semibold text-white transition-colors hover:bg-[#204bc4]"
          >
            <Plus className="h-4 w-4" />
            {t('workspace.createFirstTrader', language)}
          </button>

          <button
            type="button"
            onClick={onAskNofxi}
            className="inline-flex items-center gap-2 rounded-lg border border-[#c8d7fc] bg-[#edf2ff] px-4 py-2.5 text-sm font-semibold text-[#295be8] transition-colors hover:bg-[#e1eaff]"
          >
            <MessageSquareText className="h-4 w-4" />
            {t('workspace.askNofxi', language)}
          </button>
        </div>

        <div className="mt-5 border-t border-[var(--line)] pt-4">
          <button
            type="button"
            onClick={onGoToConfig}
            className="inline-flex items-center gap-1.5 text-xs font-medium text-nofx-text-muted transition-colors hover:text-[#295be8]"
          >
            <Settings className="h-3.5 w-3.5" />
            {t('workspace.goToConfig', language)}
          </button>
        </div>
      </div>
    </div>
  )
}
