import { useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Clock,
  RefreshCw,
  ShieldAlert,
  XCircle,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import { api } from '../../lib/api'
import { isTraderActive } from '../../lib/api/traders'
import type {
  ManualAccountClarification,
  MessageActionProposal,
  ProposalAffectedTrader,
  ProposalOption,
  StopContextResponse,
  WorkspaceFocusContext,
} from '../../types'
import { StopPreviewList } from '../trader/StopTraderDialog'
import { Combobox, type SelectOption } from '@/components/ui/select'

export interface ActionProposalCardProps {
  proposal: MessageActionProposal
  focusContext: WorkspaceFocusContext
  language: Language
  onResolve: (
    proposal: MessageActionProposal,
    option: ProposalOption,
    targetTraderId?: string
  ) => Promise<void>
  onCheckStopOperation?: (proposal: MessageActionProposal) => void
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
  if (proposal.invalidated) {
    return {
      label: t('workspace.proposal.statusInvalidated', language),
      badgeClass: 'bg-[#eef2f8] text-nofx-text-muted border-[var(--line)]',
      borderClass: 'border-[var(--line)] bg-[#f8fafd] opacity-80',
    }
  }
  if (proposal.alreadyResolved && proposal.status === 'pending') {
    return {
      label: t('workspace.proposalStatusResolved', language),
      badgeClass: 'bg-[#eef2f8] text-nofx-text-muted border-[var(--line)]',
      borderClass: 'border-[var(--line)] bg-[#f8fafd]',
    }
  }
  switch (proposal.status) {
    case 'executing':
      return {
        label: t('workspace.proposal.statusExecuting', language),
        badgeClass: 'bg-[#edf2ff] text-[#295be8] border-[#c8d7fc]',
        borderClass: 'border-[#c8d7fc] bg-[#f8faff]',
      }
    case 'confirmed':
      return {
        label: t('workspace.proposalStatusConfirmed', language),
        badgeClass:
          proposal.stopOutcomeKind === 'error'
            ? 'bg-nofx-danger/12 text-nofx-danger border-nofx-danger/30'
            : proposal.stopOutcomeKind === 'warning'
              ? 'bg-amber-500/12 text-amber-700 border-amber-500/30'
              : 'bg-nofx-success/12 text-nofx-success border-nofx-success/30',
        borderClass:
          proposal.stopOutcomeKind === 'error'
            ? 'border-nofx-danger/35 bg-[#fdf8f8]'
            : proposal.stopOutcomeKind === 'warning'
              ? 'border-amber-300/70 bg-[#fffdf7]'
              : 'border-nofx-success/35 bg-[#f7fcf9]',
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
    case 'superseded':
      return {
        label: t('workspace.proposal.statusSuperseded', language),
        badgeClass: 'bg-amber-500/12 text-amber-700 border-amber-500/30',
        borderClass: 'border-amber-300/70 bg-[#fffdf7]',
      }
    case 'failed':
      return {
        label: t('workspace.proposal.statusFailed', language),
        badgeClass: 'bg-nofx-danger/12 text-nofx-danger border-nofx-danger/30',
        borderClass: 'border-nofx-danger/35 bg-[#fdf8f8]',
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

function riskMeta(
  risk: string | undefined,
  language: Language
): { label: string; className: string } | null {
  if (!risk) return null
  switch (risk.trim().toLowerCase()) {
    case 'high':
      return {
        label: t('workspace.proposal.riskHigh', language),
        className: 'border-nofx-danger/30 bg-nofx-danger/10 text-nofx-danger',
      }
    case 'low':
      return {
        label: t('workspace.proposal.riskLow', language),
        className:
          'border-nofx-success/30 bg-nofx-success/10 text-nofx-success',
      }
    case 'medium':
      return {
        label: t('workspace.proposal.riskMedium', language),
        className: 'border-amber-500/30 bg-amber-500/10 text-amber-800',
      }
    default:
      return {
        label: risk,
        className: 'border-[var(--line)] bg-[#f4f7fc] text-nofx-text-muted',
      }
  }
}

function isInFlightStopWarning(text: string): boolean {
  const normalized = text.toLowerCase()
  return (
    text.includes('无法撤回') ||
    text.includes('送达交易所') ||
    normalized.includes('cannot be recalled')
  )
}

function optionButtonClass(option: ProposalOption): string {
  if (option.style === 'danger') {
    return 'border-nofx-danger bg-nofx-danger text-white hover:bg-[#be352c] focus-visible:ring-nofx-danger'
  }
  if (option.style === 'primary' || option.key === 'confirm') {
    return 'border-[#295be8] bg-[#295be8] text-white hover:bg-[#204bc4] focus-visible:ring-[#295be8]'
  }
  return 'border-[var(--line)] bg-white text-nofx-text-main hover:bg-[#f4f7fc] focus-visible:ring-[#295be8]'
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function readResultSummaryRows(
  proposal: MessageActionProposal,
  language: Language
): Array<{ label: string; value: string; mono?: boolean }> {
  const rows: Array<{ label: string; value: string; mono?: boolean }> = []
  const payload = proposal.resultPayload
  if (proposal.operationId) {
    rows.push({
      label: t('workspace.proposal.resultOperationId', language),
      value: proposal.operationId,
      mono: true,
    })
  }
  if (proposal.stage) {
    rows.push({
      label: t('workspace.proposal.resultStage', language),
      value: proposal.stage,
      mono: true,
    })
  }
  if (payload && typeof payload.order_id === 'string' && payload.order_id) {
    rows.push({
      label: t('workspace.proposal.resultOrderId', language),
      value: payload.order_id,
      mono: true,
    })
  }
  if (payload && isRecord(payload.protection)) {
    const status =
      typeof payload.protection.status === 'string'
        ? payload.protection.status
        : ''
    const valid =
      typeof payload.protection.coverage_valid === 'boolean'
        ? payload.protection.coverage_valid
          ? t('workspace.proposal.resultYes', language)
          : t('workspace.proposal.resultNo', language)
        : ''
    if (status || valid) {
      rows.push({
        label: t('workspace.proposal.resultProtection', language),
        value: [status, valid].filter(Boolean).join(' · '),
        mono: true,
      })
    }
  }
  if (payload && isRecord(payload.verification)) {
    const checked = payload.verification.checked === true
    const resent = payload.verification.resent === true
    const parts = [
      checked
        ? `${t('workspace.proposal.resultYes', language)}`
        : `${t('workspace.proposal.resultNo', language)}`,
    ]
    if (typeof payload.verification.resent === 'boolean') {
      parts.push(`resent=${resent ? 'true' : 'false'}`)
    }
    rows.push({
      label: t('workspace.proposal.resultVerification', language),
      value: parts.join(' · '),
      mono: true,
    })
  }
  if (payload && isRecord(payload.remaining)) {
    const qty = payload.remaining.remaining_quantity
    if (typeof qty === 'number' || typeof qty === 'string') {
      rows.push({
        label: t('workspace.proposal.resultRemaining', language),
        value: String(qty),
        mono: true,
      })
    }
  }
  if (payload && isRecord(payload.emergency_close)) {
    const stage =
      typeof payload.emergency_close.stage === 'string'
        ? payload.emergency_close.stage
        : ''
    const orderId =
      typeof payload.emergency_close.order_id === 'string'
        ? payload.emergency_close.order_id
        : ''
    if (stage || orderId) {
      rows.push({
        label: t('workspace.proposal.resultEmergencyClose', language),
        value: [stage, orderId].filter(Boolean).join(' · '),
        mono: true,
      })
    }
  }
  return rows
}

function fallbackResolutionMessage(
  proposal: MessageActionProposal,
  language: Language
): string {
  if (proposal.invalidated) {
    return t('workspace.proposal.invalidatedFallback', language)
  }
  switch (proposal.status) {
    case 'executing':
      return t('workspace.proposal.executingFallback', language)
    case 'confirmed':
      return t('workspace.proposalConfirmedFallback', language)
    case 'expired':
      return t('workspace.proposalExpiredError', language)
    case 'superseded':
      return t('workspace.proposal.supersededFallback', language)
    case 'failed':
      return t('workspace.proposal.failedFallback', language)
    default:
      return t('workspace.proposalCancelledFallback', language)
  }
}

export function ActionProposalCard({
  proposal,
  focusContext,
  language,
  onResolve,
  onCheckStopOperation,
}: ActionProposalCardProps) {
  const [submittingKey, setSubmittingKey] = useState<string | null>(null)
  const submittingRef = useRef(false)
  // Capture mount-time focus once so switching traders never transfers an open card.
  const initialFocusTraderIdRef = useRef(focusContext.trader_id)

  const forkOption = useMemo(
    () => proposal.options.find((opt) => opt.key === 'fork_for_trader'),
    [proposal.options]
  )

  const isActionable =
    proposal.status === 'pending' &&
    !proposal.alreadyResolved &&
    !proposal.invalidated

  const needsForkTargetSelect =
    isActionable &&
    Boolean(forkOption) &&
    !forkOption?.target_trader_id &&
    proposal.affected_traders.length > 0

  const pinnedForkTraderId = useMemo(() => {
    if (proposal.affected_traders.length === 0) return ''
    if (
      proposal.boundTargetTraderId &&
      proposal.affected_traders.some(
        (tr) => tr.trader_id === proposal.boundTargetTraderId
      )
    ) {
      return proposal.boundTargetTraderId
    }
    if (
      forkOption?.target_trader_id &&
      proposal.affected_traders.some(
        (tr) => tr.trader_id === forkOption.target_trader_id
      )
    ) {
      return forkOption.target_trader_id
    }
    const mountedFocusId = initialFocusTraderIdRef.current
    if (
      mountedFocusId &&
      proposal.affected_traders.some((tr) => tr.trader_id === mountedFocusId)
    ) {
      return mountedFocusId
    }
    return proposal.affected_traders[0].trader_id
  }, [
    forkOption?.target_trader_id,
    proposal.affected_traders,
    proposal.boundTargetTraderId,
  ])

  const [selectedForkTraderId, setSelectedForkTraderId] =
    useState(pinnedForkTraderId)

  useEffect(() => {
    setSelectedForkTraderId((prev) => {
      if (
        prev &&
        proposal.affected_traders.some((tr) => tr.trader_id === prev)
      ) {
        return prev
      }
      return pinnedForkTraderId
    })
  }, [pinnedForkTraderId, proposal.affected_traders])

  const isStopPreview = proposal.action_kind === 'trader.stop' && isActionable
  const stopTargetTraderId =
    proposal.object_id || proposal.affected_traders[0]?.trader_id || ''
  const [stopContext, setStopContext] = useState<StopContextResponse | null>(
    null
  )
  const [stopContextFailed, setStopContextFailed] = useState(false)

  useEffect(() => {
    if (!isStopPreview || !stopTargetTraderId) {
      setStopContext(null)
      setStopContextFailed(false)
      return
    }
    let cancelled = false
    setStopContextFailed(false)
    void api
      .getStopContext(stopTargetTraderId, true)
      .then((data) => {
        if (cancelled) return
        if (data && typeof data === 'object') {
          setStopContext(data)
        }
      })
      .catch(() => {
        if (cancelled) return
        setStopContext(null)
        setStopContextFailed(true)
      })
    return () => {
      cancelled = true
    }
  }, [isStopPreview, stopTargetTraderId])

  const duplicateTraderNames = useMemo(() => {
    const counts = new Map<string, number>()
    for (const tr of proposal.affected_traders) {
      if (!tr.trader_name) continue
      counts.set(tr.trader_name, (counts.get(tr.trader_name) ?? 0) + 1)
    }
    return new Set(
      [...counts.entries()]
        .filter(([, count]) => count > 1)
        .map(([name]) => name)
    )
  }, [proposal.affected_traders])

  const formatTraderLabel = (tr: ProposalAffectedTrader) =>
    tr.trader_name
      ? duplicateTraderNames.has(tr.trader_name)
        ? `${tr.trader_name} · ${tr.trader_id}`
        : tr.trader_name
      : tr.trader_id

  const traderStateLabel = (tr: ProposalAffectedTrader) => {
    switch (tr.runtime_status) {
      case 'recovering':
        return t('workspace.overview.statusRecovering', language)
      case 'restricted':
        return t('workspace.overview.statusRestricted', language)
      case 'failed':
        return t('workspace.overview.statusFailed', language)
      case 'running':
        return t('running', language)
      case 'stopped':
        return t('stopped', language)
      default:
        return isTraderActive(tr)
          ? t('running', language)
          : t('stopped', language)
    }
  }

  const forkTraderOptions = useMemo<SelectOption[]>(
    () =>
      proposal.affected_traders.map((tr) => ({
        value: tr.trader_id,
        label: formatTraderLabel(tr),
        description: traderStateLabel(tr),
      })),
    [duplicateTraderNames, language, proposal.affected_traders]
  )

  const boundTargetLabel = useMemo(() => {
    if (needsForkTargetSelect && selectedForkTraderId) {
      const match = proposal.affected_traders.find(
        (tr) => tr.trader_id === selectedForkTraderId
      )
      return match ? formatTraderLabel(match) : selectedForkTraderId
    }
    if (proposal.action_kind.startsWith('trader.') && stopTargetTraderId) {
      const match = proposal.affected_traders.find(
        (tr) => tr.trader_id === stopTargetTraderId
      )
      return match?.trader_name || stopTargetTraderId
    }
    return ''
  }, [
    duplicateTraderNames,
    needsForkTargetSelect,
    proposal.action_kind,
    proposal.affected_traders,
    selectedForkTraderId,
    stopTargetTraderId,
  ])

  const hasLargeOrderOption = proposal.options.some(
    (opt) => opt.key === 'confirm_large'
  )

  const visibleWarnings = useMemo(() => {
    const raw = proposal.warnings ?? []
    if (proposal.action_kind !== 'trader.stop') return raw
    return raw.filter((warning) => !isInFlightStopWarning(warning))
  }, [proposal.action_kind, proposal.warnings])

  const baseResolvedMessage =
    proposal.resolutionMessage || fallbackResolutionMessage(proposal, language)
  const needsReproposeHint =
    !proposal.invalidated &&
    (proposal.errorCode === 'PROPOSAL_ALREADY_RESOLVED' ||
      proposal.errorCode === 'PROPOSAL_EXPIRED' ||
      proposal.errorCode === 'PROPOSAL_STALE' ||
      proposal.errorCode === 'PROPOSAL_NOT_FOUND' ||
      proposal.status === 'expired' ||
      proposal.status === 'superseded' ||
      proposal.alreadyResolved === true) &&
    !baseResolvedMessage.includes('NOFXi')
  const resolvedMessage = needsReproposeHint
    ? `${baseResolvedMessage} ${t('workspace.proposal.reproposeHint', language)}`
    : baseResolvedMessage

  const visibleResolutionWarnings = useMemo(() => {
    const raw = proposal.resolutionWarnings ?? []
    const normalizedMsg = resolvedMessage.trim()
    return raw.filter((warning) => {
      const trimmed = warning.trim()
      if (!trimmed) return false
      if (normalizedMsg.includes(trimmed)) return false
      if (
        proposal.stopOutcomeKind &&
        isInFlightStopWarning(trimmed) &&
        isInFlightStopWarning(normalizedMsg)
      ) {
        return false
      }
      return true
    })
  }, [proposal.resolutionWarnings, proposal.stopOutcomeKind, resolvedMessage])

  const resultRows = useMemo(
    () => readResultSummaryRows(proposal, language),
    [language, proposal]
  )

  const meta = statusMeta(proposal, language)
  const risk = riskMeta(proposal.risk, language)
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
      className={`mt-2.5 min-w-0 max-w-full overflow-hidden rounded-xl border p-3 text-xs shadow-2xs ${meta.borderClass}`}
    >
      <div className="flex min-w-0 items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="break-all font-mono text-[10px] uppercase tracking-wide text-nofx-text-muted">
              {proposal.action_kind}
            </span>
            {risk && (
              <span
                className={`rounded-full border px-1.5 py-0.5 text-[10px] font-semibold ${risk.className}`}
              >
                {t('workspace.proposal.riskLabel', language)}: {risk.label}
              </span>
            )}
            {hasLargeOrderOption && (
              <span className="rounded-full border border-nofx-danger/30 bg-nofx-danger/10 px-1.5 py-0.5 text-[10px] font-semibold text-nofx-danger">
                {t('workspace.proposal.largeOrderBadge', language)}
              </span>
            )}
          </div>
          <div className="mt-0.5 break-words text-[13px] font-semibold leading-snug text-nofx-text-main">
            {proposal.title}
          </div>
        </div>
        <span
          className={`shrink-0 whitespace-nowrap rounded-full border px-2 py-0.5 text-[10px] font-semibold ${meta.badgeClass}`}
        >
          {meta.label}
        </span>
      </div>

      {boundTargetLabel && (
        <div className="mt-1 break-all text-[10.5px] font-medium text-nofx-text-muted">
          {t('workspace.proposal.boundTargetLabel', language, {
            target: boundTargetLabel,
          })}
        </div>
      )}

      {proposal.summary && (
        <p className="mt-1.5 break-words text-xs leading-relaxed text-nofx-text-muted">
          {proposal.summary}
        </p>
      )}

      {proposal.data_reliability && (
        <div className="mt-1.5 break-words rounded-md border border-[var(--line)] bg-[#f8fafd] px-2 py-1 text-[10.5px] text-nofx-text-muted">
          <span className="font-semibold text-nofx-text-main">
            {t('workspace.proposal.reliabilityLabel', language)}:{' '}
          </span>
          {proposal.data_reliability}
        </div>
      )}

      {proposal.diff.length > 0 && (
        <div className="mt-2.5 min-w-0 rounded-lg border border-[var(--line)] bg-[#f8fafd] p-2">
          <div className="mb-1.5 text-[10px] font-semibold uppercase tracking-wide text-nofx-text-muted">
            {t('workspace.proposalDiffTitle', language)}
          </div>
          <div className="space-y-1.5">
            {proposal.diff.map((item, idx) => (
              <div
                key={`${item.field}-${idx}`}
                className="min-w-0 rounded-md bg-white px-2 py-1.5 text-[11px]"
              >
                <div className="break-words font-medium text-nofx-text-main">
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
        <div className="mt-2.5 min-w-0">
          <div className="mb-1 text-[10px] font-semibold uppercase tracking-wide text-nofx-text-muted">
            {t('workspace.proposalAffectedTraders', language)}
          </div>
          <div className="flex flex-wrap gap-1.5">
            {proposal.affected_traders.map((tr) => {
              const active = isTraderActive(tr)
              return (
                <span
                  key={tr.trader_id}
                  className="inline-flex max-w-full min-w-0 items-center gap-1 rounded-md border border-[var(--line)] bg-white px-2 py-0.5 text-[11px] font-medium text-nofx-text-main"
                >
                  <span
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${
                      tr.runtime_status === 'recovering'
                        ? 'bg-sky-600'
                        : tr.runtime_status === 'restricted'
                          ? 'bg-amber-600'
                          : tr.runtime_status === 'failed'
                            ? 'bg-nofx-danger'
                            : active
                              ? 'bg-nofx-success'
                              : 'bg-nofx-text-muted/50'
                    }`}
                  />
                  <span className="min-w-0 break-all">
                    {formatTraderLabel(tr)}
                  </span>
                  <span className="shrink-0 text-[10px] text-nofx-text-muted">
                    ({traderStateLabel(tr)})
                  </span>
                </span>
              )
            })}
          </div>
        </div>
      )}

      {isStopPreview && (
        <div className="mt-2.5" data-testid="proposal-stop-preview">
          <StopPreviewList
            context={stopContext}
            contextLoadFailed={stopContextFailed}
            language={language}
            compact
          />
        </div>
      )}

      {visibleWarnings.length > 0 && (
        <div className="mt-2.5 space-y-1 rounded-lg border border-amber-200 bg-amber-50/80 p-2 text-[11px] text-amber-900">
          {visibleWarnings.map((warning, idx) => (
            <div
              key={idx}
              className="flex min-w-0 items-start gap-1.5 leading-snug"
            >
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600" />
              <span className="min-w-0 break-words">{warning}</span>
            </div>
          ))}
        </div>
      )}

      {needsForkTargetSelect && (
        <div className="mt-2.5 min-w-0 space-y-1">
          <div className="break-words text-[11px] font-medium text-nofx-text-main">
            {t('workspace.proposalForkTargetLabel', language)}
          </div>
          <Combobox
            value={selectedForkTraderId}
            onValueChange={setSelectedForkTraderId}
            options={forkTraderOptions}
            size="sm"
            disabled={submittingKey !== null}
            placeholder={t('workspace.proposalForkTargetPlaceholder', language)}
            searchPlaceholder={
              language === 'zh' ? '搜索交易员…' : 'Search traders…'
            }
            emptyText={
              language === 'zh' ? '无匹配交易员' : 'No matching traders'
            }
            aria-label={t('workspace.proposalForkTargetLabel', language)}
            data-testid={`proposal-fork-target-${proposal.proposal_id}`}
            className="w-full"
          />
        </div>
      )}

      {proposal.errorMessage && (
        <div
          role="alert"
          className="mt-2.5 flex min-w-0 items-start gap-1.5 rounded-lg border border-nofx-danger/30 bg-nofx-danger/8 p-2 text-[11px] text-nofx-danger"
        >
          <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <span className="min-w-0 break-words">{proposal.errorMessage}</span>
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
                className={`max-w-full rounded-lg border px-2.5 py-1.5 text-left text-xs font-semibold transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50 ${optionButtonClass(option)}`}
              >
                <span className="block break-words">
                  {submittingKey === option.key
                    ? t('workspace.proposalSubmitting', language)
                    : option.label}
                </span>
                {option.description && (
                  <span
                    className={`mt-0.5 block break-words text-[10.5px] font-normal leading-snug ${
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
            <div className="flex min-w-0 items-center gap-1 text-[10px] text-nofx-text-muted">
              <Clock className="h-3 w-3 shrink-0" />
              <span className="break-words">
                {t('workspace.proposalExpiresAt', language, {
                  time: expiryLabel,
                })}
              </span>
            </div>
          )}
        </div>
      ) : (
        <div className="mt-2.5 space-y-1.5 border-t border-[var(--line)] pt-2">
          <div className="flex min-w-0 items-start gap-1.5 text-[11px] font-medium text-nofx-text-main">
            {proposal.status === 'confirmed' &&
            proposal.stopOutcomeKind !== 'error' ? (
              proposal.stopOutcomeKind === 'warning' ? (
                <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600" />
              ) : (
                <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-nofx-success" />
              )
            ) : proposal.status === 'executing' ? (
              <RefreshCw className="mt-0.5 h-3.5 w-3.5 shrink-0 animate-spin text-[#295be8]" />
            ) : proposal.status === 'expired' ||
              proposal.status === 'superseded' ? (
              <Clock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600" />
            ) : (
              <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-nofx-text-muted" />
            )}
            <div className="min-w-0 flex-1 space-y-1">
              <span className="block break-words">{resolvedMessage}</span>
              {proposal.alreadyProcessed && (
                <span className="inline-block rounded-full border border-[var(--line)] bg-[#eef2f8] px-1.5 py-0.5 text-[10px] font-medium text-nofx-text-muted">
                  {t('workspace.proposal.alreadyProcessedBadge', language)}
                </span>
              )}
            </div>
          </div>

          {resultRows.length > 0 && (
            <div className="rounded-lg border border-[var(--line)] bg-[#f8fafd] p-2 text-[10.5px]">
              <div className="mb-1 font-semibold text-nofx-text-main">
                {t('workspace.proposal.resultTitle', language)}
              </div>
              <dl className="space-y-0.5">
                {resultRows.map((row) => (
                  <div
                    key={row.label}
                    className="flex min-w-0 flex-wrap items-baseline justify-between gap-x-2"
                  >
                    <dt className="text-nofx-text-muted">{row.label}</dt>
                    <dd
                      className={`min-w-0 break-all text-nofx-text-main ${row.mono ? 'font-mono' : ''}`}
                    >
                      {row.value}
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
          )}

          {proposal.stopPolling && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-[10.5px] text-amber-800">
              <span className="break-words">
                {t('workspace.proposal.resultPolling', language)}
              </span>
              {onCheckStopOperation && (
                <button
                  type="button"
                  onClick={() => onCheckStopOperation(proposal)}
                  className="inline-flex shrink-0 items-center gap-1 rounded-md border border-amber-400/50 bg-white px-2 py-0.5 text-[10.5px] font-semibold text-amber-900 hover:bg-amber-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 focus-visible:ring-offset-1"
                >
                  <RefreshCw className="h-3 w-3" />
                  {t('workspace.proposal.resultCheckNow', language)}
                </button>
              )}
            </div>
          )}

          {visibleResolutionWarnings.length > 0 && (
            <div className="space-y-1 rounded-lg border border-amber-200 bg-amber-50/90 p-2 text-[11px] text-amber-900">
              {visibleResolutionWarnings.map((warning, idx) => (
                <div
                  key={idx}
                  className="flex min-w-0 items-start gap-1.5 leading-snug"
                >
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600" />
                  <span className="min-w-0 break-words">{warning}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  )
}

export function AccountClarificationCard({
  clarification,
  language,
}: {
  clarification: ManualAccountClarification
  language: Language
}) {
  return (
    <div
      data-testid="account-clarification-card"
      className="mt-2.5 min-w-0 max-w-full overflow-hidden rounded-xl border border-amber-300/70 bg-[#fffdf7] p-3 text-xs"
    >
      <div className="flex min-w-0 items-center gap-1.5 font-semibold text-amber-900">
        <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-600" />
        <span className="min-w-0 break-words">
          {t('workspace.proposal.accountClarificationTitle', language)}
        </span>
      </div>
      {clarification.message && (
        <p className="mt-1 break-words text-[11px] leading-relaxed text-amber-900/90">
          {clarification.message}
        </p>
      )}
      <ul className="mt-2 space-y-1.5">
        {clarification.accounts.map((acc) => (
          <li
            key={acc.exchange_id}
            className="flex min-w-0 flex-wrap items-center justify-between gap-1.5 rounded-lg border border-[var(--line)] bg-white px-2.5 py-1.5 text-[11px]"
          >
            <div className="min-w-0 flex-1">
              <div className="break-words font-semibold text-nofx-text-main">
                {acc.account_name || acc.name || acc.exchange_id}
              </div>
              <div className="break-all font-mono text-[10px] text-nofx-text-muted">
                {acc.exchange} · {acc.exchange_id}
              </div>
            </div>
            <span className="shrink-0 whitespace-nowrap rounded-full border border-[var(--line)] bg-[#f4f7fc] px-2 py-0.5 text-[10px] font-medium text-nofx-text-muted">
              {acc.testnet
                ? t('workspace.proposal.accountClarificationTestnet', language)
                : t('workspace.proposal.accountClarificationLive', language)}
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}
