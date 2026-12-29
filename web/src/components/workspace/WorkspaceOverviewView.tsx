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
import { PunkAvatar, getTraderAvatar } from '../common/PunkAvatar'
import { protectionView, type ProtectionTone } from '../trader/positionDisplay'
import { formatPrice, formatQuantity } from '../../utils/format'
import { WorkspaceRecoveryPanel } from './WorkspaceRecoveryPanel'
import {
  formatSignedContribution,
  getEffectiveRuntimeStatus,
  sortTradersRunningFirst,
} from './workspaceRefresh'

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

function protectionToneClass(tone: ProtectionTone): string {
  switch (tone) {
    case 'ok':
      return 'bg-nofx-success/10 text-nofx-success'
    case 'warn':
      return 'bg-amber-500/12 text-amber-700'
    case 'danger':
      return 'bg-nofx-danger/10 text-nofx-danger'
    case 'muted':
    default:
      return 'bg-[#edf1f7] text-nofx-text-muted'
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
        badgeClass: 'bg-nofx-success/10 text-nofx-success',
        dotClass: 'bg-nofx-success',
        labelKey: 'workspace.overview.statusRunning',
      }
    case 'recovering':
      return {
        badgeClass: 'bg-sky-500/12 text-sky-700',
        dotClass: 'bg-sky-600',
        labelKey: 'workspace.overview.statusRecovering',
      }
    case 'restricted':
      return {
        badgeClass: 'bg-amber-500/15 text-amber-800',
        dotClass: 'bg-amber-600',
        labelKey: 'workspace.overview.statusRestricted',
      }
    case 'failed':
      return {
        badgeClass: 'bg-nofx-danger/12 text-nofx-danger',
        dotClass: 'bg-nofx-danger',
        labelKey: 'workspace.overview.statusFailed',
      }
    case 'stopped':
    default:
      return {
        badgeClass: 'bg-[#edf1f7] text-nofx-text-muted',
        dotClass: 'bg-nofx-text-muted/60',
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

interface RiskItem {
  key: string
  label: string
  reason?: string
  tone: 'danger' | 'warn'
  icon: 'shield' | 'alert'
}

function collectTraderRisks(
  trader: WorkspaceTraderSummary,
  language: Language
): RiskItem[] {
  const items: RiskItem[] = []
  if (trader.safe_mode) {
    items.push({
      key: 'safe_mode',
      label: t('workspace.overview.riskSafeMode', language),
      reason: trader.safe_mode_reason,
      tone: 'danger',
      icon: 'shield',
    })
  }
  if (trader.open_blocked) {
    items.push({
      key: 'open_blocked',
      label: t('workspace.overview.riskOpensBlocked', language),
      reason: trader.open_block_reason,
      tone: 'danger',
      icon: 'alert',
    })
  }
  if (trader.protection_alert_level === 'critical') {
    items.push({
      key: 'prot_critical',
      label: t('workspace.overview.riskCritical', language),
      reason: trader.protection_alert_message,
      tone: 'danger',
      icon: 'alert',
    })
  } else if (trader.protection_alert_level === 'warning') {
    items.push({
      key: 'prot_warning',
      label: t('workspace.overview.riskWarning', language),
      reason: trader.protection_alert_message,
      tone: 'warn',
      icon: 'alert',
    })
  }
  return items
}

function renderTraderRiskCell(
  trader: WorkspaceTraderSummary,
  language: Language
) {
  const risks = collectTraderRisks(trader, language)
  if (risks.length > 0) {
    return (
      <div
        data-testid="trader-risk-cell"
        className="flex flex-col items-end gap-1"
      >
        {risks.map((risk) => (
          <div key={risk.key} className="flex flex-col items-end">
            <span
              className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                risk.tone === 'danger'
                  ? 'bg-nofx-danger/12 text-nofx-danger'
                  : 'bg-amber-500/15 text-amber-800'
              }`}
            >
              {risk.icon === 'shield' ? (
                <ShieldAlert className="h-3 w-3 shrink-0" />
              ) : (
                <AlertTriangle className="h-3 w-3 shrink-0" />
              )}
              {risk.label}
            </span>
            {risk.reason && (
              <span className="mt-0.5 max-w-[16rem] break-words text-right text-[11px] text-nofx-text-muted">
                {risk.reason}
              </span>
            )}
          </div>
        ))}
      </div>
    )
  }

  // Never render green "正常" / "OK" / "Normal"; keep no-reminder, unmonitored,
  // and unknown visually distinct in neutral/amber tones.
  if (trader.protection_monitor_state === 'unknown') {
    return (
      <div data-testid="trader-risk-cell" className="flex justify-end">
        <span className="inline-flex rounded-full bg-amber-500/12 px-2 py-0.5 text-[11px] font-semibold text-amber-800">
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
        <span className="inline-flex rounded-full bg-slate-200/80 px-2 py-0.5 text-[11px] font-semibold text-slate-700">
          {t('workspace.overview.unmonitored', language)}
        </span>
      </div>
    )
  }
  return (
    <div data-testid="trader-risk-cell" className="flex justify-end">
      <span className="inline-flex rounded-full bg-[#edf1f7] px-2 py-0.5 text-[11px] font-semibold text-nofx-text-muted">
        {t('workspace.overview.noReminders', language)}
      </span>
    </div>
  )
}

function managementLabel(pos: WorkspacePositionSummary, language: Language) {
  if (pos.pending || pos.management_status === 'pending') {
    return {
      text: t('workspace.overview.mgmtPending', language),
      className: 'bg-amber-500/15 text-amber-800',
    }
  }
  if (pos.manual || pos.management_status === 'manual') {
    return {
      text: t('workspace.overview.mgmtManual', language),
      className: 'bg-slate-200/80 text-slate-700',
    }
  }
  return {
    text: t('workspace.overview.mgmtTrader', language),
    className: 'bg-[#edf2ff] text-[#295be8]',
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
  const equityAvailable = summary.equity_available
  const accountSubtitle = formatAccountCoverageSubtitle(summary, language)
  const periodAmount = summary.trader_contribution
  const periodKnown = periodAmount.amount_known && periodAmount.net !== null
  const periodNetText = periodKnown
    ? formatSignedContribution(periodAmount.net)
    : null
  const periodNetNum =
    periodKnown && periodAmount.net !== null ? Number(periodAmount.net) : null
  const periodToneClass =
    periodNetNum === null || periodNetNum === 0
      ? 'text-nofx-text-main'
      : periodNetNum > 0
        ? 'text-nofx-success'
        : 'text-nofx-danger'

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
          <h1 className="text-xl font-semibold tracking-tight text-nofx-text-main">
            {t('workspace.overviewTitle', language)}
          </h1>
          <p className="mt-0.5 text-xs text-nofx-text-muted">
            {t('workspace.overviewSubtitle', language)}
          </p>
        </div>
        <div
          data-testid="overview-cutoff-meta"
          data-revision={summary.revision}
          data-to={summary.to}
          className="rounded-lg border border-[var(--line)] bg-white px-2.5 py-1 font-mono text-[11px] text-nofx-text-muted"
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
        <div className="nofx-workspace-card relative overflow-hidden">
          <Wallet className="absolute right-3.5 top-3.5 h-6 w-6 text-[#dce4f2]" />
          <div className="pr-7 text-xs font-medium text-nofx-text-muted">
            {t('totalEquity', language)}
          </div>
          {equityAvailable ? (
            <div className="mt-2 flex items-baseline gap-1 font-mono text-xl font-semibold text-nofx-text-main">
              <span>{summary.total_equity.toFixed(2)}</span>
              <span className="text-xs font-medium text-nofx-text-muted">
                USDT
              </span>
            </div>
          ) : (
            <div className="mt-2 font-mono text-xl font-semibold text-nofx-text-muted">
              --
            </div>
          )}
          <div className="mt-1 text-xs text-nofx-text-muted">
            {accountSubtitle}
          </div>
        </div>

        <div className="nofx-workspace-card relative overflow-hidden">
          <TrendingUp className="absolute right-3.5 top-3.5 h-6 w-6 text-[#dce4f2]" />
          <div className="pr-7 text-xs font-medium text-nofx-text-muted">
            {t('workspace.overview.periodPnlCard', language)}
          </div>
          {periodNetText !== null ? (
            <div
              className={`mt-2 flex items-baseline gap-1 font-mono text-xl font-semibold ${periodToneClass}`}
            >
              <span>{periodNetText}</span>
              <span className="text-xs font-medium text-nofx-text-muted">
                USDT
              </span>
            </div>
          ) : (
            <div className="mt-2 font-mono text-xl font-semibold text-nofx-text-muted">
              -- · {t('workspace.overview.periodPnlUnknown', language)}
            </div>
          )}
          <div className="mt-1 text-xs text-nofx-text-muted">
            {periodNotes.length > 0 ? periodNotes.join(' · ') : accountSubtitle}
          </div>
        </div>

        <div className="nofx-workspace-card relative overflow-hidden">
          <BarChart3 className="absolute right-3.5 top-3.5 h-6 w-6 text-[#dce4f2]" />
          <div className="pr-7 text-xs font-medium text-nofx-text-muted">
            {t('workspace.overview.actualPositionsCard', language)}
          </div>
          <div className="mt-2 font-mono text-xl font-semibold text-nofx-text-main">
            {summary.total_positions}
          </div>
          <div className="mt-1 text-xs text-nofx-text-muted">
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

        <div className="nofx-workspace-card relative overflow-hidden">
          <AlertTriangle
            className={`absolute right-3.5 top-3.5 h-6 w-6 ${
              summary.alert_count > 0 ? 'text-nofx-danger/35' : 'text-[#dce4f2]'
            }`}
          />
          <div className="pr-7 text-xs font-medium text-nofx-text-muted">
            {t('workspace.overview.needsAttentionCard', language)}
          </div>
          <div
            className={`mt-2 font-mono text-xl font-semibold ${
              summary.alert_count > 0
                ? 'text-nofx-danger'
                : 'text-nofx-text-main'
            }`}
          >
            {summary.alert_count}
          </div>
          <div className="mt-1 text-xs text-nofx-text-muted">
            {summary.alert_count > 0
              ? t('workspace.overview.needsAttentionCount', language, {
                  count: summary.alert_count,
                })
              : t('workspace.overview.noReminders', language)}
          </div>
        </div>
      </div>

      <section className="nofx-workspace-card min-w-0">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-nofx-text-main">
            {t('workspace.equityComparison', language)}
          </h2>
          <span className="text-xs text-nofx-text-muted">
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

      <section className="nofx-workspace-card min-w-0">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-nofx-text-main">
            {t('workspace.allTradersTitle', language)}
          </h2>
          <span className="text-xs text-nofx-text-muted">
            {orderedTraders.length}
          </span>
        </div>
        <div className="overflow-x-auto">
          <table
            data-testid="overview-traders-table"
            className="w-full text-left text-xs"
          >
            <thead>
              <tr className="border-b border-[var(--line)] text-nofx-text-muted">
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
                const contributionNum =
                  trader.amount_known && trader.net !== null
                    ? Number(trader.net)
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
                    className="cursor-pointer border-b border-[var(--line)]/70 transition-colors hover:bg-[#f4f7ff]"
                  >
                    <td className="py-2.5 pr-2 xl:pr-3 whitespace-nowrap">
                      <div className="flex items-center gap-2">
                        <PunkAvatar
                          seed={getTraderAvatar(
                            trader.trader_id,
                            trader.trader_name
                          )}
                          size={24}
                          className="shrink-0 rounded-md"
                        />
                        <div className="min-w-0">
                          <span className="font-semibold text-nofx-text-main">
                            {trader.trader_name}
                          </span>
                          <div
                            className="max-w-[12rem] xl:max-w-[16rem] truncate text-[11px] text-nofx-text-muted"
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
                          className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11px] font-semibold whitespace-nowrap ${statusMeta.badgeClass}`}
                        >
                          {runtimeStatus === 'recovering' ? (
                            <Loader2 className="h-3 w-3 animate-spin" />
                          ) : (
                            <span
                              className={`h-1.5 w-1.5 rounded-full ${statusMeta.dotClass}`}
                            />
                          )}
                          {t(statusMeta.labelKey, language)}
                        </span>
                        {trader.reason && (
                          <span className="max-w-[10.5rem] xl:max-w-[14rem] break-words text-[11px] text-nofx-text-muted">
                            {trader.reason}
                          </span>
                        )}
                        {restrictedImpactLabel && (
                          <span
                            title={restrictedImpactLabel}
                            className="max-w-[10.5rem] xl:max-w-[14rem] truncate rounded bg-amber-500/12 px-1.5 py-0.5 font-mono text-[10px] font-medium text-amber-800"
                          >
                            {restrictedImpactLabel}
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="py-2.5 pr-2 xl:pr-3 whitespace-nowrap text-nofx-text-muted">
                      {trader.strategy_name ||
                        t('dashboardPage.noStrategy', language)}
                    </td>
                    <td className="py-2.5 pr-2 xl:pr-3 text-right font-mono whitespace-nowrap">
                      {contributionText !== null ? (
                        <div className="flex flex-col items-end">
                          <span
                            className={
                              contributionNum !== null && contributionNum > 0
                                ? 'font-semibold text-nofx-success'
                                : contributionNum !== null &&
                                    contributionNum < 0
                                  ? 'font-semibold text-nofx-danger'
                                  : 'font-semibold text-nofx-text-main'
                            }
                          >
                            {contributionText} USDT
                            {pnlPct !== null
                              ? ` (${pnlPct >= 0 ? '+' : ''}${pnlPct.toFixed(2)}%)`
                              : ''}
                          </span>
                          {(!trader.complete || trader.pending_review) && (
                            <span className="text-[10px] text-amber-700">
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
                          <span className="text-nofx-text-muted">
                            {t(
                              'workspace.overview.contributionUnknown',
                              language
                            )}
                          </span>
                          {trader.known_subtotal &&
                            trader.known_subtotal !== '0' && (
                              <span className="text-[10px] text-nofx-text-muted">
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
                    <td className="py-2.5 pr-2 xl:pr-3 text-right font-mono whitespace-nowrap text-nofx-text-main">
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

      <section className="nofx-workspace-card min-w-0">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-nofx-text-main">
            {t('workspace.aggregatedPositionsTitle', language)}
          </h2>
          <span className="text-xs text-nofx-text-muted">
            {summary.positions.length}
          </span>
        </div>

        {summary.positions.length > 0 ? (
          <div className="overflow-x-auto">
            <table
              data-testid="overview-positions-table"
              className="w-full text-left text-xs"
            >
              <thead>
                <tr className="border-b border-[var(--line)] text-nofx-text-muted">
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
                  const prot = protectionView(pos, language)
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
                      className={`border-b border-[var(--line)]/70 transition-colors ${
                        selectable ? 'cursor-pointer hover:bg-[#f4f7ff]' : ''
                      }`}
                    >
                      <td className="py-2.5 pr-3 whitespace-nowrap">
                        <div className="flex flex-col items-start gap-0.5">
                          <div className="flex items-center gap-1.5">
                            <span
                              className={`inline-flex rounded-full px-2 py-0.5 text-[10px] font-semibold ${mgmt.className}`}
                            >
                              {mgmt.text}
                            </span>
                            {pos.trader_name && (
                              <span className="font-semibold text-[#295be8]">
                                {pos.trader_name}
                              </span>
                            )}
                          </div>
                          {pos.exchange_name && (
                            <span className="text-[11px] text-nofx-text-muted">
                              {pos.shared_account
                                ? `${pos.exchange_name} · ${t('workspace.overview.sharedAccountBadge', language)}`
                                : pos.exchange_name}
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="py-2.5 pr-3 font-mono font-semibold whitespace-nowrap text-nofx-text-main">
                        {pos.symbol}
                      </td>
                      <td className="py-2.5 pr-3 text-center whitespace-nowrap">
                        <span
                          className={`rounded px-1.5 py-0.5 text-[10px] font-bold uppercase ${
                            pos.side.toLowerCase() === 'long'
                              ? 'bg-nofx-success/10 text-nofx-success'
                              : 'bg-nofx-danger/10 text-nofx-danger'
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
                      <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap text-nofx-text-main">
                        {formatQuantity(pos.quantity)}
                      </td>
                      <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap text-nofx-text-main">
                        {formatPrice(pos.entry_price)}
                      </td>
                      <td className="py-2.5 pr-3 text-center font-mono whitespace-nowrap text-[#295be8]">
                        {pos.leverage}x
                      </td>
                      <td className="py-2.5 text-right whitespace-nowrap">
                        <span
                          className={`inline-flex rounded-full px-2 py-0.5 text-[10px] font-semibold ${protectionToneClass(prot.tone)}`}
                          title={pos.protection_reason || undefined}
                        >
                          {prot.status}
                        </span>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="py-8 text-center text-xs text-nofx-text-muted">
            {t('workspace.noAggregatedPositions', language)}
          </div>
        )}
      </section>
    </div>
  )
}
