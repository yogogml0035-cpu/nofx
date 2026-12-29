import type {
  WorkspaceEquityHistoryBatchResponse,
  WorkspaceRecoveryResolveRequest,
  WorkspaceRecoveryResolveResponse,
  WorkspaceRecoveryResponse,
  WorkspaceSummary,
} from '../../types'
import { API_BASE, httpClient } from './helpers'

export const workspaceApi = {
  async getWorkspaceSummary(
    silent?: boolean,
    hours?: number
  ): Promise<WorkspaceSummary> {
    const options: { silent?: boolean; params?: { hours: number } } = {
      silent,
    }
    if (hours !== undefined) options.params = { hours }
    const result = await httpClient.request<WorkspaceSummary>(
      `${API_BASE}/workspace/summary`,
      options
    )
    if (!result.success) throw new Error('Failed to fetch workspace summary')
    return result.data!
  },

  async getWorkspaceEquityHistoryBatch(
    traderIds?: string[],
    hours?: number,
    to?: string,
    revision?: number
  ): Promise<WorkspaceEquityHistoryBatchResponse> {
    let currentRevision = revision
    for (let attempt = 0; attempt < 3; attempt += 1) {
      const body: {
        trader_ids?: string[]
        hours?: number
        to?: string
        revision?: number
      } = {}
      if (traderIds && traderIds.length > 0) body.trader_ids = traderIds
      if (hours !== undefined) body.hours = hours
      if (to !== undefined) body.to = to
      if (currentRevision !== undefined) body.revision = currentRevision

      const result = await httpClient.post<WorkspaceEquityHistoryBatchResponse>(
        `${API_BASE}/workspace/equity-history-batch`,
        body
      )
      if (result.success) return result.data!
      if (result.statusCode === 409) {
        const nextRevision = Number(result.details?.revision)
        if (
          Number.isFinite(nextRevision) &&
          nextRevision !== currentRevision
        ) {
          // Re-fetch the whole batch under the new revision. Never merge a
          // stale response fragment with data from another revision.
          currentRevision = nextRevision
          continue
        }
      }
      const message =
        typeof result.details?.error === 'string'
          ? result.details.error
          : result.message
      throw new Error(
        message || 'Failed to fetch workspace batch equity history'
      )
    }
    throw new Error(
      'Failed to refresh workspace batch equity history after revision change'
    )
  },

  async getWorkspaceRecovery(
    silent?: boolean
  ): Promise<WorkspaceRecoveryResponse | null> {
    const result = await httpClient.request<WorkspaceRecoveryResponse>(
      `${API_BASE}/workspace/recovery`,
      { silent }
    )
    if (result.success) return result.data ?? null
    if (result.statusCode === 404) return null
    const message =
      typeof result.details?.error === 'string'
        ? result.details.error
        : result.message
    throw new Error(message || 'Failed to fetch workspace recovery status')
  },

  async resolveWorkspaceRecoveryConflict(
    request: WorkspaceRecoveryResolveRequest
  ): Promise<WorkspaceRecoveryResolveResponse> {
    const result = await httpClient.post<WorkspaceRecoveryResolveResponse>(
      `${API_BASE}/workspace/recovery/conflicts/resolve`,
      request
    )
    if (!result.success) {
      const message =
        typeof result.details?.error === 'string'
          ? result.details.error
          : result.message
      throw new Error(message || 'Failed to resolve recovery conflict')
    }
    return result.data!
  },
}
