import { t, translations, type Language } from '../../i18n/translations'
import type {
  MessageActionProposal,
  ProposalOption,
  ProposalWarning,
} from '../../types'

type P2 = Record<string, unknown>

function p2Root(lang: Language): P2 {
  return (translations[lang] as unknown as { workspace: { proposalV2: P2 } })
    .workspace.proposalV2
}

function lookupGroup(
  lang: Language,
  group: string,
  key: string | undefined
): string | undefined {
  if (!key) return undefined
  const v = (p2Root(lang)[group] as Record<string, unknown> | undefined)?.[key]
  return typeof v === 'string' ? v : undefined
}

function lookupOptionText(
  lang: Language,
  sub: 'labels' | 'descriptions',
  key: string
): string | undefined {
  const opts = p2Root(lang).options as Record<string, unknown>
  const bucket = opts[sub] as Record<string, unknown> | undefined
  const v = bucket?.[key]
  return typeof v === 'string' ? v : undefined
}

function fill(template: string, params?: Record<string, string | number>): string {
  if (!params) return template
  let out = template
  for (const [k, v] of Object.entries(params)) {
    out = out.replace(`{${k}}`, String(v))
  }
  return out
}

function paramStr(
  params: Record<string, unknown> | undefined,
  key: string
): string {
  if (!params) return ''
  const v = params[key]
  if (typeof v === 'string') return v.trim()
  if (typeof v === 'number' && Number.isFinite(v)) return String(v)
  return ''
}

function paramBool(
  params: Record<string, unknown> | undefined,
  key: string
): boolean {
  return params?.[key] === true
}

function labelParam(v: unknown, language: Language): string | number {
  if (typeof v === 'string') return v
  if (typeof v === 'number' && Number.isFinite(v)) return v
  if (typeof v === 'boolean') {
    return v ? (language === 'zh' ? '是' : 'Yes') : (language === 'zh' ? '否' : 'No')
  }
  return ''
}

const ACTION_TITLE_KEYS: Record<string, string> = {
  'strategy.create': 'strategyCreate',
  'strategy.update': 'strategyUpdate',
  'strategy.delete': 'strategyDelete',
  'trader.create': 'traderCreate',
  'trader.update': 'traderUpdate',
  'trader.start': 'traderStart',
  'trader.stop': 'traderStop',
  'trader.delete': 'traderDelete',
  'trade.execute': 'tradeExecute',
}

function actionTitleKey(actionKind: string, large: boolean): string {
  if (actionKind === 'trade.execute' && large) return 'tradeExecuteLarge'
  return ACTION_TITLE_KEYS[actionKind] || 'generic'
}

export function formatProposalTitle(
  p: { action_kind: string; target_name?: string },
  large: boolean,
  language: Language
): string {
  const name = p.target_name?.trim() || (p2Root(language).notRecorded as string)
  const tpl =
    lookupGroup(language, 'titles', actionTitleKey(p.action_kind, large)) ||
    lookupGroup(language, 'titles', 'generic')!
  return fill(tpl, { name })
}

export function formatDiffFieldLabel(field: string, language: Language): string {
  const raw = (field || '').trim()
  const groups = p2Root(language).diffFields as P2
  const m = (groups.manual as Record<string, unknown>)[raw]
  if (typeof m === 'string') return m
  const lookup = raw.replace(/^ai_config\./, '').replace(/^grid_config\./, '')
  const st = (groups.strategy as Record<string, unknown>)[lookup]
  if (typeof st === 'string') return st
  return p2Root(language).unknownField as string
}

export function formatDiffValue(
  field: string,
  value: string,
  unit: string | undefined,
  language: Language
): string {
  let v = (value || '').trim()
  if (!v) return p2Root(language).notRecorded as string
  if (field === 'is_cross_margin') {
    if (v === 'true') v = 'cross'
    else if (v === 'false') v = 'isolated'
  }
  const translatePart = (part: string) =>
    lookupGroup(language, 'diffValues', part.trim()) ?? part
  let out = v.includes(' · ')
    ? v
        .split(' · ')
        .map((part) => translatePart(part))
        .join(' · ')
    : translatePart(v)
  const u = (unit || '').trim()
  if (u) out += u === 'min' && language === 'zh' ? ' 分钟' : ` ${u}`
  return out
}

export const KNOWN_PROPOSAL_OPTION_KEYS: ReadonlySet<string> = new Set([
  'confirm',
  'confirm_large',
  'apply_shared',
  'fork_for_trader',
  'cancel',
])

export function isKnownProposalOptionKey(key: string): boolean {
  return KNOWN_PROPOSAL_OPTION_KEYS.has(key)
}

export function formatProposalWarning(
  w: ProposalWarning,
  language: Language
): string {
  const code = typeof w?.code === 'string' ? w.code.trim() : ''
  const params = w?.params && typeof w.params === 'object' ? w.params : {}
  if (code === 'irreversible_delete') {
    const key =
      paramStr(params, 'kind') === 'trader'
        ? 'irreversible_delete_trader'
        : 'irreversible_delete_strategy'
    return lookupGroup(language, 'warnings', key)!
  }
  if (code === 'token_budget_notice') {
    const key =
      paramStr(params, 'basis') === 'observed'
        ? 'token_budget_notice_observed'
        : 'token_budget_notice'
    return lookupGroup(language, 'warnings', key)!
  }
  const tpl = lookupGroup(language, 'warnings', code)
  if (!tpl) return p2Root(language).unknownWarning as string
  switch (code) {
    case 'strategy_clamp_field':
      return fill(tpl, {
        field: formatDiffFieldLabel(paramStr(params, 'field'), language),
        before: labelParam(params.before, language),
        after: labelParam(params.after, language),
      })
    case 'account_occupied_running':
      return fill(tpl, { name: paramStr(params, 'occupant_name') })
    case 'account_start_card_mutex':
      return fill(tpl, { other: paramStr(params, 'other_trader_name') })
    case 'strategy_running_version_hold':
    case 'trader_running_reload':
      return fill(tpl, { name: paramStr(params, 'trader_name') })
    case 'large_order_review':
      return fill(tpl, { notional: paramStr(params, 'notional') })
    case 'manual_protection_tag':
      return fill(tpl, { tag: paramStr(params, 'tag') })
    case 'strategy_shared_scope':
      return fill(tpl, { count: labelParam(params.count ?? '', language) })
    case 'grid_cancel_scope': {
      const base = fill(tpl, { count: paramStr(params, 'count') })
      const rawIds = params.order_ids
      const ids = Array.isArray(rawIds)
        ? rawIds
            .filter((x): x is string => typeof x === 'string' && x.trim() !== '')
            .map((x) => x.trim())
            .join(', ')
        : ''
      return ids
        ? `${base}${language === 'zh' ? ' 订单：' : ' Orders: '}${ids}`
        : base
    }
    default:
      return tpl
  }
}

function renderReasonKey(
  rk: string,
  safeReason: string,
  language: Language
): string {
  if (!rk) return ''
  const base = lookupGroup(language, 'reasonKeys', rk)
  if (!base) return ''
  if (safeReason && (rk === 'not_sent' || rk === 'loss_at_stop_cap')) {
    return `${base} ${p2Root(language).reasonPrefixLabel}: ${safeReason}`
  }
  return base
}

export function formatProposalReason(
  code: string | undefined,
  params: Record<string, unknown> | undefined,
  language: Language
): string {
  const c = (code || '').trim()
  const p = params && typeof params === 'object' ? params : {}
  const safeReason = paramStr(p, 'safe_reason')

  if (c === 'ACCOUNT_BUSY') {
    const occ = paramStr(p, 'occupant_name')
    const busyKey = occ
      ? paramBool(p, 'with_positions')
        ? 'withPositionsNamed'
        : 'named'
      : 'generic'
    return fill(lookupGroup(language, 'busy', busyKey)!, { name: occ })
  }
  if (c === 'delivery_unconfirmed') {
    return lookupGroup(language, 'reasons', 'delivery_unconfirmed')!
  }

  const rk = renderReasonKey(paramStr(p, 'reason_key'), safeReason, language)
  if (rk) return rk

  const direct = lookupGroup(language, 'reasons', c)
  if (direct) return direct

  if (safeReason) return safeReason
  return p2Root(language).unknownError as string
}

const TRADE_STAGE_KEYS = new Set([
  'not_sent',
  'pending_verification',
  'close_incomplete',
  'protection_unverified',
  'protection_unprotected',
])

const TRADE_STAGE_RENDERED = new Set([
  'sent',
  'confirmed',
  'pending_verification',
  'close_incomplete',
  'protection_unverified',
  'protection_unprotected',
  'not_sent',
  'failed',
  'cancelled',
  'rejected',
  'dispatching',
  'prepared',
  'processing',
])

function isTradeStage(actionKind: string, stage: string): boolean {
  if (actionKind === 'trade.execute') return true
  return TRADE_STAGE_KEYS.has(stage)
}

function remainingQtyText(
  result: Record<string, unknown> | undefined
): string {
  if (!result) return ''
  const top = result.remaining_quantity
  if (typeof top === 'string' && top.trim()) return top.trim()
  if (typeof top === 'number' && Number.isFinite(top)) return String(top)
  const sub = result.remaining
  if (sub && typeof sub === 'object' && !Array.isArray(sub)) {
    const rq = (sub as Record<string, unknown>).remaining_quantity
    if (typeof rq === 'string' && rq.trim()) return rq.trim()
    if (typeof rq === 'number' && Number.isFinite(rq)) return String(rq)
  }
  return ''
}

export function formatTradeStageMessage(
  stage: string,
  params: Record<string, unknown> | undefined,
  result: Record<string, unknown> | undefined,
  language: Language
): string {
  const st = stage || 'processing'
  const base =
    lookupGroup(language, 'tradeStages', st) ||
    lookupGroup(language, 'tradeStages', 'processing')!
  const safeReason = paramStr(params, 'safe_reason')
  let msg = base
  if (safeReason && (st === 'not_sent' || st === 'failed')) {
    msg += ` ${p2Root(language).reasonPrefixLabel}: ${safeReason}`
  }
  if (st === 'close_incomplete') {
    const rq = remainingQtyText(result)
    if (rq) msg += ` ${p2Root(language).remainingSuffixLabel}: ${rq}`
  }
  return msg
}

export function formatStageLabel(
  stage: string | undefined,
  language: Language
): string {
  const s = (stage || '').trim()
  if (!s) return lookupGroup(language, 'stages', 'unknown')!
  return (
    lookupGroup(language, 'stages', s) ||
    lookupGroup(language, 'stages', 'unknown')!
  )
}

const REPROPOSE_CODES = new Set([
  'PROPOSAL_ALREADY_RESOLVED',
  'PROPOSAL_EXPIRED',
  'PROPOSAL_STALE',
  'PROPOSAL_NOT_FOUND',
  'PROPOSAL_INVALID_OPTION',
])

export function formatProposalCardReason(
  proposal: MessageActionProposal,
  language: Language
): string {
  const code =
    proposal.errorCode ||
    proposal.code ||
    (proposal.status === 'failed' ? 'PROPOSAL_EXECUTION_FAILED' : '')
  const params =
    (proposal.errorCode && proposal.reasonParams) || proposal.params || {}
  const payload = proposal.resultPayload ?? proposal.result
  const stage =
    proposal.stage ||
    (typeof payload?.stage === 'string' ? payload.stage : '')

  let text: string
  if (code === 'delivery_unconfirmed') {
    text = formatProposalReason(code, params, language)
  } else if (
    isTradeStage(proposal.action_kind, stage) &&
    !['ACCOUNT_BUSY', 'HANDOVER_REQUIRED'].includes(code)
  ) {
    text = formatTradeStageMessage(
      stage || 'failed',
      params,
      payload,
      language
    )
  } else {
    text = formatProposalReason(
      code || 'PROPOSAL_EXECUTION_FAILED',
      params,
      language
    )
  }

  if (REPROPOSE_CODES.has(code)) {
    text += ` ${t('workspace.proposal.reproposeHint', language)}`
  }
  return text
}

function protectionStatusLabel(
  status: string,
  language: Language
): string {
  if (!status) return ''
  if (status === 'verified' || status === 'protected') {
    return language === 'zh' ? '保护已核实' : 'Protection verified'
  }
  if (status === 'unverified' || status === 'pending') {
    return language === 'zh' ? '保护待核' : 'Protection unverified'
  }
  if (status === 'unprotected' || status === 'missing') {
    return language === 'zh' ? '保护不足' : 'Protection insufficient'
  }
  return language === 'zh' ? '保护状态已核对' : 'Protection checked'
}

export function formatProtectionStatusLabel(
  status: string,
  language: Language
): string {
  return protectionStatusLabel(status, language)
}

interface StopCounts {
  pending: number
  failed: number
  cancelled: number
  filled: number
}

function countCancelItems(
  result: Record<string, unknown> | undefined
): StopCounts {
  const counts: StopCounts = { pending: 0, failed: 0, cancelled: 0, filled: 0 }
  const items = result?.cancel_items
  if (!Array.isArray(items)) return counts
  for (const item of items) {
    if (!item || typeof item !== 'object') continue
    const st = String(
      (item as Record<string, unknown>).status || ''
    ).toLowerCase()
    if (st === 'pending' || st === 'cancel_pending' || st === 'unknown')
      counts.pending += 1
    else if (st === 'failed' || st === 'cancel_failed') counts.failed += 1
    else if (st === 'cancelled' || st === 'canceled') counts.cancelled += 1
    else if (st === 'filled') counts.filled += 1
  }
  return counts
}

function stopLikePayload(result: Record<string, unknown> | undefined): boolean {
  if (!result) return false
  return (
    Array.isArray(result.cancel_items) ||
    typeof result.already_stopped === 'boolean' ||
    (typeof result.status === 'string' &&
      ['succeeded', 'failed', 'pending', 'severe'].includes(result.status))
  )
}

function buildStopOutcomeText(
  proposal: MessageActionProposal,
  language: Language
): { text: string; includesInFlight: boolean } {
  const payload = proposal.resultPayload ?? proposal.result
  const params = proposal.params || proposal.reasonParams || {}
  const rawStage =
    proposal.stage ||
    (typeof payload?.stage === 'string' ? payload.stage : '')
  const rawStatus = typeof payload?.status === 'string' ? payload.status : ''
  const stopStatus = ['succeeded', 'failed', 'pending', 'severe'].includes(rawStage)
    ? rawStage
    : ['succeeded', 'failed', 'pending', 'severe'].includes(rawStatus)
      ? rawStatus
      : 'succeeded'
  const opId = proposal.operationId || ''
  const counts = countCancelItems(payload)
  const hasInFlightWarning =
    payload?.in_flight_cancel_risk === true ||
    Boolean(proposal.warnings?.some((w) => w.code === 'in_flight_order_stop')) ||
    Boolean(
      proposal.resolutionWarnings?.some((w) => w.code === 'in_flight_order_stop')
    )

  let base = ''
  if (proposal.status === 'cancelled') {
    base =
      language === 'zh'
        ? '已取消该操作，未执行任何修改，零撤单。'
        : 'Action cancelled. No changes were made and zero order cancellations were sent.'
  } else if (stopStatus === 'pending') {
    base = t('traders.stop.resultUnconfirmed', language, { opId: opId || '-' })
  } else if (stopStatus === 'severe') {
    base = t('traders.stop.resultSevere', language, { opId: opId || '-' })
  } else if (stopStatus === 'failed' || proposal.status === 'failed') {
    base = t('traders.stop.resultFailed', language, {
      reason: formatProposalReason(
        proposal.code || proposal.errorCode || 'PROPOSAL_EXECUTION_FAILED',
        params,
        language
      ),
    })
  } else if (counts.pending > 0) {
    const failedPart =
      counts.failed > 0
        ? t('traders.stop.resultCancelFailedPart', language, {
            failed: counts.failed,
          })
        : ''
    base = t('traders.stop.resultDecisionsStoppedWithCancelPending', language, {
      pending: counts.pending,
      failedPart,
      opId: opId || '-',
    })
  } else if (counts.failed > 0) {
    base = t('traders.stop.resultDecisionsStoppedWithCancelFailed', language, {
      failed: counts.failed,
      opId: opId || '-',
    })
  } else {
    base = payload?.already_stopped
      ? t('traders.stop.resultAlreadyStopped', language)
      : t('aiTradersToast.stopped', language)
    const cancelSummary =
      counts.cancelled > 0 || counts.filled > 0
        ? ` ${t('traders.stop.resultCancelSummary', language, {
            cancelled: counts.cancelled,
            filled: counts.filled,
          })}`
        : ''
    base += cancelSummary
  }

  if (hasInFlightWarning) {
    const inFlight = lookupGroup(language, 'warnings', 'in_flight_order_stop')!
    const tail = inFlight
      .replace(/^已停止。\s*/, '')
      .replace(/^Stopped\.\s*/, '')
    base = `${base}${language === 'zh' ? '' : ' '}${tail}`
  }
  return { text: base, includesInFlight: hasInFlightWarning }
}

export function buildProposalOutcome(
  proposal: MessageActionProposal,
  language: Language
): { text: string; includesInFlight: boolean } {
  if (proposal.invalidated) {
    return {
      text: t('workspace.proposal.invalidatedFallback', language),
      includesInFlight: false,
    }
  }

  const payload = proposal.resultPayload ?? proposal.result
  const params =
    (proposal.errorCode && proposal.reasonParams) || proposal.params || {}
  const stage =
    proposal.stage ||
    (typeof payload?.stage === 'string' ? payload.stage : '')
  const code = proposal.code || proposal.errorCode || ''

  if (
    (proposal.action_kind === 'trade.execute' || TRADE_STAGE_KEYS.has(stage)) &&
    proposal.status !== 'cancelled' &&
    proposal.status !== 'expired' &&
    stage &&
    TRADE_STAGE_RENDERED.has(stage) &&
    stage !== 'cancelled'
  ) {
    return {
      text: formatTradeStageMessage(stage, params, payload, language),
      includesInFlight: false,
    }
  }

  if (proposal.status === 'confirmed') {
    if (
      proposal.action_kind === 'trader.stop' ||
      proposal.stopOutcomeKind ||
      stopLikePayload(payload)
    ) {
      return buildStopOutcomeText(proposal, language)
    }
    const key = ACTION_TITLE_KEYS[proposal.action_kind] || 'generic'
    return {
      text:
        lookupGroup(language, 'confirmed', key) ||
        lookupGroup(language, 'confirmed', 'generic')!,
      includesInFlight: false,
    }
  }

  if (proposal.status === 'failed') {
    return {
      text: formatProposalCardReason(proposal, language),
      includesInFlight: false,
    }
  }
  if (proposal.status === 'cancelled') {
    return {
      text:
        language === 'zh'
          ? '已取消该操作，未执行任何修改，零撤单。'
          : 'Action cancelled. No changes were made and zero order cancellations were sent.',
      includesInFlight: false,
    }
  }
  if (proposal.status === 'executing') {
    return {
      text: t('workspace.proposal.executingFallback', language),
      includesInFlight: false,
    }
  }
  if (proposal.status === 'expired') {
    return {
      text: `${formatProposalReason('PROPOSAL_EXPIRED', {}, language)} ${t('workspace.proposal.reproposeHint', language)}`,
      includesInFlight: false,
    }
  }
  if (proposal.status === 'superseded') {
    return {
      text:
        language === 'zh'
          ? `该提案已被新内容替代。 ${t('workspace.proposal.reproposeHint', language)}`
          : `This proposal was superseded. ${t('workspace.proposal.reproposeHint', language)}`,
      includesInFlight: false,
    }
  }
  if (proposal.status === 'pending') {
    if (proposal.errorCode || proposal.code) {
      return {
        text: formatProposalCardReason(proposal, language),
        includesInFlight: false,
      }
    }
    if (proposal.alreadyResolved) {
      return {
        text: `${formatProposalReason('PROPOSAL_ALREADY_RESOLVED', {}, language)} ${t('workspace.proposal.reproposeHint', language)}`,
        includesInFlight: false,
      }
    }
    return {
      text: t('workspace.proposalStatusPending', language),
      includesInFlight: false,
    }
  }

  return {
    text: formatProposalReason(code || undefined, params, language),
    includesInFlight: false,
  }
}

export function formatProposalOutcomeMessage(
  proposal: MessageActionProposal,
  language: Language
): string {
  return buildProposalOutcome(proposal, language).text
}

export function formatProposalOptionLabel(
  option: ProposalOption,
  count: number,
  targetName: string | undefined,
  language: Language
): string {
  const key = option.key
  if (key === 'confirm' || key === 'confirm_large' || key === 'cancel') {
    return lookupOptionText(language, 'labels', key)!
  }
  if (key === 'apply_shared') {
    return fill(lookupOptionText(language, 'labels', 'apply_shared')!, { count })
  }
  if (key === 'fork_for_trader') {
    const name = (option.target_trader_name || targetName || '').trim()
    if (name) {
      return fill(lookupOptionText(language, 'labels', 'fork_for_trader')!, {
        name,
      })
    }
    return lookupOptionText(language, 'labels', 'fork_for_trader_generic')!
  }
  return lookupOptionText(language, 'labels', 'generic')!
}

export function formatProposalOptionDescription(
  option: ProposalOption,
  count: number,
  _targetName: string | undefined,
  language: Language
): string {
  if (
    option.key === 'confirm' ||
    option.key === 'confirm_large' ||
    option.key === 'fork_for_trader' ||
    option.key === 'cancel'
  ) {
    return lookupOptionText(language, 'descriptions', option.key) || ''
  }
  if (option.key === 'apply_shared') {
    return fill(lookupOptionText(language, 'descriptions', 'apply_shared') || '', {
      count,
    })
  }
  return ''
}

const TOOL_KINDS_FROM_DICT = (
  (translations.en as unknown as { workspace: { proposalV2: { toolKinds: Record<string, string> } } })
    .workspace.proposalV2.toolKinds
)

export const TOOL_KIND_KEYS: ReadonlySet<string> = new Set(
  Object.keys(TOOL_KINDS_FROM_DICT)
)

export function formatToolKindLabel(kind: string, language: Language): string {
  const k = (kind || '').trim()
  return lookupGroup(language, 'toolKinds', k) || lookupGroup(language, 'toolKinds', 'other')!
}
