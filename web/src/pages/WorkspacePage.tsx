import {
  type ReactNode,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import useSWR, { useSWRConfig } from 'swr'
import { toast } from 'sonner'
import { TriangleAlert } from 'lucide-react'
import { useAuth } from '../contexts/AuthContext'
import { useLanguage } from '../contexts/LanguageContext'
import { t } from '../i18n/translations'
import { api } from '../lib/api'
import { isTraderActive } from '../lib/api/traders'
import {
  buildWorkspacePath,
  findTraderBySlug,
  getTraderSlug,
  ROUTES,
} from '../router/paths'
import type {
  AccountInfo,
  AIModel,
  AskNofxiPayload,
  CreateTraderRequest,
  DecisionRecord,
  Exchange,
  HandoverChoice,
  Position,
  StartConfirmRequest,
  StartContextResponse,
  SystemStatus,
  TraderConfigData,
  WorkspaceCopilotSlotProps,
  WorkspaceFocusContext,
  WorkspaceRecoveryResolveRequest,
  WorkspaceRecoveryResponse,
  WorkspaceSummary,
} from '../types'
import { TraderConfigModal } from '../components/trader/TraderConfigModal'
import {
  PendingStopBanner,
  StopTraderDialog,
  useStopTraderFlow,
} from '../components/trader/StopTraderDialog'
import { StartHandoverModal } from '../components/trader/StartHandoverModal'
import { summarizeHandoverOutcome } from '../components/trader/handoverDisplay'
import { filterEnabledExchanges } from '../components/trader/exchangeFilters'
import { buildTraderUpdateRequest } from '../components/trader/traderUpdateRequest'
import { WorkspaceCopilotPanel } from '../components/workspace/WorkspaceCopilotPanel'
import { WorkspaceEmptyState } from '../components/workspace/WorkspaceEmptyState'
import { WorkspaceOverviewStrip } from '../components/workspace/WorkspaceOverviewStrip'
import { WorkspaceOverviewView } from '../components/workspace/WorkspaceOverviewView'
import { WorkspaceTraderView } from '../components/workspace/WorkspaceTraderView'
import type { ModelsState } from '../components/workspace/useCopilotChat'
import { usePollingSWR } from '../components/workspace/usePollingSWR'
import {
  refreshWorkspaceScopes,
  sortTradersRunningFirst,
} from '../components/workspace/workspaceRefresh'

const DESKTOP_BREAKPOINT = 1100

function isDesktopViewport(): boolean {
  return typeof window === 'undefined'
    ? true
    : window.innerWidth >= DESKTOP_BREAKPOINT
}

export interface WorkspacePageProps {
  renderCopilot?: (props: WorkspaceCopilotSlotProps) => ReactNode
}

export function WorkspacePage({ renderCopilot }: WorkspacePageProps) {
  const { user, token } = useAuth()
  const { language } = useLanguage()
  const { mutate } = useSWRConfig()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const isAuthenticated = !!user && !!token

  const [isNarrow, setIsNarrow] = useState<boolean>(() => !isDesktopViewport())
  const [copilotOpen, setCopilotOpen] = useState<boolean>(() =>
    isDesktopViewport()
  )
  const [activeSymbol, setActiveSymbol] = useState<string | undefined>(
    undefined
  )
  const [pendingAsk, setPendingAsk] = useState<AskNofxiPayload | null>(null)
  const [showCreateModal, setShowCreateModal] = useState(false)
  const [editingTrader, setEditingTrader] = useState<TraderConfigData | null>(
    null
  )
  const [decisionsLimit, setDecisionsLimit] = useState(10)
  const [summaryHours, setSummaryHours] = useState(168)
  const summaryHoursRef = useRef(168)
  summaryHoursRef.current = summaryHours
  const [lastUpdate, setLastUpdate] = useState('--:--:--')

  const pendingTraderToggles = useRef(new Set<string>())
  const [togglingTraderIds, setTogglingTraderIds] = useState<Set<string>>(
    () => new Set()
  )
  const [handoverState, setHandoverState] = useState<{
    traderId: string
    traderName: string
    context: StartContextResponse
    isRunning: boolean
    initialChoiceByLifecycle?: Record<string, HandoverChoice>
  } | null>(null)
  const openingHandoverRef = useRef(false)

  useEffect(() => {
    const onResize = () => {
      setIsNarrow(!isDesktopViewport())
    }
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented) return
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        setCopilotOpen((prev) => !prev)
        return
      }
      if (event.key === 'Escape' && isNarrow && copilotOpen) {
        setCopilotOpen(false)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [copilotOpen, isNarrow])

  const { data: summary, error: summaryError } = useSWR<WorkspaceSummary>(
    isAuthenticated ? 'workspace-summary' : null,
    () =>
      summaryHoursRef.current === 168
        ? api.getWorkspaceSummary(true)
        : api.getWorkspaceSummary(true, summaryHoursRef.current),
    {
      refreshInterval: 15000,
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    }
  )

  const handleSummaryHoursChange = useCallback(
    (nextHours: number) => {
      summaryHoursRef.current = nextHours
      setSummaryHours(nextHours)
      void mutate('workspace-summary')
    },
    [mutate]
  )

  const { data: exchanges } = useSWR<Exchange[]>(
    isAuthenticated ? 'exchanges-workspace' : null,
    api.getExchangeConfigs,
    {
      refreshInterval: 60000,
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    }
  )

  const {
    data: models,
    error: modelsError,
    isLoading: modelsLoading,
  } = useSWR<AIModel[]>(
    isAuthenticated ? 'models-workspace' : null,
    api.getModelConfigs,
    {
      refreshInterval: 60000,
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    }
  )

  const orderedSummaryTraders = useMemo(
    () => sortTradersRunningFirst(summary?.traders ?? []),
    [summary?.traders]
  )

  const hasRecoveryConcern = useMemo(
    () =>
      summary?.recovery_attention_needed === true ||
      orderedSummaryTraders.some(
        (tr) =>
          tr.runtime_status === 'restricted' ||
          tr.runtime_status === 'recovering' ||
          tr.runtime_status === 'failed'
      ),
    [orderedSummaryTraders, summary?.recovery_attention_needed]
  )

  const { data: recovery, mutate: mutateRecovery } =
    useSWR<WorkspaceRecoveryResponse | null>(
      isAuthenticated && hasRecoveryConcern ? 'workspace-recovery' : null,
      () => api.getWorkspaceRecovery(true),
      {
        refreshInterval: 15000,
        revalidateOnFocus: false,
        shouldRetryOnError: false,
      }
    )

  const handleResolveRecoveryConflict = useCallback(
    async (request: WorkspaceRecoveryResolveRequest) => {
      await api.resolveWorkspaceRecoveryConflict(request)
      toast.success(t('workspace.overview.recoveryResolved', language))
      await Promise.all([mutate('workspace-summary'), mutateRecovery()])
    },
    [language, mutate, mutateRecovery]
  )

  const enabledModels = useMemo(
    () => (models ?? []).filter((m) => m.enabled),
    [models]
  )
  // Stale data after a failed refresh still counts as loaded; only an empty
  // loaded list may lock the copilot.
  const modelsState: ModelsState = models
    ? 'loaded'
    : modelsError && !modelsLoading
      ? 'error'
      : 'loading'

  const enabledExchanges = useMemo(
    () => filterEnabledExchanges(exchanges),
    [exchanges]
  )

  const viewParam = searchParams.get('view')
  const traderSlugParam = searchParams.get('trader') || undefined
  const resolvedTraderSummary = useMemo(() => {
    if (
      viewParam === 'overview' ||
      !traderSlugParam ||
      orderedSummaryTraders.length === 0
    ) {
      return undefined
    }
    return findTraderBySlug(traderSlugParam, orderedSummaryTraders)
  }, [orderedSummaryTraders, traderSlugParam, viewParam])

  const viewMode: 'overview' | 'trader' =
    viewParam !== 'overview' && resolvedTraderSummary ? 'trader' : 'overview'
  const selectedTraderSummary =
    viewMode === 'trader' ? resolvedTraderSummary : undefined

  const selectedTraderId =
    viewMode === 'trader' ? selectedTraderSummary?.trader_id : undefined

  const invalidTraderLink =
    summary !== undefined &&
    viewParam !== 'overview' &&
    Boolean(traderSlugParam) &&
    !resolvedTraderSummary

  useEffect(() => {
    if (!invalidTraderLink) return
    navigate(buildWorkspacePath({ view: 'overview' }), { replace: true })
  }, [invalidTraderLink, navigate])

  useEffect(() => {
    setActiveSymbol(undefined)
  }, [selectedTraderId])

  const { data: status } = useSWR<SystemStatus>(
    selectedTraderId ? `status-${selectedTraderId}` : null,
    () => api.getStatus(selectedTraderId, true),
    {
      refreshInterval: 15000,
      revalidateOnFocus: false,
      dedupingInterval: 10000,
    }
  )

  const { data: account, pollOff: accountPollOff } = usePollingSWR<AccountInfo>(
    selectedTraderId ? `account-${selectedTraderId}` : null,
    () => api.getAccount(selectedTraderId, true),
    {
      refreshInterval: 15000,
      dedupingInterval: 10000,
      resetKey: selectedTraderId,
    }
  )

  const { data: positions, pollOff: positionsPollOff } = usePollingSWR<
    Position[]
  >(
    selectedTraderId ? `positions-${selectedTraderId}` : null,
    () => api.getPositions(selectedTraderId, true),
    {
      refreshInterval: 15000,
      dedupingInterval: 10000,
      resetKey: selectedTraderId,
    }
  )

  const { data: startContext, mutate: mutateStartContext } = useSWR<
    StartContextResponse | undefined
  >(
    selectedTraderId ? `start-context-${selectedTraderId}` : null,
    () => api.getStartContext(selectedTraderId!, true),
    {
      refreshInterval: 30000,
      revalidateOnFocus: true,
      shouldRetryOnError: false,
    }
  )

  const { data: decisions, pollOff: decisionsPollOff } = usePollingSWR<
    DecisionRecord[]
  >(
    selectedTraderId
      ? `decisions/latest-${selectedTraderId}-${decisionsLimit}`
      : null,
    () => api.getLatestDecisions(selectedTraderId, decisionsLimit, true),
    {
      refreshInterval: 30000,
      dedupingInterval: 20000,
      resetKey: selectedTraderId,
    }
  )

  useEffect(() => {
    if (account) {
      setLastUpdate(new Date().toLocaleTimeString())
    }
  }, [account])

  const handleSelectOverview = useCallback(() => {
    navigate(buildWorkspacePath({ view: 'overview' }))
  }, [navigate])

  const handleSelectTrader = useCallback(
    (traderId: string) => {
      const target = orderedSummaryTraders.find(
        (item) => item.trader_id === traderId
      )
      navigate(
        buildWorkspacePath({
          traderSlug: target ? getTraderSlug(target) : undefined,
        })
      )
    },
    [navigate, orderedSummaryTraders]
  )

  const handleAskNofxi = useCallback((payload: AskNofxiPayload) => {
    if (payload.focus?.active_symbol) {
      setActiveSymbol(payload.focus.active_symbol)
    }
    setPendingAsk(payload)
    setCopilotOpen(true)
  }, [])

  const handleConsumePendingAsk = useCallback(() => {
    setPendingAsk(null)
  }, [])

  const handleRefreshScopes = useCallback(
    (scopes: string[]) =>
      refreshWorkspaceScopes(scopes, selectedTraderId, mutate),
    [mutate, selectedTraderId]
  )

  useEffect(() => {
    const onConfigRefresh = () => {
      void handleRefreshScopes([
        'workspace_summary',
        'traders',
        'exchanges',
        'models',
      ])
    }
    window.addEventListener('agent-config-refresh', onConfigRefresh)
    return () =>
      window.removeEventListener('agent-config-refresh', onConfigRefresh)
  }, [handleRefreshScopes])

  const handleAfterStop = useCallback(
    async (traderId: string) => {
      await Promise.all([
        mutate('workspace-summary'),
        mutate(`status-${traderId}`),
        mutate(`start-context-${traderId}`),
      ])
    },
    [mutate]
  )

  const stopFlow = useStopTraderFlow({
    language,
    onAfterStop: handleAfterStop,
  })

  const handleToggleTrader = useCallback(
    async (traderId: string, running: boolean, traderName: string) => {
      if (running) {
        await stopFlow.requestStop(traderId, traderName)
        return
      }
      if (pendingTraderToggles.current.has(traderId)) return
      pendingTraderToggles.current.add(traderId)

      try {
        setTogglingTraderIds(new Set(pendingTraderToggles.current))
        const context = await api.getStartContext(traderId, false, 'start')
        if (
          context &&
          (context.decisions_required || context.positions.length > 0)
        ) {
          setHandoverState({
            traderId,
            traderName,
            context,
            isRunning: false,
          })
          return
        }
        const started = await api.startTrader(traderId)
        if (started?.warnings && started.warnings.length > 0) {
          toast.warning(started.warnings.join('；'))
        } else {
          toast.success(t('aiTradersToast.started', language))
        }

        await Promise.all([
          mutate('workspace-summary'),
          mutate(`status-${traderId}`),
          mutate(`start-context-${traderId}`),
        ])
      } catch (error) {
        console.error('Failed to toggle trader:', error)
        const message =
          error instanceof Error && error.message
            ? error.message
            : t('operationFailed', language)
        toast.error(message)
      } finally {
        pendingTraderToggles.current.delete(traderId)
        setTogglingTraderIds((prev) => {
          const next = new Set(prev)
          next.delete(traderId)
          return next
        })
      }
    },
    [language, mutate, stopFlow]
  )

  const handleRequestAddProtection = useCallback(
    async (lifecycleId: string) => {
      if (!selectedTraderId || openingHandoverRef.current) return
      openingHandoverRef.current = true
      try {
        const context = await api.getStartContext(selectedTraderId)
        setHandoverState({
          traderId: selectedTraderId,
          traderName: selectedTraderSummary?.trader_name ?? selectedTraderId,
          context,
          isRunning:
            selectedTraderSummary?.desired_state !== undefined ||
            selectedTraderSummary?.runtime_status !== undefined
              ? isTraderActive(selectedTraderSummary)
              : Boolean(
                  status?.is_running ?? selectedTraderSummary?.is_running
                ),
          initialChoiceByLifecycle: { [lifecycleId]: 'add_protection' },
        })
      } catch (error) {
        toast.error(
          error instanceof Error && error.message
            ? error.message
            : t('operationFailed', language)
        )
      } finally {
        openingHandoverRef.current = false
      }
    },
    [
      language,
      selectedTraderId,
      selectedTraderSummary,
      status?.is_running,
    ]
  )

  const handleConfirmHandover = useCallback(
    async (
      request: StartConfirmRequest,
      reviewedContext: StartContextResponse
    ) => {
      if (!handoverState) return
      const targetId = handoverState.traderId
      const started = await api.startTrader(targetId, request)
      const { warnings, summary } = summarizeHandoverOutcome(
        reviewedContext,
        request.decisions,
        started.handover,
        language
      )
      const allWarnings = [...(started.warnings ?? []), ...warnings]
      if (allWarnings.length > 0) {
        toast.warning(allWarnings.join('；'))
      } else {
        const detail = summary.length > 0 ? ` (${summary.join(' · ')})` : ''
        toast.success(`${t('aiTradersToast.started', language)}${detail}`)
      }
      setHandoverState(null)
      await Promise.all([
        mutate('workspace-summary'),
        mutate(`status-${targetId}`),
        mutate(`positions-${targetId}`),
        mutate(`account-${targetId}`),
        mutate(`start-context-${targetId}`),
      ])
    },
    [handoverState, language, mutate]
  )

  const handleCreateTrader = useCallback(
    async (data: CreateTraderRequest) => {
      try {
        const created = await api.createTrader(data)
        toast.success(t('aiTradersToast.created', language))
        setShowCreateModal(false)
        await mutate('workspace-summary')
        if (created?.trader_id) {
          navigate(
            buildWorkspacePath({
              traderSlug: getTraderSlug(created),
            })
          )
        }
      } catch (error) {
        console.error('Failed to create trader:', error)
        toast.error(
          error instanceof Error && error.message
            ? error.message
            : t('createTraderFailed', language)
        )
      }
    },
    [language, mutate, navigate]
  )

  const handleOpenEditTrader = useCallback(
    async (traderId: string) => {
      try {
        const config = await api.getTraderConfig(traderId)
        setEditingTrader(config)
      } catch (error) {
        console.error('Failed to fetch trader config:', error)
        toast.error(t('getTraderConfigFailed', language))
      }
    },
    [language]
  )

  const handleSaveEditTrader = useCallback(
    async (data: CreateTraderRequest) => {
      if (!editingTrader?.trader_id) return
      try {
        const updated = await api.updateTrader(
          editingTrader.trader_id,
          buildTraderUpdateRequest(data)
        )
        if (updated.start_blocked) {
          toast.warning(
            t('modelCapability.startBlocked', language, {
              reason: updated.last_stop_reason || '',
            })
          )
        } else if (updated.warning) {
          toast.warning(updated.warning)
        } else {
          toast.success(t('aiTradersToast.saved', language))
        }
        const editedId = editingTrader.trader_id
        setEditingTrader(null)
        await Promise.all([
          mutate('workspace-summary'),
          mutate(`status-${editedId}`),
        ])
      } catch (error) {
        console.error('Failed to update trader:', error)
        const message =
          error instanceof Error && error.message
            ? error.message
            : t('updateTraderFailed', language)
        toast.error(message)
      }
    },
    [editingTrader, language, mutate]
  )

  const isSummaryLoaded = summary !== undefined
  const hasZeroTraders = isSummaryLoaded && summary.traders.length === 0

  const focusContext = useMemo<WorkspaceFocusContext>(() => {
    if (viewMode === 'overview' || hasZeroTraders || !selectedTraderId) {
      return { view_mode: 'overview' }
    }
    return {
      view_mode: 'trader',
      trader_id: selectedTraderId,
      trader_name: selectedTraderSummary?.trader_name,
      strategy_id: selectedTraderSummary?.strategy_id || undefined,
      strategy_name: selectedTraderSummary?.strategy_name || undefined,
      active_symbol: activeSymbol,
    }
  }, [
    activeSymbol,
    hasZeroTraders,
    selectedTraderId,
    selectedTraderSummary?.strategy_id,
    selectedTraderSummary?.strategy_name,
    selectedTraderSummary?.trader_name,
    viewMode,
  ])

  const copilotProps: WorkspaceCopilotSlotProps = {
    open: copilotOpen,
    onOpenChange: setCopilotOpen,
    focusContext,
    hasTraders: !hasZeroTraders,
    pendingAsk,
    onConsumePendingAsk: handleConsumePendingAsk,
    onRefreshScopes: handleRefreshScopes,
  }

  return (
    <div
      data-testid="workspace-root"
      className="flex min-h-[calc(100vh-72px)] w-full max-w-full flex-col overflow-x-clip bg-[var(--canvas)]"
    >
      <WorkspaceOverviewStrip
        traders={orderedSummaryTraders}
        runningCount={summary?.running_count ?? 0}
        viewMode={viewMode}
        selectedTraderId={selectedTraderId}
        copilotOpen={copilotOpen}
        language={language}
        onSelectOverview={handleSelectOverview}
        onSelectTrader={handleSelectTrader}
        onQuickCreateTrader={() => setShowCreateModal(true)}
        onToggleCopilot={() => setCopilotOpen((prev) => !prev)}
      />

      <div className="relative flex min-h-0 flex-1">
        <div className="@container min-w-0 flex-1 px-3 py-4 md:px-5 md:py-5">
          {stopFlow.pendingOps.length > 0 ? (
            <div className="mb-4">
              <PendingStopBanner
                items={stopFlow.pendingOps}
                language={language}
                onCheckNow={stopFlow.checkPendingNow}
                onDismiss={stopFlow.dismissPending}
              />
            </div>
          ) : null}
          {summaryError && !summary ? (
            <div className="flex min-h-[60vh] items-center justify-center p-4">
              <div className="nofx-workspace-card max-w-md p-6 text-center">
                <div className="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-nofx-danger/10 text-nofx-danger">
                  <TriangleAlert className="h-6 w-6" />
                </div>
                <h2 className="text-lg font-semibold text-nofx-text-main">
                  {t('traderDashboard.connectionFailed', language)}
                </h2>
                <p className="mt-1.5 text-xs text-nofx-text-muted">
                  {t('traderDashboard.connectionFailedDesc', language)}
                </p>
                <button
                  type="button"
                  onClick={() => void mutate('workspace-summary')}
                  className="mt-4 rounded-lg bg-[#295be8] px-4 py-2 text-xs font-semibold text-white hover:bg-[#204bc4]"
                >
                  {t('traderDashboard.retry', language)}
                </button>
              </div>
            </div>
          ) : !isSummaryLoaded ? (
            <div className="space-y-4 animate-pulse">
              <div className="h-24 rounded-2xl border border-[var(--line)] bg-white" />
              <div className="grid grid-cols-2 gap-3 @[760px]:grid-cols-4">
                {[0, 1, 2, 3].map((idx) => (
                  <div
                    key={idx}
                    className="h-24 rounded-2xl border border-[var(--line)] bg-white"
                  />
                ))}
              </div>
              <div className="h-96 rounded-2xl border border-[var(--line)] bg-white" />
            </div>
          ) : hasZeroTraders ? (
            <WorkspaceEmptyState
              language={language}
              onCreateTrader={() => setShowCreateModal(true)}
              onAskNofxi={() =>
                handleAskNofxi({
                  prompt: t('workspace.askOnboardingPrompt', language),
                  focus: { view_mode: 'overview' },
                })
              }
              onGoToConfig={() => navigate(ROUTES.traders)}
            />
          ) : viewMode === 'overview' ? (
            <WorkspaceOverviewView
              summary={summary}
              language={language}
              onSelectTrader={handleSelectTrader}
              hours={summaryHours}
              onHoursChange={handleSummaryHoursChange}
              userId={user?.id}
              recovery={recovery}
              onResolveConflict={handleResolveRecoveryConflict}
            />
          ) : selectedTraderId ? (
            <WorkspaceTraderView
              traderId={selectedTraderId}
              traderSummary={selectedTraderSummary}
              status={status}
              account={account}
              accountFailed={accountPollOff}
              positions={positions}
              positionsFailed={positionsPollOff}
              startContext={startContext}
              decisions={decisions}
              decisionsFailed={decisionsPollOff}
              decisionsLimit={decisionsLimit}
              onDecisionsLimitChange={setDecisionsLimit}
              lastUpdate={lastUpdate}
              exchanges={exchanges}
              language={language}
              isToggling={togglingTraderIds.has(selectedTraderId)}
              onToggleTrader={handleToggleTrader}
              onEditTrader={handleOpenEditTrader}
              onActiveSymbolChange={setActiveSymbol}
              onAskNofxi={handleAskNofxi}
              onRefreshStartContext={() => mutateStartContext()}
              onRequestAddProtection={(lifecycleId) => {
                void handleRequestAddProtection(lifecycleId)
              }}
            />
          ) : null}
        </div>

        {copilotOpen && (
          <>
            <div
              data-testid="workspace-copilot-backdrop"
              onClick={() => setCopilotOpen(false)}
              className="fixed inset-0 top-[72px] z-40 bg-[#192434]/30 min-[1100px]:hidden"
              aria-hidden="true"
            />
            <aside
              data-testid="workspace-copilot-panel"
              aria-label={t('workspace.copilotTitle', language)}
              className="fixed bottom-0 right-0 top-[72px] z-40 w-[min(400px,calc(100vw-24px))] border-l border-[var(--line)] bg-white shadow-xl min-[1100px]:sticky min-[1100px]:top-[124px] min-[1100px]:z-auto min-[1100px]:h-[calc(100vh-124px)] min-[1100px]:w-[380px] min-[1100px]:shrink-0 min-[1100px]:shadow-none xl:w-[400px]"
            >
              {renderCopilot ? (
                renderCopilot(copilotProps)
              ) : (
                <WorkspaceCopilotPanel
                  {...copilotProps}
                  language={language}
                  models={models ?? []}
                  modelsState={modelsState}
                  onRetryModels={() => {
                    void mutate('models-workspace')
                  }}
                />
              )}
            </aside>
          </>
        )}
      </div>

      {showCreateModal && (
        <TraderConfigModal
          isOpen={showCreateModal}
          isEditMode={false}
          availableModels={enabledModels}
          availableExchanges={enabledExchanges}
          onSave={handleCreateTrader}
          onClose={() => setShowCreateModal(false)}
        />
      )}

      {editingTrader && (
        <TraderConfigModal
          key={editingTrader.trader_id}
          isOpen={true}
          isEditMode={true}
          traderData={editingTrader}
          availableModels={enabledModels}
          availableExchanges={enabledExchanges}
          onSave={handleSaveEditTrader}
          onClose={() => setEditingTrader(null)}
        />
      )}

      {handoverState && (
        <StartHandoverModal
          isOpen={true}
          traderName={handoverState.traderName}
          context={handoverState.context}
          language={language}
          isRunning={handoverState.isRunning}
          initialChoiceByLifecycle={handoverState.initialChoiceByLifecycle}
          onConfirm={handleConfirmHandover}
          onRefreshContext={() => api.getStartContext(handoverState.traderId)}
          onClose={() => setHandoverState(null)}
        />
      )}

      {stopFlow.dialogState && (
        <StopTraderDialog
          isOpen={true}
          traderName={stopFlow.dialogState.traderName}
          context={stopFlow.dialogState.context}
          contextLoadFailed={stopFlow.dialogState.contextLoadFailed}
          language={language}
          isSubmitting={
            stopFlow.submittingTraderId === stopFlow.dialogState.traderId
          }
          onConfirm={() => {
            void stopFlow.confirmStop()
          }}
          onCancel={stopFlow.cancelStop}
        />
      )}
    </div>
  )
}
