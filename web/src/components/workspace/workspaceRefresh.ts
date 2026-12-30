import { mutate as globalMutate, type ScopedMutator } from 'swr'
import type { TraderRuntimeStatus, WorkspaceTraderSummary } from '../../types'

const RUNTIME_STATUS_ORDER: Record<TraderRuntimeStatus, number> = {
  running: 0,
  recovering: 1,
  restricted: 2,
  failed: 3,
  stopped: 4,
}

export function getEffectiveRuntimeStatus(trader: {
  runtime_status?: TraderRuntimeStatus
  is_running?: boolean
}): TraderRuntimeStatus {
  if (trader.runtime_status) return trader.runtime_status
  return trader.is_running ? 'running' : 'stopped'
}

export function sortTradersRunningFirst(
  traders: WorkspaceTraderSummary[]
): WorkspaceTraderSummary[] {
  return [...traders].sort(
    (a, b) =>
      RUNTIME_STATUS_ORDER[getEffectiveRuntimeStatus(a)] -
      RUNTIME_STATUS_ORDER[getEffectiveRuntimeStatus(b)]
  )
}

export function formatSignedContribution(
  raw: string | null | undefined,
  decimals = 2
): string | null {
  if (raw === null || raw === undefined || raw.trim() === '') return null
  const num = Number(raw)
  if (!Number.isFinite(num)) return null
  if (num === 0) return (0).toFixed(decimals)
  const sign = num > 0 ? '+' : '-'
  return `${sign}${Math.abs(num).toFixed(decimals)}`
}

export function getTraderAlertSeverity(
  trader: WorkspaceTraderSummary
): 'critical' | 'warning' | null {
  if (
    trader.protection_alert_level === 'critical' ||
    trader.open_blocked ||
    trader.safe_mode
  ) {
    return 'critical'
  }
  if (trader.protection_alert_level === 'warning') {
    return 'warning'
  }
  return null
}

export function getTraderAlertTooltip(
  trader: WorkspaceTraderSummary
): string | undefined {
  return (
    trader.open_block_reason ||
    trader.protection_alert_message ||
    trader.safe_mode_reason ||
    undefined
  )
}

export async function refreshWorkspaceScopes(
  scopes: string[],
  selectedTraderId?: string,
  mutate: ScopedMutator = globalMutate
): Promise<void> {
  const uniqueScopes = Array.from(new Set(scopes.filter(Boolean)))
  if (uniqueScopes.length === 0) return

  const exactKeys = new Set<string>()
  const keyPrefixes = new Set<string>()

  for (const scope of uniqueScopes) {
    if (scope.startsWith('trader:')) {
      const targetId = scope.slice('trader:'.length).trim()
      if (!targetId) continue
      exactKeys.add('workspace-summary')
      exactKeys.add(`status-${targetId}`)
      exactKeys.add(`account-${targetId}`)
      exactKeys.add(`positions-${targetId}`)
      exactKeys.add(`equity-history-${targetId}`)
      keyPrefixes.add(`decisions/latest-${targetId}-`)
      keyPrefixes.add('equity-histories-')
      keyPrefixes.add('workspace-contributions-')
      continue
    }

    switch (scope) {
      case 'workspace_summary':
        exactKeys.add('workspace-summary')
        keyPrefixes.add('equity-histories-')
        keyPrefixes.add('workspace-contributions-')
        break
      case 'traders':
        exactKeys.add('workspace-summary')
        exactKeys.add('traders')
        exactKeys.add('traders-route')
        keyPrefixes.add('equity-histories-')
        keyPrefixes.add('workspace-contributions-')
        break
      case 'strategies':
        exactKeys.add('workspace-summary')
        break
      case 'exchanges':
        exactKeys.add('exchanges-workspace')
        break
      case 'models':
        exactKeys.add('models-workspace')
        break
      case 'status':
        if (selectedTraderId) {
          exactKeys.add(`status-${selectedTraderId}`)
        } else {
          keyPrefixes.add('status-')
        }
        break
      case 'account':
        if (selectedTraderId) {
          exactKeys.add(`account-${selectedTraderId}`)
        } else {
          keyPrefixes.add('account-')
        }
        break
      case 'positions':
        if (selectedTraderId) {
          exactKeys.add(`positions-${selectedTraderId}`)
        } else {
          keyPrefixes.add('positions-')
        }
        break
      case 'decisions':
        if (selectedTraderId) {
          keyPrefixes.add(`decisions/latest-${selectedTraderId}-`)
        } else {
          keyPrefixes.add('decisions/latest-')
        }
        break
      default:
        exactKeys.add(scope)
        break
    }
  }

  const normalizedPrefixes = Array.from(keyPrefixes).filter(
    (prefix, _, all) =>
      !all.some((other) => other !== prefix && prefix.startsWith(other))
  )

  const tasks: Promise<unknown>[] = []
  for (const key of exactKeys) {
    if (normalizedPrefixes.some((prefix) => key.startsWith(prefix))) {
      continue
    }
    tasks.push(mutate(key))
  }
  for (const prefix of normalizedPrefixes) {
    tasks.push(
      mutate((key) => typeof key === 'string' && key.startsWith(prefix))
    )
  }

  await Promise.all(tasks)
}
