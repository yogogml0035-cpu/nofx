import { useState } from 'react'
import {
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Loader2,
  Wrench,
  XCircle,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { AgentStep } from '../../types/agent'
import type { AgentToolCallTrace } from '../../types'
import { formatToolKindLabel } from './proposalV2Labels'

interface ToolTraceBarProps {
  toolCalls?: AgentToolCallTrace[]
  steps?: AgentStep[]
  streaming?: boolean
  language: Language
}

interface ToolGroup {
  kind: string
  items: AgentToolCallTrace[]
}

export function ToolTraceBar({
  toolCalls,
  steps,
  streaming,
  language,
}: ToolTraceBarProps) {
  const [expanded, setExpanded] = useState(false)

  const seenCallIds = new Set<string>()
  const uniqueCalls: AgentToolCallTrace[] = []
  for (const call of toolCalls ?? []) {
    if (!call || !call.call_id || seenCallIds.has(call.call_id)) continue
    seenCallIds.add(call.call_id)
    uniqueCalls.push(call)
  }

  const legacySteps = uniqueCalls.length === 0 ? (steps ?? []) : []

  const groupMap = new Map<string, ToolGroup>()
  for (const call of uniqueCalls) {
    const kind = (call.kind || '').trim() || 'other'
    const existing = groupMap.get(kind)
    if (existing) {
      existing.items.push(call)
    } else {
      groupMap.set(kind, { kind, items: [call] })
    }
  }
  const groups = Array.from(groupMap.values())

  const totalCount =
    uniqueCalls.length > 0 ? uniqueCalls.length : legacySteps.length
  if (totalCount === 0) return null

  const failedTotal = uniqueCalls.filter((c) => c.state === 'failed').length
  const unknownTotal = uniqueCalls.filter(
    (c) => c.state === 'unknown' || c.state === 'pending_confirmation'
  ).length
  const runningTotal = uniqueCalls.filter((c) => c.state === 'running').length

  const isRunning = Boolean(streaming) && runningTotal > 0

  let summaryText: string
  if (failedTotal > 0) {
    summaryText = t('workspace.proposalV2.toolTraceWithFailures', language, {
      count: totalCount,
      failed: failedTotal,
    })
  } else if (isRunning) {
    summaryText = t('workspace.toolTraceRunning', language, {
      count: totalCount,
    })
  } else if (unknownTotal > 0 || runningTotal > 0) {
    summaryText = t('workspace.proposalV2.toolTraceSummary', language, {
      count: totalCount,
    })
  } else if (legacySteps.length > 0 && legacySteps.some((s) => s.status === 'running' && streaming)) {
    summaryText = t('workspace.toolTraceRunning', language, { count: totalCount })
  } else {
    summaryText =
      totalCount === 1
        ? t('workspace.toolTraceOneDone', language)
        : t('workspace.toolTraceDone', language, { count: totalCount })
  }

  return (
    <div
      data-testid="copilot-tool-trace"
      className="mb-2 rounded-lg border border-[var(--line)] bg-[#f8fafd] text-xs"
    >
      <button
        type="button"
        onClick={() => setExpanded((prev) => !prev)}
        aria-expanded={expanded}
        className="flex w-full items-center justify-between gap-2 px-2.5 py-1.5 text-left text-[11px] font-medium text-nofx-text-muted transition-colors hover:text-nofx-text-main"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          {isRunning ? (
            <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-[#295be8]" />
          ) : (
            <Wrench className="h-3 w-3 shrink-0 text-[#295be8]" />
          )}
          <span className="truncate">{summaryText}</span>
        </span>
        {expanded ? (
          <ChevronDown className="h-3.5 w-3.5 shrink-0" />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 shrink-0" />
        )}
      </button>

      {expanded && (
        <div className="space-y-1 border-t border-[var(--line)] px-2.5 py-2">
          {groups.length > 0
            ? groups.map((group) => {
                const failedCount = group.items.filter(
                  (c) => c.state === 'failed'
                ).length
                const unknownCount = group.items.filter(
                  (c) =>
                    c.state === 'unknown' ||
                    c.state === 'pending_confirmation'
                ).length
                const anyRunning = group.items.some(
                  (c) => c.state === 'running'
                )
                const targetLabel = group.items.find(
                  (c) => c.target_label && c.target_label.trim()
                )?.target_label

                return (
                  <div
                    key={group.kind}
                    className="flex min-w-0 items-center justify-between gap-2 text-[11px]"
                  >
                    <div className="flex min-w-0 items-center gap-1.5">
                      {anyRunning ? (
                        <Loader2 className="h-3 w-3 shrink-0 animate-spin text-[#295be8]" />
                      ) : failedCount > 0 ? (
                        <XCircle className="h-3 w-3 shrink-0 text-nofx-danger" />
                      ) : unknownCount > 0 ? (
                        <Clock className="h-3 w-3 shrink-0 text-amber-600" />
                      ) : (
                        <Check className="h-3 w-3 shrink-0 text-nofx-success" />
                      )}
                      <span className="truncate font-medium text-nofx-text-main">
                        {formatToolKindLabel(group.kind, language)}
                      </span>
                      {targetLabel && (
                        <span className="max-w-32 truncate text-[10px] text-nofx-text-muted">
                          {targetLabel}
                        </span>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      {failedCount > 0 && (
                        <span className="rounded bg-nofx-danger/10 px-1 py-0.5 text-[10px] text-nofx-danger">
                          {t(
                            'workspace.proposalV2.toolTraceFailedCount',
                            language,
                            { count: failedCount }
                          )}
                        </span>
                      )}
                      {unknownCount > 0 && (
                        <span className="rounded bg-amber-500/10 px-1 py-0.5 text-[10px] text-amber-800">
                          {t(
                            'workspace.proposalV2.toolTraceUnknownCount',
                            language,
                            { count: unknownCount }
                          )}
                        </span>
                      )}
                      {group.items.length > 1 && (
                        <span className="rounded bg-white px-1 py-0.5 font-mono text-[10px] text-nofx-text-muted">
                          ×{group.items.length}
                        </span>
                      )}
                    </div>
                  </div>
                )
              })
            : legacySteps.map((step) => (
                <div
                  key={step.id}
                  className="flex items-center gap-1.5 text-[11px]"
                >
                  {step.status === 'running' && streaming ? (
                    <Loader2 className="h-3 w-3 shrink-0 animate-spin text-[#295be8]" />
                  ) : (
                    <Check className="h-3 w-3 shrink-0 text-nofx-success" />
                  )}
                  <span className="truncate text-nofx-text-main">
                    {step.label}
                  </span>
                </div>
              ))}
        </div>
      )}
    </div>
  )
}
