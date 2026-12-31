import { useEffect, useMemo, useRef, useState } from 'react'
import {
  Clock,
  Hand,
  Loader2,
  LogOut,
  MessageSquareText,
  MoreHorizontal,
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
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { cn } from '@/lib/cn'
import { formatPrice, formatQuantity } from '../../utils/format'
import {
  entrySourceLabel,
  feeView,
  firstSeenLabel,
  formatHoldingDuration,
  formatMoment,
  marginBasisLabel,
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
import {
  buildPositionCoverageDisplay,
  positionBaseUnit,
  type SideCoverageState,
} from './positionCoverageDisplay'

const COL_VISIBILITY = {
  symbol: '',
  side: 'hidden @[640px]:table-cell',
  action: '',
  entry: 'hidden @[900px]:table-cell',
  mark: 'hidden @[900px]:table-cell',
  qty: 'hidden @[760px]:table-cell',
  value: 'hidden @[1100px]:table-cell',
  lev: 'hidden @[1100px]:table-cell',
  uPnL: 'hidden @[900px]:table-cell',
  fees: 'hidden @[1100px]:table-cell',
  protection: 'hidden @[510px]:table-cell',
  margin: 'hidden @[1400px]:table-cell',
  firstSeen: 'hidden @[1400px]:table-cell',
  duration: 'hidden @[1400px]:table-cell',
  liq: 'hidden @[1400px]:table-cell',
} as const

function safePrice(value?: number): string {
  return typeof value === 'number' && Number.isFinite(value)
    ? formatPrice(value)
    : '—'
}

function safeQuantity(value?: number): string {
  return typeof value === 'number' && Number.isFinite(value)
    ? formatQuantity(value)
    : '—'
}

function coverageBadgeClass(state: SideCoverageState): string {
  switch (state) {
    case 'full':
      return 'whitespace-nowrap rounded bg-secondary px-1 py-0.5 font-semibold text-secondary-foreground'
    case 'short':
    case 'missing':
    case 'wrong_side':
      return 'whitespace-nowrap rounded bg-destructive/10 px-1 py-0.5 font-semibold text-foreground'
    case 'unreadable':
    case 'stale':
      return 'whitespace-nowrap rounded bg-amber-500/12 px-1 py-0.5 font-semibold text-foreground'
    default:
      return 'whitespace-nowrap rounded bg-muted px-1 py-0.5 font-medium text-muted-foreground'
  }
}

function buildAskNofxiPayload(
  pos: Position,
  lifecyclePos: StartContextPosition | undefined,
  traderId: string,
  language: Language
): AskNofxiPayload {
  const side: 'long' | 'short' =
    pos.side.trim().toLowerCase() === 'short' ? 'short' : 'long'
  const hasLifecycleRef = Boolean(
    lifecyclePos &&
      typeof lifecyclePos.lifecycle_id === 'string' &&
      lifecyclePos.lifecycle_id.trim() &&
      Number.isFinite(lifecyclePos.revision) &&
      lifecyclePos.revision > 0
  )
  return {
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
              lifecycle_id: lifecyclePos.lifecycle_id,
              revision: lifecyclePos.revision,
            },
            quantity: lifecyclePos.quantity ?? pos.quantity,
          },
        }
      : {}),
  }
}

interface CloseIncompleteShape {
  stage?: string
  remaining_quantity?: number
  quantity_known?: boolean
  remaining?: {
    remaining_quantity?: number
    quantity_known?: boolean
  }
}

function readCloseIncompleteRemaining(
  res: unknown
): { qty: number } | null {
  if (!res || typeof res !== 'object') return null
  const r = res as CloseIncompleteShape
  if (r.stage !== 'close_incomplete') return null
  const rem =
    r.remaining && typeof r.remaining === 'object'
      ? r.remaining
      : undefined
  const qtyCandidate = rem?.remaining_quantity ?? r.remaining_quantity
  const knownFlag = rem?.quantity_known ?? r.quantity_known
  if (
    typeof qtyCandidate === 'number' &&
    Number.isFinite(qtyCandidate) &&
    knownFlag !== false
  ) {
    return { qty: qtyCandidate }
  }
  return null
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
  const noTouchReturnFocusRef = useRef<HTMLElement | null>(null)
  const [pageSize, setPageSize] = useState<number>(20)
  const [currentPage, setCurrentPage] = useState<number>(1)

  const closingLockRef = useRef(new Set<string>())
  const managingLockRef = useRef(new Set<string>())
  const menuTriggerRefs = useRef(new Map<string, HTMLButtonElement>())
  const skipMenuCloseFocusRef = useRef(false)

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
      const incompleteRemaining = readCloseIncompleteRemaining(res)
      if (incompleteRemaining) {
        notify.warning(
          t('workspace.positions.coverage.remainingQty', language, {
            qty: formatQuantity(incompleteRemaining.qty),
            unit: positionBaseUnit(symbol),
          })
        )
      } else if (res.stage && res.stage !== 'sent' && res.stage !== 'confirmed') {
        notify.warning(t('traderDashboard.closePending', language))
      } else {
        notify.success(t('traderDashboard.positionClosed', language))
      }
      await refreshAfterMutation()
    } catch (err: unknown) {
      notify.error(t('traderDashboard.closeFailed', language))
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
        notify.error(t('operationFailed', language))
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
    noTouchReturnFocusRef.current =
      document.activeElement instanceof HTMLElement &&
      document.activeElement !== document.body
        ? document.activeElement
        : null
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
      <div className="py-10 text-center text-sm text-muted-foreground">
        {t('traderDashboard.positionsFetchFailed', language)}
      </div>
    )
  }

  if (!positions || positions.length === 0) {
    return (
      <div className="py-10 text-center">
        <div className="text-sm font-semibold text-foreground">
          {t('noPositions', language)}
        </div>
        <div className="mt-1 text-xs text-muted-foreground">
          {t('noActivePositions', language)}
        </div>
      </div>
    )
  }

  return (
    <div className="@container min-w-0 max-w-full">
      <div className="max-w-full overflow-x-auto">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-border text-muted-foreground">
              <th className={cn(COL_VISIBILITY.symbol, 'py-2 pr-1.5 font-semibold whitespace-nowrap')}>
                {t('symbol', language)}
              </th>
              <th className={cn(COL_VISIBILITY.side, 'py-2 px-1.5 text-center font-semibold whitespace-nowrap')}>
                {t('side', language)}
              </th>
              <th className={cn(COL_VISIBILITY.action, 'py-2 px-1.5 text-center font-semibold whitespace-nowrap')}>
                {t('traderDashboard.action', language)}
              </th>
              <th className={cn(COL_VISIBILITY.entry, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('traderDashboard.entry', language)}
              </th>
              <th className={cn(COL_VISIBILITY.mark, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('traderDashboard.mark', language)}
              </th>
              <th className={cn(COL_VISIBILITY.qty, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('traderDashboard.qty', language)}
              </th>
              <th className={cn(COL_VISIBILITY.value, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('traderDashboard.value', language)}
              </th>
              <th className={cn(COL_VISIBILITY.lev, 'py-2 px-1.5 text-center font-semibold whitespace-nowrap')}>
                {t('traderDashboard.lev', language)}
              </th>
              <th className={cn(COL_VISIBILITY.uPnL, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('traderDashboard.uPnL', language)}
              </th>
              <th className={cn(COL_VISIBILITY.fees, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('currentPositionFields.fees', language)}
              </th>
              <th className={cn(COL_VISIBILITY.protection, 'py-2 px-1.5 text-left font-semibold whitespace-nowrap')}>
                {t('currentPositionFields.protection', language)}
              </th>
              <th className={cn(COL_VISIBILITY.margin, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('currentPositionFields.margin', language)}
              </th>
              <th className={cn(COL_VISIBILITY.firstSeen, 'py-2 px-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('currentPositionFields.firstSeen', language)}
              </th>
              <th className={cn(COL_VISIBILITY.duration, 'py-2 px-1.5 text-center font-semibold whitespace-nowrap')}>
                {t('positionHistory.duration', language)}
              </th>
              <th className={cn(COL_VISIBILITY.liq, 'py-2 pl-2 pr-1.5 text-right font-semibold whitespace-nowrap')}>
                {t('traderDashboard.liq', language)}
              </th>
            </tr>
          </thead>
          <tbody>
            {paginatedPositions.map((pos, index) => {
              const fees = feeView(pos, language)
              const isLong = pos.side.toLowerCase() === 'long'
              const lifecyclePos = findLifecyclePosition(pos, lifecycleIndex)
              const coverage = buildPositionCoverageDisplay(pos, {
                language,
                lp: lifecyclePos,
                hasAddProtectionHandler:
                  typeof onRequestAddProtection === 'function',
              })
              const lockKey = `${pos.symbol}:${pos.side.toUpperCase()}`
              const rowKey = `${pos.symbol}-${pos.side}-${index}`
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
                  className="cursor-pointer border-b border-border transition-colors hover:bg-accent/50"
                >
                  <td className={cn(COL_VISIBILITY.symbol, 'py-2 pr-1.5 align-top')}>
                    <div className="font-mono font-semibold whitespace-nowrap text-foreground">
                      {pos.symbol}
                    </div>
                    {lifecyclePos && (
                      <div className="mt-1 flex max-w-[240px] flex-wrap items-center gap-1 text-[10px]">
                        <span className="max-w-full whitespace-normal break-words rounded bg-muted px-1.5 py-0.5 text-muted-foreground">
                          {originLabel(lifecyclePos, language)}
                        </span>
                        {manualOnly && (
                          <span
                            data-testid={`badge-manual-${lifecyclePos.lifecycle_id}`}
                            className="max-w-full whitespace-normal break-words rounded bg-secondary px-1.5 py-0.5 font-semibold text-secondary-foreground"
                          >
                            {t('workspace.positions.badgeManualOnly', language)}
                          </span>
                        )}
                        {lifecyclePos.restriction.type === 'no_touch' && (
                          <span
                            data-testid={`badge-notouch-${lifecyclePos.lifecycle_id}`}
                            className={`max-w-full whitespace-normal break-words rounded px-1.5 py-0.5 font-semibold ${
                              activeNoTouch
                                ? 'bg-accent text-accent-foreground'
                                : 'bg-muted text-muted-foreground'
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
                          <span className="max-w-full whitespace-normal break-words rounded bg-amber-500/12 px-1.5 py-0.5 font-semibold text-foreground">
                            {t('workspace.positions.badgeNoAddRisk', language)}
                          </span>
                        )}
                        {lifecyclePos.conflict_pending && (
                          <span className="max-w-full whitespace-normal break-words rounded bg-amber-500/15 px-1.5 py-0.5 font-semibold text-foreground">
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
                          <span className="max-w-full whitespace-normal break-words rounded bg-destructive/10 px-1.5 py-0.5 font-semibold text-foreground">
                            {t(
                              'workspace.positions.badgeExposureUnknown',
                              language
                            )}
                          </span>
                        )}
                      </div>
                    )}
                    {(
                      coverage.sl.state === 'short' ||
                      coverage.sl.state === 'missing' ||
                      coverage.sl.state === 'wrong_side' ||
                      coverage.tp.state === 'short'
                    ) && (
                      <div
                        data-testid="mobile-shortfall-box"
                        className="mt-1 flex flex-col items-start gap-0.5 text-[10px] @[510px]:hidden"
                      >
                        {(coverage.sl.state === 'short' ||
                          coverage.sl.state === 'missing' ||
                          coverage.sl.state === 'wrong_side') && (
                          <span
                            data-testid="sl-gap-mobile"
                            className={cn(
                              coverageBadgeClass(coverage.sl.state),
                              'max-w-full whitespace-normal break-words'
                            )}
                          >
                            {coverage.sl.label}
                          </span>
                        )}
                        {coverage.sl.state === 'short' && coverage.sl.priceText ? (
                          <span className="max-w-full whitespace-nowrap text-muted-foreground">
                            {coverage.sl.priceText}
                          </span>
                        ) : null}
                        {coverage.tp.state === 'short' && (
                          <>
                            <span
                              data-testid="tp-shortfall-mobile"
                              className={cn(
                                coverageBadgeClass(coverage.tp.state),
                                'max-w-full whitespace-normal'
                              )}
                            >
                              {coverage.tp.label}
                            </span>
                            {coverage.tp.priceText ? (
                              <span className="max-w-full whitespace-nowrap text-muted-foreground">
                                {coverage.tp.priceText}
                              </span>
                            ) : null}
                          </>
                        )}
                      </div>
                    )}
                  </td>
                  <td className={cn(COL_VISIBILITY.side, 'py-2 px-1.5 text-center align-top whitespace-nowrap')}>
                    <span
                      className={`rounded-sm px-1.5 py-0.5 text-[10px] font-bold uppercase tracking-wider ${
                        isLong
                          ? 'bg-secondary text-secondary-foreground'
                          : 'bg-muted text-foreground'
                      }`}
                    >
                      {t(isLong ? 'long' : 'short', language)}
                    </span>
                  </td>
                  <td className={cn(COL_VISIBILITY.action, 'py-2 px-1 text-center align-top')}>
                    <div className="inline-flex flex-nowrap items-center justify-center gap-1">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={(e) => {
                          e.stopPropagation()
                          void handleClosePosition(pos)
                        }}
                        disabled={closingPosition === lockKey}
                        title={t('traderDashboard.closePosition', language)}
                        className="h-7 gap-1 border-border bg-card px-1.5 text-[11px] font-semibold text-foreground hover:bg-accent hover:text-accent-foreground"
                      >
                        {closingPosition === lockKey ? (
                          <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                        ) : (
                          <LogOut className="hidden h-3 w-3 @[1100px]:block" aria-hidden="true" />
                        )}
                        {t('traderDashboard.close', language)}
                      </Button>

                      {coverage.addProtectionAllowed && lifecyclePos && (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={(e) => {
                            e.stopPropagation()
                            onRequestAddProtection?.(
                              lifecyclePos.lifecycle_id
                            )
                          }}
                          className="h-auto min-h-7 w-[72px] gap-1 whitespace-normal border-primary/30 bg-accent px-1.5 py-0.5 text-[10px] font-semibold leading-tight text-accent-foreground hover:bg-accent/80 @[510px]:h-7 @[510px]:w-auto @[510px]:whitespace-nowrap"
                        >
                          <ShieldPlus className="hidden h-3 w-3 @[1100px]:block" aria-hidden="true" />
                          {t(
                            'workspace.positions.actionAddProtection',
                            language
                          )}
                        </Button>
                      )}

                      <DropdownMenu
                        onOpenChange={(open) => {
                          if (open) skipMenuCloseFocusRef.current = false
                        }}
                      >
                        <DropdownMenuTrigger asChild>
                          <Button
                            ref={(el) => {
                              if (el) menuTriggerRefs.current.set(rowKey, el)
                              else menuTriggerRefs.current.delete(rowKey)
                            }}
                            type="button"
                            variant="outline"
                            size="icon"
                            aria-label={t(
                              'workspace.positions.moreActions',
                              language
                            )}
                            onClick={(e) => e.stopPropagation()}
                            className="h-7 w-7 border-border bg-card text-foreground hover:bg-accent hover:text-accent-foreground"
                          >
                            <MoreHorizontal
                              className="h-4 w-4"
                              aria-hidden="true"
                            />
                          </Button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent
                          align="end"
                          className="w-44"
                          onCloseAutoFocus={(e) => {
                            if (skipMenuCloseFocusRef.current) {
                              skipMenuCloseFocusRef.current = false
                              e.preventDefault()
                            }
                          }}
                        >
                          {lifecyclePos && !manualOnly && (
                            <DropdownMenuItem
                              disabled={isBusyLifecycle}
                              onClick={(e) => e.stopPropagation()}
                              onSelect={() => {
                                const target = lifecyclePos
                                const rowTrigger = menuTriggerRefs.current.get(rowKey)
                                skipMenuCloseFocusRef.current = true
                                setTimeout(() => {
                                  rowTrigger?.focus()
                                  void handleSetManualOnly(target)
                                }, 0)
                              }}
                            >
                              <Hand aria-hidden="true" />
                              {t(
                                'workspace.positions.actionManualOnly',
                                language
                              )}
                            </DropdownMenuItem>
                          )}

                          {lifecyclePos && (
                            <DropdownMenuItem
                              disabled={isBusyLifecycle}
                              onClick={(e) => e.stopPropagation()}
                              onSelect={() => {
                                const target = lifecyclePos
                                const rowTrigger = menuTriggerRefs.current.get(rowKey)
                                skipMenuCloseFocusRef.current = true
                                setTimeout(() => {
                                  rowTrigger?.focus()
                                  openNoTouchDialog(target)
                                }, 0)
                              }}
                            >
                              <Clock aria-hidden="true" />
                              {t('workspace.positions.actionNoTouch', language)}
                            </DropdownMenuItem>
                          )}

                          {lifecyclePos && hasRestriction && (
                            <DropdownMenuItem
                              disabled={isBusyLifecycle}
                              onClick={(e) => e.stopPropagation()}
                              onSelect={() => {
                                const target = lifecyclePos
                                const rowTrigger = menuTriggerRefs.current.get(rowKey)
                                skipMenuCloseFocusRef.current = true
                                setTimeout(() => {
                                  rowTrigger?.focus()
                                  void handleLiftRestriction(target)
                                }, 0)
                              }}
                            >
                              <Unlock aria-hidden="true" />
                              {t(
                                'workspace.positions.actionLiftRestriction',
                                language
                              )}
                            </DropdownMenuItem>
                          )}

                          <DropdownMenuItem
                            onClick={(e) => e.stopPropagation()}
                            onSelect={() => {
                              const payload = buildAskNofxiPayload(
                                pos,
                                lifecyclePos,
                                traderId,
                                language
                              )
                              const rowTrigger = menuTriggerRefs.current.get(rowKey)
                              skipMenuCloseFocusRef.current = true
                              setTimeout(() => {
                                rowTrigger?.focus()
                                onAskNofxi(payload)
                              }, 0)
                            }}
                          >
                            <MessageSquareText aria-hidden="true" />
                            {t('workspace.askNofxi', language)}
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  </td>
                  <td className={cn(COL_VISIBILITY.entry, 'py-2 px-1.5 text-right font-mono whitespace-nowrap text-foreground')}>
                    {safePrice(pos.entry_price)}
                  </td>
                  <td className={cn(COL_VISIBILITY.mark, 'py-2 px-1.5 text-right font-mono whitespace-nowrap text-foreground')}>
                    {safePrice(pos.mark_price)}
                    {pos.snapshot_time_ms ? (
                      <div className="text-[9px] font-normal text-muted-foreground">
                        @ {formatMoment(pos.snapshot_time_ms, language)}
                      </div>
                    ) : null}
                  </td>
                  <td className={cn(COL_VISIBILITY.qty, 'py-2 px-1.5 text-right font-mono whitespace-nowrap text-foreground')}>
                    {safeQuantity(pos.quantity)}
                  </td>
                  <td className={cn(COL_VISIBILITY.value, 'py-2 px-1.5 text-right font-mono font-semibold whitespace-nowrap text-foreground')}>
                    {Number.isFinite(pos.quantity) && Number.isFinite(pos.mark_price)
                      ? (pos.quantity * pos.mark_price).toFixed(2)
                      : '—'}
                  </td>
                  <td className={cn(COL_VISIBILITY.lev, 'py-2 px-1.5 text-center font-mono whitespace-nowrap text-primary')}>
                    {Number.isFinite(pos.leverage) ? `${pos.leverage}x` : '—'}
                  </td>
                  <td className={cn(COL_VISIBILITY.uPnL, 'py-2 px-1.5 text-right font-mono whitespace-nowrap')}>
                    <span className="font-semibold text-foreground">
                      {formatUnrealizedPnl(pos.unrealized_pnl)}
                    </span>
                  </td>
                  <td className={cn(COL_VISIBILITY.fees, 'py-2 px-1.5 text-right font-mono text-[10px] whitespace-nowrap text-muted-foreground')}>
                    <div>{fees.entry}</div>
                    <div>{fees.exit}</div>
                    <div title={pos.funding_note || ''}>{fees.funding}</div>
                    <div className="text-[8px]" title={pos.funding_note || ''}>
                      {pos.funding_source ||
                        t('modelUsage.unavailable', language)}
                    </div>
                  </td>
                  <td className={cn(COL_VISIBILITY.protection, 'py-2 px-1.5 text-left align-top text-[10px] text-foreground')}>
                    <div className="whitespace-nowrap text-muted-foreground">
                      {t('currentPositionFields.stopLoss', language)}{' '}
                      <span className="font-mono text-foreground">{coverage.slEffectivePrice}</span>
                    </div>
                    <div className="whitespace-nowrap text-muted-foreground">
                      {t('currentPositionFields.takeProfit', language)}{' '}
                      <span className="font-mono text-foreground">{coverage.tpEffectivePrice}</span>
                    </div>
                    <div className="mt-0.5 flex flex-nowrap items-center justify-start gap-1 whitespace-nowrap">
                      <span className="shrink-0 text-muted-foreground">SL</span>
                      <span className={coverageBadgeClass(coverage.sl.state)}>
                        {coverage.sl.label}
                      </span>
                    </div>
                    <div className="mt-0.5 flex flex-nowrap items-center justify-start gap-1 whitespace-nowrap">
                      {coverage.tp.state === 'short' ? null : (
                        <span className="shrink-0 text-muted-foreground">TP</span>
                      )}
                      <span
                        data-testid={coverage.tp.state === 'short' ? 'tp-shortfall-badge' : undefined}
                        className={coverageBadgeClass(coverage.tp.state)}
                      >
                        {coverage.tp.label}
                      </span>
                    </div>
                    {coverage.sl.state === 'short' && coverage.sl.priceText ? (
                      <div className="mt-0.5 whitespace-nowrap text-muted-foreground">
                        {coverage.sl.priceText}
                      </div>
                    ) : null}
                    {coverage.tp.state === 'short' && coverage.tp.priceText ? (
                      <div className="mt-0.5 whitespace-nowrap text-muted-foreground">
                        {coverage.tp.priceText}
                      </div>
                    ) : null}
                    {pos.protection_captured_at_ms ? (
                      <div className="mt-0.5 whitespace-nowrap text-[9px] text-muted-foreground">
                        {t('currentPositionFields.capturedAt', language)}{' '}
                        {formatMoment(pos.protection_captured_at_ms, language)}
                      </div>
                    ) : null}
                  </td>
                  <td className={cn(COL_VISIBILITY.margin, 'py-2 px-1.5 text-right font-mono text-[10px] whitespace-nowrap text-muted-foreground')}>
                    {marginBasisLabel(pos, language)}
                  </td>
                  <td className={cn(COL_VISIBILITY.firstSeen, 'py-2 px-1.5 text-right font-mono text-[9px] whitespace-nowrap text-muted-foreground')}>
                    {firstSeenLabel(pos, language)}
                  </td>
                  <td
                    className={cn(COL_VISIBILITY.duration, 'py-2 px-1.5 text-center font-mono whitespace-nowrap text-muted-foreground')}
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
                  <td className={cn(COL_VISIBILITY.liq, 'py-2 pl-2 pr-1.5 text-right font-mono whitespace-nowrap text-muted-foreground')}>
                    {safePrice(pos.liquidation_price)}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>

      {totalPositions > 10 && (
        <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-border pt-3 text-xs text-muted-foreground">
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
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() => setCurrentPage(1)}
                  disabled={currentPage === 1}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  «
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() => setCurrentPage((p) => Math.max(1, p - 1))}
                  disabled={currentPage === 1}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  ‹
                </Button>
                <span className="px-2 text-foreground">
                  {currentPage} / {totalPages}
                </span>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() =>
                    setCurrentPage((p) => Math.min(totalPages, p + 1))
                  }
                  disabled={currentPage === totalPages}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  ›
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={() => setCurrentPage(totalPages)}
                  disabled={currentPage === totalPages}
                  className="h-7 w-7 border-border bg-card text-foreground"
                >
                  »
                </Button>
              </div>
            )}
          </div>
        </div>
      )}

      <Dialog
        open={noTouchTarget !== null}
        onOpenChange={(open) => {
          if (!open && !managingLifecycle) {
            setNoTouchTarget(null)
            setNoTouchError(null)
          }
        }}
      >
        <DialogContent
          data-testid="notouch-dialog"
          onEscapeKeyDown={(e) => {
            if (managingLifecycle) e.preventDefault()
          }}
          onCloseAutoFocus={(e) => {
            const el = noTouchReturnFocusRef.current
            if (el && el.isConnected) {
              e.preventDefault()
              el.focus()
            }
            noTouchReturnFocusRef.current = null
          }}
          className="max-h-[90vh] w-[calc(100vw-24px)] max-w-md overflow-y-auto gap-3 border border-border bg-card p-4 text-card-foreground sm:p-5 [&>button:last-of-type]:hidden"
        >
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <DialogTitle className="text-sm font-semibold text-foreground sm:text-base"
                >
                  {t('workspace.positions.noTouchDialogTitle', language, {
                    symbol: noTouchTarget?.symbol ?? '',
                    side: noTouchTarget?.side ?? '',
                  })}
                </DialogTitle>
                <DialogDescription className="mt-1 text-xs text-muted-foreground">
                  {t('workspace.positions.noTouchDialogDesc', language)}
                </DialogDescription>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                disabled={Boolean(managingLifecycle)}
                onClick={() => {
                  if (managingLifecycle) return
                  setNoTouchTarget(null)
                  setNoTouchError(null)
                }}
                aria-label={t('traderConfigView.close', language)}
                className="h-7 w-7 shrink-0 text-muted-foreground hover:text-foreground"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </Button>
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
                <Button
                  key={preset.id}
                  type="button"
                  size="sm"
                  variant={
                    noTouchPreset === preset.id ? 'default' : 'outline'
                  }
                  aria-pressed={noTouchPreset === preset.id}
                  onClick={() => {
                    setNoTouchPreset(preset.id)
                    setNoTouchError(null)
                  }}
                  className="text-xs"
                >
                  {preset.label}
                </Button>
              ))}
            </div>

            <div className="mt-3">
              <label
                htmlFor="notouch-custom-minutes"
                className="block text-xs font-medium text-foreground"
              >
                {t('workspace.positions.noTouchCustomLabel', language)}
              </label>
              <Input
                id="notouch-custom-minutes"
                type="number"
                min={1}
                max={10080}
                step={1}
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
                className="mt-1 w-full border-input bg-card font-mono text-xs text-foreground"
              />
            </div>

            {noTouchError && (
              <p role="alert" className="mt-2 text-xs font-medium text-foreground">
                {noTouchError}
              </p>
            )}

            <div className="mt-4 flex items-center justify-end gap-2">
              <Button
                type="button"
                variant="outline"
                disabled={managingLifecycle === noTouchTarget?.lifecycleId}
                onClick={() => {
                  if (managingLifecycle) return
                  setNoTouchTarget(null)
                  setNoTouchError(null)
                }}
                className="border-border text-xs"
              >
                {t('workspace.positions.cancel', language)}
              </Button>
              <Button
                type="button"
                onClick={() => void handleSubmitNoTouch()}
                disabled={managingLifecycle === noTouchTarget?.lifecycleId}
                aria-busy={
                  managingLifecycle === noTouchTarget?.lifecycleId
                }
                className="gap-1.5 text-xs"
              >
                {managingLifecycle === noTouchTarget?.lifecycleId && (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                )}
                {t('workspace.positions.noTouchConfirm', language)}
              </Button>
            </div>
        </DialogContent>
      </Dialog>
    </div>
  )
}
