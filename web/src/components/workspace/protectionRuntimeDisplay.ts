import { t, type Language } from '../../i18n/translations'
import type {
  KeeperMonitorState,
  KeeperState,
  ProtectionIssue,
  TraderRuntimeStatus,
} from '../../types'

export interface ProtectionRuntimeInput {
  isRunning: boolean
  runtimeStatus?: TraderRuntimeStatus
  quietStopped?: boolean
  positionSnapshotKnown?: boolean
  positionCount?: number
  pendingIntents?: number
  pendingStopOps?: number
  activeProtectionReplacements?: number
  keeperState?: KeeperState | string
  protectionMonitorState?: KeeperMonitorState | string
  openBlocked?: boolean
  safeMode?: boolean
  alertReasons?: ProtectionIssue[]
}

export interface RuntimeRiskItem {
  key: string
  text: string
  tone: 'neutral' | 'warning' | 'danger'
}

export interface ProtectionRuntimeView {
  runtimeLabel: string
  keeperLabel: string | null
  keeperTone: 'neutral' | 'warning' | 'danger'
  hideMonitorNoise: boolean
  riskItems: RuntimeRiskItem[]
  openBlockedLabel: string | null
  safeModeLabel: string | null
}

const RUNTIME_LABEL_KEYS: Record<TraderRuntimeStatus, string> = {
  running: 'workspace.overview.statusRunning',
  recovering: 'workspace.overview.statusRecovering',
  restricted: 'workspace.overview.statusRestricted',
  failed: 'workspace.keeper.runtimeAbnormal',
  stopped: 'workspace.overview.statusStopped',
}

type RiskTone = 'neutral' | 'warning' | 'danger'

function finiteCount(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

function countLabel(
  baseKey: string,
  genericKey: string,
  count: unknown,
  language: Language
): string {
  const parsed =
    typeof count === 'string' && count.trim() !== '' ? Number(count) : count
  const n = finiteCount(parsed)
  return n !== null
    ? t(baseKey, language, { count: n })
    : t(genericKey, language)
}

function coverageReasonLabel(
  code: string,
  params: Record<string, string> | undefined,
  language: Language
): string {
  const kind = params?.kind
  const isSl = kind === 'stop_loss'
  const isTp = kind === 'take_profit'
  let base: string | null = null
  if (code === 'missing') {
    base = t(
      isTp ? 'workspace.positions.coverage.tpMissing' : 'workspace.positions.coverage.slMissingAlert',
      language
    )
  } else if (code === 'coverage_short') {
    base = t(
      isTp ? 'workspace.positions.coverage.tpShortAlert' : 'workspace.positions.coverage.slShortAlert',
      language
    )
  } else if (code === 'wrong_side') {
    base = t(
      isTp ? 'workspace.positions.coverage.tpWrongSide' : 'workspace.positions.coverage.slWrongSide',
      language
    )
  } else if (code === 'unreadable_quantity') {
    base = t(
      isTp ? 'workspace.positions.coverage.tpUnreadable' : 'workspace.positions.coverage.slUnreadable',
      language
    )
  }
  if (!base) return t('workspace.keeper.riskToReview', language)
  const symbol = params?.symbol?.trim()
  if (symbol) return `${base} · ${symbol}`
  if (!isSl && !isTp && kind) return base
  return base
}

function mapReasonItem(
  code: string,
  params: Record<string, string> | undefined,
  language: Language
): RuntimeRiskItem | null {
  switch (code) {
    case 'keeper_interrupted':
    case 'keeper_unknown':
      return null
    case 'position_snapshot_unknown':
      return {
        key: '',
        text: t('workspace.keeper.positionSnapshotUnknown', language),
        tone: 'warning',
      }
    case 'position_count_nonzero':
      return {
        key: '',
        text: countLabel(
          'workspace.keeper.positionCountNonzero',
          'workspace.keeper.positionCountNonzeroGeneric',
          params?.count,
          language
        ),
        tone: 'warning',
      }
    case 'pending_intents':
      return {
        key: '',
        text: countLabel(
          'workspace.keeper.pendingIntents',
          'workspace.keeper.pendingIntentsGeneric',
          params?.count,
          language
        ),
        tone: 'warning',
      }
    case 'pending_stop_ops':
      return {
        key: '',
        text: countLabel(
          'workspace.keeper.pendingStopOps',
          'workspace.keeper.pendingStopOpsGeneric',
          params?.count,
          language
        ),
        tone: 'warning',
      }
    case 'active_protection_replacements':
      return {
        key: '',
        text: countLabel(
          'workspace.keeper.activeProtectionReplacements',
          'workspace.keeper.activeProtectionReplacementsGeneric',
          params?.count,
          language
        ),
        tone: 'warning',
      }
    case 'position_read_failed':
    case 'protection_read_failed': {
      const base = t('workspace.keeper.readFailed', language)
      const symbol = params?.symbol?.trim()
      return {
        key: '',
        text: symbol ? `${base} · ${symbol}` : base,
        tone: 'danger',
      }
    }
    case 'push_disconnected':
      return null
    case 'missing':
    case 'coverage_short':
    case 'wrong_side':
    case 'unreadable_quantity':
      return {
        key: '',
        text: coverageReasonLabel(code, params, language),
        tone: 'warning',
      }
    case 'not_captured': {
      const base = t('workspace.keeper.notCaptured', language)
      const symbol = params?.symbol?.trim()
      return {
        key: '',
        text: symbol ? `${base} · ${symbol}` : base,
        tone: 'neutral',
      }
    }
    default:
      return {
        key: '',
        text: t('workspace.keeper.riskToReview', language),
        tone: 'warning',
      }
  }
}

function dedupeItems(items: Array<RuntimeRiskItem | null>): RuntimeRiskItem[] {
  const seen = new Set<string>()
  const out: RuntimeRiskItem[] = []
  for (const item of items) {
    if (!item || seen.has(item.text)) continue
    seen.add(item.text)
    out.push({ ...item, key: item.text })
  }
  return out
}

export function buildProtectionRuntimeDisplay(
  input: ProtectionRuntimeInput,
  language: Language
): ProtectionRuntimeView {
  const status: TraderRuntimeStatus =
    input.runtimeStatus ?? (input.isRunning ? 'running' : 'stopped')
  const runtimeLabel = t(RUNTIME_LABEL_KEYS[status], language)
  const openBlockedLabel = input.openBlocked
    ? t('workspace.overview.riskOpensBlocked', language)
    : null
  const safeModeLabel = input.safeMode
    ? t('workspace.overview.riskSafeMode', language)
    : null

  const countsZero = [
    input.positionCount,
    input.pendingIntents,
    input.pendingStopOps,
    input.activeProtectionReplacements,
  ].every((v) => v === undefined || v === 0)

  const quietStopVerified =
    !input.isRunning &&
    input.quietStopped === true &&
    input.positionSnapshotKnown !== false &&
    !input.openBlocked &&
    countsZero

  if (quietStopVerified) {
    return {
      runtimeLabel,
      keeperLabel: null,
      keeperTone: 'neutral',
      hideMonitorNoise: true,
      riskItems: [],
      openBlockedLabel,
      safeModeLabel,
    }
  }

  const reasons = Array.isArray(input.alertReasons) ? input.alertReasons : []
  const hasReadFailure = reasons.some(
    (r) =>
      r?.code === 'protection_read_failed' ||
      r?.code === 'position_read_failed'
  )
  const hasPushDisconnected = reasons.some(
    (r) => r?.code === 'push_disconnected'
  )

  if (input.isRunning) {
    const mapped = reasons.map((r) =>
      mapReasonItem(r?.code ?? '', r?.params, language)
    )
    const items: Array<RuntimeRiskItem | null> = []
    if (hasPushDisconnected && !hasReadFailure) {
      items.push({
        key: '',
        text: t('workspace.keeper.monitorDegraded', language),
        tone: 'warning',
      })
    }
    items.push(...mapped)
    const riskItems = dedupeItems(items)
    if (
      riskItems.length === 0 &&
      (input.protectionMonitorState === 'unknown' ||
        input.protectionMonitorState === 'stopped' ||
        input.protectionMonitorState === 'unmonitored' ||
        input.protectionMonitorState === 'unsupported')
    ) {
      riskItems.push({
        key: '',
        text: t('workspace.keeper.monitorStatusUnknown', language),
        tone: 'warning',
      })
    }
    return {
      runtimeLabel,
      keeperLabel: null,
      keeperTone: 'neutral',
      hideMonitorNoise: false,
      riskItems,
      openBlockedLabel,
      safeModeLabel,
    }
  }

  const flatUnknownSnapshot =
    input.positionCount === 0 &&
    input.positionSnapshotKnown === false &&
    input.keeperState !== 'interrupted' &&
    input.keeperState !== 'unknown'

  let keeperLabel: string | null
  let keeperTone: RiskTone
  if (input.keeperState === 'interrupted') {
    keeperLabel = t('workspace.keeper.keeperInterrupted', language)
    keeperTone = 'warning'
  } else if (
    input.keeperState === 'active' &&
    input.positionSnapshotKnown !== false
  ) {
    keeperLabel = t('workspace.keeper.keeperActive', language)
    keeperTone = 'neutral'
  } else if (flatUnknownSnapshot) {
    keeperLabel = null
    keeperTone = 'neutral'
  } else {
    keeperLabel = t('workspace.keeper.keeperUnknown', language)
    keeperTone = 'warning'
  }

  const mappedReasons = reasons.map((r) =>
    mapReasonItem(r?.code ?? '', r?.params, language)
  )
  if (flatUnknownSnapshot) {
    mappedReasons.unshift(
      mapReasonItem('position_snapshot_unknown', undefined, language)
    )
  }
  const riskItems = dedupeItems(mappedReasons)
  if (
    hasPushDisconnected &&
    riskItems.length === 0 &&
    keeperTone === 'neutral' &&
    input.positionSnapshotKnown !== false
  ) {
    riskItems.push({
      key: '',
      text: t('workspace.keeper.monitorPushDisconnected', language),
      tone: 'neutral',
    })
  }

  return {
    runtimeLabel,
    keeperLabel,
    keeperTone,
    hideMonitorNoise: false,
    riskItems,
    openBlockedLabel,
    safeModeLabel,
  }
}
