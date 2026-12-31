import { useEffect, useMemo, useRef, useState } from 'react'
import {
  Clock,
  Hand,
  Loader2,
  LogOut,
  MessageSquareText,
  ShieldPlus,
  Unlock,
  X,
} from 'lucide-react'
import { useSWRConfig } from 'swr'
import { t, type Language } from '../../i18n/translations'
import { api } from '../../lib/api'
import { isStateChangedError, newClientRequestId } from '../../lib/api/traders'
import { notify } from '../../lib/notify'
import { useConfirmDialog } from '../common/ConfirmDialog'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { formatPrice, formatQuantity } from '../../utils/format'
import {
  entrySourceLabel,
  feeView,
  firstSeenLabel,
  formatHoldingDuration,
  formatMoment,
  marginBasisLabel,
  protectionView,
} from '../trader/positionDisplay'
import {
  driftReasonLabel,
  findLifecyclePosition,
  indexStartContextPositions,
  isActiveNoTouch,
  isManualOnly,
  originLabel,
} from '../trader/handoverDisplay'
import type {
  AskNofxiPayload,
  Position,
  PositionManagementRestriction,
  StartContextPosition,
  StartContextResponse,
} from '../../types'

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
  startContext?: StartContextResponse | null
  language: Language
  onSelectSymbol: (symbol: string) => void
  onAskNofxi: (payload: AskNofxiPayload) => void
  onRefreshStartContext?: () => Promise<StartContextResponse | undefined>
  onRequestAddProtection?: (lifecycleId: string) => void
}

interface NoTouchTarget {
  lifecycleId: string
  symbol: string
  side: string
}

export function WorkspacePositionsTab({
  traderId,
  positions,
  positionsFailed,
  startContext,
  language,
  onSelectSymbol,
  onAskNofxi,
  onRefreshStartContext,
  onRequestAddProtection,
}: WorkspacePositionsTabProps) {
  const { mutate } = useSWRConfig()
  const { confirm } = useConfirmDialog()
  const [closingPosition, setClosingPosition] = useState<string | null>(null)
  const [managingLifecycle, setManagingLifecycle] = useState<string | null>(
    null
  )
  const [revisions, setRevisions] = useState<Record<string, number>>({})
  const [noTouchTarget, setNoTouchTarget] = useState<NoTouchTarget | null>(null)
  const [noTouchPreset, setNoTouchPreset] = useState<
    '30m' | '1h' | '4h' | 'custom'
  >('1h')
  const [noTouchCustomMinutes, setNoTouchCustomMinutes] = useState('')
  const [noTouchError, setNoTouchError] = useState<string | null>(null)
  const [pageSize, setPageSize] = useState<number>(20)
  const [currentPage, setCurrentPage] = useState<number>(1)

  const closingLockRef = useRef(new Set<string>())
  const managingLockRef = useRef(new Set<string>())

  useEffect(() => {
    setCurrentPage(1)
  }, [traderId, pageSize])

  useEffect(() => {
    setRevisions({})
    setNoTouchTarget(null)
    setNoTouchError(null)
    closingLockRef.current.clear()
    managingLockRef.current.clear()
  }, [traderId])

  useEffect(() => {
    if (!noTouchTarget) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.isComposing || event.keyCode === 229) return
      if (event.key === 'Escape') {
        event.preventDefault()
        setNoTouchTarget(null)
        setNoTouchError(null)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [noTouchTarget])

  const lifecycleIndex = useMemo(
    () => indexStartContextPositions(startContext),
    [startContext]
  )

  const totalPositions = positions?.length ?? 0
  const totalPages = Math.ceil(totalPositions / pageSize)
  const paginatedPositions =
    positions?.slice((currentPage - 1) * pageSize, currentPage * pageSize) ?? []

  const refreshAfterMutation = async () => {
    await Promise.all([
      mutate(`positions-${traderId}`),
      mutate(`account-${traderId}`),
      mutate('workspace-summary'),
      mutate(`start-context-${traderId}`),
      onRefreshStartContext?.(),
    ])
  }

  const handleClosePosition = async (pos: Position) => {
    const symbol = pos.symbol
    const side = pos.side.toUpperCase()
    const lockKey = `${symbol}:${side}`
    if (closingLockRef.current.has(lockKey)) return

    // AC-10: the close must name the account, lifecycle and revision the user
    // reviewed. Without them there is no safe request to send.
    const lifecyclePos = findLifecyclePosition(pos, lifecycleIndex)
    const accountKey = startContext?.account.account_key
    if (!lifecyclePos || !accountKey) {
      notify.error(t('traderDashboard.closeNeedsRefresh', language))
      return
    }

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
    if (!confirmed || closingLockRef.current.has(lockKey)) return

    closingLockRef.current.add(lockKey)
    setClosingPosition(lockKey)
    try {
      const res = await api.closePosition(traderId, {
        account_key: accountKey,
        lifecycle_id: lifecyclePos.lifecycle_id,
        lifecycle_revision: lifecyclePos.revision,
        quantity: pos.quantity,
        request_id: newClientRequestId('close'),
        symbol,
        side,
      })
      if (res.stage && res.stage !== 'sent' && res.stage !== 'confirmed') {
        notify.warning(t('traderDashboard.closePending', language))
      } else {
        notify.success(t('traderDashboard.positionClosed', language))
      }
      await refreshAfterMutation()
    } catch (err: unknown) {
      const errorMsg =
        err instanceof Error
          ? err.message
          : t('traderDashboard.closeFailed', language)
      notify.error(errorMsg)
      if (isStateChangedError(err)) {
        void onRefreshStartContext?.()
      }
    } finally {
      closingLockRef.current.delete(lockKey)
      setClosingPosition(null)
    }
  }

  const applyManagement = async (
    lifecycleId: string,
    restriction: PositionManagementRestriction,
    until?: number
  ) => {
    if (managingLockRef.current.has(lifecycleId)) return false
    managingLockRef.current.add(lifecycleId)
    setManagingLifecycle(lifecycleId)
    try {
      const expectedRevision = revisions[lifecycleId]
      const res = await api.updatePositionManagement(traderId, lifecycleId, {
        request_id: newClientRequestId('mgmt'),
        restriction,
        ...(until !== undefined ? { until } : {}),
        ...(expectedRevision ? { expected_revision: expectedRevision } : {}),
      })
      setRevisions((prev) => ({ ...prev, [lifecycleId]: res.revision }))
      notify.success(t('workspace.positions.managementUpdated', language))
      await refreshAfterMutation()
      return true
    } catch (err: unknown) {
      const stateChanged = isStateChangedError(err)
      if (stateChanged) {
        setRevisions((prev) => {
          const next = { ...prev }
          delete next[lifecycleId]
          return next
        })
        notify.error(
          t('workspace.positions.managementStateChanged', language, {
            reason: driftReasonLabel(stateChanged.reason, language),
          })
        )
        await refreshAfterMutation()
      } else {
        notify.error(
          err instanceof Error ? err.message : t('operationFailed', language)
        )
      }
      return false
    } finally {
      managingLockRef.current.delete(lifecycleId)
      setManagingLifecycle(null)
    }
  }

  const handleSetManualOnly = async (lp: StartContextPosition) => {
    const confirmed = await confirm({
      title: t('workspace.positions.confirmManualOnlyTitle', language),
      message: t('workspace.positions.confirmManualOnlyMessage', language, {
        symbol: lp.symbol,
        side: lp.side.toUpperCase(),
      }),
      okText: t('workspace.positions.confirmOk', language),
      cancelText: t('workspace.positions.cancel', language),
    })
    if (!confirmed) return
    await applyManagement(lp.lifecycle_id, 'manual_only', 0)
  }

  const handleLiftRestriction = async (lp: StartContextPosition) => {
    const confirmed = await confirm({
      title: t('workspace.positions.confirmLiftTitle', language),
      message: t('workspace.positions.confirmLiftMessage', language, {
        symbol: lp.symbol,
        side: lp.side.toUpperCase(),
      }),
      okText: t('workspace.positions.confirmOk', language),
      cancelText: t('workspace.positions.cancel', language),
    })
    if (!confirmed) return
    await applyManagement(lp.lifecycle_id, 'none', 0)
  }

  const openNoTouchDialog = (lp: StartContextPosition) => {
    setNoTouchTarget({
      lifecycleId: lp.lifecycle_id,
      symbol: lp.symbol,
      side: lp.side.toUpperCase(),
    })
    setNoTouchPreset('1h')
    setNoTouchCustomMinutes('')
    setNoTouchError(null)
  }

  const handleSubmitNoTouch = async () => {
    if (!noTouchTarget) return
    if (managingLockRef.current.has(noTouchTarget.lifecycleId)) return

    let until = 0
    if (noTouchPreset === 'custom') {
      const minutes = Number(noTouchCustomMinutes)
      if (!Number.isFinite(minutes) || minutes < 1 || minutes > 10080) {
        setNoTouchError(
          t('workspace.positions.noTouchInvalidMinutes', language)
        )
        return
      }
      until = Date.now() + Math.round(minutes) * 60_000
    } else if (noTouchPreset === '30m') {
      until = Date.now() + 30 * 60_000
    } else if (noTouchPreset === '4h') {
      until = Date.now() + 4 * 60 * 60_000
    } else {
      until = 0
    }

    setNoTouchError(null)
    const ok = await applyManagement(
      noTouchTarget.lifecycleId,
      'no_touch',
      until
    )
    if (ok) {
      setNoTouchTarget(null)
      setNoTouchCustomMinutes('')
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
              const lifecyclePos = findLifecyclePosition(pos, lifecycleIndex)
              const lockKey = `${pos.symbol}:${pos.side.toUpperCase()}`
              const activeNoTouch = lifecyclePos
                ? isActiveNoTouch(lifecyclePos)
                : false
              const manualOnly = lifecyclePos
                ? isManualOnly(lifecyclePos)
                : false
              const hasRestriction = manualOnly || activeNoTouch
              const isBusyLifecycle =
                lifecyclePos !== undefined &&
                managingLifecycle === lifecyclePos.lifecycle_id

              return (
                <tr
                  key={`${pos.symbol}-${pos.side}-${index}`}
                  onClick={() => onSelectSymbol(pos.symbol)}
                  className="cursor-pointer border-b border-[var(--line)]/70 transition-colors hover:bg-[#f4f7ff]"
                >
                  <td className="min-w-[148px] py-2.5 pr-3 align-top">
                    <div className="font-mono font-semibold whitespace-nowrap text-nofx-text-main">
                      {pos.symbol}
                    </div>
                    {lifecyclePos && (
                      <div className="mt-1 flex max-w-[260px] flex-wrap items-center gap-1 text-[10px]">
                        <span className="whitespace-nowrap rounded bg-[#f4f7fc] px-1.5 py-0.5 text-nofx-text-muted">
                          {originLabel(lifecyclePos, language)}
                        </span>
                        {manualOnly && (
                          <span
                            data-testid={`badge-manual-${lifecyclePos.lifecycle_id}`}
                            className="whitespace-nowrap rounded bg-slate-200 px-1.5 py-0.5 font-semibold text-slate-800"
                            title={t(
                              'workspace.positions.restrictionManualOnly',
                              language
                            )}
                          >
                            {t('workspace.positions.badgeManualOnly', language)}
                          </span>
                        )}
                        {lifecyclePos.restriction.type === 'no_touch' && (
                          <span
                            data-testid={`badge-notouch-${lifecyclePos.lifecycle_id}`}
                            className={`whitespace-nowrap rounded px-1.5 py-0.5 font-semibold ${
                              activeNoTouch
                                ? 'bg-indigo-100 text-indigo-800'
                                : 'bg-[#edf1f7] text-nofx-text-muted'
                            }`}
                          >
                            {activeNoTouch
                              ? t(
                                  'workspace.positions.badgeNoTouch',
                                  language,
                                  {
                                    time:
                                      lifecyclePos.restriction.until > 0
                                        ? formatMoment(
                                            lifecyclePos.restriction.until,
                                            language
                                          )
                                        : '—',
                                  }
                                )
                              : t(
                                  'workspace.positions.badgeNoTouchExpired',
                                  language
                                )}
                          </span>
                        )}
                        {!lifecyclePos.permissions.add_risk && (
                          <span className="whitespace-nowrap rounded bg-amber-500/12 px-1.5 py-0.5 font-semibold text-amber-800">
                            {t('workspace.positions.badgeNoAddRisk', language)}
                          </span>
                        )}
                        {lifecyclePos.conflict_pending && (
                          <span className="whitespace-nowrap rounded bg-amber-500/15 px-1.5 py-0.5 font-semibold text-amber-800">
                            {t(
                              'workspace.positions.badgePendingConflict',
                              language,
                              {
                                count: lifecyclePos.pending_orders.length,
                              }
                            )}
                          </span>
                        )}
                        {!lifecyclePos.exposure_known && (
                          <span className="whitespace-nowrap rounded bg-nofx-danger/10 px-1.5 py-0.5 font-semibold text-nofx-danger">
                            {t(
                              'workspace.positions.badgeExposureUnknown',
                              language
                            )}
                          </span>
                        )}
                        {!lifecyclePos.protection.coverage_valid && (
                          <span
                            className="rounded bg-nofx-danger/10 px-1.5 py-0.5 font-semibold text-nofx-danger"
                            title={lifecyclePos.protection.reason || undefined}
                          >
                            {t(
                              'workspace.positions.badgePendingProtection',
                              language
                            )}
                            {lifecyclePos.protection.reason
                              ? `: ${lifecyclePos.protection.reason}`
                              : ''}
                          </span>
                        )}
                      </div>
                    )}
                  </td>
                  <td className="py-2.5 px-2 text-center align-top whitespace-nowrap">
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
                  <td className="min-w-[152px] py-2.5 px-2 text-center align-top">
                    <div className="inline-flex max-w-[220px] flex-wrap items-center justify-center gap-1">
                      {lifecyclePos &&
                        !lifecyclePos.protection.coverage_valid && (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation()
                              onRequestAddProtection?.(
                                lifecyclePos.lifecycle_id
                              )
                            }}
                            className="inline-flex items-center gap-1 whitespace-nowrap rounded-sm border border-amber-500/35 bg-amber-500/10 px-2 py-1 text-[10px] font-semibold text-amber-800 transition-colors hover:bg-amber-500/20"
                          >
                            <ShieldPlus className="h-3 w-3" />
                            {t(
                              'workspace.positions.actionAddProtection',
                              language
                            )}
                          </button>
                        )}

                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          void handleClosePosition(pos)
                        }}
                        disabled={closingPosition === lockKey}
                        className="inline-flex items-center gap-1 whitespace-nowrap rounded-sm border border-nofx-danger/30 bg-nofx-danger/10 px-2 py-1 text-[10px] font-semibold text-nofx-danger transition-colors hover:bg-nofx-danger/20 disabled:cursor-not-allowed disabled:opacity-50"
                        title={t('traderDashboard.closePosition', language)}
                      >
                        {closingPosition === lockKey ? (
                          <Loader2 className="h-3 w-3 animate-spin" />
                        ) : (
                          <LogOut className="h-3 w-3" />
                        )}
                        {t('traderDashboard.close', language)}
                      </button>

                      {lifecyclePos && !manualOnly && (
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation()
                            void handleSetManualOnly(lifecyclePos)
                          }}
                          disabled={isBusyLifecycle}
                          className="inline-flex items-center gap-1 whitespace-nowrap rounded-sm border border-slate-300 bg-slate-100 px-2 py-1 text-[10px] font-semibold text-slate-800 transition-colors hover:bg-slate-200 disabled:cursor-not-allowed disabled:opacity-50"
                        >
                          <Hand className="h-3 w-3" />
                          {t('workspace.positions.actionManualOnly', language)}
                        </button>
                      )}

                      {lifecyclePos && (
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation()
                            openNoTouchDialog(lifecyclePos)
                          }}
                          disabled={isBusyLifecycle}
                          className="inline-flex items-center gap-1 whitespace-nowrap rounded-sm border border-indigo-300 bg-indigo-50 px-2 py-1 text-[10px] font-semibold text-indigo-800 transition-colors hover:bg-indigo-100 disabled:cursor-not-allowed disabled:opacity-50"
                        >
                          <Clock className="h-3 w-3" />
                          {t('workspace.positions.actionNoTouch', language)}
                        </button>
                      )}

                      {lifecyclePos && hasRestriction && (
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation()
                            void handleLiftRestriction(lifecyclePos)
                          }}
                          disabled={isBusyLifecycle}
                          className="inline-flex items-center gap-1 whitespace-nowrap rounded-sm border border-nofx-success/30 bg-nofx-success/10 px-2 py-1 text-[10px] font-semibold text-nofx-success transition-colors hover:bg-nofx-success/20 disabled:cursor-not-allowed disabled:opacity-50"
                        >
                          <Unlock className="h-3 w-3" />
                          {t(
                            'workspace.positions.actionLiftRestriction',
                            language
                          )}
                        </button>
                      )}

                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          const side: 'long' | 'short' =
                            pos.side.trim().toLowerCase() === 'short'
                              ? 'short'
                              : 'long'
                          const hasLifecycleRef = Boolean(
                            lifecyclePos &&
                              typeof lifecyclePos.lifecycle_id === 'string' &&
                              lifecyclePos.lifecycle_id.trim() &&
                              Number.isFinite(lifecyclePos.revision) &&
                              lifecyclePos.revision > 0
                          )
                          onAskNofxi({
                            prompt: t('workspace.askPositionPrompt', language, {
                              symbol: pos.symbol,
                              side: pos.side.toUpperCase(),
                            }),
                            focus: { active_symbol: pos.symbol },
                            ...(hasLifecycleRef && lifecyclePos
                              ? {
                                  target: {
                                    traderId,
                                    symbol: pos.symbol.trim().toUpperCase(),
                                    side,
                                    positionRef: {
                                      position_side: side,
                                      lifecycle_id:
                                        lifecyclePos.lifecycle_id,
                                      revision: lifecyclePos.revision,
                                    },
                                    quantity:
                                      lifecyclePos.quantity ?? pos.quantity,
                                  },
                                }
                              : {}),
                          })
                        }}
                        className="inline-flex items-center gap-1 whitespace-nowrap rounded-sm border border-[#c8d7fc] bg-[#f4f7ff] px-2 py-1 text-[10px] font-semibold text-[#295be8] transition-colors hover:bg-[#e5eeff]"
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
              <Select
                value={String(pageSize)}
                onValueChange={(val) => setPageSize(Number(val))}
              >
                <SelectTrigger
                  size="sm"
                  aria-label={t('traderDashboard.perPage', language)}
                  className="w-auto min-w-[4.5rem]"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {['20', '50', '100'].map((size) => (
                    <SelectItem key={size} value={size}>
                      {size}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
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

      {noTouchTarget && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-[#192434]/50 p-3"
          role="dialog"
          aria-modal="true"
          aria-labelledby="notouch-dialog-title"
          data-testid="notouch-dialog"
        >
          <div className="w-full max-w-md rounded-xl border border-[var(--line)] bg-white p-4 shadow-2xl sm:p-5">
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <h3
                  id="notouch-dialog-title"
                  className="text-sm font-semibold text-nofx-text-main sm:text-base"
                >
                  {t('workspace.positions.noTouchDialogTitle', language, {
                    symbol: noTouchTarget.symbol,
                    side: noTouchTarget.side,
                  })}
                </h3>
                <p className="mt-1 text-xs text-nofx-text-muted">
                  {t('workspace.positions.noTouchDialogDesc', language)}
                </p>
              </div>
              <button
                type="button"
                onClick={() => {
                  setNoTouchTarget(null)
                  setNoTouchError(null)
                }}
                aria-label={t('workspace.positions.cancel', language)}
                className="rounded p-1 text-nofx-text-muted hover:bg-[#f4f7fc]"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mt-3 flex flex-wrap gap-2">
              {(
                [
                  {
                    id: '30m',
                    label: t('workspace.positions.noTouchPreset30m', language),
                  },
                  {
                    id: '1h',
                    label: t('workspace.positions.noTouchPreset1h', language),
                  },
                  {
                    id: '4h',
                    label: t('workspace.positions.noTouchPreset4h', language),
                  },
                ] as const
              ).map((preset) => (
                <button
                  key={preset.id}
                  type="button"
                  onClick={() => {
                    setNoTouchPreset(preset.id)
                    setNoTouchError(null)
                  }}
                  className={`rounded-md border px-2.5 py-1.5 text-xs font-medium ${
                    noTouchPreset === preset.id
                      ? 'border-[#295be8] bg-[#edf2ff] text-[#295be8]'
                      : 'border-[var(--line)] bg-white text-nofx-text-main hover:bg-[#f4f7fc]'
                  }`}
                >
                  {preset.label}
                </button>
              ))}
            </div>

            <div className="mt-3">
              <label
                htmlFor="notouch-custom-minutes"
                className="block text-xs font-medium text-nofx-text-main"
              >
                {t('workspace.positions.noTouchCustomLabel', language)}
              </label>
              <input
                id="notouch-custom-minutes"
                type="number"
                min="1"
                max="10080"
                step="1"
                value={noTouchCustomMinutes}
                onFocus={() => setNoTouchPreset('custom')}
                onChange={(e) => {
                  setNoTouchPreset('custom')
                  setNoTouchCustomMinutes(e.target.value)
                  setNoTouchError(null)
                }}
                onKeyDown={(e) => {
                  if (e.nativeEvent.isComposing || e.keyCode === 229) return
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    void handleSubmitNoTouch()
                  }
                }}
                placeholder={t(
                  'workspace.positions.noTouchCustomPlaceholder',
                  language
                )}
                className="mt-1 w-full rounded-md border border-[var(--line)] bg-white px-2.5 py-1.5 font-mono text-xs text-nofx-text-main focus:border-[#295be8] focus:outline-none"
              />
            </div>

            {noTouchError && (
              <p role="alert" className="mt-2 text-xs text-nofx-danger">
                {noTouchError}
              </p>
            )}

            <div className="mt-4 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => {
                  setNoTouchTarget(null)
                  setNoTouchError(null)
                }}
                className="rounded-lg border border-[var(--line)] bg-white px-3.5 py-1.5 text-xs font-semibold text-nofx-text-main hover:bg-[#f4f7fc]"
              >
                {t('workspace.positions.cancel', language)}
              </button>
              <button
                type="button"
                onClick={() => void handleSubmitNoTouch()}
                disabled={managingLifecycle === noTouchTarget.lifecycleId}
                className="inline-flex items-center gap-1.5 rounded-lg bg-[#295be8] px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-[#204bc4] disabled:cursor-not-allowed disabled:opacity-50"
              >
                {managingLifecycle === noTouchTarget.lifecycleId && (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                )}
                {t('workspace.positions.noTouchConfirm', language)}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
