import type {
  WorkspaceEquityHistoryBatchResponse,
  WorkspaceSummary,
} from '../../types'
import { API_BASE, httpClient } from './helpers'

export const workspaceApi = {
  async getWorkspaceSummary(silent?: boolean): Promise<WorkspaceSummary> {
    const result = await httpClient.request<WorkspaceSummary>(
      `${API_BASE}/workspace/summary`,
      { silent }
    )
    if (!result.success) throw new Error('Failed to fetch workspace summary')
    return result.data!
  },

  async getWorkspaceEquityHistoryBatch(
    traderIds?: string[],
    hours?: number
  ): Promise<WorkspaceEquityHistoryBatchResponse> {
    const body: { trader_ids?: string[]; hours?: number } = {}
    if (traderIds && traderIds.length > 0) {
      body.trader_ids = traderIds
    }
    if (hours !== undefined) {
      body.hours = hours
    }
    const result = await httpClient.post<WorkspaceEquityHistoryBatchResponse>(
      `${API_BASE}/workspace/equity-history-batch`,
      body
    )
    if (!result.success)
      throw new Error('Failed to fetch workspace batch equity history')
    return result.data!
  },
}
