import { useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Clock,
  ShieldAlert,
  XCircle,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type {
  MessageActionProposal,
  ProposalOption,
  WorkspaceFocusContext,
} from '../../types'
import { NofxSelect, type SelectOption } from '../ui/select'

export interface ActionProposalCardProps {
  proposal: MessageActionProposal
  focusContext: WorkspaceFocusContext
  language: Language
  onResolve: (
    proposal: MessageActionProposal,
    option: ProposalOption,
    targetTraderId?: string
  ) => Promise<void>
}

function formatExpiryTime(iso: string): string {
  if (!iso) return ''
  const parsed = new Date(iso)
  if (Number.isNaN(parsed.getTime())) return iso
  return parsed.toLocaleTimeString([], {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}

function statusMeta(
  proposal: MessageActionProposal,
  language: Language
): { label: string; badgeClass: string; borderClass: string } {
  if (proposal.alreadyResolved && proposal.status === 'pending') {
    return {
      label: t('workspace.proposalStatusResolved', language),
      badgeClass: 'bg-[#eef2f8] text-nofx-text-muted border-[var(--line)]',
      borderClass: 'border-[var(--line)] bg-[#f8fafd]',
    }
  }
  switch (proposal.status) {
    case 'confirmed':
      return {
        label: t('workspace.proposalStatusConfirmed', language),
        badgeClass:
          'bg-nofx-success/12 text-nofx-success border-nofx-success/30',
        borderClass: 'border-nofx-success/35 bg-[#f7fcf9]',
      }
    case 'cancelled':
      return {
        label: t('workspace.proposalStatusCancelled', language),
        badgeClass: 'bg-[#eef2f8] text-nofx-text-muted border-[var(--line)]',
        borderClass: 'border-[var(--line)] bg-[#f8fafd]',
      }
    case 'expired':
      return {
        label: t('workspace.proposalStatusExpired', language),
        badgeClass: 'bg-amber-500/12 text-amber-700 border-amber-500/30',
        borderClass: 'border-amber-300/70 bg-[#fffdf7]',
      }
    case 'pending':
    default:
      return {
        label: t('workspace.proposalStatusPending', language),
        badgeClass: 'bg-[#edf2ff] text-[#295be8] border-[#c8d7fc]',
        borderClass: 'border-[#c8d7fc] bg-white',
      }
  }
}

function optionButtonClass(option: ProposalOption): string {
  if (option.style === 'danger') {
    return 'border-nofx-danger bg-nofx-danger text-white hover:bg-[#be352c]'
  }
  if (option.style === 'primary' || option.key === 'confirm') {
    return 'border-[#295be8] bg-[#295be8] text-white hover:bg-[#204bc4]'
  }
  return 'border-[var(--line)] bg-white text-nofx-text-main hover:bg-[#f4f7fc]'
}

export function ActionProposalCard({
  proposal,
  focusContext,
  language,
  onResolve,
}: ActionProposalCardProps) {
  const [submittingKey, setSubmittingKey] = useState<string | null>(null)
  const submittingRef = useRef(false)

  const forkOption = useMemo(
    () => proposal.options.find((opt) => opt.key === 'fork_for_trader'),
    [proposal.options]
  )

  const needsForkTargetSelect =
    proposal.status === 'pending' &&
    !proposal.alreadyResolved &&
    Boolean(forkOption) &&
    !forkOption?.target_trader_id &&
    proposal.affected_traders.length > 0

  const defaultForkTraderId = useMemo(() => {
    if (proposal.affected_traders.length === 0) return ''
    if (
      focusContext.trader_id &&
      proposal.affected_traders.some(
        (tr) => tr.trader_id === focusContext.trader_id
      )
    ) {
      return focusContext.trader_id
    }
    return proposal.affected_traders[0].trader_id
  }, [focusContext.trader_id, proposal.affected_traders])

  const [selectedForkTraderId, setSelectedForkTraderId] =
    useState(defaultForkTraderId)

  useEffect(() => {
    setSelectedForkTraderId((prev) => {
      if (
        prev &&
        proposal.affected_traders.some((tr) => tr.trader_id === prev)
      ) {
        return prev
      }
      return defaultForkTraderId
    })
  }, [defaultForkTraderId, proposal.affected_traders])

  const forkTraderOptions = useMemo<SelectOption[]>(
    () =>
      proposal.affected_traders.map((tr) => ({
        value: tr.trader_id,
        label: tr.trader_name || tr.trader_id,
        description: tr.is_running
          ? t('running', language)
          : t('stopped', language),
      })),
    [language, proposal.affected_traders]
  )

  const meta = statusMeta(proposal, language)
  const isActionable =
    proposal.status === 'pending' && !proposal.alreadyResolved
  const expiryLabel = formatExpiryTime(proposal.expires_at)

  const handleOptionClick = async (option: ProposalOption) => {
    if (!isActionable || submittingRef.current) return
    submittingRef.current = true
    setSubmittingKey(option.key)
    try {
      const targetTraderId =
        option.key === 'fork_for_trader'
          ? option.target_trader_id || selectedForkTraderId || undefined
          : option.target_trader_id
      await onResolve(proposal, option, targetTraderId)
    } finally {
      submittingRef.current = false
      setSubmittingKey(null)
    }
  }

  return (
    <div
      data-testid={`action-proposal-card-${proposal.proposal_id}`}
      className={`mt-2.5 rounded-xl border p-3 text-xs shadow-2xs ${meta.borderClass}`}
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="font-mono text-[10px] uppercase tracking-wide text-nofx-text-muted">
            {proposal.action_kind}
          </div>
          <div className="mt-0.5 text-[13px] font-semibold leading-snug text-nofx-text-main">
            {proposal.title}
          </div>
        </div>
        <span
          className={`shrink-0 rounded-full border px-2 py-0.5 text-[10px] font-semibold ${meta.badgeClass}`}
        >
          {meta.label}
        </span>
      </div>

      {proposal.summary && (
        <p className="mt-1.5 text-xs leading-relaxed text-nofx-text-muted">
          {proposal.summary}
        </p>
      )}

      {proposal.diff.length > 0 && (
        <div className="mt-2.5 rounded-lg border border-[var(--line)] bg-[#f8fafd] p-2">
          <div className="mb-1.5 text-[10px] font-semibold uppercase tracking-wide text-nofx-text-muted">
            {t('workspace.proposalDiffTitle', language)}
          </div>
          <div className="space-y-1.5">
            {proposal.diff.map((item, idx) => (
              <div
                key={`${item.field}-${idx}`}
                className="rounded-md bg-white px-2 py-1.5 text-[11px]"
              >
                <div className="font-medium text-nofx-text-main">
                  {item.label || item.field}
                </div>
                <div className="mt-0.5 flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
                  <span className="max-w-full break-all rounded bg-[#f4f6fa] px-1.5 py-0.5 text-nofx-text-muted line-through">
                    {item.before ||
                      t('workspace.proposalEmptyBefore', language)}
                  </span>
                  <ArrowRight className="h-3 w-3 shrink-0 text-nofx-text-muted" />
                  <span className="max-w-full break-all rounded bg-[#edf2ff] px-1.5 py-0.5 font-semibold text-[#204bc4]">
                    {item.after}
                  </span>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {proposal.affected_traders.length > 0 && (
        <div className="mt-2.5">
          <div className="mb-1 text-[10px] font-semibold uppercase tracking-wide text-nofx-text-muted">
            {t('workspace.proposalAffectedTraders', language)}
          </div>
          <div className="flex flex-wrap gap-1.5">
            {proposal.affected_traders.map((tr) => (
              <span
                key={tr.trader_id}
                className="inline-flex items-center gap-1 rounded-md border border-[var(--line)] bg-white px-2 py-0.5 text-[11px] font-medium text-nofx-text-main"
              >
                <span
                  className={`h-1.5 w-1.5 rounded-full ${
                    tr.is_running ? 'bg-nofx-success' : 'bg-nofx-text-muted/50'
                  }`}
                />
                <span>{tr.trader_name}</span>
                <span className="text-[10px] text-nofx-text-muted">
                  (
                  {tr.is_running
                    ? t('running', language)
                    : t('stopped', language)}
                  )
                </span>
              </span>
            ))}
          </div>
        </div>
      )}

      {proposal.warnings && proposal.warnings.length > 0 && (
        <div className="mt-2.5 space-y-1 rounded-lg border border-amber-200 bg-amber-50/80 p-2 text-[11px] text-amber-900">
          {proposal.warnings.map((warning, idx) => (
            <div key={idx} className="flex items-start gap-1.5 leading-snug">
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600" />
              <span>{warning}</span>
            </div>
          ))}
        </div>
      )}

      {needsForkTargetSelect && (
        <div className="mt-2.5 space-y-1">
          <div className="text-[11px] font-medium text-nofx-text-main">
            {t('workspace.proposalForkTargetLabel', language)}
          </div>
          <NofxSelect
            value={selectedForkTraderId}
            onChange={setSelectedForkTraderId}
            options={forkTraderOptions}
            size="sm"
            disabled={submittingKey !== null}
            placeholder={t('workspace.proposalForkTargetPlaceholder', language)}
            aria-label={t('workspace.proposalForkTargetLabel', language)}
            data-testid={`proposal-fork-target-${proposal.proposal_id}`}
            className="w-full"
          />
        </div>
      )}

      {proposal.errorMessage && (
        <div
          role="alert"
          className="mt-2.5 flex items-start gap-1.5 rounded-lg border border-nofx-danger/30 bg-nofx-danger/8 p-2 text-[11px] text-nofx-danger"
        >
          <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <span>{proposal.errorMessage}</span>
        </div>
      )}

      {isActionable ? (
        <div className="mt-3 space-y-2">
          <div
            className={
              proposal.options.some((opt) => Boolean(opt.description))
                ? 'flex flex-col gap-1.5'
                : 'flex flex-wrap gap-1.5'
            }
          >
            {proposal.options.map((option) => (
              <button
                key={option.key}
                type="button"
                disabled={submittingKey !== null}
                title={option.description}
                onClick={() => void handleOptionClick(option)}
                className={`rounded-lg border px-2.5 py-1.5 text-left text-xs font-semibold transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${optionButtonClass(option)}`}
              >
                <span className="block">
                  {submittingKey === option.key
                    ? t('workspace.proposalSubmitting', language)
                    : option.label}
                </span>
                {option.description && (
                  <span
                    className={`mt-0.5 block text-[10.5px] font-normal leading-snug ${
                      option.style === 'danger' || option.style === 'primary'
                        ? 'text-white/85'
                        : 'text-nofx-text-muted'
                    }`}
                  >
                    {option.description}
                  </span>
                )}
              </button>
            ))}
          </div>

          {expiryLabel && (
            <div className="flex items-center gap-1 text-[10px] text-nofx-text-muted">
              <Clock className="h-3 w-3 shrink-0" />
              <span>
                {t('workspace.proposalExpiresAt', language, {
                  time: expiryLabel,
                })}
              </span>
            </div>
          )}
        </div>
      ) : (
        <div className="mt-2.5 space-y-1.5 border-t border-[var(--line)] pt-2">
          <div className="flex items-start gap-1.5 text-[11px] font-medium text-nofx-text-main">
            {proposal.status === 'confirmed' ? (
              <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-nofx-success" />
            ) : proposal.status === 'expired' ? (
              <Clock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600" />
            ) : (
              <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-nofx-text-muted" />
            )}
            <span>
              {proposal.resolutionMessage ||
                (proposal.status === 'confirmed'
                  ? t('workspace.proposalConfirmedFallback', language)
                  : proposal.status === 'expired'
                    ? t('workspace.proposalExpiredError', language)
                    : t('workspace.proposalCancelledFallback', language))}
            </span>
          </div>

          {proposal.resolutionWarnings &&
            proposal.resolutionWarnings.length > 0 && (
              <div className="space-y-1 rounded-lg border border-amber-200 bg-amber-50/90 p-2 text-[11px] text-amber-900">
                {proposal.resolutionWarnings.map((warning, idx) => (
                  <div
                    key={idx}
                    className="flex items-start gap-1.5 leading-snug"
                  >
                    <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600" />
                    <span>{warning}</span>
                  </div>
                ))}
              </div>
            )}
        </div>
      )}
    </div>
  )
}
