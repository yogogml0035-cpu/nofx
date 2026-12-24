import { useEffect, useState } from 'react'
import { Loader2, LogOut, MessageSquareText } from 'lucide-react'
import { useSWRConfig } from 'swr'
import { t, type Language } from '../../i18n/translations'
import { api } from '../../lib/api'
import { notify } from '../../lib/notify'
import { useConfirmDialog } from '../common/ConfirmDialog'
import { NofxSelect } from '../ui/select'
import { formatPrice, formatQuantity } from '../../utils/format'
import {
  entrySourceLabel,
  feeView,
  firstSeenLabel,
  formatMoment,
  marginBasisLabel,
  protectionView,
} from '../trader/positionDisplay'
import type { AskNofxiPayload, Position } from '../../types'

function formatHoldingDuration(seconds?: number): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0)
    return '-'
  if (seconds < 60) return `${Math.floor(seconds)}s`
  const mins = Math.floor(seconds / 60)
  const secs = Math.floor(seconds % 60)
  if (mins < 60) return `${mins}m${secs.toString().padStart(2, '0')}s`
  const hours = Math.floor(mins / 60)
  return `${hours}h${(mins % 60).toString().padStart(2, '0')}m${secs.toString().padStart(2, '0')}s`
}

function formatUnrealizedPnl(value?: number): string {
  if (value === undefined || !Number.isFinite(value)) return '-'
  const sign = value > 0 ? '+' : ''
  if (value === 0) return '0.00'
  if (Math.abs(value) < 0.01) {
    const precise = value.toFixed(4)
    if (Number(precise) === 0) return value > 0 ? '<0.0001' : '>-0.0001'
    return precise
  }
  return `${sign}${value.toFixed(2)}`
}

interface WorkspacePositionsTabProps {
  traderId: string
  positions?: Position[]
  positionsFailed?: boolean
  language: Language
  onSelectSymbol: (symbol: string) => void
  onAskNofxi: (payload: AskNofxiPayload) => void
}

export function WorkspacePositionsTab({
  traderId,
  positions,
  positionsFailed,
  language,
  onSelectSymbol,
  onAskNofxi,
}: WorkspacePositionsTabProps) {
  const { mutate } = useSWRConfig()
  const { confirm } = useConfirmDialog()
  const [closingPosition, setClosingPosition] = useState<string | null>(null)
  const [pageSize, setPageSize] = useState<number>(20)
  const [currentPage, setCurrentPage] = useState<number>(1)

  useEffect(() => {
    setCurrentPage(1)
  }, [traderId, pageSize])

  const totalPositions = positions?.length ?? 0
  const totalPages = Math.ceil(totalPositions / pageSize)
  const paginatedPositions =
    positions?.slice((currentPage - 1) * pageSize, currentPage * pageSize) ?? []

  const handleClosePosition = async (symbol: string, side: string) => {
    const sideLabel = side === 'LONG' ? 'LONG' : 'SHORT'
    const confirmMsg = t('traderDashboard.confirmClosePosition', language, {
      symbol,
      side: sideLabel,
    })

    const confirmed = await confirm({
      title: t('traderDashboard.confirmClose', language),
      message: confirmMsg,
      okText: t('traderDashboard.confirm', language),
      cancelText: t('traderDashboard.cancel', language),
    })
    if (!confirmed) return

    setClosingPosition(symbol)
    try {
      await api.closePosition(traderId, symbol, side)
      notify.success(t('traderDashboard.positionClosed', language))
      await Promise.all([
        mutate(`positions-${traderId}`),
        mutate(`account-${traderId}`),
        mutate('workspace-summary'),
      ])
    } catch (err: unknown) {
      const errorMsg =
        err instanceof Error
          ? err.message
          : t('traderDashboard.closeFailed', language)
      notify.error(errorMsg)
    } finally {
      setClosingPosition(null)
    }
  }

  if (positionsFailed && (!positions || positions.length === 0)) {
    return (
      <div className="py-10 text-center text-sm text-nofx-text-muted">
        {t('traderDashboard.positionsFetchFailed', language)}
      </div>
    )
  }

  if (!positions || positions.length === 0) {
    return (
      <div className="py-10 text-center">
        <div className="text-sm font-semibold text-nofx-text-main">
          {t('noPositions', language)}
        </div>
        <div className="mt-1 text-xs text-nofx-text-muted">
          {t('noActivePositions', language)}
        </div>
      </div>
    )
  }

  return (
    <div>
      <div className="overflow-x-auto">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-[var(--line)] text-nofx-text-muted">
              <th className="py-2 pr-3 font-semibold whitespace-nowrap">
                {t('symbol', language)}
              </th>
              <th className="py-2 px-2 text-center font-semibold whitespace-nowrap">
                {t('side', language)}
              </th>
              <th className="py-2 px-2 text-center font-semibold whitespace-nowrap">
                {t('traderDashboard.action', language)}
              </th>
              <th className="hidden py-2 px-2 text-right font-semibold whitespace-nowrap md:table-cell">
                {t('traderDashboard.entry', language)}
              </th>
              <th className="hidden py-2 px-2 text-right font-semibold whitespace-nowrap md:table-cell">
                {t('traderDashboard.mark', language)}
              </th>
              <th className="py-2 px-2 text-right font-semibold whitespace-nowrap">
                {t('traderDashboard.qty', language)}
              </th>
              <th className="hidden py-2 px-2 text-right font-semibold whitespace-nowrap md:table-cell">
                {t('traderDashboard.value', language)}
              </th>
              <th className="hidden py-2 px-2 text-center font-semibold whitespace-nowrap md:table-cell">
                {t('traderDashboard.lev', language)}
              </th>
              <th className="py-2 px-2 text-right font-semibold whitespace-nowrap">
                {t('traderDashboard.uPnL', language)}
              </th>
              <th className="hidden py-2 px-2 text-right font-semibold whitespace-nowrap lg:table-cell">
                {t('currentPositionFields.fees', language)}
              </th>
              <th className="hidden py-2 px-2 text-center font-semibold whitespace-nowrap md:table-cell">
                {t('currentPositionFields.protection', language)}
              </th>
              <th className="hidden py-2 px-2 text-right font-semibold whitespace-nowrap xl:table-cell">
                {t('currentPositionFields.margin', language)}
              </th>
              <th className="hidden py-2 px-2 text-right font-semibold whitespace-nowrap xl:table-cell">
                {t('currentPositionFields.firstSeen', language)}
              </th>
              <th className="hidden py-2 px-2 text-center font-semibold whitespace-nowrap lg:table-cell">
                {t('positionHistory.duration', language)}
              </th>
              <th className="hidden py-2 pl-2 text-right font-semibold whitespace-nowrap lg:table-cell">
                {t('traderDashboard.liq', language)}
              </th>
            </tr>
          </thead>
          <tbody>
            {paginatedPositions.map((pos, index) => {
              const fees = feeView(pos, language)
              const protection = protectionView(pos, language)
              const isLong = pos.side.toLowerCase() === 'long'

              return (
                <tr
                  key={`${pos.symbol}-${pos.side}-${index}`}
                  onClick={() => onSelectSymbol(pos.symbol)}
                  className="cursor-pointer border-b border-[var(--line)]/70 transition-colors hover:bg-[#f4f7ff]"
                >
                  <td className="py-2.5 pr-3 font-mono font-semibold whitespace-nowrap text-nofx-text-main">
                    {pos.symbol}
                  </td>
                  <td className="py-2.5 px-2 text-center whitespace-nowrap">
                    <span
                      className={`rounded-sm px-1.5 py-0.5 text-[10px] font-bold uppercase tracking-wider ${
                        isLong
                          ? 'bg-nofx-success/10 text-nofx-success'
                          : 'bg-nofx-danger/10 text-nofx-danger'
                      }`}
                    >
                      {t(isLong ? 'long' : 'short', language)}
                    </span>
                  </td>
                  <td className="py-2.5 px-2 text-center whitespace-nowrap">
                    <div className="inline-flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          void handleClosePosition(
                            pos.symbol,
                            pos.side.toUpperCase()
                          )
                        }}
                        disabled={closingPosition === pos.symbol}
                        className="inline-flex items-center gap-1 rounded-sm border border-nofx-danger/30 bg-nofx-danger/10 px-2 py-1 text-[10px] font-semibold text-nofx-danger transition-colors hover:bg-nofx-danger/20 disabled:cursor-not-allowed disabled:opacity-50"
                        title={t('traderDashboard.closePosition', language)}
                      >
                        {closingPosition === pos.symbol ? (
                          <Loader2 className="h-3 w-3 animate-spin" />
                        ) : (
                          <LogOut className="h-3 w-3" />
                        )}
                        {t('traderDashboard.close', language)}
                      </button>

                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          onAskNofxi({
                            prompt: t('workspace.askPositionPrompt', language, {
                              symbol: pos.symbol,
                              side: pos.side.toUpperCase(),
                            }),
                            focus: { active_symbol: pos.symbol },
                          })
                        }}
                        className="inline-flex items-center gap-1 rounded-sm border border-[#c8d7fc] bg-[#f4f7ff] px-2 py-1 text-[10px] font-semibold text-[#295be8] transition-colors hover:bg-[#e5eeff]"
                      >
                        <MessageSquareText className="h-3 w-3" />
                        {t('workspace.askNofxi', language)}
                      </button>
                    </div>
                  </td>
                  <td className="hidden py-2.5 px-2 text-right font-mono whitespace-nowrap text-nofx-text-main md:table-cell">
                    {formatPrice(pos.entry_price)}
                  </td>
                  <td className="hidden py-2.5 px-2 text-right font-mono whitespace-nowrap text-nofx-text-main md:table-cell">
                    {formatPrice(pos.mark_price)}
                    {pos.snapshot_time_ms ? (
                      <div className="text-[9px] font-normal text-nofx-text-muted">
                        @ {formatMoment(pos.snapshot_time_ms, language)}
                      </div>
                    ) : null}
                  </td>
                  <td className="py-2.5 px-2 text-right font-mono whitespace-nowrap text-nofx-text-main">
                    {formatQuantity(pos.quantity)}
                  </td>
                  <td className="hidden py-2.5 px-2 text-right font-mono font-semibold whitespace-nowrap text-nofx-text-main md:table-cell">
                    {(pos.quantity * pos.mark_price).toFixed(2)}
                  </td>
                  <td className="hidden py-2.5 px-2 text-center font-mono whitespace-nowrap text-[#295be8] md:table-cell">
                    {pos.leverage}x
                  </td>
                  <td className="py-2.5 px-2 text-right font-mono whitespace-nowrap">
                    <span
                      className={`font-semibold ${
                        pos.unrealized_pnl >= 0
                          ? 'text-nofx-success'
                          : 'text-nofx-danger'
                      }`}
                    >
                      {formatUnrealizedPnl(pos.unrealized_pnl)}
                    </span>
                  </td>
                  <td className="hidden py-2.5 px-2 text-right font-mono text-[10px] whitespace-nowrap text-nofx-text-muted lg:table-cell">
                    <div>{fees.entry}</div>
                    <div>{fees.exit}</div>
                    <div title={pos.funding_note || ''}>{fees.funding}</div>
                    <div className="text-[8px]" title={pos.funding_note || ''}>
                      {pos.funding_source ||
                        t('modelUsage.unavailable', language)}
                    </div>
                  </td>
                  <td className="hidden py-2.5 px-2 text-center font-mono text-[10px] whitespace-nowrap text-nofx-text-muted md:table-cell">
                    <div>
                      {t('currentPositionFields.stopLoss', language)}{' '}
                      {protection.stopLoss}
                    </div>
                    <div>
                      {t('currentPositionFields.takeProfit', language)}{' '}
                      {protection.takeProfit}
                    </div>
                    <div
                      className={
                        protection.tone === 'ok'
                          ? 'font-semibold text-nofx-success'
                          : protection.tone === 'danger'
                            ? 'font-semibold text-nofx-danger'
                            : protection.tone === 'warn'
                              ? 'font-semibold text-amber-700'
                              : 'text-nofx-text-muted'
                      }
                      title={pos.protection_reason || ''}
                    >
                      {protection.status}
                    </div>
                    {pos.protection_captured_at_ms ? (
                      <div className="text-[8px]">
                        {t('currentPositionFields.capturedAt', language)}{' '}
                        {protection.capturedAt}
                      </div>
                    ) : null}
                  </td>
                  <td className="hidden py-2.5 px-2 text-right font-mono text-[10px] whitespace-nowrap text-nofx-text-muted xl:table-cell">
                    {marginBasisLabel(pos, language)}
                  </td>
                  <td className="hidden py-2.5 px-2 text-right font-mono text-[9px] whitespace-nowrap text-nofx-text-muted xl:table-cell">
                    {firstSeenLabel(pos, language)}
                  </td>
                  <td
                    className="hidden py-2.5 px-2 text-center font-mono whitespace-nowrap text-nofx-text-muted lg:table-cell"
                    title={
                      pos.entry_time_ms
                        ? t('dashboardPage.entryOpened', language, {
                            time: new Date(pos.entry_time_ms).toLocaleString(),
                            source: pos.entry_time_source || 'unknown',
                          })
                        : t('dashboardPage.entryPending', language)
                    }
                  >
                    <div>
                      {pos.entry_time_ms
                        ? formatHoldingDuration(pos.holding_seconds)
                        : t('dashboardPage.entryPending', language)}
                    </div>
                    <div className="text-[9px]">
                      {t('currentPositionFields.entrySource', language)}:{' '}
                      {entrySourceLabel(pos)}
                    </div>
                  </td>
                  <td className="hidden py-2.5 pl-2 text-right font-mono whitespace-nowrap text-nofx-text-muted lg:table-cell">
                    {formatPrice(pos.liquidation_price)}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>

      {totalPositions > 10 && (
        <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--line)] pt-3 text-xs text-nofx-text-muted">
          <span>
            {t('traderDashboard.showingPositions', language, {
              shown: paginatedPositions.length,
              total: totalPositions,
            })}
          </span>
          <div className="flex items-center gap-3">
            <div className="flex items-center gap-2">
              <span>{t('traderDashboard.perPage', language)}:</span>
              <NofxSelect
                value={pageSize}
                onChange={(val) => setPageSize(Number(val))}
                options={[
                  { value: 20, label: '20' },
                  { value: 50, label: '50' },
                  { value: 100, label: '100' },
                ]}
                size="sm"
                className="rounded border border-[var(--line)] bg-white px-2 py-1 text-xs text-nofx-text-main"
              />
            </div>
            {totalPages > 1 && (
              <div className="flex items-center gap-1">
                <button
                  type="button"
                  onClick={() => setCurrentPage(1)}
                  disabled={currentPage === 1}
                  className="rounded bg-[#f4f7fc] px-2 py-1 text-nofx-text-main hover:bg-[#e8eef8] disabled:opacity-30"
                >
                  «
                </button>
                <button
                  type="button"
                  onClick={() => setCurrentPage((p) => Math.max(1, p - 1))}
                  disabled={currentPage === 1}
                  className="rounded bg-[#f4f7fc] px-2 py-1 text-nofx-text-main hover:bg-[#e8eef8] disabled:opacity-30"
                >
                  ‹
                </button>
                <span className="px-2 text-nofx-text-main">
                  {currentPage} / {totalPages}
                </span>
                <button
                  type="button"
                  onClick={() =>
                    setCurrentPage((p) => Math.min(totalPages, p + 1))
                  }
                  disabled={currentPage === totalPages}
                  className="rounded bg-[#f4f7fc] px-2 py-1 text-nofx-text-main hover:bg-[#e8eef8] disabled:opacity-30"
                >
                  ›
                </button>
                <button
                  type="button"
                  onClick={() => setCurrentPage(totalPages)}
                  disabled={currentPage === totalPages}
                  className="rounded bg-[#f4f7fc] px-2 py-1 text-nofx-text-main hover:bg-[#e8eef8] disabled:opacity-30"
                >
                  »
                </button>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
