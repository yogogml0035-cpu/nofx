import { useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  RefreshCw,
  ShieldAlert,
  TriangleAlert,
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
  ProposalWarning,
  StopContextResponse,
  WorkspaceFocusContext,
} from '../../types'
import { StopPreviewList } from '../trader/StopTraderDialog'
import { Card } from '@/components/ui/card'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox, type SelectOption } from '@/components/ui/select'
import {
  KNOWN_CARD_ACTION_KINDS,
  STATUS_LABEL_KEYS,
  buildCardOutcomeView,
  formatCardDiffFieldLabel,
  formatCardDiffValue,
  formatCardErrorReason,
  formatCardOptionDescription,
  formatCardOptionLabel,
  formatCardRuntimeLabel,
  formatCardTitle,
  formatCardWarning,
  isKnownProposalOptionKey,
  safeCardErrorCode,
  safeCardOperationId,
} from './proposalV2Labels'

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
  onRecheckProposal?: (proposal: MessageActionProposal) => void
}

const DRAFT_OCCUPANCY_CODES = new Set([
  'account_occupied_running',
  'account_occupied_opaque',
  'account_start_card_mutex',
])

const KNOWN_TRADE_ACTIONS = new Set([
  'open_long',
  'open_short',
  'close_long',
  'close_short',
  'close_all',
  'close_long_partial',
  'close_short_partial',
  'update_stop_loss',
  'update_take_profit',
  'set_trailing_stop',
  'cancel_trailing_stop',
])

const TRADE_META_FIELDS = new Set([
  'account',
  'action',
  'symbol',
  'risk_source',
  'protection_impact',
])

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function stableSerialize(value: unknown): string {
  if (Array.isArray(value)) {
    return `[${value.map(stableSerialize).join(',')}]`
  }
  if (isRecord(value)) {
    return `{${Object.keys(value)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${stableSerialize(value[k])}`)
      .join(',')}}`
  }
  return JSON.stringify(value) ?? 'null'
}

function warningKey(w: ProposalWarning): string {
  return `${w.code.trim()}|${stableSerialize(w.params ?? {})}`
}

function isPositiveFiniteText(value: string | undefined): boolean {
  const text = (value || '').trim()
  if (!text) return false
  const n = Number(text)
  return Number.isFinite(n) && n > 0
}

function hasMissingTradeInfo(
  actionKind: string,
  diff: MessageActionProposal['diff']
): boolean {
  if (actionKind !== 'trade.execute') return false
  const actionRow = diff.find((d) => d.field === 'action')
  const actionCode = (actionRow?.after || '').trim()
  if (!actionRow || !KNOWN_TRADE_ACTIONS.has(actionCode)) return true
  if (actionCode === 'update_stop_loss' || actionCode === 'update_take_profit') {
    return !isPositiveFiniteText(
      diff.find((d) => d.field === 'target_price')?.after
    )
  }
  if (actionCode.startsWith('open_')) {
    return !(
      isPositiveFiniteText(diff.find((d) => d.field === 'quantity')?.after) ||
      isPositiveFiniteText(diff.find((d) => d.field === 'notional')?.after)
    )
  }
  return !diff.some(
    (d) =>
      !TRADE_META_FIELDS.has(d.field) && isPositiveFiniteText(d.after)
  )
}

function OutcomeIcon({
  tone,
  executing,
}: {
  tone: 'success' | 'warning' | 'error' | 'info'
  executing: boolean
}) {
  if (executing) {
    return (
      <RefreshCw
        className="mt-0.5 h-3.5 w-3.5 shrink-0 animate-spin text-primary"
        aria-hidden="true"
      />
    )
  }
  if (tone === 'warning') {
    return (
      <TriangleAlert
        className="mt-0.5 h-3.5 w-3.5 shrink-0 text-foreground"
        aria-hidden="true"
      />
    )
  }
  if (tone === 'error') {
    return (
      <XCircle
        className="mt-0.5 h-3.5 w-3.5 shrink-0 text-foreground"
        aria-hidden="true"
      />
    )
  }
  if (tone === 'success') {
    return (
      <CheckCircle2
        className="mt-0.5 h-3.5 w-3.5 shrink-0 text-foreground"
        aria-hidden="true"
      />
    )
  }
  return (
    <Clock
      className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground"
      aria-hidden="true"
    />
  )
}

export function ActionProposalCard({
  proposal,
  focusContext,
  language,
  onResolve,
  onCheckStopOperation,
  onRecheckProposal,
}: ActionProposalCardProps) {
  const [submittingKey, setSubmittingKey] = useState<string | null>(null)
  const submittingRef = useRef(false)
  const initialFocusTraderIdRef = useRef(focusContext?.trader_id)
  const [detailsOpen, setDetailsOpen] = useState(false)
  const [nowMs, setNowMs] = useState(() => Date.now())

  const diffItems = useMemo(
    () => (Array.isArray(proposal.diff) ? proposal.diff : []),
    [proposal.diff]
  )
  const options = useMemo(
    () => (Array.isArray(proposal.options) ? proposal.options : []),
    [proposal.options]
  )
  const uniqueAffected = useMemo(() => {
    const seen = new Set<string>()
    const out: ProposalAffectedTrader[] = []
    for (const tr of Array.isArray(proposal.affected_traders)
      ? proposal.affected_traders
      : []) {
      if (!tr) continue
      const key = tr.trader_id || `name:${tr.trader_name || ''}`
      if (seen.has(key)) continue
      seen.add(key)
      out.push(tr)
    }
    return out
  }, [proposal.affected_traders])

  const expiresAtMs = useMemo(() => {
    const ms = Date.parse(proposal.expires_at || '')
    return Number.isFinite(ms) ? ms : undefined
  }, [proposal.expires_at])

  const targetOk =
    typeof proposal.target_name === 'string' &&
    proposal.target_name.trim().length > 0
  const knownActionKind = KNOWN_CARD_ACTION_KINDS.has(proposal.action_kind)
  const actionableOptions = useMemo(
    () => options.filter((opt) => isKnownProposalOptionKey(opt.key)),
    [options]
  )
  const hasKnownConfirmOption = actionableOptions.some(
    (opt) => opt.key !== 'cancel'
  )
  const isMissingRequiredInfo =
    !targetOk ||
    !knownActionKind ||
    !hasKnownConfirmOption ||
    hasMissingTradeInfo(proposal.action_kind, diffItems)

  const isPendingCard =
    proposal.status === 'pending' &&
    !proposal.alreadyResolved &&
    !proposal.invalidated
  const showActiveCountdown =
    isPendingCard &&
    !proposal.reconcileRequired &&
    !isMissingRequiredInfo &&
    expiresAtMs !== undefined

  useEffect(() => {
    if (!showActiveCountdown) return
    setNowMs(Date.now())
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [showActiveCountdown, expiresAtMs])

  const remainingSec =
    expiresAtMs !== undefined
      ? Math.max(0, Math.ceil((expiresAtMs - nowMs) / 1000))
      : 0
  const isExpiredNow = expiresAtMs !== undefined && nowMs >= expiresAtMs
  const canSubmit =
    showActiveCountdown && !isExpiredNow && remainingSec > 0

  const forkOption = actionableOptions.find(
    (opt) => opt.key === 'fork_for_trader'
  )
  const showForkPicker =
    isPendingCard &&
    !proposal.reconcileRequired &&
    !isMissingRequiredInfo &&
    !isExpiredNow &&
    Boolean(forkOption) &&
    !forkOption?.target_trader_id &&
    uniqueAffected.length > 0

  const pinnedForkTraderId = useMemo(() => {
    if (uniqueAffected.length === 0) return ''
    if (
      proposal.boundTargetTraderId &&
      uniqueAffected.some((tr) => tr.trader_id === proposal.boundTargetTraderId)
    ) {
      return proposal.boundTargetTraderId
    }
    if (
      forkOption?.target_trader_id &&
      uniqueAffected.some((tr) => tr.trader_id === forkOption.target_trader_id)
    ) {
      return forkOption.target_trader_id
    }
    const mountedFocusId = initialFocusTraderIdRef.current
    if (
      mountedFocusId &&
      uniqueAffected.some((tr) => tr.trader_id === mountedFocusId)
    ) {
      return mountedFocusId
    }
    return ''
  }, [forkOption?.target_trader_id, uniqueAffected, proposal.boundTargetTraderId])

  const [selectedForkTraderId, setSelectedForkTraderId] =
    useState(pinnedForkTraderId)

  useEffect(() => {
    setSelectedForkTraderId((prev) => {
      if (prev && uniqueAffected.some((tr) => tr.trader_id === prev)) {
        return prev
      }
      return pinnedForkTraderId
    })
  }, [pinnedForkTraderId, uniqueAffected])

  const isStopPreview =
    isPendingCard &&
    !proposal.reconcileRequired &&
    proposal.action_kind === 'trader.stop'
  const stopTargetTraderId =
    proposal.object_id || uniqueAffected[0]?.trader_id || ''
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
        if (data && typeof data === 'object') setStopContext(data)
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

  const traderStateLabel = (tr: ProposalAffectedTrader) =>
    formatCardRuntimeLabel(tr.runtime_status, isTraderActive(tr), language)

  const duplicateTraderNames = useMemo(() => {
    const counts = new Map<string, number>()
    for (const tr of uniqueAffected) {
      const name = (tr.trader_name || '').trim()
      if (!name) continue
      counts.set(name, (counts.get(name) ?? 0) + 1)
    }
    return new Set(
      [...counts.entries()]
        .filter(([, count]) => count > 1)
        .map(([name]) => name)
    )
  }, [uniqueAffected])

  const traderAccountLabel = (tr: ProposalAffectedTrader) => {
    const entry = proposal.account_contexts?.[tr.trader_id]
    return entry && typeof entry.account_label === 'string'
      ? entry.account_label.trim()
      : ''
  }

  const formatForkTargetName = (tr: ProposalAffectedTrader) => {
    const rawName = (tr.trader_name || '').trim()
    const name = rawName || t('copilotUi.card.unnamedTrader', language)
    const accountLabel = traderAccountLabel(tr)
    return duplicateTraderNames.has(rawName) && accountLabel
      ? `${name} · ${accountLabel}`
      : name
  }

  const formatTraderLabel = (tr: ProposalAffectedTrader) => {
    const name = (tr.trader_name || '').trim()
    if (!name) return t('copilotUi.card.unnamedTrader', language)
    return duplicateTraderNames.has(name)
      ? `${formatForkTargetName(tr)} · ${traderStateLabel(tr)}`
      : name
  }

  const forkTraderOptions = useMemo<SelectOption[]>(
    () =>
      uniqueAffected.map((tr) => {
        const isDup = duplicateTraderNames.has(
          (tr.trader_name || '').trim()
        )
        return {
          value: tr.trader_id,
          label: formatTraderLabel(tr),
          description: isDup ? undefined : traderStateLabel(tr),
        }
      }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [duplicateTraderNames, language, proposal.account_contexts, uniqueAffected]
  )

  const hasDuplicateLabels =
    new Set(forkTraderOptions.map((opt) => opt.label)).size <
    forkTraderOptions.length

  const selectedForkTraderName = useMemo(() => {
    const match = uniqueAffected.find(
      (tr) => tr.trader_id === selectedForkTraderId
    )
    return match ? formatForkTargetName(match) : undefined
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    uniqueAffected,
    selectedForkTraderId,
    duplicateTraderNames,
    language,
    proposal.account_contexts,
  ])

  const errorCodeForReason =
    typeof proposal.errorCode === 'string'
      ? proposal.errorCode.trim()
      : proposal.status === 'failed' && typeof proposal.code === 'string'
        ? proposal.code.trim()
        : ''
  const showReasonAlert =
    proposal.status === 'failed' ||
    Boolean(proposal.errorCode) ||
    Boolean(proposal.reconcileRequired)

  const visibleWarnings = useMemo(() => {
    const raw = [
      ...(Array.isArray(proposal.warnings) ? proposal.warnings : []),
      ...(proposal.status !== 'pending' &&
      Array.isArray(proposal.resolutionWarnings)
        ? proposal.resolutionWarnings
        : []),
    ]
    const seen = new Set<string>()
    const out: ProposalWarning[] = []
    for (const w of raw) {
      if (!w || typeof w.code !== 'string' || !w.code.trim()) continue
      const code = w.code.trim()
      if (
        proposal.action_kind === 'trader.stop' &&
        code === 'in_flight_order_stop'
      ) {
        continue
      }
      if (showReasonAlert && errorCodeForReason && code === errorCodeForReason) {
        continue
      }
      if (
        proposal.status !== 'pending' &&
        DRAFT_OCCUPANCY_CODES.has(code)
      ) {
        continue
      }
      const key = warningKey(w)
      if (seen.has(key)) continue
      seen.add(key)
      out.push({ ...w, code })
    }

    const hasPartialReplace = diffItems.some(
      (d) =>
        d.field === 'protection_impact' &&
        d.after === 'cancel_all_partial_and_replace_full'
    )
    if (
      hasPartialReplace &&
      !out.some((w) => w.code === 'protection_replace_full')
    ) {
      out.push({ code: 'protection_replace_full', params: {} })
    }
    return out
  }, [
    diffItems,
    errorCodeForReason,
    proposal.action_kind,
    proposal.resolutionWarnings,
    proposal.status,
    proposal.warnings,
    showReasonAlert,
  ])

  const renderedDiffItems = diffItems.filter(
    (item) =>
      !(
        item.field === 'protection_impact' &&
        item.after === 'cancel_all_partial_and_replace_full'
      )
  )

  const showAffected =
    uniqueAffected.length > 1 ||
    (uniqueAffected.length === 1 &&
      uniqueAffected[0].trader_id !== focusContext?.trader_id)

  const handleOptionClick = async (option: ProposalOption) => {
    if (!canSubmit || submittingRef.current) return
    if (option.key === 'fork_for_trader') {
      if (hasDuplicateLabels) return
      const target =
        option.target_trader_id || selectedForkTraderId || undefined
      if (!target) return
      submittingRef.current = true
      setSubmittingKey(option.key)
      try {
        await onResolve(proposal, option, target)
      } finally {
        submittingRef.current = false
        setSubmittingKey(null)
      }
      return
    }
    submittingRef.current = true
    setSubmittingKey(option.key)
    try {
      await onResolve(proposal, option, option.target_trader_id)
    } finally {
      submittingRef.current = false
      setSubmittingKey(null)
    }
  }

  const primaryOptionIndex = actionableOptions.findIndex(
    (opt) =>
      opt.key !== 'cancel' &&
      opt.key !== 'confirm_large' &&
      opt.style !== 'danger'
  )

  const hasLargeOrderOption = options.some(
    (opt) => opt.key === 'confirm_large'
  )

  const statusKey = proposal.invalidated
    ? 'invalidated'
    : proposal.alreadyResolved && proposal.status === 'pending'
      ? 'resolved'
      : STATUS_LABEL_KEYS[proposal.status]
        ? proposal.status
        : 'unknown'
  const statusLabel = t(STATUS_LABEL_KEYS[statusKey], language)

  const outcome = useMemo(
    () => buildCardOutcomeView(proposal, language),
    [language, proposal]
  )

  const accountContextItems = useMemo(() => {
    const ac = proposal.account_contexts
    if (!ac || typeof ac !== 'object') {
      return [] as Array<{ label: string; testnet: boolean }>
    }
    const ids: string[] = []
    const seenIds = new Set<string>()
    const pushId = (id: unknown) => {
      if (typeof id !== 'string') return
      const trimmed = id.trim()
      if (!trimmed || seenIds.has(trimmed)) return
      seenIds.add(trimmed)
      ids.push(trimmed)
    }
    for (const tr of uniqueAffected) pushId(tr.trader_id)
    pushId(proposal.object_id)
    const out: Array<{ label: string; testnet: boolean }> = []
    const seenLabels = new Set<string>()
    for (const id of ids) {
      const entry = ac[id]
      if (!entry || typeof entry !== 'object') continue
      const label =
        typeof entry.account_label === 'string'
          ? entry.account_label.trim()
          : ''
      if (!label) continue
      const testnet = entry.testnet === true
      const dedupeKey = `${label}|${testnet}`
      if (seenLabels.has(dedupeKey)) continue
      seenLabels.add(dedupeKey)
      out.push({ label, testnet })
    }
    return out
  }, [proposal.account_contexts, proposal.object_id, uniqueAffected])

  const safeCode =
    safeCardErrorCode(proposal.errorCode) ||
    safeCardErrorCode(proposal.code) ||
    safeCardErrorCode(proposal.result?.code) ||
    safeCardErrorCode(proposal.resultPayload?.code)
  const safeOperationId =
    safeCardOperationId(proposal.operationId) ||
    safeCardOperationId(proposal.result?.operation_id) ||
    safeCardOperationId(proposal.resultPayload?.operation_id)
  const hasError =
    proposal.status === 'failed' ||
    Boolean(safeCode) ||
    proposal.hasLocalError === true
  const showDetails = hasError && Boolean(safeCode || safeOperationId)

  const riskLevel = (proposal.risk || '').trim().toLowerCase()
  const showRisk = riskLevel === 'medium' || riskLevel === 'high'
  const countdownMinutes = Math.floor(remainingSec / 60)
  const countdownSeconds = remainingSec % 60
  const payloadStageRaw = (proposal.resultPayload ?? proposal.result)?.stage
  const currentStage =
    proposal.stage ||
    (typeof payloadStageRaw === 'string' ? payloadStageRaw : '')

  return (
    <Card
      data-testid={`action-proposal-card-${proposal.proposal_id}`}
      className="mt-2 min-w-0 max-w-full overflow-hidden rounded-lg border-border bg-card p-3 text-xs text-card-foreground shadow-sm"
    >
      <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 space-y-1">
          {(showRisk || hasLargeOrderOption) && (
            <div className="flex flex-wrap items-center gap-1.5">
              {showRisk && (
                <Badge
                  data-testid="proposal-risk-badge"
                  variant="outline"
                  className="border-border px-2 py-0 text-[11px] font-medium text-foreground"
                >
                  {riskLevel === 'high'
                    ? t('copilotUi.card.riskHigh', language)
                    : t('copilotUi.card.riskMedium', language)}
                </Badge>
              )}
              {hasLargeOrderOption && (
                <Badge
                  variant="secondary"
                  className="border-border px-2 py-0 text-[11px] font-medium text-foreground"
                >
                  {t('copilotUi.card.largeOrderBadge', language)}
                </Badge>
              )}
            </div>
          )}
          <div className="min-w-0 break-all text-[13px] font-semibold leading-snug text-foreground">
            {formatCardTitle(proposal, hasLargeOrderOption, language)}
          </div>
          {accountContextItems.length > 0 && (
            <div
              data-testid="proposal-account-context"
              className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] text-muted-foreground"
            >
              <span>
                {t('copilotUi.card.accountContext', language)}
                {' · '}
              </span>
              {accountContextItems.map((item, idx) => (
                <span
                  key={idx}
                  className="inline-flex min-w-0 flex-wrap items-center gap-1"
                >
                  {idx > 0 && <span aria-hidden="true">·</span>}
                  <span className="break-words text-foreground">
                    {item.label}
                  </span>
                  {item.testnet && (
                    <Badge
                      variant="outline"
                      className="border-border px-1.5 py-0 text-[11px] font-medium text-foreground"
                    >
                      {t('copilotUi.card.testnetBadge', language)}
                    </Badge>
                  )}
                </span>
              ))}
            </div>
          )}
        </div>
        <Badge
          data-testid="proposal-status-badge"
          variant={
            proposal.status === 'confirmed' && outcome.isProtectionOrVerifyPending
              ? 'outline'
              : 'secondary'
          }
          className="shrink-0 gap-1 whitespace-normal break-words border-border px-2 py-0.5 text-[11px] font-semibold text-foreground"
        >
          {proposal.status === 'executing' ? (
            <RefreshCw className="h-3 w-3 animate-spin" aria-hidden="true" />
          ) : proposal.status === 'confirmed' &&
            outcome.isProtectionOrVerifyPending ? (
            <TriangleAlert className="h-3 w-3" aria-hidden="true" />
          ) : proposal.status === 'confirmed' ? (
            <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
          ) : null}
          {statusLabel}
        </Badge>
      </div>

      {renderedDiffItems.length > 0 && (
        <div className="mt-2.5 min-w-0">
          <div className="mb-1 text-[11px] font-semibold text-muted-foreground">
            {t('copilotUi.card.diffTitle', language)}
          </div>
          <div className="space-y-1.5">
            {renderedDiffItems.map((item, idx) => (
              <div
                key={`${item.field}-${idx}`}
                className="min-w-0 rounded-md bg-muted px-2 py-1.5"
              >
                <div className="break-words text-[11px] font-medium text-foreground">
                  {formatCardDiffFieldLabel(item.field, language)}
                </div>
                <div className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-foreground">
                  <span className="min-w-0 break-all text-muted-foreground">
                    {formatCardDiffValue(
                      item.field,
                      item.before,
                      item.unit,
                      language
                    )}
                  </span>
                  <ArrowRight
                    className="h-3 w-3 shrink-0 text-muted-foreground"
                    aria-hidden="true"
                  />
                  <span className="min-w-0 break-all font-medium text-foreground">
                    {formatCardDiffValue(
                      item.field,
                      item.after,
                      item.unit,
                      language
                    )}
                  </span>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {showAffected && (
        <div
          data-testid="proposal-affected-traders"
          className="mt-2.5 min-w-0"
        >
          <div className="mb-1 text-[11px] font-semibold text-muted-foreground">
            {t('copilotUi.card.affectedTraders', language)}
          </div>
          <ul role="list" className="space-y-1">
            {uniqueAffected.map((tr, idx) => (
              <li
                role="listitem"
                key={`${tr.trader_id || tr.trader_name}-${idx}`}
                className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-xs"
              >
                <span className="min-w-0 break-all text-foreground">
                  {formatForkTargetName(tr)}
                </span>
                <span className="text-xs text-muted-foreground">
                  ({traderStateLabel(tr)})
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {isStopPreview && (
        <div className="mt-2.5 min-w-0" data-testid="proposal-stop-preview">
          <StopPreviewList
            context={stopContext}
            contextLoadFailed={stopContextFailed}
            language={language}
            compact
          />
        </div>
      )}

      {visibleWarnings.length > 0 && (
        <div
          data-testid="proposal-warnings"
          className="mt-2.5 min-w-0 rounded-lg border border-border bg-muted p-2 text-xs text-foreground"
        >
          <ul role="list" className="space-y-1.5">
            {visibleWarnings.map((warning) => (
              <li
                role="listitem"
                key={warningKey(warning)}
                className="flex min-w-0 items-start gap-1.5 leading-snug"
              >
                <TriangleAlert
                  className="mt-0.5 h-3.5 w-3.5 shrink-0 text-foreground"
                  aria-hidden="true"
                />
                <span className="min-w-0 break-words">
                  {formatCardWarning(warning, language)}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {showForkPicker && (
        <div className="mt-2.5 min-w-0 space-y-1">
          <div className="break-words text-xs font-medium text-foreground">
            {t('copilotUi.card.forkTargetLabel', language)}
          </div>
          <Combobox
            value={selectedForkTraderId}
            onValueChange={setSelectedForkTraderId}
            options={forkTraderOptions}
            size="sm"
            disabled={submittingKey !== null}
            placeholder={t('copilotUi.card.forkPlaceholder', language)}
            searchPlaceholder={t('copilotUi.card.forkSearch', language)}
            emptyText={t('copilotUi.card.forkEmpty', language)}
            aria-label={t('copilotUi.card.forkTargetLabel', language)}
            data-testid={`proposal-fork-target-${proposal.proposal_id}`}
            className="w-full border-input bg-card text-foreground"
          />
          {hasDuplicateLabels && (
            <p className="break-words text-[11px] text-muted-foreground">
              {t('copilotUi.card.sameNameHint', language)}
            </p>
          )}
        </div>
      )}

      {isPendingCard && proposal.reconcileRequired ? (
        <div className="mt-2.5 space-y-1.5">
          <div
            role="alert"
            className="flex min-w-0 items-start gap-1.5 rounded-lg border border-border bg-muted p-2 text-xs text-foreground"
          >
            <ShieldAlert
              className="mt-0.5 h-3.5 w-3.5 shrink-0 text-foreground"
              aria-hidden="true"
            />
            <span className="min-w-0 break-words">
              {formatCardErrorReason(proposal, language)}
            </span>
          </div>
          {proposal.recheckNotice === 'not_found' && (
            <p role="status" className="break-words text-xs text-foreground">
              {t('copilotUi.card.recheckStillUnverified', language)}
            </p>
          )}
          {proposal.recheckNotice === 'failed' && (
            <p role="status" className="break-words text-xs text-foreground">
              {t('copilotUi.card.recheckFailed', language)}
            </p>
          )}
          {onRecheckProposal && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              data-variant="outline"
              disabled={proposal.rechecking === true}
              aria-busy={proposal.rechecking === true}
              onClick={() => onRecheckProposal(proposal)}
              className="h-auto min-h-8 max-w-full whitespace-normal break-words border-input text-left text-foreground focus-visible:ring-2"
            >
              {proposal.rechecking
                ? t('copilotUi.card.rechecking', language)
                : t('copilotUi.card.recheck', language)}
            </Button>
          )}
        </div>
      ) : isPendingCard ? (
        canSubmit ? (
          <div className="mt-3 space-y-2.5">
            <div className="flex min-w-0 flex-col gap-2">
              {actionableOptions.map((option, index) => {
                const description = formatCardOptionDescription(
                  option,
                  uniqueAffected.length,
                  language
                )
                const variant:
                  | 'default'
                  | 'destructive'
                  | 'outline'
                  | 'secondary' =
                  option.key === 'cancel'
                    ? 'outline'
                    : option.key === 'confirm_large' ||
                        option.style === 'danger'
                      ? 'destructive'
                      : index === primaryOptionIndex
                        ? 'default'
                        : 'secondary'
                const forkTarget =
                  option.target_trader_id ||
                  selectedForkTraderId ||
                  undefined
                const disabled =
                  submittingKey !== null ||
                  (option.key === 'fork_for_trader' &&
                    (!forkTarget || hasDuplicateLabels))
                return (
                  <div key={option.key} className="min-w-0 space-y-0.5">
                    <Button
                      type="button"
                      size="sm"
                      variant={variant}
                      data-variant={variant}
                      disabled={disabled}
                      aria-busy={submittingKey === option.key || undefined}
                      onClick={() => void handleOptionClick(option)}
                      className="h-auto min-h-8 max-w-full whitespace-normal break-words text-left focus-visible:ring-2"
                    >
                      {submittingKey === option.key
                        ? t('copilotUi.card.submitting', language)
                        : formatCardOptionLabel(
                            option,
                            uniqueAffected.length,
                            selectedForkTraderName,
                            language
                          )}
                    </Button>
                    {description && (
                      <p className="break-words text-[11px] leading-snug text-muted-foreground">
                        {description}
                      </p>
                    )}
                  </div>
                )
              })}
            </div>
            {showActiveCountdown && (
              <div
                data-testid="proposal-countdown"
                className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
              >
                <Clock
                  className="h-3 w-3 shrink-0"
                  aria-hidden="true"
                />
                <span className="break-words">
                  {t('copilotUi.card.expiresIn', language, {
                    m: countdownMinutes,
                    s: countdownSeconds,
                  })}
                </span>
              </div>
            )}
          </div>
        ) : (
          <p className="mt-2.5 break-words text-xs text-foreground">
            {isExpiredNow
              ? t('copilotUi.card.expiredShort', language)
              : t('copilotUi.card.insufficientInfo', language)}
          </p>
        )
      ) : (
        <div
          data-testid="proposal-outcome-banner"
          data-tone={outcome.tone}
          role={outcome.role}
          className="mt-2.5 min-w-0 rounded-lg border border-border bg-muted p-2 text-xs text-foreground"
        >
          <div className="flex min-w-0 items-start gap-1.5">
            <OutcomeIcon
              tone={outcome.tone}
              executing={
                proposal.status === 'executing' ||
                currentStage === 'dispatching'
              }
            />
            <div className="min-w-0 flex-1 space-y-1">
              <div className="break-words font-semibold">{outcome.title}</div>
              {outcome.body && (
                <p className="break-words leading-snug">{outcome.body}</p>
              )}
            </div>
          </div>
          {outcome.facts.length > 0 && (
            <dl className="mt-2 space-y-1 border-t border-border pt-1.5">
              {outcome.facts.map((fact, idx) => (
                <div
                  key={`${fact.label}-${idx}`}
                  className="flex min-w-0 flex-wrap items-baseline justify-between gap-x-2 gap-y-0.5"
                >
                  <dt className="text-muted-foreground">{fact.label}</dt>
                  <dd className="min-w-0 break-all font-medium text-foreground">
                    {fact.value}
                  </dd>
                </div>
              ))}
            </dl>
          )}
          {proposal.alreadyProcessed && (
            <div className="mt-1.5">
              <span className="inline-block rounded-md border border-border bg-card px-1.5 py-0.5 text-[11px] text-foreground">
                {t('copilotUi.card.alreadyProcessed', language)}
              </span>
            </div>
          )}
          {proposal.status !== 'failed' &&
            proposal.stopPolling &&
            onCheckStopOperation && (
              <div className="mt-2 flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => onCheckStopOperation(proposal)}
                  className="h-auto min-h-8 whitespace-normal break-words border-input text-foreground"
                >
                  <RefreshCw className="h-3 w-3" aria-hidden="true" />
                  {t('copilotUi.card.checkNow', language)}
                </Button>
              </div>
            )}
        </div>
      )}

      {showDetails && (
        <Collapsible open={detailsOpen} onOpenChange={setDetailsOpen}>
          <div className="mt-2 flex justify-end">
            <CollapsibleTrigger asChild>
              <button
                type="button"
                className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
              >
                {detailsOpen ? (
                  <ChevronDown className="h-3 w-3" aria-hidden="true" />
                ) : (
                  <ChevronRight className="h-3 w-3" aria-hidden="true" />
                )}
                {t('copilotUi.card.details', language)}
              </button>
            </CollapsibleTrigger>
          </div>
          <CollapsibleContent>
            <dl className="mt-1 space-y-1 rounded-md bg-muted p-2 text-[11px] text-foreground">
              {safeCode && (
                <div className="flex min-w-0 flex-wrap items-baseline justify-between gap-2">
                  <dt className="text-muted-foreground">
                    {t('copilotUi.card.errorCodeLabel', language)}
                  </dt>
                  <dd className="min-w-0 break-all font-mono text-foreground">
                    {safeCode}
                  </dd>
                </div>
              )}
              {safeOperationId && (
                <div className="flex min-w-0 flex-wrap items-baseline justify-between gap-2">
                  <dt className="text-muted-foreground">
                    {t('copilotUi.card.operationIdLabel', language)}
                  </dt>
                  <dd className="min-w-0 break-all font-mono text-foreground">
                    {safeOperationId}
                  </dd>
                </div>
              )}
            </dl>
          </CollapsibleContent>
        </Collapsible>
      )}
    </Card>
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
    <Card
      data-testid="account-clarification-card"
      className="mt-2 min-w-0 max-w-full overflow-hidden rounded-lg border-border bg-card p-3 text-xs text-card-foreground shadow-sm"
    >
      <div className="flex min-w-0 items-center gap-1.5 font-semibold text-foreground">
        <ShieldAlert
          className="h-3.5 w-3.5 shrink-0 text-foreground"
          aria-hidden="true"
        />
        <span className="min-w-0 break-words">
          {t('copilotUi.card.accountClarifyTitle', language)}
        </span>
      </div>
      <p className="mt-1 break-words text-xs text-foreground">
        {t('copilotUi.card.accountClarifyHint', language)}
      </p>
      <ul role="list" className="mt-2">
        {clarification.accounts.map((acc, idx) => {
          const primary =
            (acc.account_name || '').trim() ||
            (acc.name || '').trim() ||
            (acc.exchange || '').trim() ||
            t('copilotUi.card.unnamedAccount', language)
          const secondary = [acc.name, acc.exchange]
            .map((s) => (s || '').trim())
            .filter(
              (s, i, arr) => s && s !== primary && arr.indexOf(s) === i
            )
            .join(' · ')
          return (
            <li
              role="listitem"
              key={`${acc.exchange_id || idx}`}
              className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-b border-border py-1.5 last:border-b-0"
            >
              <div className="min-w-0 flex-1">
                <div className="break-words font-semibold text-foreground">
                  {primary}
                </div>
                {secondary && (
                  <div className="break-words text-[11px] text-muted-foreground">
                    {secondary}
                  </div>
                )}
              </div>
              <Badge
                variant="secondary"
                className="border-border text-[11px] text-foreground"
              >
                {acc.testnet
                  ? t('copilotUi.card.values.testnet', language)
                  : t('copilotUi.card.values.live', language)}
              </Badge>
            </li>
          )
        })}
      </ul>
    </Card>
  )
}
