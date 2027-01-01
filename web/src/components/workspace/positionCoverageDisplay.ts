import { t, type Language } from '../../i18n/translations'
import type { ProtectionIssue, StartContextPosition } from '../../types'
import { DEFAULT_PROTECTION_STALE_AFTER_MS } from '../trader/positionDisplay'
import { formatPrice, formatQuantity } from '../../utils/format'

export type SideCoverageState =
  | 'full'
  | 'short'
  | 'missing'
  | 'wrong_side'
  | 'unreadable'
  | 'not_captured'
  | 'stale'

export interface SideView {
  state: SideCoverageState
  label: string
  coveredText: string | null
  priceText: string | null
}

export interface CoverageDisplayPosition {
  symbol: string
  side?: string
  quantity?: number
  position_quantity?: number
  stop_loss_covered_quantity?: number
  take_profit_covered_quantity?: number
  observed_stop_loss_price?: number
  observed_take_profit_price?: number
  stop_loss?: number
  take_profit?: number
  protection_status?: string
  protection_coverage_valid?: boolean
  protection_captured_at_ms?: number
  protection_stale_after_ms?: number
  issues?: ProtectionIssue[]
}

export interface PositionCoverageOptions {
  language: Language
  lp?: StartContextPosition | null
  hasAddProtectionHandler?: boolean
  nowMs?: number
}

export interface PositionCoverageView {
  sl: SideView
  tp: SideView
  slEffectivePrice: string
  tpEffectivePrice: string
  unit: string
  addProtectionAllowed: boolean
}

function isPositiveFinite(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0
}

function isNonNegativeFinite(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
}

export function positionBaseUnit(symbol: string): string {
  const compact = (symbol || '').toUpperCase().replace(/_/g, '')
  for (const suffix of ['USDT', 'USDC', 'BUSD', 'USD']) {
    if (compact.endsWith(suffix) && compact.length > suffix.length) {
      return compact.slice(0, -suffix.length)
    }
  }
  return compact || symbol
}

function resolvePrice(
  observed: unknown,
  fallback: unknown
): number | null {
  if (isPositiveFinite(observed)) return observed
  if (isPositiveFinite(fallback)) return fallback
  return null
}

function legacySide(
  kind: 'stop_loss' | 'take_profit',
  pos: CoverageDisplayPosition,
  language: Language
): SideView {
  const label = (state: SideCoverageState): string => {
    switch (state) {
      case 'full':
        return t(
          kind === 'stop_loss'
            ? 'workspace.positions.coverage.slFull'
            : 'workspace.positions.coverage.tpFull',
          language
        )
      case 'missing':
        return t(
          kind === 'stop_loss'
            ? 'workspace.positions.coverage.slMissing'
            : 'workspace.positions.coverage.tpMissing',
          language
        )
      case 'unreadable':
        return t(
          kind === 'stop_loss'
            ? 'workspace.positions.coverage.slUnreadable'
            : 'workspace.positions.coverage.tpUnreadable',
          language
        )
      default:
        return t('currentPositionFields.notCaptured', language)
    }
  }
  let state: SideCoverageState
  switch (pos.protection_status) {
    case 'both_active':
      state = pos.protection_coverage_valid !== false ? 'full' : 'not_captured'
      break
    case 'sl_only':
      state = kind === 'stop_loss' ? 'full' : 'missing'
      break
    case 'tp_only':
      state = kind === 'stop_loss' ? 'missing' : 'full'
      break
    case 'missing':
      state = 'missing'
      break
    case 'unreadable':
      state = 'unreadable'
      break
    default:
      state = 'not_captured'
      break
  }
  return { state, label: label(state), coveredText: null, priceText: null }
}

export function buildPositionCoverageDisplay(
  pos: CoverageDisplayPosition,
  options: PositionCoverageOptions
): PositionCoverageView {
  const { language, lp, nowMs = Date.now() } = options
  const unit = positionBaseUnit(pos.symbol)
  const issues = Array.isArray(pos.issues) ? pos.issues : []

  const slPrice = resolvePrice(pos.observed_stop_loss_price, pos.stop_loss)
  const tpPrice = resolvePrice(pos.observed_take_profit_price, pos.take_profit)
  const slEffectivePrice =
    slPrice !== null ? formatPrice(slPrice) : '—'
  const tpEffectivePrice =
    tpPrice !== null ? formatPrice(tpPrice) : '—'

  const qty = isPositiveFinite(pos.position_quantity)
    ? pos.position_quantity
    : isPositiveFinite(pos.quantity)
      ? pos.quantity
      : null

  const staleAfterMs =
    isPositiveFinite(pos.protection_stale_after_ms)
      ? pos.protection_stale_after_ms
      : DEFAULT_PROTECTION_STALE_AFTER_MS
  const isStale =
    typeof pos.protection_captured_at_ms === 'number' &&
    Number.isFinite(pos.protection_captured_at_ms) &&
    nowMs - pos.protection_captured_at_ms > staleAfterMs

  const globalNotCaptured =
    pos.protection_status === 'not_captured' ||
    issues.some((i) => i?.code === 'not_captured' && !i?.params?.kind)
  const lpUnreadable = lp?.protection?.readable === false

  const buildSide = (kind: 'stop_loss' | 'take_profit'): SideView => {
    const isSl = kind === 'stop_loss'
    const covered = isSl
      ? pos.stop_loss_covered_quantity
      : pos.take_profit_covered_quantity
    const coveredQty = isNonNegativeFinite(covered) ? covered : null
    const coveredText =
      coveredQty !== null && qty !== null
        ? `${formatQuantity(coveredQty)} / ${formatQuantity(qty)} ${unit}`
        : null

    const partialObserved = isSl
      ? pos.observed_stop_loss_price
      : pos.observed_take_profit_price
    const partialPriceText = isPositiveFinite(partialObserved)
      ? t(
          isSl
            ? 'workspace.positions.coverage.partialSlPrice'
            : 'workspace.positions.coverage.partialTpPrice',
          language,
          { price: formatPrice(partialObserved) }
        )
      : t('workspace.positions.coverage.partialPriceUnknown', language)

    const sideIssues = issues.filter(
      (i) => i && i.params?.kind === kind
    )
    const withMeta = (v: Omit<SideView, 'coveredText'>): SideView => ({
      ...v,
      coveredText,
    })
    const hasFullSideQty =
      coveredQty !== null &&
      qty !== null &&
      coveredQty + 1e-9 >= qty * (1 - 1e-6)
    const hasSideProof =
      hasFullSideQty || sideIssues.some((i) => i.code === 'coverage_short')
    const hasOtherSideUnreadable = issues.some(
      (i) =>
        i &&
        i.code === 'unreadable_quantity' &&
        (i.params?.kind === 'stop_loss' || i.params?.kind === 'take_profit') &&
        i.params?.kind !== kind
    )
    const globalUnreadableFallback =
      pos.protection_status === 'unreadable' &&
      (!hasSideProof || !hasOtherSideUnreadable)

    if (
      globalNotCaptured ||
      sideIssues.some((i) => i.code === 'not_captured')
    ) {
      return withMeta({
        state: 'not_captured',
        label: t('currentPositionFields.notCaptured', language),
        priceText: null,
      })
    }

    if (
      lpUnreadable ||
      globalUnreadableFallback ||
      sideIssues.some((i) => i.code === 'unreadable_quantity')
    ) {
      return withMeta({
        state: 'unreadable',
        label: t(
          isSl
            ? 'workspace.positions.coverage.slUnreadable'
            : 'workspace.positions.coverage.tpUnreadable',
          language
        ),
        priceText: null,
      })
    }

    if (isStale) {
      return withMeta({
        state: 'stale',
        label: t('currentPositionFields.stale', language),
        priceText: null,
      })
    }

    const shortIssue = sideIssues.find(
      (i) =>
        i.code === 'coverage_short' ||
        i.code === 'missing' ||
        i.code === 'wrong_side'
    )
    if (shortIssue?.code === 'wrong_side') {
      return withMeta({
        state: 'wrong_side',
        label: t(
          isSl
            ? 'workspace.positions.coverage.slWrongSide'
            : 'workspace.positions.coverage.tpWrongSide',
          language
        ),
        priceText: null,
      })
    }
    if (shortIssue?.code === 'missing') {
      return withMeta({
        state: 'missing',
        label: t(
          isSl
            ? 'workspace.positions.coverage.slMissing'
            : 'workspace.positions.coverage.tpMissing',
          language
        ),
        priceText: null,
      })
    }
    if (shortIssue?.code === 'coverage_short') {
      return withMeta({
        state: 'short',
        label:
          coveredQty !== null && qty !== null
            ? t(
                isSl
                  ? 'workspace.positions.coverage.slShort'
                  : 'workspace.positions.coverage.tpShort',
                language,
                {
                  covered: formatQuantity(coveredQty),
                  qty: formatQuantity(qty),
                  unit,
                }
              )
            : t(
                isSl
                  ? 'workspace.positions.coverage.slShortAlert'
                  : 'workspace.positions.coverage.tpShortAlert',
                language
              ),
        priceText: partialPriceText,
      })
    }

    if (coveredQty !== null && qty !== null) {
      if (coveredQty + 1e-9 >= qty * (1 - 1e-6)) {
        return withMeta({
          state: 'full',
          label: t(
            isSl
              ? 'workspace.positions.coverage.slFull'
              : 'workspace.positions.coverage.tpFull',
            language
          ),
          priceText: null,
        })
      }
      return withMeta({
        state: 'short',
        label: t(
          isSl
            ? 'workspace.positions.coverage.slShort'
            : 'workspace.positions.coverage.tpShort',
          language,
          {
            covered: formatQuantity(coveredQty),
            qty: formatQuantity(qty),
            unit,
          }
        ),
        priceText: partialPriceText,
      })
    }

    return withMeta(legacySide(kind, pos, language))
  }

  const sl = buildSide('stop_loss')
  const tp = buildSide('take_profit')

  const hasSlUnreadableIssue = issues.some(
    (i) =>
      i &&
      i.code === 'unreadable_quantity' &&
      i.params?.kind === 'stop_loss'
  )
  const hasSlNotCapturedIssue = issues.some(
    (i) =>
      i &&
      i.code === 'not_captured' &&
      (!i.params?.kind || i.params.kind === 'stop_loss')
  )

  const addProtectionAllowed =
    Boolean(lp) &&
    lp?.handover?.choices?.includes('add_protection') === true &&
    options.hasAddProtectionHandler === true &&
    lp?.protection?.readable === true &&
    lp.protection.status !== 'unreadable' &&
    pos.protection_status !== 'unreadable' &&
    pos.protection_status !== 'not_captured' &&
    !hasSlUnreadableIssue &&
    !hasSlNotCapturedIssue &&
    (sl.state === 'short' || sl.state === 'missing')

  return {
    sl,
    tp,
    slEffectivePrice,
    tpEffectivePrice,
    unit,
    addProtectionAllowed,
  }
}
