import { useState } from 'react'
import {
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Loader2,
  TriangleAlert,
  XCircle,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import { parseToolState } from '../../lib/api/agent'
import type { AgentStep } from '../../types/agent'
import type { AgentToolCallTrace, AgentToolState } from '../../types'
import { Badge } from '@/components/ui/badge'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { TOOL_KIND_KEYS, formatToolKindLabel } from './proposalV2Labels'

export interface ToolTraceBarProps {
  toolCalls?: AgentToolCallTrace[]
  steps?: AgentStep[]
  streaming?: boolean
  language: Language
}

export interface ToolTraceGroup {
  kind: string
  total: number
  failedCount: number
  unknownCount: number
  runningCount: number
  pendingCount: number
  completedCount: number
}

const STATE_RANK: Record<AgentToolState, number> = {
  running: 0,
  pending_confirmation: 1,
  unknown: 2,
  completed: 3,
  failed: 4,
}

function mergeToolState(
  prev: AgentToolState,
  next: AgentToolState
): AgentToolState {
  if (prev === 'failed' || next === 'failed') return 'failed'
  if (next === 'running') return prev
  if (prev === 'running') return next
  return STATE_RANK[next] > STATE_RANK[prev] ? next : prev
}

export function groupToolTrace(
  toolCalls?: AgentToolCallTrace[],
  streaming?: boolean
): ToolTraceGroup[] {
  const byCallId = new Map<string, { kind: string; state: AgentToolState }>()
  for (const item of toolCalls ?? []) {
    if (!item || typeof item.call_id !== 'string') continue
    const callId = item.call_id.trim()
    if (!callId) continue
    const rawKind = typeof item.kind === 'string' ? item.kind.trim() : ''
    const kind = rawKind && TOOL_KIND_KEYS.has(rawKind) ? rawKind : 'other'
    const state = parseToolState(item.state)
    const prev = byCallId.get(callId)
    if (!prev) {
      byCallId.set(callId, { kind, state })
    } else {
      prev.state = mergeToolState(prev.state, state)
      if (prev.kind === 'other' && kind !== 'other') prev.kind = kind
    }
  }

  const groups = new Map<string, ToolTraceGroup>()
  for (const item of byCallId.values()) {
    let group = groups.get(item.kind)
    if (!group) {
      group = {
        kind: item.kind,
        total: 0,
        failedCount: 0,
        unknownCount: 0,
        runningCount: 0,
        pendingCount: 0,
        completedCount: 0,
      }
      groups.set(item.kind, group)
    }
    group.total += 1
    if (item.state === 'failed') {
      group.failedCount += 1
    } else if (item.state === 'pending_confirmation') {
      group.pendingCount += 1
    } else if (item.state === 'running') {
      if (streaming === false) group.unknownCount += 1
      else group.runningCount += 1
    } else if (item.state === 'completed') {
      group.completedCount += 1
    } else {
      group.unknownCount += 1
    }
  }
  return Array.from(groups.values())
}

const TOOL_NAME_TO_KIND: Record<string, string> = {
  get_preferences: 'preferences',
  manage_preferences: 'preferences_write',
  get_backend_logs: 'backend_logs',
  get_workspace_summary: 'workspace_summary',
  query_trader_evidence: 'trader_evidence',
  get_trader_protection_status: 'protection_status',
  get_trader_memory: 'trader_memory',
  get_decisions: 'decisions',
  get_exchange_configs: 'exchange_query',
  manage_exchange_config: 'exchange_write',
  get_model_configs: 'model_query',
  manage_model_config: 'model_write',
  get_strategies: 'strategy_query',
  manage_strategy: 'strategy_write',
  draft_strategy_action: 'strategy_write',
  manage_trader: 'trader_write',
  draft_trader_action: 'trader_write',
  search_stock: 'stock_search',
  execute_trade: 'trade_execute',
  draft_manual_trade: 'trade_draft',
  analyze_trade_setup: 'trade_analysis',
  get_order_book_and_flow: 'order_book_flow',
  simulate_trade_plan: 'trade_simulation',
  get_market_reference: 'market_reference',
  get_market_intelligence: 'market_intelligence',
  manage_watchpoints: 'watchpoints_write',
  manage_watchlist: 'watchlist_write',
  get_positions: 'positions',
  get_balance: 'balance',
  get_market_price: 'market_price',
  get_market_snapshot: 'market_snapshot',
  get_kline: 'kline',
  get_trade_history: 'trade_history',
  get_candidate_coins: 'candidate_coins',
  get_watchlist: 'watchlist',
}

function legacyStepKind(label: string): string {
  const raw = (label || '').trim()
  if (raw && TOOL_KIND_KEYS.has(raw)) return raw
  const tokens = raw.toLowerCase().match(/[a-z][a-z0-9_]{2,}/g) ?? []
  for (const token of tokens) {
    if (TOOL_NAME_TO_KIND[token]) return TOOL_NAME_TO_KIND[token]
  }
  return 'other'
}

function isBudgetPlaceholderStep(step: AgentStep | undefined): boolean {
  if (!step) return false
  const rawType = (step as { type?: unknown }).type
  if (rawType === 'budget' || rawType === 'budget_exhausted') return true
  const label = typeof step.label === 'string' ? step.label.toLowerCase() : ''
  return (
    label.includes('budget_exhausted') ||
    /(^|[^a-z])budget([^a-z]|$)/.test(label)
  )
}

function groupLegacySteps(
  steps: AgentStep[] | undefined,
  streaming: boolean | undefined
): ToolTraceGroup[] {
  const mapped: AgentToolCallTrace[] = (steps ?? [])
    .filter((step) => !isBudgetPlaceholderStep(step))
    .map((step, idx) => ({
      call_id: `legacy-step-${idx}`,
      kind: legacyStepKind(step?.label || ''),
      state:
        step?.status === 'completed'
          ? 'completed'
          : step?.status === 'running'
            ? 'running'
            : 'unknown',
    }))
  return groupToolTrace(mapped, streaming)
}

type RowStatus = 'failed' | 'unknown' | 'pending' | 'running' | 'completed'

function groupRowStatus(group: ToolTraceGroup): RowStatus {
  if (group.failedCount > 0) return 'failed'
  if (group.unknownCount > 0) return 'unknown'
  if (group.pendingCount > 0) return 'pending'
  if (group.runningCount > 0) return 'running'
  return 'completed'
}

function StatusIcon({ status }: { status: RowStatus }) {
  switch (status) {
    case 'failed':
      return <XCircle className="h-3.5 w-3.5 shrink-0 text-foreground" aria-hidden="true" />
    case 'unknown':
      return (
        <TriangleAlert className="h-3.5 w-3.5 shrink-0 text-foreground" aria-hidden="true" />
      )
    case 'pending':
      return <Clock className="h-3.5 w-3.5 shrink-0 text-foreground" aria-hidden="true" />
    case 'running':
      return (
        <Loader2
          className="h-3.5 w-3.5 shrink-0 animate-spin text-primary"
          aria-hidden="true"
        />
      )
    default:
      return <Check className="h-3.5 w-3.5 shrink-0 text-foreground" aria-hidden="true" />
  }
}

export function ToolTraceBar({
  toolCalls,
  steps,
  streaming,
  language,
}: ToolTraceBarProps) {
  const [open, setOpen] = useState(false)

  const structuredGroups = groupToolTrace(toolCalls, streaming)
  const groups =
    structuredGroups.length > 0
      ? structuredGroups
      : groupLegacySteps(steps, streaming)

  if (groups.length === 0) return null

  const totalCount = groups.reduce((sum, g) => sum + g.total, 0)
  const failedTotal = groups.reduce((sum, g) => sum + g.failedCount, 0)
  const unknownTotal = groups.reduce((sum, g) => sum + g.unknownCount, 0)
  const pendingTotal = groups.reduce((sum, g) => sum + g.pendingCount, 0)
  const runningTotal = groups.reduce((sum, g) => sum + g.runningCount, 0)

  let summaryText: string
  if (failedTotal > 0) {
    summaryText = t('copilotUi.tools.summaryWithFailed', language, {
      count: totalCount,
      failed: failedTotal,
    })
  } else if (unknownTotal > 0) {
    summaryText = t('copilotUi.tools.summaryWithUnknown', language, {
      count: totalCount,
      unknown: unknownTotal,
    })
  } else if (pendingTotal > 0) {
    summaryText = t('copilotUi.tools.summaryPending', language, {
      count: pendingTotal,
    })
  } else if (runningTotal > 0) {
    summaryText = t('copilotUi.tools.summaryRunning', language, {
      count: totalCount,
    })
  } else if (totalCount === 1) {
    summaryText = t('copilotUi.tools.summaryOne', language)
  } else {
    summaryText = t('copilotUi.tools.summaryMany', language, {
      count: totalCount,
    })
  }

  const overallStatus: RowStatus =
    failedTotal > 0
      ? 'failed'
      : unknownTotal > 0
        ? 'unknown'
        : pendingTotal > 0
          ? 'pending'
          : runningTotal > 0
            ? 'running'
            : 'completed'

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <div
        data-testid="copilot-tool-trace"
        className="mb-2 min-w-0 max-w-full rounded-lg border border-border bg-card text-xs text-foreground"
      >
        <CollapsibleTrigger asChild>
          <button
            type="button"
            className="flex w-full min-w-0 items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
          >
            <span className="flex min-w-0 items-center gap-1.5">
              <StatusIcon status={overallStatus} />
              <span className="min-w-0 break-words">{summaryText}</span>
            </span>
            {open ? (
              <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            ) : (
              <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            )}
          </button>
        </CollapsibleTrigger>
        <CollapsibleContent>
          <div className="space-y-1.5 border-t border-border px-2.5 py-2">
            {groups.map((group) => {
              const status = groupRowStatus(group)
              return (
                <div
                  key={group.kind}
                  data-testid="copilot-tool-row"
                  data-tool-state={status}
                  className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs"
                >
                  <StatusIcon status={status} />
                  <span className="min-w-0 break-words font-medium text-foreground">
                    {formatToolKindLabel(group.kind, language)}
                  </span>
                  {group.total > 1 && (
                    <span className="shrink-0 font-mono text-[11px] text-foreground">
                      ×{group.total}
                    </span>
                  )}
                  {group.failedCount > 0 && (
                    <Badge
                      variant="outline"
                      className="border-border bg-muted px-1.5 py-0 text-[11px] font-medium text-foreground"
                    >
                      {t('copilotUi.tools.failedBadge', language, {
                        count: group.failedCount,
                      })}
                    </Badge>
                  )}
                  {group.unknownCount > 0 && (
                    <Badge
                      variant="outline"
                      className="border-border bg-muted px-1.5 py-0 text-[11px] font-medium text-foreground"
                    >
                      {t('copilotUi.tools.unknownBadge', language, {
                        count: group.unknownCount,
                      })}
                    </Badge>
                  )}
                  {group.pendingCount > 0 && (
                    <Badge
                      variant="secondary"
                      className="border-border px-1.5 py-0 text-[11px] font-medium text-foreground"
                    >
                      {t('copilotUi.tools.pendingBadge', language, {
                        count: group.pendingCount,
                      })}
                    </Badge>
                  )}
                </div>
              )
            })}
          </div>
        </CollapsibleContent>
      </div>
    </Collapsible>
  )
}
