import type { ReactNode } from 'react'
import {
  AlertTriangle,
  BarChart3,
  ShieldAlert,
  TrendingUp,
  Wallet,
} from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { WorkspaceSummary, WorkspaceTraderSummary } from '../../types'
import { ComparisonChart } from '../charts/ComparisonChart'
import { PunkAvatar, getTraderAvatar } from '../common/PunkAvatar'
import { protectionView, type ProtectionTone } from '../trader/positionDisplay'
import { formatPrice, formatQuantity } from '../../utils/format'
import {
  getTraderAlertSeverity,
  getTraderAlertTooltip,
  sortTradersRunningFirst,
} from './workspaceRefresh'

interface WorkspaceOverviewViewProps {
  summary: WorkspaceSummary
  language: Language
  onSelectTrader: (traderId: string) => void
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

function renderTraderAlertBadge(
  trader: WorkspaceTraderSummary,
  language: Language
) {
  const severity = getTraderAlertSeverity(trader)
  const tooltip = getTraderAlertTooltip(trader)

  if (trader.safe_mode) {
    return (
      <span
        className="inline-flex items-center gap-1 rounded-full bg-nofx-danger/12 px-2 py-0.5 text-[11px] font-semibold text-nofx-danger"
        title={tooltip}
      >
        <ShieldAlert className="h-3 w-3" />
        {t('workspace.alertSafeMode', language)}
      </span>
    )
  }
  if (trader.open_blocked) {
    return (
      <span
        className="inline-flex items-center gap-1 rounded-full bg-nofx-danger/12 px-2 py-0.5 text-[11px] font-semibold text-nofx-danger"
        title={tooltip}
      >
        <AlertTriangle className="h-3 w-3" />
        {t('workspace.alertOpensBlocked', language)}
      </span>
    )
  }
  if (severity === 'critical') {
    return (
      <span
        className="inline-flex items-center gap-1 rounded-full bg-nofx-danger/12 px-2 py-0.5 text-[11px] font-semibold text-nofx-danger"
        title={tooltip}
      >
        <AlertTriangle className="h-3 w-3" />
        {t('workspace.alertCritical', language)}
      </span>
    )
  }
  if (severity === 'warning') {
    return (
      <span
        className="inline-flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-semibold text-amber-700"
        title={tooltip}
      >
        <AlertTriangle className="h-3 w-3" />
        {t('workspace.alertWarning', language)}
      </span>
    )
  }
  return (
    <span className="inline-flex rounded-full bg-nofx-success/10 px-2 py-0.5 text-[11px] font-semibold text-nofx-success">
      {t('workspace.alertHealthy', language)}
    </span>
  )
}

export function WorkspaceOverviewView({
  summary,
  language,
  onSelectTrader,
}: WorkspaceOverviewViewProps) {
  const orderedTraders = sortTradersRunningFirst(summary.traders)
  const comparisonTraders = orderedTraders.map((tr) => ({
    trader_id: tr.trader_id,
    trader_name: tr.trader_name,
  }))
  const pnlPositive = summary.total_pnl >= 0
  const equityAvailable = summary.equity_available
  // Mirrors the backend buckets: a trader without an exchange is its own account.
  const boundAccountCount = new Set(
    summary.traders.map((tr) => tr.exchange_id || tr.trader_id)
  ).size
  const dataAccountCount = equityAvailable ? summary.account_count : 0
  const accountSubtitle =
    dataAccountCount < boundAccountCount
      ? t('workspace.overviewAccountsPartial', language, {
          accounts: dataAccountCount,
          total: boundAccountCount,
          traders: summary.traders.length,
        })
      : t('workspace.overviewAccounts', language, {
          accounts: dataAccountCount,
          traders: summary.traders.length,
        })
  const renderTotal = (value: ReactNode, toneClass: string) =>
    equityAvailable ? (
      <div
        className={`mt-2 flex items-baseline gap-1 font-mono text-xl font-semibold ${toneClass}`}
      >
        {value}
        <span className="text-xs font-medium text-nofx-text-muted">USDT</span>
      </div>
    ) : (
      <div className="mt-2 font-mono text-xl font-semibold text-nofx-text-muted">
        --
      </div>
    )

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight text-nofx-text-main">
          {t('workspace.overviewTitle', language)}
        </h1>
        <p className="mt-0.5 text-xs text-nofx-text-muted">
          {t('workspace.overviewSubtitle', language)}
        </p>
      </div>

      <div className="grid grid-cols-2 gap-3 @[760px]:grid-cols-4">
        <div className="nofx-workspace-card relative overflow-hidden">
          <Wallet className="absolute right-3.5 top-3.5 h-6 w-6 text-[#dce4f2]" />
          <div className="text-xs font-medium text-nofx-text-muted">
            {t('totalEquity', language)}
          </div>
          {renderTotal(
            <span>{summary.total_equity.toFixed(2)}</span>,
            'text-nofx-text-main'
          )}
          <div className="mt-1 text-xs text-nofx-text-muted">
            {accountSubtitle}
          </div>
        </div>

        <div className="nofx-workspace-card relative overflow-hidden">
          <TrendingUp className="absolute right-3.5 top-3.5 h-6 w-6 text-[#dce4f2]" />
          <div className="text-xs font-medium text-nofx-text-muted">
            {t('totalPnL', language)}
          </div>
          {renderTotal(
            <span>
              {pnlPositive ? '+' : ''}
              {summary.total_pnl.toFixed(2)}
            </span>,
            pnlPositive ? 'text-nofx-success' : 'text-nofx-danger'
          )}
          <div className="mt-1 text-xs text-nofx-text-muted">
            {accountSubtitle}
          </div>
        </div>

        <div className="nofx-workspace-card relative overflow-hidden">
          <BarChart3 className="absolute right-3.5 top-3.5 h-6 w-6 text-[#dce4f2]" />
          <div className="text-xs font-medium text-nofx-text-muted">
            {t('workspace.activePositionsCard', language)}
          </div>
          <div className="mt-2 font-mono text-xl font-semibold text-nofx-text-main">
            {summary.total_positions}
          </div>
          <div className="mt-1 text-xs text-nofx-text-muted">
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
          <div className="text-xs font-medium text-nofx-text-muted">
            {t('workspace.alertingTradersCard', language)}
          </div>
          <div
            className={`mt-2 font-mono text-xl font-semibold ${
              summary.alert_count > 0 ? 'text-nofx-danger' : 'text-nofx-success'
            }`}
          >
            {summary.alert_count}
          </div>
          <div className="mt-1 text-xs text-nofx-text-muted">
            {summary.alert_count > 0
              ? t('workspace.alertsAttention', language, {
                  count: summary.alert_count,
                })
              : t('workspace.allHealthy', language)}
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
        <ComparisonChart traders={comparisonTraders} />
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
                <th className="py-2 pr-3 font-semibold whitespace-nowrap">
                  {t('workspace.colStatus', language)}
                </th>
                <th className="py-2 pr-3 font-semibold whitespace-nowrap">
                  {t('workspace.colTrader', language)}
                </th>
                <th className="py-2 pr-3 font-semibold whitespace-nowrap">
                  {t('workspace.colStrategy', language)}
                </th>
                <th className="py-2 pr-3 text-right font-semibold whitespace-nowrap">
                  {t('workspace.colEquity', language)}
                </th>
                <th className="py-2 pr-3 text-right font-semibold whitespace-nowrap">
                  {t('workspace.colPnl', language)}
                </th>
                <th className="py-2 pr-3 text-right font-semibold whitespace-nowrap">
                  {t('workspace.colPositions', language)}
                </th>
                <th className="py-2 pr-3 text-right font-semibold whitespace-nowrap">
                  {t('workspace.colMargin', language)}
                </th>
                <th className="py-2 text-right font-semibold whitespace-nowrap">
                  {t('workspace.colAlerts', language)}
                </th>
              </tr>
            </thead>
            <tbody>
              {orderedTraders.map((trader) => {
                const parsedNet = trader.net === null ? null : Number(trader.net)
                const pnl =
                  parsedNet !== null && Number.isFinite(parsedNet)
                    ? parsedNet
                    : null
                const pnlPct =
                  trader.return !== undefined ? trader.return * 100 : null
                const hasSnapshot = trader.snapshot_available
                const accountLine = trader.shared_account
                  ? `${trader.exchange_name} · ${t('workspace.overviewSharedAccount', language)}`
                  : trader.exchange_name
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
                    <td className="py-2.5 pr-3 whitespace-nowrap">
                      <span
                        className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                          trader.is_running
                            ? 'bg-nofx-success/10 text-nofx-success'
                            : 'bg-[#edf1f7] text-nofx-text-muted'
                        }`}
                      >
                        <span
                          className={`h-1.5 w-1.5 rounded-full ${
                            trader.is_running
                              ? 'bg-nofx-success'
                              : 'bg-nofx-text-muted/60'
                          }`}
                        />
                        {trader.is_running
                          ? t('running', language)
                          : t('stopped', language)}
                      </span>
                    </td>
                    <td className="py-2.5 pr-3 whitespace-nowrap">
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
                            className="max-w-[14rem] truncate text-[11px] text-nofx-text-muted"
                            title={accountLine}
                          >
                            {accountLine}
                          </div>
                        </div>
                      </div>
                    </td>
                    <td className="py-2.5 pr-3 whitespace-nowrap text-nofx-text-muted">
                      {trader.strategy_name ||
                        t('dashboardPage.noStrategy', language)}
                    </td>
                    <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap text-nofx-text-main">
                      {hasSnapshot && trader.total_equity !== null
                        ? `${trader.total_equity.toFixed(2)}`
                        : '--'}
                    </td>
                    <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap">
                      {pnl !== null ? (
                        <span
                          className={
                            pnl >= 0
                              ? 'font-semibold text-nofx-success'
                              : 'font-semibold text-nofx-danger'
                          }
                        >
                          {pnl >= 0 ? '+' : ''}
                          {pnl.toFixed(2)}
                          {pnlPct !== null
                            ? ` (${pnlPct >= 0 ? '+' : ''}${pnlPct.toFixed(2)}%)`
                            : ''}
                        </span>
                      ) : (
                        <span className="text-nofx-text-muted">--</span>
                      )}
                    </td>
                    <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap text-nofx-text-main">
                      {trader.position_count}
                    </td>
                    <td className="py-2.5 pr-3 text-right font-mono whitespace-nowrap text-nofx-text-muted">
                      {hasSnapshot && trader.margin_used_pct !== null
                        ? `${trader.margin_used_pct.toFixed(1)}%`
                        : '--'}
                    </td>
                    <td className="py-2.5 text-right whitespace-nowrap">
                      {renderTraderAlertBadge(trader, language)}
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
                    {t('workspace.colTrader', language)}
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
                  return (
                    <tr
                      key={`${pos.trader_id}-${pos.symbol}-${pos.side}-${index}`}
                      onClick={() => onSelectTrader(pos.trader_id)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          onSelectTrader(pos.trader_id)
                        }
                      }}
                      tabIndex={0}
                      className="cursor-pointer border-b border-[var(--line)]/70 transition-colors hover:bg-[#f4f7ff]"
                    >
                      <td className="py-2.5 pr-3 font-semibold whitespace-nowrap text-[#295be8]">
                        {pos.trader_name}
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
