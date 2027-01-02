import {
  AlertTriangle,
  LayoutGrid,
  PanelRightClose,
  PanelRightOpen,
  Plus,
  Sparkles,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { WorkspaceTraderSummary } from '../../types'
import {
  formatSignedContribution,
  getEffectiveRuntimeStatus,
  getTraderAlertSeverity,
} from './workspaceRefresh'
import { buildProtectionRuntimeDisplay } from './protectionRuntimeDisplay'
import { Button } from '@/components/ui/button'

interface WorkspaceOverviewStripProps {
  traders: WorkspaceTraderSummary[]
  runningCount: number
  viewMode: 'overview' | 'trader'
  selectedTraderId?: string
  copilotOpen: boolean
  language: Language
  onSelectOverview: () => void
  onSelectTrader: (traderId: string) => void
  onQuickCreateTrader: () => void
  onToggleCopilot: () => void
}

function capsuleDotClass(trader: WorkspaceTraderSummary): string {
  switch (getEffectiveRuntimeStatus(trader)) {
    case 'running':
      return 'bg-success'
    case 'recovering':
      return 'bg-sky-600'
    case 'restricted':
      return 'bg-amber-600'
    case 'failed':
      return 'bg-destructive'
    case 'stopped':
    default:
      return 'bg-muted-foreground/50'
  }
}

function formatCapsuleContribution(trader: WorkspaceTraderSummary): {
  text: string
  toneClass: string
} {
  if (!trader.amount_known || trader.net === null) {
    return { text: '--', toneClass: 'text-muted-foreground' }
  }
  const formatted = formatSignedContribution(trader.net)
  const num = Number(trader.net)
  if (formatted === null || !Number.isFinite(num)) {
    return { text: '--', toneClass: 'text-muted-foreground' }
  }
  return { text: formatted, toneClass: 'text-foreground' }
}

function buildCapsuleTooltip(
  trader: WorkspaceTraderSummary,
  language: Language
): string | undefined {
  const view = buildProtectionRuntimeDisplay(
    {
      isRunning: getEffectiveRuntimeStatus(trader) === 'running',
      runtimeStatus: getEffectiveRuntimeStatus(trader),
      quietStopped: trader.quiet_stopped,
      positionSnapshotKnown: trader.position_snapshot_known,
      positionCount: trader.position_count,
      pendingIntents: trader.pending_intents,
      pendingStopOps: trader.pending_stop_ops,
      activeProtectionReplacements: trader.active_protection_replacements,
      keeperState: trader.keeper_state,
      protectionMonitorState: trader.protection_monitor_state,
      openBlocked: trader.open_blocked,
      safeMode: trader.safe_mode,
      alertReasons: trader.alert_reasons ?? [],
    },
    language
  )
  const parts = [
    view.openBlockedLabel,
    view.safeModeLabel,
    view.keeperLabel,
    ...view.riskItems.map((item) => item.text),
  ].filter((part): part is string => Boolean(part))
  const unique = Array.from(new Set(parts))
  return unique.length > 0 ? unique.join(' · ') : undefined
}

export function WorkspaceOverviewStrip({
  traders,
  runningCount,
  viewMode,
  selectedTraderId,
  copilotOpen,
  language,
  onSelectOverview,
  onSelectTrader,
  onQuickCreateTrader,
  onToggleCopilot,
}: WorkspaceOverviewStripProps) {
  return (
    <div
      data-testid="workspace-overview-strip"
      className="sticky top-[73px] z-30 flex h-[52px] max-w-full items-center gap-2 border-b border-border bg-card/95 px-3 text-card-foreground backdrop-blur-xs md:px-5"
    >
      <button
        type="button"
        onClick={onSelectOverview}
        aria-pressed={viewMode === 'overview'}
        className={`inline-flex shrink-0 items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-semibold whitespace-nowrap transition-colors ${
          viewMode === 'overview'
            ? 'border-primary bg-accent text-accent-foreground'
            : 'border-border bg-muted text-foreground hover:bg-accent/60'
        }`}
      >
        <LayoutGrid className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>{t('workspace.allOverview', language)}</span>
        <span className="rounded bg-card px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
          {runningCount}/{traders.length}
        </span>
      </button>

      <div className="h-5 w-px shrink-0 bg-border" aria-hidden="true" />

      <div className="no-scrollbar flex min-w-0 flex-1 items-center gap-2 overflow-x-auto py-0.5">
        {traders.map((trader) => {
          const isSelected =
            viewMode === 'trader' && selectedTraderId === trader.trader_id
          const net = formatCapsuleContribution(trader)
          const alertSeverity = getTraderAlertSeverity(trader)
          const alertTooltip = buildCapsuleTooltip(trader, language)
          const runtimeView = buildProtectionRuntimeDisplay(
            {
              isRunning: getEffectiveRuntimeStatus(trader) === 'running',
              runtimeStatus: getEffectiveRuntimeStatus(trader),
              quietStopped: trader.quiet_stopped,
              positionSnapshotKnown: trader.position_snapshot_known,
              positionCount: trader.position_count,
              pendingIntents: trader.pending_intents,
              pendingStopOps: trader.pending_stop_ops,
              activeProtectionReplacements:
                trader.active_protection_replacements,
              keeperState: trader.keeper_state,
              protectionMonitorState: trader.protection_monitor_state,
              openBlocked: trader.open_blocked,
              safeMode: trader.safe_mode,
              alertReasons: trader.alert_reasons ?? [],
            },
            language
          )
          const alertBadgeText =
            runtimeView.openBlockedLabel ??
            runtimeView.safeModeLabel ??
            (runtimeView.keeperTone !== 'neutral'
              ? runtimeView.keeperLabel
              : null) ??
            runtimeView.riskItems[0]?.text ??
            t('workspace.overview.riskWarning', language)

          return (
            <button
              key={trader.trader_id}
              type="button"
              data-testid="workspace-trader-capsule"
              aria-pressed={isSelected}
              onClick={() => onSelectTrader(trader.trader_id)}
              title={alertTooltip}
              className={`inline-flex shrink-0 items-center gap-2 rounded-lg border px-2.5 py-1.5 text-xs whitespace-nowrap transition-colors ${
                isSelected
                  ? 'border-primary bg-accent text-foreground shadow-2xs'
                  : 'border-border bg-card text-foreground hover:bg-accent/50'
              }`}
            >
              <span
                data-testid="capsule-status-dot"
                className={`h-2 w-2 shrink-0 rounded-full ${capsuleDotClass(trader)}`}
                aria-hidden="true"
              />
              <span className="max-w-[132px] truncate font-semibold">
                {trader.trader_name}
              </span>
              <span
                data-testid="capsule-net"
                className={`font-mono text-[11px] font-semibold ${net.toneClass}`}
              >
                {net.text}
              </span>
              {trader.position_count > 0 && (
                <span className="rounded-full bg-muted px-1.5 py-0.5 font-mono text-[10px] font-semibold text-foreground">
                  {trader.position_count}
                </span>
              )}
              {alertSeverity === 'critical' && (
                <span
                  data-testid="capsule-alert-critical"
                  className="inline-flex max-w-[8rem] items-center gap-0.5 truncate rounded-full border border-destructive/30 bg-destructive/10 px-1.5 py-0.5 text-[10px] font-semibold text-foreground"
                  title={alertTooltip}
                >
                  <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
                  <span className="truncate">{alertBadgeText}</span>
                </span>
              )}
              {alertSeverity === 'warning' && (
                <span
                  data-testid="capsule-alert-warning"
                  className="inline-flex max-w-[8rem] shrink-0 items-center truncate rounded-full border border-amber-500/35 bg-amber-500/12 px-1.5 py-0.5 text-[10px] font-medium text-foreground"
                  title={alertTooltip}
                >
                  <span className="truncate">{alertBadgeText}</span>
                </span>
              )}
            </button>
          )
        })}
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        <Button
          type="button"
          variant="outline"
          size="icon"
          onClick={onQuickCreateTrader}
          aria-label={t('workspace.quickCreateTrader', language)}
          title={t('workspace.quickCreateTrader', language)}
          className="h-8 w-8 border-border bg-card text-foreground hover:bg-accent hover:text-accent-foreground"
        >
          <Plus className="h-4 w-4" aria-hidden="true" />
        </Button>

        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={onToggleCopilot}
          aria-expanded={copilotOpen}
          aria-label={
            copilotOpen
              ? t('workspace.closeCopilot', language)
              : t('workspace.openCopilot', language)
          }
          className={`h-auto items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-semibold whitespace-nowrap ${
            copilotOpen
              ? 'border-primary bg-accent text-accent-foreground'
              : 'border-border bg-card text-foreground hover:bg-accent/50'
          }`}
        >
          <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
          <span className="hidden sm:inline">NOFXi</span>
          {copilotOpen ? (
            <PanelRightClose className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          ) : (
            <PanelRightOpen className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          )}
          <kbd className="hidden rounded border border-border bg-card px-1 py-0.5 font-mono text-[10px] font-medium text-muted-foreground xl:inline">
            ⌘K
          </kbd>
        </Button>
      </div>
    </div>
  )
}
