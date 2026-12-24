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
  getTraderAlertSeverity,
  getTraderAlertTooltip,
} from './workspaceRefresh'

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

function formatCompactEquity(trader: WorkspaceTraderSummary): string | null {
  if (
    !trader.snapshot_available ||
    trader.total_equity === null ||
    !Number.isFinite(trader.total_equity)
  ) {
    return null
  }
  const value = trader.total_equity
  const abs = Math.abs(value)
  const sign = value < 0 ? '-' : ''
  if (abs >= 1_000_000) {
    return `${sign}$${(abs / 1_000_000).toFixed(1)}M`
  }
  if (abs >= 1_000) {
    return `${sign}$${(abs / 1_000).toFixed(1)}k`
  }
  if (abs >= 100) {
    return `${sign}$${abs.toFixed(0)}`
  }
  return `${sign}$${abs.toFixed(2)}`
}

function formatCapsulePnl(trader: WorkspaceTraderSummary): {
  text: string
  toneClass: string
} {
  if (!trader.snapshot_available || trader.total_pnl_pct === null) {
    return { text: '--', toneClass: 'text-nofx-text-muted' }
  }
  const pct = trader.total_pnl_pct
  const sign = pct >= 0 ? '+' : ''
  return {
    text: `${sign}${pct.toFixed(2)}%`,
    toneClass: pct >= 0 ? 'text-nofx-success' : 'text-nofx-danger',
  }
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
      className="sticky top-[72px] z-30 flex h-[52px] items-center gap-2 border-b border-[var(--line)] bg-white/95 px-3 backdrop-blur-xs md:px-5"
    >
      <button
        type="button"
        onClick={onSelectOverview}
        aria-pressed={viewMode === 'overview'}
        className={`inline-flex shrink-0 items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-semibold whitespace-nowrap transition-colors ${
          viewMode === 'overview'
            ? 'border-[#295be8] bg-[#edf2ff] text-[#295be8]'
            : 'border-[var(--line)] bg-[#f8fafd] text-nofx-text-main hover:border-[#c8d7fc] hover:bg-[#f4f7ff]'
        }`}
      >
        <LayoutGrid className="h-3.5 w-3.5 shrink-0" />
        <span>{t('workspace.allOverview', language)}</span>
        <span className="rounded bg-white/80 px-1.5 py-0.5 font-mono text-[10px] text-nofx-text-muted">
          {runningCount}/{traders.length}
        </span>
      </button>

      <div className="h-5 w-px shrink-0 bg-[var(--line)]" aria-hidden="true" />

      <div className="no-scrollbar flex min-w-0 flex-1 items-center gap-2 overflow-x-auto py-0.5">
        {traders.map((trader) => {
          const isSelected =
            viewMode === 'trader' && selectedTraderId === trader.trader_id
          const equity = formatCompactEquity(trader)
          const pnl = formatCapsulePnl(trader)
          const alertSeverity = getTraderAlertSeverity(trader)
          const alertTooltip = getTraderAlertTooltip(trader)

          return (
            <button
              key={trader.trader_id}
              type="button"
              data-testid="workspace-trader-capsule"
              aria-pressed={isSelected}
              onClick={() => onSelectTrader(trader.trader_id)}
              title={alertTooltip || trader.trader_name}
              className={`inline-flex shrink-0 items-center gap-2 rounded-lg border px-2.5 py-1.5 text-xs whitespace-nowrap transition-colors ${
                isSelected
                  ? 'border-[#295be8] bg-[#edf2ff] text-[#192434] shadow-2xs'
                  : 'border-[var(--line)] bg-white text-nofx-text-main hover:border-[#c8d7fc] hover:bg-[#f8faff]'
              }`}
            >
              <span
                className={`h-2 w-2 shrink-0 rounded-full ${
                  trader.is_running
                    ? 'bg-nofx-success'
                    : 'bg-nofx-text-muted/50'
                }`}
                aria-hidden="true"
              />
              <span className="max-w-[132px] truncate font-semibold">
                {trader.trader_name}
              </span>
              {equity && (
                <span
                  data-testid="capsule-equity"
                  className="font-mono text-[11px] text-nofx-text-muted"
                >
                  {equity}
                </span>
              )}
              <span
                className={`font-mono text-[11px] font-semibold ${pnl.toneClass}`}
              >
                {pnl.text}
              </span>
              {trader.position_count > 0 && (
                <span className="rounded-full bg-[#eef2f8] px-1.5 py-0.5 font-mono text-[10px] font-semibold text-nofx-text-main">
                  {trader.position_count}
                </span>
              )}
              {alertSeverity === 'critical' && (
                <span
                  data-testid="capsule-alert-critical"
                  className="inline-flex items-center gap-0.5 rounded-full bg-nofx-danger/12 px-1.5 py-0.5 text-[10px] font-semibold text-nofx-danger"
                  title={alertTooltip}
                >
                  <AlertTriangle className="h-3 w-3" />
                </span>
              )}
              {alertSeverity === 'warning' && (
                <span
                  data-testid="capsule-alert-warning"
                  className="inline-flex h-2 w-2 shrink-0 rounded-full bg-amber-500"
                  title={alertTooltip}
                />
              )}
            </button>
          )
        })}
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          onClick={onQuickCreateTrader}
          aria-label={t('workspace.quickCreateTrader', language)}
          title={t('workspace.quickCreateTrader', language)}
          className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-[var(--line)] bg-white text-nofx-text-main transition-colors hover:border-[#295be8]/40 hover:bg-[#edf2ff] hover:text-[#295be8]"
        >
          <Plus className="h-4 w-4" />
        </button>

        <button
          type="button"
          onClick={onToggleCopilot}
          aria-expanded={copilotOpen}
          aria-label={
            copilotOpen
              ? t('workspace.closeCopilot', language)
              : t('workspace.openCopilot', language)
          }
          className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-xs font-semibold whitespace-nowrap transition-colors ${
            copilotOpen
              ? 'border-[#295be8] bg-[#edf2ff] text-[#295be8]'
              : 'border-[var(--line)] bg-white text-nofx-text-main hover:border-[#c8d7fc] hover:bg-[#f4f7ff]'
          }`}
        >
          <Sparkles className="h-3.5 w-3.5 shrink-0 text-[#295be8]" />
          <span className="hidden sm:inline">NOFXi</span>
          {copilotOpen ? (
            <PanelRightClose className="h-3.5 w-3.5 shrink-0" />
          ) : (
            <PanelRightOpen className="h-3.5 w-3.5 shrink-0" />
          )}
          <kbd className="hidden rounded border border-[var(--line)] bg-white/80 px-1 py-0.5 font-mono text-[10px] font-medium text-nofx-text-muted xl:inline">
            ⌘K
          </kbd>
        </button>
      </div>
    </div>
  )
}
