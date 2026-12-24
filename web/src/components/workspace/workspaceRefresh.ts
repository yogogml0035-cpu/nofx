import { mutate as globalMutate, type ScopedMutator } from 'swr'
import type { WorkspaceTraderSummary } from '../../types'

export function sortTradersRunningFirst(
  traders: WorkspaceTraderSummary[]
): WorkspaceTraderSummary[] {
  return [...traders].sort(
    (a, b) => Number(b.is_running) - Number(a.is_running)
  )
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

  const tasks: Promise<unknown>[] = []
  const mutatePrefix = (prefix: string) => {
    tasks.push(
      mutate((key) => typeof key === 'string' && key.startsWith(prefix))
    )
  }

  for (const scope of uniqueScopes) {
    if (scope.startsWith('trader:')) {
      const targetId = scope.slice('trader:'.length).trim()
      if (!targetId) continue
      tasks.push(mutate('workspace-summary'))
      tasks.push(mutate('traders-workspace'))
      tasks.push(mutate(`status-${targetId}`))
      tasks.push(mutate(`account-${targetId}`))
      tasks.push(mutate(`positions-${targetId}`))
      tasks.push(mutate(`statistics-${targetId}`))
      mutatePrefix(`decisions/latest-${targetId}-`)
      mutatePrefix('equity-histories-')
      continue
    }

    switch (scope) {
      case 'workspace_summary':
        tasks.push(mutate('workspace-summary'))
        mutatePrefix('equity-histories-')
        break
      case 'traders':
        tasks.push(mutate('workspace-summary'))
        tasks.push(mutate('traders-workspace'))
        tasks.push(mutate('traders'))
        tasks.push(mutate('traders-route'))
        mutatePrefix('equity-histories-')
        break
      case 'strategies':
        tasks.push(mutate('strategies'))
        mutatePrefix('strategies')
        break
      case 'status':
        if (selectedTraderId) {
          tasks.push(mutate(`status-${selectedTraderId}`))
        } else {
          mutatePrefix('status-')
        }
        break
      case 'account':
        if (selectedTraderId) {
          tasks.push(mutate(`account-${selectedTraderId}`))
        } else {
          mutatePrefix('account-')
        }
        break
      case 'positions':
        if (selectedTraderId) {
          tasks.push(mutate(`positions-${selectedTraderId}`))
        } else {
          mutatePrefix('positions-')
        }
        break
      case 'decisions':
        if (selectedTraderId) {
          mutatePrefix(`decisions/latest-${selectedTraderId}-`)
        } else {
          mutatePrefix('decisions/latest-')
        }
        break
      default:
        tasks.push(mutate(scope))
        break
    }
  }

  await Promise.all(tasks)
}
