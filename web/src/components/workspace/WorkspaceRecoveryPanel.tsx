import { useState } from 'react'
import { AlertTriangle, ShieldAlert } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import { newClientRequestId } from '../../lib/api/traders'
import type {
  WorkspaceRecoveryConflict,
  WorkspaceRecoveryResolveRequest,
  WorkspaceRecoveryResponse,
} from '../../types'

interface WorkspaceRecoveryPanelProps {
  recovery: WorkspaceRecoveryResponse
  language: Language
  onResolveConflict?: (
    request: WorkspaceRecoveryResolveRequest
  ) => Promise<void> | void
}

const STOP_ALL_VALUE = '__stop_all__'

function conflictKindLabel(kind: string, language: Language): string {
  switch (kind) {
    case 'multiple_desired_running':
      return t('workspace.overview.recoveryConflictMultiple', language)
    case 'legacy_flag_conflict':
      return t('workspace.overview.recoveryConflictLegacy', language)
    case 'version_unverified':
      return t('workspace.overview.recoveryConflictVersion', language)
    default:
      return kind
  }
}

function conflictKey(conflict: WorkspaceRecoveryConflict): string {
  return `${conflict.account_key}:${conflict.conflict_kind}`
}

function ConflictCard({
  conflict,
  language,
  onResolveConflict,
}: {
  conflict: WorkspaceRecoveryConflict
  language: Language
  onResolveConflict?: (
    request: WorkspaceRecoveryResolveRequest
  ) => Promise<void> | void
}) {
  const [choice, setChoice] = useState<string>('')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const cardKey = conflictKey(conflict)

  const handleConfirm = async () => {
    if (!choice || submitting || !onResolveConflict) return
    setSubmitting(true)
    setError(null)
    try {
      const stopAll = choice === STOP_ALL_VALUE
      const stopIds = conflict.candidates
        .map((c) => c.trader_id)
        .filter((id) => stopAll || id !== choice)
      await onResolveConflict({
        account_key: conflict.account_key,
        keep_trader_id: stopAll ? null : choice,
        stop_trader_ids: stopIds,
        request_id: newClientRequestId('req'),
      })
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div
      data-testid={`recovery-conflict-${cardKey}`}
      className="min-w-0 rounded-xl border border-amber-500/35 bg-white p-3"
    >
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="font-semibold text-nofx-text-main">
            {conflict.exchange_name || conflict.account_key}
          </span>
          <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-semibold text-amber-800">
            {conflictKindLabel(conflict.conflict_kind, language)}
          </span>
        </div>
        {conflict.autonomous_writes_paused && (
          <span className="rounded-full bg-nofx-danger/12 px-2 py-0.5 text-[11px] font-semibold text-nofx-danger">
            {t('workspace.overview.recoveryPausedBadge', language)}
          </span>
        )}
      </div>

      <p className="mt-1 break-words text-xs text-nofx-text-muted">
        {conflict.reason}
      </p>
      {conflict.impact && (
        <div className="mt-1 inline-flex max-w-full break-all rounded bg-amber-500/12 px-1.5 py-0.5 font-mono text-[10px] font-medium text-amber-800">
          {t('workspace.overview.restrictedImpact', language, {
            impact: conflict.impact,
          })}
        </div>
      )}

      {conflict.conflict_kind === 'version_unverified' ? (
        <p
          data-testid="recovery-version-guidance"
          className="mt-3 rounded-lg border border-amber-500/25 bg-amber-50/70 px-3 py-2 text-xs text-amber-900"
        >
          {t('workspace.overview.recoveryVersionGuidance', language)}
        </p>
      ) : (
        <>
          <fieldset className="mt-3 space-y-1.5">
            <legend className="sr-only">
              {conflictKindLabel(conflict.conflict_kind, language)}
            </legend>
            {conflict.candidates.map((candidate) => (
              <label
                key={candidate.trader_id}
                className={`flex cursor-pointer flex-wrap items-center justify-between gap-2 rounded-lg border px-2.5 py-2 text-xs transition-colors ${
                  choice === candidate.trader_id
                    ? 'border-[#295be8] bg-[#edf2ff]'
                    : 'border-[var(--line)] hover:bg-[#f8faff]'
                }`}
              >
                <span className="flex min-w-0 flex-wrap items-center gap-2">
                  <input
                    type="radio"
                    name={`recovery-${cardKey}`}
                    value={candidate.trader_id}
                    checked={choice === candidate.trader_id}
                    onChange={() => setChoice(candidate.trader_id)}
                    disabled={submitting}
                  />
                  <span className="font-semibold text-nofx-text-main">
                    {t('workspace.overview.recoveryKeepOption', language, {
                      name: candidate.trader_name,
                    })}
                  </span>
                  <span className="font-mono text-[10px] text-nofx-text-muted">
                    {candidate.trader_id}
                  </span>
                </span>
                <span className="flex items-center gap-1.5 text-[11px] text-nofx-text-muted">
                  <span>
                    {t('workspace.overview.recoveryDesiredLabel', language, {
                      state: candidate.desired_state,
                    })}
                  </span>
                  {candidate.run_strategy_version !== undefined &&
                    candidate.run_strategy_version > 0 && (
                      <span className="rounded bg-[#f4f7fc] px-1.5 py-0.5 font-mono text-[10px]">
                        {t('workspace.overview.recoveryVersionLabel', language, {
                          version: candidate.run_strategy_version,
                        })}
                      </span>
                    )}
                </span>
              </label>
            ))}

            <label
              className={`flex cursor-pointer items-center gap-2 rounded-lg border px-2.5 py-2 text-xs transition-colors ${
                choice === STOP_ALL_VALUE
                  ? 'border-nofx-danger bg-nofx-danger/5'
                  : 'border-[var(--line)] hover:bg-[#fff8f8]'
              }`}
            >
              <input
                type="radio"
                name={`recovery-${cardKey}`}
                value={STOP_ALL_VALUE}
                checked={choice === STOP_ALL_VALUE}
                onChange={() => setChoice(STOP_ALL_VALUE)}
                disabled={submitting}
              />
              <span className="font-semibold text-nofx-danger">
                {t('workspace.overview.recoveryStopAllOption', language)}
              </span>
            </label>
          </fieldset>

          {error && (
            <p className="mt-2 text-xs font-medium text-nofx-danger" role="alert">
              {error}
            </p>
          )}

          <div className="mt-3 flex items-center justify-between gap-2">
            <span className="text-[11px] text-nofx-text-muted">
              {!choice
                ? t('workspace.overview.recoverySelectedNone', language)
                : null}
            </span>
            <button
              type="button"
              data-testid="recovery-confirm-btn"
              disabled={!choice || submitting || !onResolveConflict}
              onClick={() => void handleConfirm()}
              className={`rounded-lg px-3 py-1.5 text-xs font-semibold text-white transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
                choice === STOP_ALL_VALUE
                  ? 'bg-nofx-danger hover:bg-nofx-danger/90'
                  : 'bg-[#295be8] hover:bg-[#204bc4]'
              }`}
            >
              {submitting
                ? t('workspace.overview.recoverySubmitting', language)
                : choice === STOP_ALL_VALUE
                  ? t('workspace.overview.recoveryConfirmStopAll', language)
                  : t('workspace.overview.recoveryConfirmKeep', language)}
            </button>
          </div>
        </>
      )}
    </div>
  )
}

export function WorkspaceRecoveryPanel({
  recovery,
  language,
  onResolveConflict,
}: WorkspaceRecoveryPanelProps) {
  const activeItems = recovery.items.filter(
    (item) =>
      item.runtime_status === 'restricted' ||
      item.runtime_status === 'recovering' ||
      item.runtime_status === 'failed'
  )
  if (recovery.conflicts.length === 0 && activeItems.length === 0) {
    return null
  }

  return (
    <section
      data-testid="workspace-recovery-panel"
      className="space-y-3 rounded-2xl border border-amber-500/40 bg-amber-50/70 p-4"
    >
      <div className="flex min-w-0 items-start gap-2.5">
        <ShieldAlert className="mt-0.5 h-5 w-5 shrink-0 text-amber-700" />
        <div className="min-w-0">
          <h2 className="text-sm font-semibold text-amber-950">
            {t('workspace.overview.recoveryTitle', language)}
          </h2>
          <p className="mt-0.5 text-xs text-amber-900/80">
            {t('workspace.overview.recoverySubtitle', language)}
          </p>
        </div>
      </div>

      {recovery.conflicts.map((conflict) => (
        <ConflictCard
          key={conflictKey(conflict)}
          conflict={conflict}
          language={language}
          onResolveConflict={onResolveConflict}
        />
      ))}

      {activeItems.length > 0 && (
        <div className="space-y-1.5">
          {activeItems.map((item) => (
            <div
              key={`${item.trader_id}-${item.phase}`}
              className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/25 bg-white/80 px-3 py-2 text-xs"
            >
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-700" />
                <span className="font-semibold text-nofx-text-main">
                  {item.trader_name || item.trader_id}
                </span>
                <span className="break-all font-mono text-[10px] text-nofx-text-muted">
                  {item.phase}
                </span>
                {item.reason && item.reason !== item.phase && (
                  <span className="break-words text-nofx-text-muted">
                    {item.reason}
                  </span>
                )}
              </div>
              <div className="flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
                {item.impact && (
                  <span className="max-w-full break-all rounded bg-amber-500/12 px-1.5 py-0.5 font-mono text-[10px] font-medium text-amber-800">
                    {t('workspace.overview.restrictedImpact', language, {
                      impact: item.impact,
                    })}
                  </span>
                )}
                {item.restricted_actions &&
                  item.restricted_actions.length > 0 && (
                    <span className="max-w-full break-words rounded bg-nofx-danger/10 px-1.5 py-0.5 text-[10px] font-medium text-nofx-danger">
                      {t(
                        'workspace.overview.recoveryRestrictedActions',
                        language,
                        { actions: item.restricted_actions.join(', ') }
                      )}
                    </span>
                  )}
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  )
}
