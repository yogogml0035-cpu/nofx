import { t, translations, type Language } from '../../i18n/translations'
import { describeModelErrorCode } from '../../lib/modelConfigErrors'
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

function fill(
  template: string,
  params?: Record<string, string | number>
): string {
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
    return v
      ? language === 'zh'
        ? '是'
        : 'Yes'
      : language === 'zh'
        ? '否'
        : 'No'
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

export function formatDiffFieldLabel(
  field: string,
  language: Language
): string {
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
            .filter(
              (x): x is string => typeof x === 'string' && x.trim() !== ''
            )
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

function remainingQtyText(result: Record<string, unknown> | undefined): string {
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
    proposal.stage || (typeof payload?.stage === 'string' ? payload.stage : '')

  let text: string
  if (code === 'delivery_unconfirmed') {
    text = formatProposalReason(code, params, language)
  } else if (
    isTradeStage(proposal.action_kind, stage) &&
    !['ACCOUNT_BUSY', 'HANDOVER_REQUIRED'].includes(code)
  ) {
    text = formatTradeStageMessage(stage || 'failed', params, payload, language)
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

function protectionStatusLabel(status: string, language: Language): string {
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
    proposal.stage || (typeof payload?.stage === 'string' ? payload.stage : '')
  const rawStatus = typeof payload?.status === 'string' ? payload.status : ''
  const stopStatus = ['succeeded', 'failed', 'pending', 'severe'].includes(
    rawStage
  )
    ? rawStage
    : ['succeeded', 'failed', 'pending', 'severe'].includes(rawStatus)
      ? rawStatus
      : 'succeeded'
  const opId = proposal.operationId || ''
  const counts = countCancelItems(payload)
  const hasInFlightWarning =
    payload?.in_flight_cancel_risk === true ||
    Boolean(
      proposal.warnings?.some((w) => w.code === 'in_flight_order_stop')
    ) ||
    Boolean(
      proposal.resolutionWarnings?.some(
        (w) => w.code === 'in_flight_order_stop'
      )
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
    proposal.stage || (typeof payload?.stage === 'string' ? payload.stage : '')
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
    return fill(lookupOptionText(language, 'labels', 'apply_shared')!, {
      count,
    })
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
    return fill(
      lookupOptionText(language, 'descriptions', 'apply_shared') || '',
      {
        count,
      }
    )
  }
  return ''
}

const TOOL_KINDS_FROM_DICT = (
  translations.en as unknown as {
    workspace: { proposalV2: { toolKinds: Record<string, string> } }
  }
).workspace.proposalV2.toolKinds

export const TOOL_KIND_KEYS: ReadonlySet<string> = new Set(
  Object.keys(TOOL_KINDS_FROM_DICT)
)

export function formatToolKindLabel(kind: string, language: Language): string {
  const k = (kind || '').trim()
  return (
    lookupGroup(language, 'toolKinds', k) ||
    lookupGroup(language, 'toolKinds', 'other')!
  )
}

export const KNOWN_CARD_ACTION_KINDS: ReadonlySet<string> = new Set([
  'strategy.create',
  'strategy.update',
  'strategy.delete',
  'trader.create',
  'trader.update',
  'trader.start',
  'trader.stop',
  'trader.delete',
  'trade.execute',
])

export const CARD_TITLE_KEYS: Record<string, string> = {
  'strategy.create': 'copilotUi.card.titles.strategyCreate',
  'strategy.update': 'copilotUi.card.titles.strategyUpdate',
  'strategy.delete': 'copilotUi.card.titles.strategyDelete',
  'trader.create': 'copilotUi.card.titles.traderCreate',
  'trader.update': 'copilotUi.card.titles.traderUpdate',
  'trader.start': 'copilotUi.card.titles.traderStart',
  'trader.stop': 'copilotUi.card.titles.traderStop',
  'trader.delete': 'copilotUi.card.titles.traderDelete',
  'trade.execute': 'copilotUi.card.titles.tradeExecute',
  'trade.execute.large': 'copilotUi.card.titles.tradeExecuteLarge',
  generic: 'copilotUi.card.titles.generic',
}

export function formatCardTitle(
  p: { action_kind: string; target_name?: string },
  large: boolean,
  language: Language
): string {
  const name =
    (p.target_name || '').trim() || t('copilotUi.card.notCaptured', language)
  const key =
    p.action_kind === 'trade.execute' && large
      ? CARD_TITLE_KEYS['trade.execute.large']
      : CARD_TITLE_KEYS[p.action_kind] || CARD_TITLE_KEYS.generic
  return t(key, language, { name })
}

export const STATUS_LABEL_KEYS: Record<string, string> = {
  pending: 'copilotUi.card.status.pending',
  executing: 'copilotUi.card.status.executing',
  confirmed: 'copilotUi.card.status.confirmed',
  cancelled: 'copilotUi.card.status.cancelled',
  expired: 'copilotUi.card.status.expired',
  superseded: 'copilotUi.card.status.superseded',
  failed: 'copilotUi.card.status.failed',
  invalidated: 'copilotUi.card.status.invalidated',
  resolved: 'copilotUi.card.status.resolved',
  unknown: 'copilotUi.card.status.unknown',
}

export const CARD_CONFIRMED_KEYS: Record<string, string> = {
  'strategy.create': 'copilotUi.card.confirmed.strategyCreate',
  'strategy.update': 'copilotUi.card.confirmed.strategyUpdate',
  'strategy.delete': 'copilotUi.card.confirmed.strategyDelete',
  'trader.create': 'copilotUi.card.confirmed.traderCreate',
  'trader.update': 'copilotUi.card.confirmed.traderUpdate',
  'trader.start': 'copilotUi.card.confirmed.traderStart',
  'trader.stop': 'copilotUi.card.confirmed.traderStop',
  'trader.delete': 'copilotUi.card.confirmed.traderDelete',
  'trade.execute': 'copilotUi.card.confirmed.tradeExecute',
  generic: 'copilotUi.card.confirmed.generic',
}

export const FIELD_LABEL_KEYS: Record<string, string> = {
  account: 'copilotUi.card.fields.account',
  action: 'copilotUi.card.fields.action',
  symbol: 'copilotUi.card.fields.symbol',
  position_side: 'copilotUi.card.fields.positionSide',
  position_quantity: 'copilotUi.card.fields.positionQuantity',
  revision: 'copilotUi.card.fields.revision',
  quantity: 'copilotUi.card.fields.quantity',
  notional: 'copilotUi.card.fields.notional',
  leverage: 'copilotUi.card.fields.leverage',
  equity: 'copilotUi.card.fields.equity',
  risk_source: 'copilotUi.card.fields.riskSource',
  stop_loss: 'copilotUi.card.fields.stopLoss',
  take_profit: 'copilotUi.card.fields.takeProfit',
  target_price: 'copilotUi.card.fields.targetPrice',
  observed_take_profit_price: 'copilotUi.card.fields.observedTakeProfitPrice',
  observed_take_profit_quantity:
    'copilotUi.card.fields.observedTakeProfitQuantity',
  observed_stop_loss_price: 'copilotUi.card.fields.observedStopLossPrice',
  environment: 'copilotUi.card.fields.environment',
  protection_impact: 'copilotUi.card.fields.protectionImpact',
  trailing_offset_pct: 'copilotUi.card.fields.trailingOffsetPct',
  trailing_activation_price: 'copilotUi.card.fields.trailingActivationPrice',
  max_loss_at_stop: 'copilotUi.card.fields.maxLossAtStop',
  est_liq_price: 'copilotUi.card.fields.estLiqPrice',
  strategy_version: 'copilotUi.card.fields.strategyVersion',
  is_running: 'copilotUi.card.fields.isRunning',
  desired_state: 'copilotUi.card.fields.desiredState',
  config: 'copilotUi.card.fields.config',
  trader: 'copilotUi.card.fields.trader',
  strategy: 'copilotUi.card.fields.strategy',
  name: 'copilotUi.card.fields.name',
  initial_balance: 'copilotUi.card.fields.initialBalance',
  is_cross_margin: 'copilotUi.card.fields.isCrossMargin',
  scan_interval_minutes: 'copilotUi.card.fields.scanIntervalMinutes',
  ai_model_id: 'copilotUi.card.fields.aiModelId',
  exchange_id: 'copilotUi.card.fields.exchangeId',
  strategy_id: 'copilotUi.card.fields.strategyId',
  description: 'copilotUi.card.fields.description',
  strategy_type: 'copilotUi.card.fields.strategyType',
  'risk_control.btc_eth_max_leverage':
    'copilotUi.card.fields.riskBtcEthMaxLeverage',
  'risk_control.altcoin_max_leverage':
    'copilotUi.card.fields.riskAltcoinMaxLeverage',
  'risk_control.position_percent': 'copilotUi.card.fields.riskPositionPercent',
  'risk_control.max_positions': 'copilotUi.card.fields.riskMaxPositions',
  'risk_control.min_risk_reward_ratio':
    'copilotUi.card.fields.riskMinRiskRewardRatio',
  'risk_control.max_margin_usage': 'copilotUi.card.fields.riskMaxMarginUsage',
  'risk_control.min_confidence': 'copilotUi.card.fields.riskMinConfidence',
  'coin_source.static_coins': 'copilotUi.card.fields.coinStaticCoins',
  'coin_source.excluded_coins': 'copilotUi.card.fields.coinExcludedCoins',
  'indicators.klines.primary_timeframe':
    'copilotUi.card.fields.indicatorsPrimaryTimeframe',
  'indicators.klines.primary_count':
    'copilotUi.card.fields.indicatorsPrimaryCount',
  'indicators.klines.selected_timeframes':
    'copilotUi.card.fields.indicatorsSelectedTimeframes',
  custom_prompt: 'copilotUi.card.fields.customPrompt',
  grid_count: 'copilotUi.card.fields.gridCount',
  total_investment: 'copilotUi.card.fields.totalInvestment',
  upper_price: 'copilotUi.card.fields.upperPrice',
  lower_price: 'copilotUi.card.fields.lowerPrice',
  stop_loss_pct: 'copilotUi.card.fields.stopLossPct',
  max_drawdown_pct: 'copilotUi.card.fields.maxDrawdownPct',
  schema_version: 'copilotUi.card.fields.schemaVersion',
  language: 'copilotUi.card.fields.language',
  market_reference: 'copilotUi.card.fields.marketReference',
  'indicators.klines.longer_timeframe':
    'copilotUi.card.fields.indicatorsLongerTimeframe',
  'ai_config.indicators.klines.longer_timeframe':
    'copilotUi.card.fields.indicatorsLongerTimeframe',
  'indicators.klines.longer_count':
    'copilotUi.card.fields.indicatorsLongerCount',
  'ai_config.indicators.klines.longer_count':
    'copilotUi.card.fields.indicatorsLongerCount',
  'indicators.klines.enable_multi_timeframe':
    'copilotUi.card.fields.indicatorsEnableMultiTimeframe',
  'ai_config.indicators.klines.enable_multi_timeframe':
    'copilotUi.card.fields.indicatorsEnableMultiTimeframe',
  'indicators.enable_raw_klines':
    'copilotUi.card.fields.indicatorsEnableRawKlines',
  'ai_config.indicators.enable_raw_klines':
    'copilotUi.card.fields.indicatorsEnableRawKlines',
  'indicators.enable_ema': 'copilotUi.card.fields.indicatorsEnableEma',
  'ai_config.indicators.enable_ema':
    'copilotUi.card.fields.indicatorsEnableEma',
  'indicators.enable_macd': 'copilotUi.card.fields.indicatorsEnableMacd',
  'ai_config.indicators.enable_macd':
    'copilotUi.card.fields.indicatorsEnableMacd',
  'indicators.enable_rsi': 'copilotUi.card.fields.indicatorsEnableRsi',
  'ai_config.indicators.enable_rsi':
    'copilotUi.card.fields.indicatorsEnableRsi',
  'indicators.enable_atr': 'copilotUi.card.fields.indicatorsEnableAtr',
  'ai_config.indicators.enable_atr':
    'copilotUi.card.fields.indicatorsEnableAtr',
  'indicators.enable_boll': 'copilotUi.card.fields.indicatorsEnableBoll',
  'ai_config.indicators.enable_boll':
    'copilotUi.card.fields.indicatorsEnableBoll',
  'indicators.enable_volume': 'copilotUi.card.fields.indicatorsEnableVolume',
  'ai_config.indicators.enable_volume':
    'copilotUi.card.fields.indicatorsEnableVolume',
  'indicators.enable_oi': 'copilotUi.card.fields.indicatorsEnableOi',
  'ai_config.indicators.enable_oi': 'copilotUi.card.fields.indicatorsEnableOi',
  'indicators.enable_funding_rate':
    'copilotUi.card.fields.indicatorsEnableFundingRate',
  'ai_config.indicators.enable_funding_rate':
    'copilotUi.card.fields.indicatorsEnableFundingRate',
  'indicators.ema_periods': 'copilotUi.card.fields.indicatorsEmaPeriods',
  'ai_config.indicators.ema_periods':
    'copilotUi.card.fields.indicatorsEmaPeriods',
  'indicators.rsi_periods': 'copilotUi.card.fields.indicatorsRsiPeriods',
  'ai_config.indicators.rsi_periods':
    'copilotUi.card.fields.indicatorsRsiPeriods',
  'indicators.atr_periods': 'copilotUi.card.fields.indicatorsAtrPeriods',
  'ai_config.indicators.atr_periods':
    'copilotUi.card.fields.indicatorsAtrPeriods',
  'indicators.boll_periods': 'copilotUi.card.fields.indicatorsBollPeriods',
  'ai_config.indicators.boll_periods':
    'copilotUi.card.fields.indicatorsBollPeriods',
  'indicators.external_data_sources':
    'copilotUi.card.fields.indicatorsExternalDataSources',
  'ai_config.indicators.external_data_sources':
    'copilotUi.card.fields.indicatorsExternalDataSources',
  'prompt_sections.role_definition':
    'copilotUi.card.fields.promptRoleDefinition',
  'ai_config.prompt_sections.role_definition':
    'copilotUi.card.fields.promptRoleDefinition',
  'prompt_sections.trading_frequency':
    'copilotUi.card.fields.promptTradingFrequency',
  'ai_config.prompt_sections.trading_frequency':
    'copilotUi.card.fields.promptTradingFrequency',
  'prompt_sections.entry_standards':
    'copilotUi.card.fields.promptEntryStandards',
  'ai_config.prompt_sections.entry_standards':
    'copilotUi.card.fields.promptEntryStandards',
  'prompt_sections.decision_process':
    'copilotUi.card.fields.promptDecisionProcess',
  'ai_config.prompt_sections.decision_process':
    'copilotUi.card.fields.promptDecisionProcess',
  use_atr_bounds: 'copilotUi.card.fields.gridUseAtrBounds',
  'grid_config.use_atr_bounds': 'copilotUi.card.fields.gridUseAtrBounds',
  atr_multiplier: 'copilotUi.card.fields.gridAtrMultiplier',
  'grid_config.atr_multiplier': 'copilotUi.card.fields.gridAtrMultiplier',
  distribution: 'copilotUi.card.fields.gridDistribution',
  'grid_config.distribution': 'copilotUi.card.fields.gridDistribution',
  daily_loss_limit_pct: 'copilotUi.card.fields.gridDailyLossLimitPct',
  'grid_config.daily_loss_limit_pct':
    'copilotUi.card.fields.gridDailyLossLimitPct',
  use_maker_only: 'copilotUi.card.fields.gridUseMakerOnly',
  'grid_config.use_maker_only': 'copilotUi.card.fields.gridUseMakerOnly',
  enable_direction_adjust: 'copilotUi.card.fields.gridEnableDirectionAdjust',
  'grid_config.enable_direction_adjust':
    'copilotUi.card.fields.gridEnableDirectionAdjust',
  direction_bias_ratio: 'copilotUi.card.fields.gridDirectionBiasRatio',
  'grid_config.direction_bias_ratio':
    'copilotUi.card.fields.gridDirectionBiasRatio',
}

export function formatCardDiffFieldLabel(
  field: string,
  language: Language
): string {
  const raw = (field || '').trim()
  const stripped = raw.replace(/^ai_config\./, '').replace(/^grid_config\./, '')
  const key =
    FIELD_LABEL_KEYS[raw] ||
    FIELD_LABEL_KEYS[stripped] ||
    'copilotUi.card.fields.generic'
  return t(key, language)
}

export const VALUE_LABEL_KEYS: Record<string, string> = {
  stopped: 'copilotUi.card.values.stopped',
  running: 'copilotUi.card.values.running',
  testnet: 'copilotUi.card.values.testnet',
  live: 'copilotUi.card.values.live',
  cross: 'copilotUi.card.values.cross',
  isolated: 'copilotUi.card.values.isolated',
  ai_trading: 'copilotUi.card.values.aiTrading',
  grid_trading: 'copilotUi.card.values.gridTrading',
  modified: 'copilotUi.card.values.modified',
  long: 'copilotUi.card.values.long',
  short: 'copilotUi.card.values.short',
  true: 'copilotUi.card.values.yes',
  false: 'copilotUi.card.values.no',
  deleted: 'copilotUi.card.values.deleted',
  default: 'copilotUi.card.values.defaultRisk',
  running_trader: 'copilotUi.card.values.runningTraderRisk',
  cancel_all_partial_and_replace_full:
    'copilotUi.card.values.cancelPartialReplaceFull',
  open_long: 'copilotUi.card.values.openLong',
  open_short: 'copilotUi.card.values.openShort',
  close_long: 'copilotUi.card.values.closeLong',
  close_short: 'copilotUi.card.values.closeShort',
  close_all: 'copilotUi.card.values.closeAll',
  close_long_partial: 'copilotUi.card.values.closeLongPartial',
  close_short_partial: 'copilotUi.card.values.closeShortPartial',
  update_stop_loss: 'copilotUi.card.values.updateStopLoss',
  update_take_profit: 'copilotUi.card.values.updateTakeProfit',
  set_trailing_stop: 'copilotUi.card.values.setTrailingStop',
  cancel_trailing_stop: 'copilotUi.card.values.cancelTrailingStop',
  uniform: 'copilotUi.card.values.uniform',
  gaussian: 'copilotUi.card.values.gaussian',
  pyramid: 'copilotUi.card.values.pyramid',
  zh: 'copilotUi.card.values.langZh',
  en: 'copilotUi.card.values.langEn',
}

export const ENUM_VALUE_FIELDS: ReadonlySet<string> = new Set([
  'strategy_type',
  'language',
  'distribution',
])

function safeBusinessToken(text: string, language: Language): string {
  if (/^[a-z][a-z0-9]*(_[a-z0-9]+)+$/.test(text)) {
    return t('copilotUi.card.values.unknownValue', language)
  }
  return text
}

export function formatCardDiffValue(
  field: string,
  value: string,
  unit: string | undefined,
  language: Language
): string {
  const raw =
    typeof value === 'string'
      ? value.trim()
      : typeof value === 'number' && Number.isFinite(value)
        ? String(value)
        : ''
  if (!raw) return t('copilotUi.card.notCaptured', language)

  let lookup = raw
  if (field === 'is_running' || field === 'desired_state') {
    if (raw === 'true') lookup = 'running'
    else if (raw === 'false') lookup = 'stopped'
  } else if (field === 'is_cross_margin') {
    if (raw === 'true') lookup = 'cross'
    else if (raw === 'false') lookup = 'isolated'
  }
  const mappedKey = VALUE_LABEL_KEYS[lookup]
  const normalizedField = field
    .replace(/^ai_config\./, '')
    .replace(/^grid_config\./, '')
  if (!mappedKey && ENUM_VALUE_FIELDS.has(normalizedField)) {
    return t('copilotUi.card.values.unknownValue', language)
  }
  let out: string
  if (mappedKey) {
    out = t(mappedKey, language)
  } else if (raw.includes(' · ')) {
    out = raw
      .split(' · ')
      .map((part) => {
        const partKey = VALUE_LABEL_KEYS[part.trim()]
        return partKey
          ? t(partKey, language)
          : safeBusinessToken(part.trim(), language)
      })
      .join(' · ')
  } else {
    out = safeBusinessToken(raw, language)
  }

  const u = (unit || '').trim()
  if (u === 'min') out += language === 'zh' ? ' 分钟' : ' min'
  else if (u === '%' || u === 'x' || u === 'USDT') out += ` ${u}`
  return out
}

export const RUNTIME_STATUS_KEYS: Record<string, string> = {
  recovering: 'copilotUi.card.runtime.recovering',
  restricted: 'copilotUi.card.runtime.restricted',
  failed: 'copilotUi.card.runtime.failed',
  running: 'copilotUi.card.runtime.running',
  stopped: 'copilotUi.card.runtime.stopped',
}

export function formatCardRuntimeLabel(
  runtimeStatus: string | undefined,
  isRunning: boolean,
  language: Language
): string {
  const key =
    (runtimeStatus && RUNTIME_STATUS_KEYS[runtimeStatus]) ||
    (isRunning ? RUNTIME_STATUS_KEYS.running : RUNTIME_STATUS_KEYS.stopped)
  return t(key, language)
}

export const WARNING_LABEL_KEYS: Record<string, string> = {
  account_occupied_running: 'copilotUi.card.warnings.accountOccupiedRunning',
  account_occupied_opaque: 'copilotUi.card.warnings.accountOccupiedOpaque',
  account_start_card_mutex: 'copilotUi.card.warnings.accountStartCardMutex',
  initial_balance_reset: 'copilotUi.card.warnings.initialBalanceReset',
  strategy_shared_scope: 'copilotUi.card.warnings.strategySharedScope',
  strategy_running_version_hold:
    'copilotUi.card.warnings.strategyRunningVersionHold',
  trader_running_reload: 'copilotUi.card.warnings.traderRunningReload',
  large_order_review: 'copilotUi.card.warnings.largeOrderReview',
  manual_protection_tag: 'copilotUi.card.warnings.manualProtectionTag',
  protection_replace_full: 'copilotUi.card.warnings.protectionReplaceFull',
  strategy_clamp_field: 'copilotUi.card.warnings.strategyClampField',
  token_budget_notice: 'copilotUi.card.warnings.tokenBudgetNotice',
  token_budget_notice_observed:
    'copilotUi.card.warnings.tokenBudgetNoticeObserved',
  in_flight_order_stop: 'copilotUi.card.warnings.inFlightOrderStop',
  positions_protection_retained:
    'copilotUi.card.warnings.positionsProtectionRetained',
  grid_cancel_scope: 'copilotUi.card.warnings.gridCancelScope',
  emergency_action_notice: 'copilotUi.card.warnings.emergencyActionNotice',
  cancel_confirmation_noop: 'copilotUi.card.warnings.cancelConfirmationNoop',
  create_does_not_start: 'copilotUi.card.warnings.createDoesNotStart',
  trader_update_start_blocked:
    'copilotUi.card.warnings.traderUpdateStartBlocked',
  irreversible_delete_trader:
    'copilotUi.card.warnings.irreversibleDeleteTrader',
  irreversible_delete_strategy:
    'copilotUi.card.warnings.irreversibleDeleteStrategy',
}

function paramText(
  params: Record<string, unknown> | undefined,
  key: string,
  maxChars = 80
): string {
  if (!params) return ''
  const v = params[key]
  if (typeof v !== 'string' && typeof v !== 'number') return ''
  const text = String(v).trim()
  if (!text) return ''
  return Array.from(text).slice(0, maxChars).join('')
}

function paramCount(
  params: Record<string, unknown> | undefined,
  key: string
): number | undefined {
  const raw = params?.[key]
  const n =
    typeof raw === 'number'
      ? raw
      : typeof raw === 'string' && raw.trim() !== ''
        ? Number(raw)
        : NaN
  return Number.isFinite(n) && n >= 0 ? n : undefined
}

export function formatCardWarning(
  w: ProposalWarning,
  language: Language
): string {
  const code = typeof w?.code === 'string' ? w.code.trim() : ''
  const params =
    w?.params && typeof w.params === 'object' ? w.params : undefined
  const genericKey = 'copilotUi.card.warnings.unknown'

  if (code === 'irreversible_delete') {
    return t(
      paramText(params, 'kind') === 'trader'
        ? WARNING_LABEL_KEYS.irreversible_delete_trader
        : WARNING_LABEL_KEYS.irreversible_delete_strategy,
      language
    )
  }
  if (code === 'token_budget_notice') {
    return t(
      paramText(params, 'basis') === 'observed'
        ? WARNING_LABEL_KEYS.token_budget_notice_observed
        : WARNING_LABEL_KEYS.token_budget_notice,
      language
    )
  }
  if (code === 'account_occupied_running') {
    const name = paramText(params, 'occupant_name')
    return name
      ? t(WARNING_LABEL_KEYS.account_occupied_running, language, { name })
      : t(WARNING_LABEL_KEYS.account_occupied_opaque, language)
  }
  if (code === 'account_start_card_mutex') {
    const other = paramText(params, 'other_trader_name')
    return other
      ? t(WARNING_LABEL_KEYS.account_start_card_mutex, language, { other })
      : t(genericKey, language)
  }
  if (
    code === 'strategy_running_version_hold' ||
    code === 'trader_running_reload'
  ) {
    const name = paramText(params, 'trader_name')
    return name
      ? t(WARNING_LABEL_KEYS[code], language, { name })
      : t(genericKey, language)
  }
  if (code === 'strategy_shared_scope' || code === 'grid_cancel_scope') {
    const count = paramCount(params, 'count')
    return count !== undefined
      ? t(WARNING_LABEL_KEYS[code], language, { count })
      : t(genericKey, language)
  }
  if (code === 'large_order_review') {
    const notional = paramText(params, 'notional', 40)
    return notional
      ? t(WARNING_LABEL_KEYS.large_order_review, language, { notional })
      : t(genericKey, language)
  }
  if (code === 'strategy_clamp_field') {
    return t(WARNING_LABEL_KEYS.strategy_clamp_field, language, {
      field: formatCardDiffFieldLabel(
        paramText(params, 'field', 120),
        language
      ),
      before: formatCardDiffValue(
        '',
        paramText(params, 'before', 40),
        undefined,
        language
      ),
      after: formatCardDiffValue(
        '',
        paramText(params, 'after', 40),
        undefined,
        language
      ),
    })
  }
  if (code === 'manual_protection_tag') {
    const tag =
      paramText(params, 'tag', 32) === 't-nofx-manual'
        ? t('copilotUi.card.values.manualOrderTag', language)
        : ''
    return tag
      ? t(WARNING_LABEL_KEYS.manual_protection_tag, language, { tag })
      : t(genericKey, language)
  }

  const key = WARNING_LABEL_KEYS[code]
  return key ? t(key, language) : t(genericKey, language)
}

export const OPTION_LABEL_KEYS: Record<string, string> = {
  confirm: 'copilotUi.card.options.labels.confirm',
  confirm_large: 'copilotUi.card.options.labels.confirmLarge',
  apply_shared: 'copilotUi.card.options.labels.applyShared',
  fork_for_trader: 'copilotUi.card.options.labels.forkForTrader',
  fork_for_trader_generic: 'copilotUi.card.options.labels.forkForTraderGeneric',
  cancel: 'copilotUi.card.options.labels.cancel',
}

export const OPTION_DESCRIPTION_KEYS: Record<string, string> = {
  confirm: 'copilotUi.card.options.descriptions.confirm',
  confirm_large: 'copilotUi.card.options.descriptions.confirmLarge',
  apply_shared: 'copilotUi.card.options.descriptions.applyShared',
  fork_for_trader: 'copilotUi.card.options.descriptions.forkForTrader',
  cancel: 'copilotUi.card.options.descriptions.cancel',
}

export function formatCardOptionLabel(
  option: ProposalOption,
  count: number,
  targetName: string | undefined,
  language: Language
): string {
  if (option.key === 'fork_for_trader') {
    const name = (targetName || option.target_trader_name || '').trim()
    return name
      ? t(OPTION_LABEL_KEYS.fork_for_trader, language, { name })
      : t(OPTION_LABEL_KEYS.fork_for_trader_generic, language)
  }
  if (option.key === 'apply_shared') {
    return t(OPTION_LABEL_KEYS.apply_shared, language, {
      count: Number.isFinite(count) ? count : 0,
    })
  }
  const key = OPTION_LABEL_KEYS[option.key]
  return key && isKnownProposalOptionKey(option.key) ? t(key, language) : ''
}

export function formatCardOptionDescription(
  option: ProposalOption,
  count: number,
  language: Language
): string {
  const key = OPTION_DESCRIPTION_KEYS[option.key]
  if (!key || !isKnownProposalOptionKey(option.key)) return ''
  if (option.key === 'apply_shared') {
    return t(key, language, { count: Number.isFinite(count) ? count : 0 })
  }
  return t(key, language)
}

export const ERROR_LABEL_KEYS: Record<string, string> = {
  ACCOUNT_BUSY: 'copilotUi.card.busy.generic',
  delivery_unconfirmed: 'copilotUi.card.errors.deliveryUnconfirmed',
  HANDOVER_REQUIRED: 'copilotUi.card.errors.handoverRequired',
  ACCOUNT_HANDOFF_REQUIRED: 'copilotUi.card.errors.accountHandoffRequired',
  ACCOUNT_IDENTITY_UNVERIFIED:
    'copilotUi.card.errors.accountIdentityUnverified',
  ACCOUNT_IDENTITY_UNSUPPORTED:
    'copilotUi.card.errors.accountIdentityUnsupported',
  ACCOUNT_LOCK_UNAVAILABLE: 'copilotUi.card.errors.accountLockUnavailable',
  ACCOUNT_STATE_UNAVAILABLE: 'copilotUi.card.errors.accountStateUnavailable',
  PROPOSAL_ALREADY_RESOLVED: 'copilotUi.card.errors.proposalAlreadyResolved',
  PROPOSAL_EXPIRED: 'copilotUi.card.errors.proposalExpired',
  PROPOSAL_STALE: 'copilotUi.card.errors.proposalStale',
  PROPOSAL_INVALID_OPTION: 'copilotUi.card.errors.proposalInvalidOption',
  PROPOSAL_VALIDATION_FAILED: 'copilotUi.card.errors.proposalValidationFailed',
  PROPOSAL_NOT_FOUND: 'copilotUi.card.errors.proposalNotFound',
  PROPOSAL_FORBIDDEN: 'copilotUi.card.errors.proposalForbidden',
  PROPOSAL_TARGET_REQUIRED: 'copilotUi.card.errors.proposalTargetRequired',
  POSITION_REF_STALE: 'copilotUi.card.errors.positionRefStale',
  PROPOSAL_EXECUTION_FAILED: 'copilotUi.card.errors.proposalExecutionFailed',
  PROPOSAL_INTERNAL_ERROR: 'copilotUi.card.errors.proposalInternalError',
  SESSION_EXPIRED: 'copilotUi.card.errors.sessionExpired',
  SESSION_VERSION_REQUIRED: 'copilotUi.card.errors.sessionVersionRequired',
  TASK_NOT_FOUND: 'copilotUi.card.errors.taskNotFound',
  MODEL_NOT_CONFIGURED: 'copilotUi.card.errors.modelNotConfigured',
  MODEL_UNAVAILABLE: 'copilotUi.card.errors.modelUnavailable',
  CREDENTIAL_INPUT: 'copilotUi.card.errors.credentialInput',
  MIGRATION_INCOMPLETE: 'copilotUi.card.errors.migrationIncomplete',
  INVALID_PROPOSAL_STATUS: 'copilotUi.card.errors.invalidProposalStatus',
  REQUEST_CONFLICT: 'copilotUi.card.errors.requestConflict',
  PROPOSAL_INVALID: 'copilotUi.card.errors.proposalInvalid',
  INVALID_TASK_REQUEST: 'copilotUi.card.errors.invalidTaskRequest',
}

export const BUSY_LABEL_KEYS: Record<string, string> = {
  withPositionsNamed: 'copilotUi.card.busy.withPositionsNamed',
  named: 'copilotUi.card.busy.named',
  generic: 'copilotUi.card.busy.generic',
}

export const REASON_KEY_LABELS: Record<string, string> = {
  model_disabled: 'copilotUi.card.reasonKeys.modelDisabled',
  exchange_disabled: 'copilotUi.card.reasonKeys.exchangeDisabled',
  token_over_limit: 'copilotUi.card.reasonKeys.tokenOverLimit',
  not_sent: 'copilotUi.card.reasonKeys.notSent',
  loss_at_stop_cap: 'copilotUi.card.reasonKeys.lossAtStopCap',
  trade_failed: 'copilotUi.card.reasonKeys.tradeFailed',
  trade_cancelled: 'copilotUi.card.reasonKeys.tradeCancelled',
  start_failed: 'copilotUi.card.reasonKeys.startFailed',
  handover_required: 'copilotUi.card.reasonKeys.handoverRequired',
  account_handoff_required: 'copilotUi.card.reasonKeys.accountHandoffRequired',
  identity_unverified: 'copilotUi.card.reasonKeys.identityUnverified',
  identity_unsupported: 'copilotUi.card.reasonKeys.identityUnsupported',
  lock_unavailable: 'copilotUi.card.reasonKeys.lockUnavailable',
  state_unavailable: 'copilotUi.card.reasonKeys.stateUnavailable',
}

const CARD_REPROPOSE_CODES = new Set([
  'PROPOSAL_ALREADY_RESOLVED',
  'PROPOSAL_EXPIRED',
  'PROPOSAL_STALE',
  'PROPOSAL_NOT_FOUND',
  'PROPOSAL_INVALID_OPTION',
  'SESSION_EXPIRED',
])

export function formatCardErrorReason(
  proposal: MessageActionProposal,
  language: Language
): string {
  const errorCode =
    typeof proposal.errorCode === 'string' ? proposal.errorCode.trim() : ''
  const proposalCode =
    typeof proposal.code === 'string' ? proposal.code.trim() : ''
  const code =
    errorCode ||
    (proposal.status === 'failed' || proposal.reconcileRequired
      ? proposalCode
      : '')
  const params =
    (errorCode ? proposal.reasonParams : undefined) ||
    proposal.reasonParams ||
    proposal.params ||
    {}
  const safeReason = paramText(params, 'safe_reason', 120)
  const reasonKey = paramText(params, 'reason_key', 64)
  const stoppedTraders = paramCount(params, 'stopped_traders')

  let text = ''
  if (code === 'ACCOUNT_BUSY') {
    const occ = paramText(params, 'occupant_name')
    const busyKey = occ
      ? params.with_positions === true
        ? BUSY_LABEL_KEYS.withPositionsNamed
        : BUSY_LABEL_KEYS.named
      : BUSY_LABEL_KEYS.generic
    text = t(busyKey, language, occ ? { name: occ } : undefined)
  } else {
    const modelReason = code
      ? describeModelErrorCode(
          code,
          language,
          stoppedTraders !== undefined
            ? { stopped_traders: stoppedTraders }
            : undefined
        )
      : null
    if (modelReason) {
      text = modelReason
    } else if (reasonKey && REASON_KEY_LABELS[reasonKey]) {
      text = t(REASON_KEY_LABELS[reasonKey], language)
    } else if (
      code === 'PROPOSAL_EXECUTION_FAILED' &&
      proposal.reconcileRequired
    ) {
      text =
        safeReason || t('copilotUi.card.errors.lockedUnconfirmed', language)
    } else if (safeReason) {
      text = safeReason
    } else if (code && ERROR_LABEL_KEYS[code]) {
      text = t(ERROR_LABEL_KEYS[code], language)
    } else if (proposal.hasLocalError) {
      text = t('copilotUi.card.errors.localNetworkError', language)
    } else {
      text = t('copilotUi.card.errors.genericFailure', language)
    }
  }

  if (CARD_REPROPOSE_CODES.has(code)) {
    text += ` ${t('copilotUi.card.reproposeHint', language)}`
  }
  return text
}

export function safeCardErrorCode(value: unknown): string | undefined {
  return typeof value === 'string' && /^[A-Z][A-Z0-9_]{1,63}$/.test(value)
    ? value
    : undefined
}

export function safeCardOperationId(value: unknown): string | undefined {
  return typeof value === 'string' &&
    value.length >= 1 &&
    value.length <= 128 &&
    /^[A-Za-z0-9_-]+$/.test(value)
    ? value
    : undefined
}

export const EMERGENCY_STAGE_KEYS: Record<string, string> = {
  not_needed_no_position: 'copilotUi.card.emergencyStages.notNeededNoPosition',
  sent: 'copilotUi.card.emergencyStages.sent',
  confirmed: 'copilotUi.card.emergencyStages.confirmed',
  pending_verification: 'copilotUi.card.emergencyStages.pendingVerification',
  failed: 'copilotUi.card.emergencyStages.failed',
  prepared: 'copilotUi.card.emergencyStages.prepared',
}

export const PROTECTION_STATUS_KEYS: Record<string, string> = {
  verified: 'copilotUi.card.protectionStates.verified',
  protected: 'copilotUi.card.protectionStates.protected',
  unverified: 'copilotUi.card.protectionStates.unverified',
  pending: 'copilotUi.card.protectionStates.pending',
  unprotected: 'copilotUi.card.protectionStates.unprotected',
  missing: 'copilotUi.card.protectionStates.missing',
}

const PROTECTION_STAGE_TITLE_KEYS: Record<string, string> = {
  protection_unverified: 'copilotUi.card.outcome.protectionUnverifiedTitle',
  protection_unprotected: 'copilotUi.card.outcome.protectionUnprotectedTitle',
  protection_failed_closed:
    'copilotUi.card.outcome.protectionFailedClosedTitle',
}

export const COPILOT_LABEL_KEY_MAPS: Record<string, Record<string, string>> = {
  titles: CARD_TITLE_KEYS,
  status: STATUS_LABEL_KEYS,
  confirmed: CARD_CONFIRMED_KEYS,
  fields: FIELD_LABEL_KEYS,
  values: VALUE_LABEL_KEYS,
  runtime: RUNTIME_STATUS_KEYS,
  warnings: WARNING_LABEL_KEYS,
  optionLabels: OPTION_LABEL_KEYS,
  optionDescriptions: OPTION_DESCRIPTION_KEYS,
  errors: ERROR_LABEL_KEYS,
  busy: BUSY_LABEL_KEYS,
  reasonKeys: REASON_KEY_LABELS,
  emergencyStages: EMERGENCY_STAGE_KEYS,
  protectionStates: PROTECTION_STATUS_KEYS,
  protectionStageTitles: PROTECTION_STAGE_TITLE_KEYS,
}

export interface CardOutcomeFact {
  label: string
  value: string
}

export interface CardOutcomeView {
  tone: 'success' | 'warning' | 'error' | 'info'
  role: 'status' | 'alert'
  title: string
  body?: string
  facts: CardOutcomeFact[]
  includesInFlight: boolean
  isProtectionOrVerifyPending: boolean
}

function finiteNumber(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function protectionFact(
  payload: Record<string, unknown> | undefined,
  language: Language
): CardOutcomeFact | undefined {
  if (!payload || !isPlainRecord(payload.protection)) return undefined
  const rawStatus =
    typeof payload.protection.status === 'string'
      ? payload.protection.status.trim()
      : ''
  const key = rawStatus
    ? PROTECTION_STATUS_KEYS[rawStatus] ||
      'copilotUi.card.protectionStates.unknown'
    : 'copilotUi.card.protectionStates.unknown'
  return {
    label: t('copilotUi.card.outcome.protectionLabel', language),
    value: t(key, language),
  }
}

function symbolFact(
  payload: Record<string, unknown> | undefined,
  language: Language
): CardOutcomeFact | undefined {
  const symbol =
    typeof payload?.symbol === 'string' ? payload.symbol.trim() : ''
  if (!symbol || symbol.length > 40) return undefined
  return {
    label: t('copilotUi.card.outcome.symbolLabel', language),
    value: symbol,
  }
}

function buildStopOutcomeView(
  proposal: MessageActionProposal,
  payload: Record<string, unknown> | undefined,
  language: Language
): CardOutcomeView {
  const counts = countCancelItems(payload)
  const rawStage = typeof payload?.stage === 'string' ? payload.stage : ''
  const rawStatus = typeof payload?.status === 'string' ? payload.status : ''
  const stopStatus = ['succeeded', 'failed', 'pending', 'severe'].includes(
    rawStage
  )
    ? rawStage
    : ['succeeded', 'failed', 'pending', 'severe'].includes(rawStatus)
      ? rawStatus
      : 'succeeded'
  const hasInFlight =
    payload?.in_flight_cancel_risk === true ||
    Boolean(
      proposal.warnings?.some((w) => w?.code === 'in_flight_order_stop')
    ) ||
    Boolean(
      proposal.resolutionWarnings?.some(
        (w) => w?.code === 'in_flight_order_stop'
      )
    )
  const inFlightBody = hasInFlight
    ? t('copilotUi.card.stopResult.inFlight', language)
    : undefined
  const facts: CardOutcomeFact[] = []
  if (counts.pending > 0) {
    facts.push({
      label: t('copilotUi.card.stopResult.pendingCountLabel', language),
      value: String(counts.pending),
    })
  }
  if (counts.failed > 0) {
    facts.push({
      label: t('copilotUi.card.stopResult.failedCountLabel', language),
      value: String(counts.failed),
    })
  }
  if (counts.cancelled > 0) {
    facts.push({
      label: t('copilotUi.card.stopResult.cancelledCountLabel', language),
      value: String(counts.cancelled),
    })
  }
  if (counts.filled > 0) {
    facts.push({
      label: t('copilotUi.card.stopResult.filledCountLabel', language),
      value: String(counts.filled),
    })
  }

  if (stopStatus === 'severe' || stopStatus === 'failed') {
    return {
      tone: 'error',
      role: 'alert',
      title: t(STATUS_LABEL_KEYS.failed, language),
      body: inFlightBody
        ? `${t('copilotUi.card.errors.proposalExecutionFailed', language)} ${inFlightBody}`
        : t('copilotUi.card.errors.proposalExecutionFailed', language),
      facts,
      includesInFlight: hasInFlight,
      isProtectionOrVerifyPending: false,
    }
  }
  if (stopStatus === 'pending' || counts.pending > 0) {
    return {
      tone: 'warning',
      role: 'status',
      title: t('copilotUi.card.stopResult.cancelPendingTitle', language),
      body: inFlightBody,
      facts,
      includesInFlight: hasInFlight,
      isProtectionOrVerifyPending: false,
    }
  }
  if (counts.failed > 0) {
    return {
      tone: 'warning',
      role: 'status',
      title: t('copilotUi.card.stopResult.cancelFailedTitle', language),
      body: inFlightBody,
      facts,
      includesInFlight: hasInFlight,
      isProtectionOrVerifyPending: false,
    }
  }
  return {
    tone: hasInFlight ? 'warning' : 'success',
    role: 'status',
    title: payload?.already_stopped
      ? t('copilotUi.card.stopResult.alreadyStopped', language)
      : t('copilotUi.card.stopResult.stopped', language),
    body: inFlightBody,
    facts,
    includesInFlight: hasInFlight,
    isProtectionOrVerifyPending: false,
  }
}

function stopLikeResult(
  proposal: MessageActionProposal,
  payload: Record<string, unknown> | undefined
): boolean {
  if (proposal.action_kind === 'trader.stop' || proposal.stopOutcomeKind) {
    return true
  }
  if (!payload) return false
  return (
    Array.isArray(payload.cancel_items) ||
    typeof payload.already_stopped === 'boolean'
  )
}

export function buildCardOutcomeView(
  proposal: MessageActionProposal,
  language: Language
): CardOutcomeView {
  const rawPayload = proposal.resultPayload ?? proposal.result
  const payload = isPlainRecord(rawPayload) ? rawPayload : undefined
  const stage =
    proposal.stage || (typeof payload?.stage === 'string' ? payload.stage : '')
  const st = (stage || '').trim()

  if (proposal.invalidated) {
    return {
      tone: 'info',
      role: 'status',
      title: t(STATUS_LABEL_KEYS.invalidated, language),
      body: t('copilotUi.card.messages.invalidatedBody', language),
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (
    st === 'not_sent' ||
    (st === 'prepared' && proposal.status !== 'executing')
  ) {
    const facts: CardOutcomeFact[] = []
    const sf = symbolFact(payload, language)
    if (sf) facts.push(sf)
    return {
      tone: 'warning',
      role: 'status',
      title: t('copilotUi.card.outcome.notSentTitle', language),
      body: t('copilotUi.card.outcome.notSentBody', language),
      facts,
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (proposal.status === 'failed') {
    return {
      tone: 'error',
      role: 'alert',
      title: t(STATUS_LABEL_KEYS.failed, language),
      body: formatCardErrorReason(proposal, language),
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (st === 'pending_verification') {
    const checked =
      isPlainRecord(payload?.verification) &&
      payload.verification.checked === true
    const filled = finiteNumber(payload?.filled_quantity)
    const facts: CardOutcomeFact[] = [
      {
        label: t('copilotUi.card.outcome.filledQuantityLabel', language),
        value:
          filled !== undefined
            ? String(filled)
            : t('copilotUi.card.outcome.filledUnverified', language),
      },
    ]
    const pf = protectionFact(payload, language)
    if (pf) facts.push(pf)
    if (
      isPlainRecord(payload?.emergency_close) &&
      typeof payload.emergency_close.stage === 'string' &&
      payload.emergency_close.stage.trim()
    ) {
      const emKey =
        EMERGENCY_STAGE_KEYS[payload.emergency_close.stage.trim()] ||
        'copilotUi.card.emergencyStages.generic'
      facts.push({
        label: t('copilotUi.card.outcome.emergencyLabel', language),
        value: t(emKey, language),
      })
    }
    return {
      tone: 'warning',
      role: 'status',
      title: t('copilotUi.card.outcome.pendingVerificationTitle', language),
      body: t(
        checked
          ? 'copilotUi.card.outcome.pendingVerificationBodyChecked'
          : 'copilotUi.card.outcome.pendingVerificationBodyPending',
        language
      ),
      facts,
      includesInFlight: false,
      isProtectionOrVerifyPending: true,
    }
  }
  if (st === 'close_incomplete') {
    const rem = isPlainRecord(payload?.remaining)
      ? payload.remaining
      : undefined
    const filled =
      finiteNumber(rem?.filled_quantity) ??
      finiteNumber(payload?.filled_quantity)
    const remainingKnown =
      rem?.quantity_known === true &&
      finiteNumber(rem?.remaining_quantity) !== undefined
    const facts: CardOutcomeFact[] = [
      {
        label: t('copilotUi.card.outcome.filledLabel', language),
        value:
          filled !== undefined
            ? String(filled)
            : t('copilotUi.card.outcome.toBeVerified', language),
      },
      {
        label: t('copilotUi.card.outcome.remainingLabel', language),
        value: remainingKnown
          ? String(rem?.remaining_quantity)
          : t('copilotUi.card.outcome.remainingUnknown', language),
      },
    ]
    const sf = symbolFact(payload, language)
    if (sf) facts.push(sf)
    return {
      tone: 'warning',
      role: 'alert',
      title: t('copilotUi.card.outcome.closeIncompleteTitle', language),
      body: t('copilotUi.card.outcome.closeIncompleteBody', language),
      facts,
      includesInFlight: false,
      isProtectionOrVerifyPending: true,
    }
  }
  if (PROTECTION_STAGE_TITLE_KEYS[st]) {
    const facts: CardOutcomeFact[] = []
    const sf = symbolFact(payload, language)
    if (sf) facts.push(sf)
    const pf = protectionFact(payload, language)
    if (pf) facts.push(pf)
    const filled = finiteNumber(payload?.filled_quantity)
    if (filled !== undefined) {
      facts.push({
        label: t('copilotUi.card.outcome.filledLabel', language),
        value: String(filled),
      })
    }
    if (
      isPlainRecord(payload?.emergency_close) &&
      typeof payload.emergency_close.stage === 'string' &&
      payload.emergency_close.stage.trim()
    ) {
      const emKey =
        EMERGENCY_STAGE_KEYS[payload.emergency_close.stage.trim()] ||
        'copilotUi.card.emergencyStages.generic'
      facts.push({
        label: t('copilotUi.card.outcome.emergencyLabel', language),
        value: t(emKey, language),
      })
    }
    return {
      tone: 'warning',
      role: 'alert',
      title: t(PROTECTION_STAGE_TITLE_KEYS[st], language),
      body: t('copilotUi.card.outcome.protectionBody', language),
      facts,
      includesInFlight: false,
      isProtectionOrVerifyPending: true,
    }
  }
  if (proposal.status === 'executing' || st === 'dispatching') {
    return {
      tone: 'info',
      role: 'status',
      title:
        proposal.status === 'executing'
          ? t(STATUS_LABEL_KEYS.executing, language)
          : t('copilotUi.card.outcome.dispatchingTitle', language),
      body: t('copilotUi.card.messages.executingBody', language),
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (st === 'failed' || st === 'rejected') {
    return {
      tone: 'error',
      role: 'alert',
      title: t(STATUS_LABEL_KEYS.failed, language),
      body: formatCardErrorReason(proposal, language),
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (proposal.status === 'confirmed') {
    if (stopLikeResult(proposal, payload)) {
      return buildStopOutcomeView(proposal, payload, language)
    }
    if (proposal.action_kind === 'trade.execute') {
      const filled = finiteNumber(payload?.filled_quantity)
      const facts: CardOutcomeFact[] = []
      const sf = symbolFact(payload, language)
      if (sf) facts.push(sf)
      if (filled !== undefined && filled > 0) {
        facts.unshift({
          label: t('copilotUi.card.outcome.filledQuantityLabel', language),
          value: String(filled),
        })
        const price = finiteNumber(payload?.fill_price)
        if (price !== undefined) {
          facts.push({
            label: t('copilotUi.card.outcome.fillPriceLabel', language),
            value: String(price),
          })
        }
        return {
          tone: 'success',
          role: 'status',
          title: t('copilotUi.card.outcome.filledTitle', language),
          facts,
          includesInFlight: false,
          isProtectionOrVerifyPending: false,
        }
      }
      return {
        tone: 'info',
        role: 'status',
        title: t('copilotUi.card.outcome.submittedTitle', language),
        body: t('copilotUi.card.outcome.submittedBody', language),
        facts,
        includesInFlight: false,
        isProtectionOrVerifyPending: false,
      }
    }
    return {
      tone: 'success',
      role: 'status',
      title: t(
        CARD_CONFIRMED_KEYS[proposal.action_kind] ||
          CARD_CONFIRMED_KEYS.generic,
        language
      ),
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (proposal.status === 'cancelled') {
    return {
      tone: 'info',
      role: 'status',
      title: t(STATUS_LABEL_KEYS.cancelled, language),
      body: t('copilotUi.card.stopResult.cancelled', language),
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (proposal.status === 'expired') {
    return {
      tone: 'warning',
      role: 'status',
      title: t(STATUS_LABEL_KEYS.expired, language),
      body: `${t('copilotUi.card.errors.proposalExpired', language)} ${t('copilotUi.card.reproposeHint', language)}`,
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (proposal.status === 'superseded' || proposal.alreadyResolved) {
    return {
      tone: 'warning',
      role: 'status',
      title:
        proposal.status === 'superseded'
          ? t(STATUS_LABEL_KEYS.superseded, language)
          : t(STATUS_LABEL_KEYS.resolved, language),
      body: proposal.errorCode
        ? formatCardErrorReason(proposal, language)
        : `${t('copilotUi.card.messages.supersededBody', language)} ${t('copilotUi.card.reproposeHint', language)}`,
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  if (proposal.status === 'pending' && (proposal.errorCode || proposal.code)) {
    return {
      tone: 'warning',
      role: 'status',
      title: t(STATUS_LABEL_KEYS.pending, language),
      body: formatCardErrorReason(proposal, language),
      facts: [],
      includesInFlight: false,
      isProtectionOrVerifyPending: false,
    }
  }
  return {
    tone: 'info',
    role: 'status',
    title: t(STATUS_LABEL_KEYS.unknown, language),
    body: t('copilotUi.card.messages.statusUnknownBody', language),
    facts: [],
    includesInFlight: false,
    isProtectionOrVerifyPending: false,
  }
}
