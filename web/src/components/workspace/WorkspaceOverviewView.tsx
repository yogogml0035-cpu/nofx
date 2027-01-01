import {
  AlertTriangle,
  BarChart3,
  Loader2,
  ShieldAlert,
  TrendingUp,
  Wallet,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type {
  TraderRuntimeStatus,
  WorkspacePositionSummary,
  WorkspaceRecoveryResolveRequest,
  WorkspaceRecoveryResponse,
  WorkspaceSummary,
  WorkspaceTraderSummary,
} from '../../types'
import { ComparisonChart } from '../charts/ComparisonChart'
import { formatMoment } from '../trader/positionDisplay'
import { formatPrice, formatQuantity } from '../../utils/format'
import { WorkspaceRecoveryPanel } from './WorkspaceRecoveryPanel'
import {
  formatSignedContribution,
  getEffectiveRuntimeStatus,
  sortTradersRunningFirst,
} from './workspaceRefresh'
import { buildProtectionRuntimeDisplay } from './protectionRuntimeDisplay'
import {
  buildPositionCoverageDisplay,
  type SideCoverageState,
} from './positionCoverageDisplay'

interface WorkspaceOverviewViewProps {
  summary: WorkspaceSummary
  language: Language
  onSelectTrader: (traderId: string) => void
  hours?: number
  onHoursChange?: (hours: number) => void
  userId?: string
  recovery?: WorkspaceRecoveryResponse | null
  onResolveConflict?: (
    request: WorkspaceRecoveryResolveRequest
  ) => Promise<void> | void
}

function coverageSideClass(state: SideCoverageState): string {
  switch (state) {
    case 'full':
      return 'bg-secondary text-secondary-foreground border-border'
    case 'short':
    case 'missing':
    case 'wrong_side':
      return 'bg-destructive/10 text-foreground border-destructive/25'
    case 'unreadable':
    case 'stale':
      return 'bg-amber-500/12 text-foreground border-amber-500/30'
    case 'not_captured':
    default:
      return 'bg-muted text-muted-foreground border-border'
  }
}

function runtimeStatusStyle(status: TraderRuntimeStatus): {
  badgeClass: string
  dotClass: string
  labelKey: string
} {
  switch (status) {
    case 'running':
      return {
        badgeClass: 'bg-secondary text-secondary-foreground border-border',
        dotClass: 'bg-success',
        labelKey: 'workspace.overview.statusRunning',
      }
    case 'recovering':
      return {
        badgeClass: 'bg-muted text-foreground border-border',
        dotClass: 'bg-sky-600',
        labelKey: 'workspace.overview.statusRecovering',
      }
    case 'restricted':
      return {
        badgeClass: 'bg-amber-500/15 text-foreground border-amber-500/30',
        dotClass: 'bg-amber-600',
        labelKey: 'workspace.overview.statusRestricted',
      }
    case 'failed':
      return {
        badgeClass: 'bg-destructive/10 text-foreground border-destructive/25',
        dotClass: 'bg-destructive',
        labelKey: 'workspace.overview.statusFailed',
      }
    case 'stopped':
    default:
      return {
        badgeClass: 'bg-muted text-foreground border-border',
        dotClass: 'bg-muted-foreground/60',
        labelKey: 'workspace.overview.statusStopped',
      }
  }
}

function formatWindowLabel(hours: number, language: Language): string {
  if (hours === 0) return t('workspace.overview.windowAll', language)
  if (hours % 24 === 0) {
    return t('workspace.overview.windowDays', language, {
      days: hours / 24,
    })
  }
  return t('workspace.overview.windowHours', language, { hours })
}

function formatAccountCoverageSubtitle(
  summary: WorkspaceSummary,
  language: Language
): string {
  const cov = summary.account_coverage
  const traders = summary.traders.length
  const coverage = cov.coverage || `${cov.covered}/${cov.total}`
  const isColdStart =
    cov.cold_start_fallback || (cov.covered === 0 && cov.total > 0)
  const accountCount = isColdStart ? cov.total : cov.covered
  const accountWord = t(
    accountCount === 1
      ? 'workspace.overview.accountOne'
      : 'workspace.overview.accountOther',
    language
  )
  const traderWord = t(
    traders === 1
      ? 'workspace.overview.traderOne'
      : 'workspace.overview.traderOther',
    language
  )
  let base: string
  if (isColdStart) {
    base = t('workspace.overview.accountsColdStart', language, {
      total: cov.total,
      accountWord,
      coverage,
      traders,
      traderWord,
    })
  } else if (cov.covered < cov.total) {
    base = t('workspace.overview.accountsPartial', language, {
      accounts: cov.covered,
      accountWord,
      coverage,
      traders,
      traderWord,
    })
  } else {
    base = t('workspace.overview.accountsFull', language, {
      accounts: cov.covered,
      accountWord,
      traders,
      traderWord,
    })
  }
  if (cov.unverified > 0) {
    return `${base} · ${t('workspace.overview.accountsUnverified', language, {
      count: cov.unverified,
    })}`
  }
  return base
}

function renderTraderRiskCell(
  trader: WorkspaceTraderSummary,
  language: Language
) {
  const runtimeStatus = getEffectiveRuntimeStatus(trader)
  const view = buildProtectionRuntimeDisplay(
    {
      isRunning: runtimeStatus === 'running',
      runtimeStatus,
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

  const badges: Array<{
    key: string
    label: string
    className: string
    icon: 'shield' | 'alert'
  }> = []
  if (view.safeModeLabel) {
    badges.push({
      key: 'safe_mode',
      label: view.safeModeLabel,
      className: 'border-destructive/30 bg-destructive/10 text-foreground',
      icon: 'shield',
    })
  }
  if (view.openBlockedLabel) {
    badges.push({
      key: 'open_blocked',
      label: view.openBlockedLabel,
      className: 'border-destructive/30 bg-destructive/10 text-foreground',
      icon: 'alert',
    })
  }
  for (const item of view.riskItems) {
    badges.push({
      key: item.key,
      label: item.text,
      className: 'border-border bg-secondary text-secondary-foreground',
      icon: 'alert',
    })
  }
  if (
    trader.keeper_state &&
    view.keeperLabel &&
    view.keeperTone !== 'neutral' &&
    !badges.some((b) => b.label === view.keeperLabel)
  ) {
    badges.push({
      key: 'keeper',
      label: view.keeperLabel,
      className: 'border-amber-500/40 bg-amber-500/15 text-foreground',
      icon: 'shield',
    })
  }

  if (badges.length > 0) {
    return (
      <div
        data-testid="trader-risk-cell"
        className="flex flex-wrap items-center justify-end gap-1"
      >
        {badges.map((b) => (
          <span
            key={b.key}
            className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold ${b.className}`}
          >
            {b.icon === 'shield' ? (
              <ShieldAlert className="h-3 w-3 shrink-0" aria-hidden="true" />
            ) : (
              <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
            )}
            <span>{b.label}</span>
          </span>
        ))}
      </div>
    )
  }

  // Never render green normal/OK; keep quiet-stopped, unmonitored, and unknown
  // distinct with non-green neutral labels.
  if (trader.quiet_stopped === true) {
    return (
      <div data-testid="trader-risk-cell" className="flex justify-end">
        <span className="inline-flex rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
          {t('workspace.overview.noReminders', language)}
        </span>
      </div>
    )
  }
  if (trader.protection_monitor_state === 'unknown') {
    return (
      <div data-testid="trader-risk-cell" className="flex justify-end">
        <span className="inline-flex rounded-full border border-amber-500/30 bg-amber-500/12 px-2 py-0.5 text-[11px] font-semibold text-foreground">
          {t('workspace.overview.statusUnknown', language)}
        </span>
      </div>
    )
  }
  if (
    trader.protection_monitor_state === 'unmonitored' ||
    trader.protection_monitor_state === 'stopped' ||
    trader.protection_monitor_state === 'unsupported'
  ) {
    return (
      <div data-testid="trader-risk-cell" className="flex justify-end">
        <span className="inline-flex rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
          {t('workspace.overview.unmonitored', language)}
        </span>
      </div>
    )
  }
  return (
    <div data-testid="trader-risk-cell" className="flex justify-end">
      <span className="inline-flex rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
        {t('workspace.overview.noReminders', language)}
      </span>
    </div>
  )
}

function managementLabel(pos: WorkspacePositionSummary, language: Language) {
  if (pos.pending || pos.management_status === 'pending') {
    return {
      text: t('workspace.overview.mgmtPending', language),
      className: 'bg-amber-500/15 text-foreground border-amber-500/30',
    }
  }
  if (pos.manual || pos.management_status === 'manual') {
    return {
      text: t('workspace.overview.mgmtManual', language),
      className: 'bg-muted text-muted-foreground border-border',
    }
  }
  return {
    text: t('workspace.overview.mgmtTrader', language),
    className: 'bg-accent text-accent-foreground border-primary/20',
  }
}

export function WorkspaceOverviewView({
  summary,
  language,
  onSelectTrader,
  hours,
  onHoursChange,
  userId,
  recovery,
  onResolveConflict,
}: WorkspaceOverviewViewProps) {
  const orderedTraders = sortTradersRunningFirst(summary.traders)
  const comparisonTraders = orderedTraders.map((tr) => ({
    trader_id: tr.trader_id,
    trader_name: tr.trader_name,
  }))
  const equityAvailable =
    summary.equity_available && Number.isFinite(summary.total_equity)
  const accountSubtitle = formatAccountCoverageSubtitle(summary, language)
  const periodAmount = summary.trader_contribution
  const periodKnown = periodAmount.amount_known && periodAmount.net !== null
  const periodNetText = periodKnown
    ? formatSignedContribution(periodAmount.net)
    : null

  const periodNotes: string[] = []
  if (!periodAmount.complete) {
    periodNotes.push(t('workspace.overview.periodPnlIncomplete', language))
  }
  if (periodAmount.pending_review) {
    periodNotes.push(t('workspace.overview.periodPnlPendingReview', language))
  }
  if (!periodKnown && periodAmount.known_subtotal) {
    periodNotes.push(
      t('workspace.overview.knownSubtotal', language, {
        value: periodAmount.known_subtotal,
      })
    )
  }
  if (summary.known_unattributed.present && summary.known_unattributed.net) {
    periodNotes.push(
      t('workspace.overview.unattributedNote', language, {
        value: summary.known_unattributed.net,
      })
    )
  }
  if (summary.manual_only.present && summary.manual_only.net) {
    periodNotes.push(
      t('workspace.overview.manualOnlyNote', language, {
        value: summary.manual_only.net,
      })
    )
  }
  if (summary.manual_independent.present && summary.manual_independent.net) {
    periodNotes.push(
      t('workspace.overview.manualIndependentNote', language, {
        value: summary.manual_independent.net,
      })
    )
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end justify-between gap-2">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-foreground">
            {t('workspace.overviewTitle', language)}
          </h1>
          <p className="mt-0.5 text-xs text-muted-foreground">
            {t('workspace.overviewSubtitle', language)}
          </p>
        </div>
        <div
          data-testid="overview-cutoff-meta"
          data-revision={summary.revision}
          data-to={summary.to}
          className="rounded-lg border border-border bg-card px-2.5 py-1 font-mono text-[11px] text-muted-foreground"
        >
          {t('workspace.overview.cutoffMeta', language, {
            hours: formatWindowLabel(summary.hours, language),
            to: summary.to,
            revision: summary.revision,
          })}
        </div>
      </div>

      {recovery && (
        <WorkspaceRecoveryPanel
          recovery={recovery}
          language={language}
          onResolveConflict={onResolveConflict}
        />
      )}

      <div className="grid grid-cols-2 gap-3 @[760px]:grid-cols-4">
        <div className="nofx-workspace-card relative overflow-hidden text-card-foreground">
          <Wallet className="absolute right-3.5 top-3.5 h-6 w-6 text-primary/15" aria-hidden="true" />
          <div className="pr-7 text-xs font-medium text-muted-foreground">
            {t('totalEquity', language)}
          </div>
          {equityAvailable ? (
            <div className="mt-2 flex items-baseline gap-1 font-mono text-xl font-semibold text-foreground">
              <span>{summary.total_equity.toFixed(2)}</span>
              <span className="text-xs font-medium text-muted-foreground">
                USDT
              </span>
            </div>
          ) : (
            <div className="mt-2 font-mono text-xl font-semibold text-muted-foreground">
              --
            </div>
          )}
          <div className="mt-1 text-xs text-muted-foreground">
            {accountSubtitle}
          </div>
        </div>

        <div className="nofx-workspace-card relative overflow-hidden text-card-foreground">
          <TrendingUp className="absolute right-3.5 top-3.5 h-6 w-6 text-primary/15" aria-hidden="true" />
          <div className="pr-7 text-xs font-medium text-muted-foreground">
            {t('workspace.overview.periodPnlCard', language)}
          </div>
          {periodNetText !== null ? (
            <div className="mt-2 flex items-baseline gap-1 font-mono text-xl font-semibold text-foreground">
              <span>{periodNetText}</span>
              <span className="text-xs font-medium text-muted-foreground">
                USDT
              </span>
            </div>
          ) : (
            <div className="mt-2 font-mono text-xl font-semibold text-muted-foreground">
              -- · {t('workspace.overview.periodPnlUnknown', language)}
            </div>
          )}
          <div className="mt-1 text-xs text-muted-foreground">
            {periodNotes.length > 0 ? periodNotes.join(' · ') : accountSubtitle}
          </div>
        </div>

        <div className="nofx-workspace-card relative overflow-hidden text-card-foreground">
          <BarChart3 className="absolute right-3.5 top-3.5 h-6 w-6 text-primary/15" aria-hidden="true" />
          <div className="pr-7 text-xs font-medium text-muted-foreground">
            {t('workspace.overview.actualPositionsCard', language)}
          </div>
          <div className="mt-2 font-mono text-xl font-semibold text-foreground">
            {summary.total_positions}
          </div>
          <div className="mt-1 text-xs text-muted-foreground">
            {t('workspace.overview.positionsBreakdown', language, {
              managed: summary.managed_position_count,
              manual: summary.manual_position_count,
              pending: summary.pending_position_count,
            })}{' '}
            ·{' '}
            {t('workspace.runningSummary', language, {
              running: summary.running_count,
              total: summary.traders.length,
            })}
          </div>
        </div>

        <div className="nofx-workspace-card relative overflow-hidden text-card-foreground">
          <AlertTriangle
            className={`absolute right-3.5 top-3.5 h-6 w-6 ${
              summary.alert_count > 0 ? 'text-primary/35' : 'text-primary/15'
            }`}
            aria-hidden="true"
          />
          <div className="pr-7 text-xs font-medium text-muted-foreground">
            {t('workspace.overview.needsAttentionCard', language)}
          </div>
          <div
            className={`mt-2 font-mono text-xl font-semibold ${
              summary.alert_count > 0
                ? 'text-foreground'
                : 'text-foreground'
            }`}
          >
            {summary.alert_count}
          </div>
          <div className="mt-1 text-xs text-muted-foreground">
            {summary.alert_count > 0
              ? t('workspace.overview.needsAttentionCount', language, {
                  count: summary.alert_count,
                })
              : t('workspace.overview.noReminders', language)}
          </div>
        </div>
      </div>

      <section className="nofx-workspace-card min-w-0 text-card-foreground">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-foreground">
            {t('workspace.equityComparison', language)}
          </h2>
          <span className="text-xs text-muted-foreground">
            {orderedTraders.length} {t('traders', language)}
          </span>
        </div>
        <ComparisonChart
          traders={comparisonTraders}
          hours={hours ?? summary.hours}
          onHoursChange={onHoursChange}
          summaryRevision={summary.revision}
          summaryTo={summary.to}
          userId={userId}
        />
      </section>

      <section className="nofx-workspace-card min-w-0 text-card-foreground">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-foreground">
            {t('workspace.allTradersTitle', language)}
          </h2>
          <span className="text-xs text-muted-foreground">
            {orderedTraders.length}
          </span>
        </div>
        <div className="max-w-full overflow-x-auto">
          <table
            data-testid="overview-traders-table"
            className="w-full text-left text-xs"
          >
            <thead>
              <tr className="border-b border-border text-muted-foreground">
                <th className="py-2 pr-2 xl:pr-3 font-semibold whitespace-nowrap">
                  {t('workspace.overview.colTraderAccount', language)}
                </th>
                <th className="py-2 pr-2 xl:pr-3 font-semibold whitespace-nowrap">
                  {t('workspace.overview.colRuntimeStatus', language)}
                </th>
                <th className="py-2 pr-2 xl:pr-3 font-semibold whitespace-nowrap">
                  {t('workspace.colStrategy', language)}
                </th>
                <th className="py-2 pr-2 xl:pr-3 text-right font-semibold whitespace-nowrap">
                  {t('workspace.overview.colNetContribution', language)}
                </th>
                <th className="py-2 pr-2 xl:pr-3 text-right font-semibold whitespace-nowrap">
                  {t('workspace.colPositions', language)}
                </th>
                <th className="py-2 text-right font-semibold whitespace-nowrap">
                  {t('workspace.overview.colRiskReminders', language)}
                </th>
              </tr>
            </thead>
            <tbody>
              {orderedTraders.map((trader) => {
                const runtimeStatus = getEffectiveRuntimeStatus(trader)
                const statusMeta = runtimeStatusStyle(runtimeStatus)
                const contributionText =
                  trader.amount_known && trader.net !== null
                    ? formatSignedContribution(trader.net)
                    : null
                const pnlPct =
                  trader.return !== undefined && Number.isFinite(trader.return)
                    ? trader.return * 100
                    : null
                const accountLine = trader.shared_account
                  ? `${trader.exchange_name} · ${t('workspace.overview.sharedAccountBadge', language)}`
                  : trader.exchange_name
                const restrictedImpactLabel =
                  runtimeStatus === 'restricted' && trader.restricted_impact
                    ? t('workspace.overview.restrictedImpact', language, {
                        impact: trader.restricted_impact,
                      })
                    : null
                return (
                  <tr
                    key={trader.trader_id}
                    onClick={() => onSelectTrader(trader.trader_id)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault()
                        onSelectTrader(trader.trader_id)
                      }
                    }}
                    tabIndex={0}
                    className="cursor-pointer border-b border-border transition-colors hover:bg-accent/50"
                  >
                    <td className="py-2.5 pr-2 xl:pr-3 whitespace-nowrap">
                      <div className="flex items-center gap-2">
                        <div className="min-w-0">
                          <span className="font-semibold text-foreground">
                            {trader.trader_name}
                          </span>
                          <div
                            className="max-w-[12rem] xl:max-w-[16rem] truncate text-[11px] text-muted-foreground"
                            title={accountLine}
                          >
                            {accountLine}
                          </div>
                        </div>
                      </div>
                    </td>
                    <td className="py-2.5 pr-2 xl:pr-3 align-middle">
                      <div className="flex flex-col items-start gap-0.5">
                        <span
                          className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-semibold whitespace-nowrap ${statusMeta.badgeClass}`}
                        >
                          {runtimeStatus === 'recovering' ? (
                            <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                          ) : (
                            <span
                              className={`h-1.5 w-1.5 rounded-full ${statusMeta.dotClass}`}
                              aria-hidden="true"
                            />
                          )}
                          {t(statusMeta.labelKey, language)}
                        </span>
                        {restrictedImpactLabel && (
                          <span
                            title={restrictedImpactLabel}
                            className="max-w-[10.5rem] xl:max-w-[14rem] truncate rounded bg-amber-500/12 px-1.5 py-0.5 font-mono text-[10px] font-medium text-foreground"
                          >
                            {restrictedImpactLabel}
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="py-2.5 pr-2 xl:pr-3 whitespace-nowrap text-muted-foreground">
                      {trader.strategy_name ||
                        t('dashboardPage.noStrategy', language)}
                    </td>
                    <td className="py-2.5 pr-2 xl:pr-3 text-right font-mono whitespace-nowrap">
                      {contributionText !== null ? (
                        <div className="flex flex-col items-end">
                          <span
                            className={
                              'font-semibold text-foreground'
                            }
                          >
                            {contributionText} USDT
                            {pnlPct !== null
                              ? ` (${pnlPct >= 0 ? '+' : ''}${pnlPct.toFixed(2)}%)`
                              : ''}
                          </span>
                          {(!trader.complete || trader.pending_review) && (
                            <span className="text-[10px] text-muted-foreground">
                              {[
                                !trader.complete
                                  ? t(
                                      'workspace.overview.contributionIncomplete',
                                      language
                                    )
                                  : null,
                                trader.pending_review
                                  ? t(
                                      'workspace.overview.contributionPending',
                                      language
                                    )
                                  : null,
                              ]
                                .filter(Boolean)
                                .join(' · ')}
                            </span>
                          )}
                        </div>
                      ) : (
                        <div className="flex flex-col items-end">
                          <span className="text-muted-foreground">
                            {t(
                              'workspace.overview.contributionUnknown',
                              language
                            )}
                          </span>
                          {trader.known_subtotal &&
                            trader.known_subtotal !== '0' && (
                              <span className="text-[10px] text-muted-foreground">
                                {t(
                                  'workspace.overview.knownSubtotal',
                                  language,
                                  {
                                    value: trader.known_subtotal,
                                  }
                                )}
                              </span>
                            )}
                        </div>
                      )}
                    </td>
                    <td className="py-2.5 pr-2 xl:pr-3 text-right font-mono whitespace-nowrap text-foreground">
                      {trader.position_count}
                    </td>
                    <td className="py-2.5 text-right align-middle">
                      {renderTraderRiskCell(trader, language)}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      </section>

      <section className="nofx-workspace-card min-w-0 text-card-foreground">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-foreground">
            {t('workspace.aggregatedPositionsTitle', language)}
          </h2>
          <span className="text-xs text-muted-foreground">
            {summary.positions.length}
          </span>
        </div>

        {summary.positions.length > 0 ? (
          <div className="max-w-full overflow-x-auto">
            <table
              data-testid="overview-positions-table"
              className="w-full text-left text-xs"
            >
              <thead>
                <tr className="border-b border-border text-muted-foreground">
                  <th className="py-2 pr-3 font-semibold whitespace-nowrap">
                    {t('workspace.overview.colManagement', language)}
                  </th>
                  <th className="py-2 pr-3 font-semibold whitespace-nowrap">
                    {t('symbol', language)}
                  </th>
                  <th className="py-2 pr-3 text-center font-semibold whitespace-nowrap">
                    {t('side', language)}
                  </th>
                  <th className="py-2 pr-3 text-right font-semibold whitespace-nowrap">
                    {t('quantity', language)}
                  </th>
                  <th className="py-2 pr-3 text-right font-semibold whitespace-nowrap">
                    {t('entryPrice', language)}
                  </th>
                  <th className="py-2 pr-3 text-center font-semibold whitespace-nowrap">
                    {t('leverage', language)}
                  </th>
                  <th className="py-2 text-right font-semibold whitespace-nowrap">
                    {t('workspace.colProtection', language)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {summary.positions.map((pos, index) => {
                  const coverage = buildPositionCoverageDisplay(pos, {
                    language,
                  })
                  const mgmt = managementLabel(pos, language)
                  const selectable = Boolean(pos.trader_id)
                  const rowKey =
                    pos.lifecycle_id ||
                    `${pos.account_key || pos.exchange_id || pos.trader_id}-${pos.symbol}-${pos.side}-${index}`
                  return (
                    <tr
                      key={rowKey}
                      onClick={() => {
                        if (selectable) onSelectTrader(pos.trader_id)
                      }}
                      onKeyDown={(e) => {
                        if (!selectable) return
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          onSelectTrader(pos.trader_id)
                        }
                      }}
                      tabIndex={selectable ? 0 : undefined}
                      className={`border-b border-border transition-colors ${
                        selectable ? 'cursor-pointer hover:bg-accent/50' : ''
                      }`}
                    >
                      <td className="py-2.5 pr-3 whitespace-nowrap">
                        <div className="flex flex-col items-start gap-0.5">
                          <div className="flex items-center gap-1.5">
                            <span
                              className={`inline-flex rounded-full border px-2 py-0.5 text-[10px] font-semibold ${mgmt.className}`}
                            >
                              {mgmt.text}
                            </span>
                            {pos.trader_name && (
                              <span className="font-semibold text-primary">
                                {pos.trader_name}
                              </span>
                            )}
                          </div>
                          {pos.exchange_name && (
                            <span className="text-[11px] text-muted-foreground">
                              {pos.shared_account
                                ? `${pos.exchange_name} · ${t('workspace.overview.sharedAccountBadge', language)}`
                                : pos.exchange_name}
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="py-2.5 pr-3 font-mono font-semibold whitespace-nowrap text-foreground">
                        {pos.symbol}
                      </td>
                      <td className="py-2.5 pr-3 text-center whitespace-nowrap">
                        <span
                          className={`rounded px-1.5 py-0.5 text-[10px] font-bold uppercase ${
                            pos.side.toLowerCase() === 'long'
                              ? 'bg-secondary text-secondary-foreground'
                              : 'bg-muted text-foreground'
                          }`}
                        >
                          {t(
                            pos.side.toLowerCase() === 'long'
                              ? 'long'
                              : 'short',
                            language
                          )}
                        </span>
                      </td>
                      <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap text-foreground">
                        {formatQuantity(pos.quantity)}
                      </td>
                      <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap text-foreground">
                        {formatPrice(pos.entry_price)}
                      </td>
                      <td className="py-2.5 pr-3 text-center font-mono whitespace-nowrap text-primary">
                        {pos.leverage}x
                      </td>
                      <td className="py-2.5 text-right align-top">
                        <div className="flex flex-col items-end gap-0.5 text-[10px]">
                          {[
                            coverage.sl,
                            coverage.tp,
                          ]
                            .filter(
                              (side, idx, arr) =>
                                idx === 0 ||
                                side.label !== arr[0].label
                            )
                            .map((side) => (
                              <span
                                key={side.label}
                                className={`inline-flex items-center rounded-md border px-1.5 py-0.5 font-semibold ${coverageSideClass(side.state)}`}
                              >
                                {side.label}
                              </span>
                            ))}
                          {coverage.sl.state === 'short' && coverage.sl.priceText ? (
                            <span className="text-muted-foreground">
                              {coverage.sl.priceText}
                            </span>
                          ) : null}
                          {coverage.tp.state === 'short' && coverage.tp.priceText ? (
                            <span className="text-muted-foreground">
                              {coverage.tp.priceText}
                            </span>
                          ) : null}
                          {pos.protection_captured_at_ms ? (
                            <span className="text-muted-foreground">
                              {t('currentPositionFields.capturedAt', language)}{' '}
                              {formatMoment(pos.protection_captured_at_ms, language)}
                            </span>
                          ) : null}
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="py-8 text-center text-xs text-muted-foreground">
            {t('workspace.noAggregatedPositions', language)}
          </div>
        )}
      </section>
    </div>
  )
}
