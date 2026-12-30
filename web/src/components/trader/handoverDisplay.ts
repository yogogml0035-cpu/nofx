import { t, type Language } from '../../i18n/translations'
import type {
  HandoverChoice,
  Position,
  StartConfirmDecision,
  StartContextPosition,
  StartContextResponse,
  StartConfirmOutcome,
} from '../../types'
import { formatMoment } from './positionDisplay'

export type HandoverUiChoice = '' | HandoverChoice | 'keep_restriction'

export function canonicalPositionKey(symbol: string, side: string): string {
  const sym = symbol.trim().toUpperCase().replace(/_/g, '')
  const normalizedSide = side.trim().toLowerCase()
  return `${sym}:${normalizedSide}`
}

export function indexStartContextPositions(
  context?: StartContextResponse | null
): Map<string, StartContextPosition> {
  const map = new Map<string, StartContextPosition>()
  if (!context?.positions) return map
  for (const pos of context.positions) {
    map.set(canonicalPositionKey(pos.contract || pos.symbol, pos.side), pos)
    map.set(canonicalPositionKey(pos.symbol, pos.side), pos)
  }
  return map
}

export function findLifecyclePosition(
  pos: Pick<Position, 'symbol' | 'side'>,
  index: Map<string, StartContextPosition>
): StartContextPosition | undefined {
  return index.get(canonicalPositionKey(pos.symbol, pos.side))
}

export function isActiveNoTouch(pos: StartContextPosition): boolean {
  return pos.restriction.type === 'no_touch' && pos.restriction.active
}

export function isManualOnly(pos: StartContextPosition): boolean {
  return pos.restriction.type === 'manual_only'
}

export function driftReasonLabel(reason: string, language: Language): string {
  switch (reason) {
    case 'expired':
      return t('workspace.positions.driftExpired', language)
    case 'positions_changed':
      return t('workspace.positions.driftPositions', language)
    case 'protection_changed':
      return t('workspace.positions.driftProtection', language)
    case 'pending_orders_changed':
      return t('workspace.positions.driftPendingOrders', language)
    case 'restriction_changed':
      return t('workspace.positions.driftRestriction', language)
    case 'version_changed':
      return t('workspace.positions.driftVersion', language)
    case 'account_changed':
      return t('workspace.positions.driftAccount', language)
    case 'scope_changed':
      return t('workspace.positions.driftScope', language)
    case 'revision_changed':
      return t('workspace.positions.driftRevision', language)
    default:
      return t('workspace.positions.driftGeneric', language)
  }
}

export function originLabel(
  pos: StartContextPosition,
  language: Language
): string {
  switch (pos.origin) {
    case 'self':
      return t('workspace.positions.originSelf', language)
    case 'predecessor':
      return t('workspace.positions.originPredecessor', language, {
        id: pos.predecessor_trader_id
          ? pos.predecessor_trader_id.slice(0, 8)
          : '—',
      })
    case 'external':
      return t('workspace.positions.originExternal', language)
    default:
      return t('workspace.positions.originUnknown', language)
  }
}

export function restrictionLabel(
  pos: StartContextPosition,
  language: Language
): string {
  if (pos.restriction.type === 'manual_only') {
    return t('workspace.positions.restrictionManualOnly', language)
  }
  if (pos.restriction.type === 'no_touch') {
    const time =
      pos.restriction.until > 0
        ? formatMoment(pos.restriction.until, language)
        : '—'
    return pos.restriction.active
      ? t('workspace.positions.restrictionNoTouchActive', language, { time })
      : t('workspace.positions.restrictionNoTouchExpired', language, { time })
  }
  return t('workspace.positions.restrictionNone', language)
}

export function defaultUiChoiceForPosition(
  pos: StartContextPosition,
  initialOverride?: HandoverChoice
): HandoverUiChoice {
  if (initialOverride && pos.handover.choices.includes(initialOverride)) {
    return initialOverride
  }
  // Backend preserves timed no_touch + until only when the position is omitted
  // from decisions[] (internal keep_restriction). Defaulting to keep_restriction
  // avoids silently converting a timed no_touch into permanent manual_only.
  if (isActiveNoTouch(pos)) {
    return 'keep_restriction'
  }
  return pos.handover.default || ''
}

export function summarizeHandoverOutcome(
  context: StartContextResponse,
  submittedDecisions: StartConfirmDecision[],
  outcome: StartConfirmOutcome | undefined,
  language: Language
): { warnings: string[]; summary: string[] } {
  const warnings: string[] = []
  const summary: string[] = []
  if (!outcome) return { warnings, summary }

  const explicitChoices = new Map(
    submittedDecisions.map((d) => [d.lifecycle_id, d.choice])
  )
  const positionsById = new Map(
    context.positions.map((p) => [p.lifecycle_id, p])
  )

  const takenOverCount = outcome.taken_over?.length ?? 0
  if (takenOverCount > 0) {
    summary.push(
      t('workspace.positions.outcomeTakenOver', language, {
        count: takenOverCount,
      })
    )
  }

  // Ticket 10 places preserved timed no_touch lifecycles inside
  // handover.manual_only; cross-reference with reviewed restriction and
  // submitted decisions so we never mislabel them as permanent manual_only.
  const manualOnlyIds = outcome.manual_only ?? []
  let keptNoTouch = 0
  let permanentManual = 0
  for (const id of manualOnlyIds) {
    const pos = positionsById.get(id)
    if (pos && isActiveNoTouch(pos) && !explicitChoices.has(id)) {
      keptNoTouch += 1
    } else {
      permanentManual += 1
    }
  }
  if (keptNoTouch > 0) {
    summary.push(
      t('workspace.positions.outcomeKeptNoTouch', language, {
        count: keptNoTouch,
      })
    )
  }
  if (permanentManual > 0) {
    summary.push(
      t('workspace.positions.outcomeManualOnly', language, {
        count: permanentManual,
      })
    )
  }

  const unattributed = outcome.unattributed?.length ?? 0
  if (unattributed > 0) {
    warnings.push(
      t('workspace.positions.outcomeUnattributed', language, {
        count: unattributed,
      })
    )
  }
  if (outcome.protection_results && outcome.protection_results.length > 0) {
    const nonCovered = outcome.protection_results.filter(
      (line) => !line.endsWith(': covered')
    )
    if (nonCovered.length > 0) {
      warnings.push(
        t('workspace.positions.outcomeProtectionIssues', language, {
          details: nonCovered.join('; '),
        })
      )
    }
  }
  if (outcome.close_results && outcome.close_results.length > 0) {
    const nonClosed = outcome.close_results.filter(
      (line) => !line.endsWith(': closed')
    )
    if (nonClosed.length > 0) {
      warnings.push(
        t('workspace.positions.outcomeCloseIssues', language, {
          details: nonClosed.join('; '),
        })
      )
    }
  }

  return { warnings, summary }
}
