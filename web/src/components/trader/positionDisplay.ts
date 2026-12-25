import { t, type Language } from '../../i18n/translations'
import type { HistoricalPosition, Position } from '../../types'

// Item #31 / C2.1 R5：页面字段的纯展示逻辑。集中在这里以便单元测试覆盖
// “来源分类、费用、有效保护、保证金口径、首见时间、决策/订单关联”的实际输出。

export type PositionSourceCategory =
  | 'model'
  | 'exchange_stop'
  | 'imported_legacy'
  | 'dev_validation'
  | 'unattributed'
  | 'caller_pending'

const sourceKey: Record<PositionSourceCategory, string> = {
  model: 'positionSources.model',
  exchange_stop: 'positionSources.exchangeStop',
  imported_legacy: 'positionSources.importedLegacy',
  dev_validation: 'positionSources.devValidation',
  unattributed: 'positionSources.unattributed',
  caller_pending: 'positionSources.callerPending',
}

// positionSourceCategory 按退出来源优先分类，其次看来源字段；没有可定位来源时
// 归为调用方待定位（不把未知冒充模型决策）。
export function positionSourceCategory(
  exitSource?: string,
  source?: string,
  sourceNote?: string
): PositionSourceCategory {
  const exit = (exitSource || '').trim().toLowerCase()
  const src = (source || '').trim().toLowerCase()
  const note = (sourceNote || '').trim().toLowerCase()
  if (exit === 'model') return 'model'
  if (exit === 'exchange_stop') return 'exchange_stop'
  if (exit === 'imported_legacy' || src === 'imported_legacy')
    return 'imported_legacy'
  if (exit === 'dev_validation' || src === 'dev_validation')
    return 'dev_validation'
  if (
    exit === 'unattributed' ||
    src === 'unattributed' ||
    note.includes('caller')
  ) {
    return 'unattributed'
  }
  return 'caller_pending'
}

export function positionSourceLabel(
  exitSource: string | undefined,
  source: string | undefined,
  sourceNote: string | undefined,
  language: Language
): string {
  return t(
    sourceKey[positionSourceCategory(exitSource, source, sourceNote)],
    language
  )
}

// formatSmallAmount 保留小额非零金额的精度（0.000000），不隐藏成 0.00。
export function formatSmallAmount(value?: number): string {
  if (value === undefined || value === null || !Number.isFinite(value))
    return '—'
  if (value === 0) return '0'
  const abs = Math.abs(value)
  if (abs >= 100) return value.toFixed(2)
  if (abs >= 0.01) return value.toFixed(4)
  return value.toFixed(6)
}

export function formatHoldingDuration(seconds?: number): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0)
    return '-'
  if (seconds < 60) return `${Math.floor(seconds)}s`
  const mins = Math.floor(seconds / 60)
  const secs = Math.floor(seconds % 60)
  if (mins < 60) return `${mins}m${secs.toString().padStart(2, '0')}s`
  const hours = Math.floor(mins / 60)
  return `${hours}h${(mins % 60).toString().padStart(2, '0')}m${secs.toString().padStart(2, '0')}s`
}

export function formatMoment(
  ms: number | undefined,
  language: Language
): string {
  if (!ms || !Number.isFinite(ms)) return '—'
  const locale = language === 'zh' ? 'zh-CN' : 'en-US'
  return new Date(ms).toLocaleString(locale, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}

export interface FeeView {
  entry: string
  exit: string
  funding: string
}

export function feeView(pos: Position, language: Language): FeeView {
  const label = (suffix: string, value?: number) =>
    `${suffix} ${formatSmallAmount(value)}`
  return {
    entry: label(
      t('currentPositionFields.entryFee', language),
      pos.entry_fee ?? 0
    ),
    exit: label(
      t('currentPositionFields.exitFee', language),
      pos.exit_fee ?? 0
    ),
    funding: label(
      t('currentPositionFields.fundingFee', language),
      pos.funding_fee ?? 0
    ),
  }
}

export const DEFAULT_PROTECTION_STALE_AFTER_MS = 90_000

export type ProtectionDisplayState =
  | 'both_active'
  | 'sl_only'
  | 'tp_only'
  | 'missing'
  | 'unreadable'
  | 'not_captured'
  | 'stale'

export type ProtectionTone = 'ok' | 'warn' | 'danger' | 'muted'

export interface ProtectionView {
  state: ProtectionDisplayState
  tone: ProtectionTone
  isFullyProtected: boolean
  isStale: boolean
  stopLoss: string
  takeProfit: string
  status: string
  capturedAt: string
}

export type ProtectionSnapshotInput = Pick<
  Position,
  | 'stop_loss'
  | 'take_profit'
  | 'protection_status'
  | 'protection_coverage_valid'
  | 'protection_reason'
  | 'protection_captured_at_ms'
  | 'protection_stale_after_ms'
>

// protectionView 只消费后端有效保护快照枚举与采集时效；
// 严禁把“接口读取成功”冒充为“双边有效”：仅止损、仅止盈、缺失、不可读、未采集与快照过期均单独呈现。
export function protectionView(
  pos: ProtectionSnapshotInput,
  language: Language,
  nowMs: number = Date.now()
): ProtectionView {
  const price = (value?: number) =>
    value !== undefined && Number.isFinite(value) && value > 0
      ? String(value)
      : '—'
  const sl = price(pos.stop_loss)
  const tp = price(pos.take_profit)
  const capturedAtMs = pos.protection_captured_at_ms
  const capturedAt = formatMoment(capturedAtMs, language)
  const withReason = (label: string) =>
    pos.protection_reason ? `${label}: ${pos.protection_reason}` : label

  const build = (
    state: ProtectionDisplayState,
    tone: ProtectionTone,
    status: string,
    opts?: { isFullyProtected?: boolean; isStale?: boolean }
  ): ProtectionView => ({
    state,
    tone,
    isFullyProtected: opts?.isFullyProtected ?? false,
    isStale: opts?.isStale ?? false,
    stopLoss: sl,
    takeProfit: tp,
    status,
    capturedAt,
  })

  if (pos.protection_status === 'unreadable') {
    return build(
      'unreadable',
      'danger',
      withReason(t('currentPositionFields.unreadable', language))
    )
  }

  if (!capturedAtMs || pos.protection_status === 'not_captured') {
    return build(
      'not_captured',
      'muted',
      t('currentPositionFields.notCaptured', language)
    )
  }

  const staleAfterMs =
    pos.protection_stale_after_ms && pos.protection_stale_after_ms > 0
      ? pos.protection_stale_after_ms
      : DEFAULT_PROTECTION_STALE_AFTER_MS
  if (nowMs - capturedAtMs > staleAfterMs) {
    return build('stale', 'warn', t('currentPositionFields.stale', language), {
      isStale: true,
    })
  }

  const coverageValid = pos.protection_coverage_valid === true
  switch (pos.protection_status) {
    case 'both_active':
      if (coverageValid && sl !== '—' && tp !== '—') {
        return build(
          'both_active',
          'ok',
          t('currentPositionFields.bothActive', language),
          { isFullyProtected: true }
        )
      }
      return build(
        'unreadable',
        'danger',
        withReason(t('currentPositionFields.unreadable', language))
      )
    case 'sl_only':
      return build(
        'sl_only',
        'warn',
        withReason(t('currentPositionFields.slOnly', language))
      )
    case 'tp_only':
      return build(
        'tp_only',
        'danger',
        withReason(t('currentPositionFields.tpOnly', language))
      )
    case 'missing':
      return build(
        'missing',
        'danger',
        withReason(t('currentPositionFields.missing', language))
      )
    default:
      return build(
        'unreadable',
        'danger',
        withReason(t('currentPositionFields.unreadable', language))
      )
  }
}

export function marginBasisLabel(pos: Position, language: Language): string {
  const amount = formatSmallAmount(pos.margin_used)
  const basis =
    pos.margin_basis === 'estimated'
      ? t('currentPositionFields.estimated', language)
      : '—'
  return `${amount} · ${basis}`
}

export function firstSeenLabel(pos: Position, language: Language): string {
  if (!pos.first_seen_ms) return '—'
  const source =
    pos.first_seen_source === 'runtime'
      ? t('currentPositionFields.sourceRuntime', language)
      : t('currentPositionFields.sourceDb', language)
  return `${formatMoment(pos.first_seen_ms, language)} · ${source}`
}

export function entrySourceLabel(pos: Position): string {
  return pos.entry_time_source ? pos.entry_time_source : '—'
}

export interface AssociationView {
  source: string
  decisions: string
  links: string[]
}

// historicalAssociationView 把已平仓行的来源、开/平决策 ID 与
// 订单/成交/条件单关联整理成可见文本（不是 tooltip）。
export function historicalAssociationView(
  pos: HistoricalPosition,
  language: Language
): AssociationView {
  const source = positionSourceLabel(
    pos.exit_source,
    pos.source,
    pos.source_note,
    language
  )
  const open =
    pos.open_decision_id && pos.open_decision_id > 0
      ? `#${pos.open_decision_id}`
      : t('currentPositionFields.none', language)
  const close =
    pos.close_decision_id && pos.close_decision_id > 0
      ? `#${pos.close_decision_id}`
      : t('currentPositionFields.none', language)
  const links: string[] = []
  if (pos.entry_order_id) {
    links.push(
      `${t('currentPositionFields.entryLink', language)}: ${pos.entry_order_id}`
    )
  }
  if (pos.exit_order_id) {
    links.push(
      `${t('currentPositionFields.exitLink', language)}: ${pos.exit_order_id}`
    )
  }
  if (pos.stop_order_id) {
    links.push(
      `${t('currentPositionFields.stopOrder', language)}: ${pos.stop_order_id}${
        pos.stop_order_source ? ` (${pos.stop_order_source})` : ''
      }`
    )
  }
  return {
    source,
    decisions: `${t('currentPositionFields.open', language)} ${open} · ${t('currentPositionFields.close', language)} ${close}`,
    links,
  }
}

// statsWindowLabel 说明统计范围与起止时刻：trader、全部已平仓或指定运行段。
export function statsWindowLabel(
  traderId: string,
  stats: {
    scope?: string
    run_id?: string
    window_start_ms?: number
    window_end_ms?: number
    initial_balance?: number
    pnl_basis?: string
    funding_recorded?: number
    funding_unavailable?: number
  },
  language: Language
): string {
  const scope =
    stats.scope === 'run'
      ? `${t('currentPositionFields.run', language)}: ${stats.run_id || '—'}`
      : t('currentPositionFields.allRuns', language)
  const start = formatMoment(stats.window_start_ms, language)
  const end = formatMoment(stats.window_end_ms, language)
  const baseline =
    stats.initial_balance && stats.initial_balance > 0
      ? `${stats.initial_balance} USDT`
      : '—'
  return `${traderId} · ${scope} · ${start} → ${end} · ${t('currentPositionFields.baseline', language)} ${baseline} · ${
    stats.pnl_basis || 'net'
  }`
}
