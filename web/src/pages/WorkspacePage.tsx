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
  Position,
  SystemStatus,
  TraderConfigData,
  TraderInfo,
  WorkspaceCopilotSlotProps,
  WorkspaceFocusContext,
  WorkspaceSummary,
} from '../types'
import { useConfirmDialog } from '../components/common/ConfirmDialog'
import { TraderConfigModal } from '../components/trader/TraderConfigModal'
import { buildTraderUpdateRequest } from '../components/trader/traderUpdateRequest'
import { WorkspaceCopilotShell } from '../components/workspace/WorkspaceCopilotShell'
import { WorkspaceEmptyState } from '../components/workspace/WorkspaceEmptyState'
import { WorkspaceOverviewStrip } from '../components/workspace/WorkspaceOverviewStrip'
import { WorkspaceOverviewView } from '../components/workspace/WorkspaceOverviewView'
import { WorkspaceTraderView } from '../components/workspace/WorkspaceTraderView'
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
  const { confirm } = useConfirmDialog()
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
  const [lastUpdate, setLastUpdate] = useState('--:--:--')
  const [accountPollOff, setAccountPollOff] = useState(false)
  const [positionsPollOff, setPositionsPollOff] = useState(false)
  const [decisionsPollOff, setDecisionsPollOff] = useState(false)

  const pendingTraderToggles = useRef(new Set<string>())
  const [togglingTraderIds, setTogglingTraderIds] = useState<Set<string>>(
    () => new Set()
  )

  useEffect(() => {
    const onResize = () => {
      setIsNarrow(!isDesktopViewport())
    }
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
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
    () => api.getWorkspaceSummary(true),
    {
      refreshInterval: 15000,
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    }
  )

  const { data: traders } = useSWR<TraderInfo[]>(
    isAuthenticated ? 'traders-workspace' : null,
    () => api.getTraders(true),
    {
      refreshInterval: 15000,
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    }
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

  const { data: models } = useSWR<AIModel[]>(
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

  const enabledModels = useMemo(
    () => (models ?? []).filter((m) => m.enabled),
    [models]
  )

  const enabledExchanges = useMemo(
    () =>
      (exchanges ?? []).filter((e) => {
        if (!e.enabled) return false
        if (e.id === 'aster') {
          return Boolean(
            e.asterUser &&
            e.asterUser.trim() !== '' &&
            e.asterSigner &&
            e.asterSigner.trim() !== ''
          )
        }
        return true
      }),
    [exchanges]
  )

  const viewParam = searchParams.get('view')
  const traderSlugParam = searchParams.get('trader') || undefined
  const viewMode: 'overview' | 'trader' =
    viewParam === 'overview' ? 'overview' : 'trader'

  const selectedTraderSummary = useMemo(() => {
    if (viewMode === 'overview' || orderedSummaryTraders.length === 0) {
      return undefined
    }
    if (traderSlugParam) {
      return (
        findTraderBySlug(traderSlugParam, orderedSummaryTraders) ??
        orderedSummaryTraders[0]
      )
    }
    return orderedSummaryTraders[0]
  }, [orderedSummaryTraders, traderSlugParam, viewMode])

  const selectedTraderId =
    viewMode === 'trader'
      ? (selectedTraderSummary?.trader_id ??
        (traderSlugParam && traders
          ? findTraderBySlug(traderSlugParam, traders)?.trader_id
          : traders?.[0]?.trader_id))
      : undefined

  const selectedTraderInfo = useMemo(
    () => traders?.find((item) => item.trader_id === selectedTraderId),
    [selectedTraderId, traders]
  )

  useEffect(() => {
    setAccountPollOff(false)
    setPositionsPollOff(false)
    setDecisionsPollOff(false)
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

  const { data: account } = useSWR<AccountInfo>(
    selectedTraderId ? `account-${selectedTraderId}` : null,
    () => api.getAccount(selectedTraderId, true),
    {
      refreshInterval: accountPollOff ? 0 : 15000,
      revalidateOnFocus: false,
      dedupingInterval: 10000,
      onErrorRetry: (_err, _key, _config, revalidate, { retryCount }) => {
        if (retryCount >= 2) {
          setAccountPollOff(true)
          return
        }
        setTimeout(() => revalidate({ retryCount }), 500)
      },
      onSuccess: () => {
        if (accountPollOff) setAccountPollOff(false)
      },
    }
  )

  const { data: positions } = useSWR<Position[]>(
    selectedTraderId ? `positions-${selectedTraderId}` : null,
    () => api.getPositions(selectedTraderId, true),
    {
      refreshInterval: positionsPollOff ? 0 : 15000,
      revalidateOnFocus: false,
      dedupingInterval: 10000,
      onErrorRetry: (_err, _key, _config, revalidate, { retryCount }) => {
        if (retryCount >= 2) {
          setPositionsPollOff(true)
          return
        }
        setTimeout(() => revalidate({ retryCount }), 500)
      },
      onSuccess: () => {
        if (positionsPollOff) setPositionsPollOff(false)
      },
    }
  )

  const { data: decisions } = useSWR<DecisionRecord[]>(
    selectedTraderId
      ? `decisions/latest-${selectedTraderId}-${decisionsLimit}`
      : null,
    () => api.getLatestDecisions(selectedTraderId, decisionsLimit, true),
    {
      refreshInterval: decisionsPollOff ? 0 : 30000,
      revalidateOnFocus: false,
      dedupingInterval: 20000,
      onErrorRetry: (_err, _key, _config, revalidate, { retryCount }) => {
        if (retryCount >= 2) {
          setDecisionsPollOff(true)
          return
        }
        setTimeout(() => revalidate({ retryCount }), 500)
      },
      onSuccess: () => {
        if (decisionsPollOff) setDecisionsPollOff(false)
      },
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
      const target =
        orderedSummaryTraders.find((item) => item.trader_id === traderId) ??
        traders?.find((item) => item.trader_id === traderId)
      navigate(
        buildWorkspacePath({
          traderSlug: target ? getTraderSlug(target) : undefined,
        })
      )
    },
    [navigate, orderedSummaryTraders, traders]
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

  const handleToggleTrader = useCallback(
    async (traderId: string, running: boolean, traderName: string) => {
      if (pendingTraderToggles.current.has(traderId)) return
      pendingTraderToggles.current.add(traderId)

      try {
        if (running) {
          const confirmed = await confirm({
            title: t('workspace.confirmStopTitle', language),
            message: t('workspace.confirmStopMessage', language, {
              name: traderName,
            }),
            okText: t('workspace.confirmStopOk', language),
            cancelText: t('cancel', language),
          })
          if (!confirmed) return

          setTogglingTraderIds(new Set(pendingTraderToggles.current))
          const stopped = await api.stopTrader(traderId)
          toast.success(t('aiTradersToast.stopped', language))
          if (stopped?.warning) {
            toast.warning(stopped.warning)
          }
        } else {
          setTogglingTraderIds(new Set(pendingTraderToggles.current))
          const started = await api.startTrader(traderId)
          if (started?.warnings && started.warnings.length > 0) {
            toast.warning(started.warnings.join('；'))
          } else {
            toast.success(t('aiTradersToast.started', language))
          }
        }

        await Promise.all([
          mutate('workspace-summary'),
          mutate('traders-workspace'),
          mutate(`status-${traderId}`),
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
    [confirm, language, mutate]
  )

  const handleCreateTrader = useCallback(
    async (data: CreateTraderRequest) => {
      try {
        const created = await api.createTrader(data)
        toast.success(t('aiTradersToast.created', language))
        setShowCreateModal(false)
        await Promise.all([
          mutate('workspace-summary'),
          mutate('traders-workspace'),
        ])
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
          mutate('traders-workspace'),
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

  const focusContext = useMemo<WorkspaceFocusContext>(() => {
    if (viewMode === 'overview') {
      return { view_mode: 'overview' }
    }
    return {
      view_mode: 'trader',
      trader_id: selectedTraderId,
      trader_name:
        selectedTraderSummary?.trader_name ?? selectedTraderInfo?.trader_name,
      strategy_id:
        selectedTraderSummary?.strategy_id ||
        selectedTraderInfo?.strategy_id ||
        undefined,
      strategy_name:
        selectedTraderSummary?.strategy_name ||
        selectedTraderInfo?.strategy_name ||
        undefined,
      active_symbol: activeSymbol,
    }
  }, [
    activeSymbol,
    selectedTraderId,
    selectedTraderInfo?.strategy_id,
    selectedTraderInfo?.strategy_name,
    selectedTraderInfo?.trader_name,
    selectedTraderSummary?.strategy_id,
    selectedTraderSummary?.strategy_name,
    selectedTraderSummary?.trader_name,
    viewMode,
  ])

  const copilotProps: WorkspaceCopilotSlotProps = {
    open: copilotOpen,
    onOpenChange: setCopilotOpen,
    focusContext,
    pendingAsk,
    onConsumePendingAsk: handleConsumePendingAsk,
    onRefreshScopes: handleRefreshScopes,
  }

  const isSummaryLoaded = summary !== undefined
  const hasZeroTraders = isSummaryLoaded && summary.traders.length === 0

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
            />
          ) : selectedTraderId ? (
            <WorkspaceTraderView
              traderId={selectedTraderId}
              traderSummary={selectedTraderSummary}
              traderInfo={selectedTraderInfo}
              status={status}
              account={account}
              accountFailed={accountPollOff}
              positions={positions}
              positionsFailed={positionsPollOff}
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
                <WorkspaceCopilotShell {...copilotProps} language={language} />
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
    </div>
  )
}
