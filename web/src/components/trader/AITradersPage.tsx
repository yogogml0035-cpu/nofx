import { useState, useEffect, useMemo, useRef, useCallback } from 'react'
import { useNavigate } from 'react-router-dom'
import useSWR from 'swr'
import { api } from '../../lib/api'
import { isStopContractError, isTraderActive } from '../../lib/api/traders'
import type {
  TraderInfo,
  CreateTraderRequest,
  AIModel,
  Exchange,
  ExchangeAccountState,
  ReasoningEffort,
  APIProtocol,
  Strategy,
} from '../../types'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import { useAuth } from '../../contexts/AuthContext'
import { TraderConfigModal } from './TraderConfigModal'
import { buildTraderUpdateRequest } from './traderUpdateRequest'
import { filterEnabledExchanges } from './exchangeFilters'
import { ExchangeConfigModal } from './ExchangeConfigModal'
import { TelegramConfigModal } from './TelegramConfigModal'
import { ModelConfigModal } from './ModelConfigModal'
import { buildModelConfigPayload } from '../../lib/modelConfigPayload'
import { ConfigStatusGrid } from './ConfigStatusGrid'
import { TradersList } from './TradersList'
import { StrategyVersionHint } from '../strategy/StrategyVersionHint'
import { StartHandoverModal } from './StartHandoverModal'
import {
  PendingStopBanner,
  StopTraderDialog,
  useStopTraderFlow,
} from './StopTraderDialog'
import { summarizeHandoverOutcome } from './handoverDisplay'
import { Plus, MessageCircle, RefreshCw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { describeModelConfigError } from '../../lib/modelConfigErrors'
import { confirmToast } from '../../lib/notify'
import { toast } from 'sonner'
import type { StartConfirmRequest, StartContextResponse } from '../../types'
import './ConfigPage.css'

interface AITradersPageProps {
  onTraderSelect?: (traderId: string) => void
}

export function AITradersPage({ onTraderSelect }: AITradersPageProps) {
  const { language } = useLanguage()
  const { user, token } = useAuth()
  const navigate = useNavigate()
  const [showCreateModal, setShowCreateModal] = useState(false)
  const [showEditModal, setShowEditModal] = useState(false)
  const [showModelModal, setShowModelModal] = useState(false)
  const [modelSaveError, setModelSaveError] = useState<{
    error: unknown
    kind: 'save' | 'force'
  } | null>(null)
  const [showExchangeModal, setShowExchangeModal] = useState(false)
  const [showTelegramModal, setShowTelegramModal] = useState(false)
  const [editingModel, setEditingModel] = useState<string | null>(null)
  const [editingExchange, setEditingExchange] = useState<string | null>(null)
  const [editingTrader, setEditingTrader] = useState<any>(null)
  const [allModels, setAllModels] = useState<AIModel[]>([])
  const [allExchanges, setAllExchanges] = useState<Exchange[]>([])
  const [exchangeAccountStates, setExchangeAccountStates] = useState<
    Record<string, ExchangeAccountState>
  >({})
  const [isExchangeAccountStatesLoading, setIsExchangeAccountStatesLoading] =
    useState(false)
  const [supportedModels, setSupportedModels] = useState<AIModel[]>([])
  const [visibleTraderAddresses, setVisibleTraderAddresses] = useState<
    Set<string>
  >(new Set())
  const [visibleExchangeAddresses, setVisibleExchangeAddresses] = useState<
    Set<string>
  >(new Set())
  const [copiedId, setCopiedId] = useState<string | null>(null)
  const pendingTraderToggles = useRef(new Set<string>())
  const [togglingTraderIds, setTogglingTraderIds] = useState<Set<string>>(
    () => new Set()
  )
  const [handoverState, setHandoverState] = useState<{
    traderId: string
    traderName: string
    context: StartContextResponse
  } | null>(null)

  const loadConfigs = async () => {
    if (!user || !token) {
      const models = await api.getSupportedModels()
      setSupportedModels(models)
      return
    }

    setIsExchangeAccountStatesLoading(true)
    try {
      const [modelConfigs, exchangeConfigs, models, accountStateResponse] =
        await Promise.all([
          api.getModelConfigs(),
          api.getExchangeConfigs(),
          api.getSupportedModels(),
          api.getExchangeAccountState().catch(() => ({ states: {} })),
        ])
      setAllModels(modelConfigs)
      setAllExchanges(exchangeConfigs)
      setExchangeAccountStates(accountStateResponse.states || {})
      setSupportedModels(models)
    } finally {
      setIsExchangeAccountStatesLoading(false)
    }
  }

  // Toggle wallet address visibility for a trader
  const toggleTraderAddressVisibility = (traderId: string) => {
    setVisibleTraderAddresses((prev) => {
      const next = new Set(prev)
      if (next.has(traderId)) {
        next.delete(traderId)
      } else {
        next.add(traderId)
      }
      return next
    })
  }

  // Toggle wallet address visibility for an exchange
  const toggleExchangeAddressVisibility = (exchangeId: string) => {
    setVisibleExchangeAddresses((prev) => {
      const next = new Set(prev)
      if (next.has(exchangeId)) {
        next.delete(exchangeId)
      } else {
        next.add(exchangeId)
      }
      return next
    })
  }

  // Copy wallet address to clipboard
  const handleCopyAddress = async (id: string, address: string) => {
    try {
      await navigator.clipboard.writeText(address)
      setCopiedId(id)
      setTimeout(() => setCopiedId(null), 2000)
    } catch (err) {
      console.error('Failed to copy address:', err)
    }
  }

  const {
    data: traders,
    mutate: mutateTraders,
    isLoading: isTradersLoading,
  } = useSWR<TraderInfo[]>(user && token ? 'traders' : null, api.getTraders, {
    refreshInterval: 5000,
  })
  // The pending-strategy hint reads the same affected_traders content the
  // strategy editor shows, so both pages say the same thing.
  const { data: strategies } = useSWR<Strategy[]>(
    user && token ? 'strategy-versions' : null,
    api.getStrategies
  )
  const strategyHints = useMemo(() => {
    const byTrader = new Map<
      string,
      { version: number; affected: Strategy['affected_traders'] }
    >()
    for (const strategy of strategies ?? []) {
      for (const affected of strategy.affected_traders ?? []) {
        if (affected.pending || !affected.can_start) {
          byTrader.set(affected.id, {
            version: strategy.version,
            affected: [affected],
          })
        }
      }
    }
    return byTrader
  }, [strategies])

  useEffect(() => {
    loadConfigs().catch((error) => {
      console.error('Failed to load configs:', error)
    })
  }, [user, token])

  useEffect(() => {
    const handleRefresh = () => {
      loadConfigs().catch((error) => {
        console.error('Failed to refresh configs:', error)
      })
    }
    window.addEventListener('agent-config-refresh', handleRefresh)
    return () =>
      window.removeEventListener('agent-config-refresh', handleRefresh)
  }, [user, token])

  const configuredModels =
    allModels?.filter((m) => {
      return m.enabled || (m.customApiUrl && m.customApiUrl.trim() !== '')
    }) || []

  const configuredExchanges =
    allExchanges?.filter((e) => {
      if (e.id === 'aster') {
        return e.asterUser && e.asterUser.trim() !== ''
      }
      return e.enabled
    }) || []

  // 这两个数组直接传给编辑弹窗。用 useMemo 保持引用稳定：页面每 5 秒轮询 trader 列表会重渲染，
  // 每次 filter 产生新数组会让弹窗里的选项 effect 反复执行，干扰未保存的表单状态。
  const enabledModels = useMemo(
    () => allModels?.filter((m) => m.enabled) || [],
    [allModels]
  )
  const enabledExchanges = useMemo(
    () => filterEnabledExchanges(allExchanges),
    [allExchanges]
  )

  const isModelInUse = (modelId: string) => {
    return traders?.some((tr) => tr.ai_model === modelId && isTraderActive(tr))
  }

  const getModelUsageInfo = (modelId: string) => {
    const usingTraders = traders?.filter((tr) => tr.ai_model === modelId) || []
    const runningCount = usingTraders.filter((tr) => isTraderActive(tr)).length
    const totalCount = usingTraders.length
    return { runningCount, totalCount, usingTraders }
  }

  const isExchangeInUse = (exchangeId: string) => {
    return traders?.some(
      (tr) => tr.exchange_id === exchangeId && isTraderActive(tr)
    )
  }

  const getExchangeUsageInfo = (exchangeId: string) => {
    const usingTraders =
      traders?.filter((tr) => tr.exchange_id === exchangeId) || []
    const runningCount = usingTraders.filter((tr) => isTraderActive(tr)).length
    const totalCount = usingTraders.length
    return { runningCount, totalCount, usingTraders }
  }

  const isModelUsedByAnyTrader = (modelId: string) => {
    return traders?.some((tr) => tr.ai_model === modelId) || false
  }

  const isExchangeUsedByAnyTrader = (exchangeId: string) => {
    return traders?.some((tr) => tr.exchange_id === exchangeId) || false
  }

  const getTradersUsingModel = (modelId: string) => {
    return traders?.filter((tr) => tr.ai_model === modelId) || []
  }

  const getTradersUsingExchange = (exchangeId: string) => {
    return traders?.filter((tr) => tr.exchange_id === exchangeId) || []
  }

  const handleCreateTrader = async (data: CreateTraderRequest) => {
    try {
      const model = allModels?.find((m) => m.id === data.ai_model_id)
      const exchange = allExchanges?.find((e) => e.id === data.exchange_id)

      if (!model?.enabled) {
        toast.error(t('modelNotConfigured', language))
        return
      }

      if (!exchange?.enabled) {
        toast.error(t('exchangeNotConfigured', language))
        return
      }

      await api.createTrader(data)
      toast.success(t('aiTradersToast.created', language))
      setShowCreateModal(false)
      await mutateTraders()
    } catch (error) {
      console.error('Failed to create trader:', error)
      toast.error(t('createTraderFailed', language))
    }
  }

  const handleEditTrader = async (traderId: string) => {
    try {
      const traderConfig = await api.getTraderConfig(traderId)
      setEditingTrader(traderConfig)
      setShowEditModal(true)
    } catch (error) {
      console.error('Failed to fetch trader config:', error)
      toast.error(t('getTraderConfigFailed', language))
    }
  }

  const handleSaveEditTrader = async (data: CreateTraderRequest) => {
    if (!editingTrader) return

    try {
      const model = enabledModels?.find((m) => m.id === data.ai_model_id)
      const exchange = enabledExchanges?.find((e) => e.id === data.exchange_id)

      if (!model) {
        toast.error(t('modelConfigNotExist', language))
        return
      }

      if (!exchange) {
        toast.error(t('exchangeConfigNotExist', language))
        return
      }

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
      setShowEditModal(false)
      setEditingTrader(null)
      await mutateTraders()
    } catch (error) {
      console.error('Failed to update trader:', error)
      const message =
        error instanceof Error && error.message
          ? error.message
          : t('updateTraderFailed', language)
      toast.error(message)
    }
  }

  const handleDeleteTrader = async (traderId: string) => {
    {
      const ok = await confirmToast(t('confirmDeleteTrader', language))
      if (!ok) return
    }

    try {
      await api.deleteTrader(traderId)
      toast.success(t('aiTradersToast.deleted', language))

      await mutateTraders()
    } catch (error) {
      console.error('Failed to delete trader:', error)
      const contractErr = isStopContractError(error)
      if (contractErr?.code === 'RESPONSIBILITY_PENDING') {
        const detail =
          contractErr.blocking.length > 0
            ? ` (${contractErr.blocking.join(', ')})`
            : ''
        toast.error(`${contractErr.message}${detail}`)
        return
      }
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t('deleteTraderFailed', language)
      )
    }
  }

  const handleAfterStop = useCallback(async () => {
    await mutateTraders()
  }, [mutateTraders])

  const stopFlow = useStopTraderFlow({
    language,
    onAfterStop: handleAfterStop,
  })

  const handleToggleTrader = async (traderId: string, running: boolean) => {
    if (running) {
      const targetTrader = traders?.find((tr) => tr.trader_id === traderId)
      await stopFlow.requestStop(
        traderId,
        targetTrader?.trader_name ?? traderId
      )
      return
    }
    if (pendingTraderToggles.current.has(traderId)) return
    pendingTraderToggles.current.add(traderId)
    setTogglingTraderIds(new Set(pendingTraderToggles.current))

    try {
      const context = await api.getStartContext(traderId, false, 'start')
      if (
        context &&
        (context.decisions_required || context.positions.length > 0)
      ) {
        const targetTrader = traders?.find((tr) => tr.trader_id === traderId)
        setHandoverState({
          traderId,
          traderName: targetTrader?.trader_name ?? traderId,
          context,
        })
        return
      }
      const started = await api.startTrader(traderId)
      if (started.warnings && started.warnings.length > 0) {
        toast.warning(started.warnings.join('；'))
      } else {
        toast.success(t('aiTradersToast.started', language))
      }

      await mutateTraders()
    } catch (error) {
      console.error('Failed to toggle trader:', error)
      const message =
        error instanceof Error && error.message
          ? error.message
          : t('operationFailed', language)
      toast.error(message)
    } finally {
      pendingTraderToggles.current.delete(traderId)
      setTogglingTraderIds(new Set(pendingTraderToggles.current))
    }
  }

  const handleConfirmHandover = async (
    request: StartConfirmRequest,
    reviewedContext: StartContextResponse
  ) => {
    if (!handoverState) return
    const started = await api.startTrader(handoverState.traderId, request)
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
    await mutateTraders()
  }

  const handleModelClick = (modelId: string) => {
    setEditingModel(modelId)
    setModelSaveError(null)
    setShowModelModal(true)
  }

  const handleExchangeClick = (exchangeId: string) => {
    setEditingExchange(exchangeId)
    setShowExchangeModal(true)
  }

  const handleDeleteConfig = async <T extends { id: string }>(config: {
    id: string
    type: 'model' | 'exchange'
    checkInUse: (id: string) => boolean
    getUsingTraders: (id: string) => any[]
    cannotDeleteKey: string
    confirmDeleteKey: string
    allItems: T[] | undefined
    clearFields: (item: T) => T
    buildRequest: (items: T[]) => any
    updateApi: (request: any) => Promise<unknown>
    refreshApi: () => Promise<T[]>
    setItems: (items: T[]) => void
    closeModal: () => void
    errorKey: string
  }) => {
    if (config.checkInUse(config.id)) {
      const usingTraders = config.getUsingTraders(config.id)
      const traderNames = usingTraders.map((tr) => tr.trader_name).join(', ')
      toast.error(
        `${t(config.cannotDeleteKey, language)} · ${t('tradersUsing', language)}: ${traderNames} · ${t('pleaseDeleteTradersFirst', language)}`
      )
      return
    }

    {
      const ok = await confirmToast(t(config.confirmDeleteKey, language))
      if (!ok) return
    }

    try {
      const updatedItems =
        config.allItems?.map((item) =>
          item.id === config.id ? config.clearFields(item) : item
        ) || []

      const request = config.buildRequest(updatedItems)
      await config.updateApi(request)
      toast.success(t('aiTradersToast.configUpdated', language))

      const refreshedItems = await config.refreshApi()
      config.setItems(refreshedItems)

      config.closeModal()
    } catch (error) {
      console.error(`Failed to delete ${config.type} config:`, error)
      toast.error(t(config.errorKey, language))
    }
  }

  const handleDeleteModelConfig = async (modelId: string) => {
    await handleDeleteConfig({
      id: modelId,
      type: 'model',
      checkInUse: isModelUsedByAnyTrader,
      getUsingTraders: getTradersUsingModel,
      cannotDeleteKey: 'cannotDeleteModelInUse',
      confirmDeleteKey: 'confirmDeleteModel',
      allItems: allModels,
      clearFields: (m) => ({
        ...m,
        apiKey: '',
        customApiUrl: '',
        customModelName: '',
        enabled: false,
      }),
      buildRequest: (models) => buildModelConfigPayload(models),
      updateApi: api.updateModelConfigs,
      refreshApi: api.getModelConfigs,
      setItems: (items) => {
        setAllModels([...items])
      },
      closeModal: () => {
        setShowModelModal(false)
        setEditingModel(null)
      },
      errorKey: 'deleteConfigFailed',
    })
  }

  const handleSaveModelConfig = async (
    modelId: string,
    apiKey: string,
    customApiUrl?: string,
    customModelName?: string,
    reasoningEffort?: ReasoningEffort,
    contextWindow?: number,
    maxOutputTokens?: number,
    apiProtocol?: APIProtocol
  ) => {
    setModelSaveError(null)
    try {
      const existingModel = allModels?.find((m) => m.id === modelId)
      let updatedModels

      const modelToUpdate =
        existingModel || supportedModels?.find((m) => m.id === modelId)
      if (!modelToUpdate) {
        toast.error(t('modelNotExist', language))
        return
      }

      if (existingModel) {
        updatedModels =
          allModels?.map((m) =>
            m.id === modelId
              ? {
                  ...m,
                  apiKey,
                  customApiUrl: customApiUrl || '',
                  customModelName: customModelName || '',
                  reasoningEffort:
                    reasoningEffort || m.reasoningEffort || 'low',
                  contextWindow: contextWindow ?? m.contextWindow,
                  maxOutputTokens: maxOutputTokens ?? m.maxOutputTokens,
                  api_protocol: apiProtocol ?? m.api_protocol,
                  enabled: true,
                }
              : m
          ) || []
      } else {
        const newModel = {
          ...modelToUpdate,
          apiKey,
          customApiUrl: customApiUrl || '',
          customModelName: customModelName || '',
          reasoningEffort: reasoningEffort || 'low',
          contextWindow: contextWindow ?? modelToUpdate.contextWindow,
          maxOutputTokens: maxOutputTokens ?? modelToUpdate.maxOutputTokens,
          api_protocol: apiProtocol,
          enabled: true,
        }
        updatedModels = [...(allModels || []), newModel]
      }

      const request = buildModelConfigPayload(updatedModels)

      await api.updateModelConfigs(request)
      toast.success(t('aiTradersToast.modelConfigUpdated', language))

      const refreshedModels = await api.getModelConfigs()
      setAllModels(refreshedModels)

      setModelSaveError(null)
      setShowModelModal(false)
      setEditingModel(null)
    } catch (error) {
      console.error('Failed to save model config:', error)
      toast.error(describeModelConfigError(error, language))
      setModelSaveError({ error, kind: 'save' })
    }
  }

  const handleDeleteExchangeConfig = async (exchangeId: string) => {
    if (isExchangeUsedByAnyTrader(exchangeId)) {
      const tradersUsing = getTradersUsingExchange(exchangeId)
      toast.error(
        `${t('cannotDeleteExchangeInUse', language)}: ${tradersUsing.map((tr) => tr.trader_name).filter(Boolean).join(', ') || t('modelCapability.affectedGeneric', language)}`
      )
      return
    }

    const ok = await confirmToast(t('confirmDeleteExchange', language))
    if (!ok) return

    try {
      await api.deleteExchange(exchangeId)
      toast.success(t('aiTradersToast.exchangeDeleted', language))

      const refreshedExchanges = await api.getExchangeConfigs()
      setAllExchanges(refreshedExchanges)

      setShowExchangeModal(false)
      setEditingExchange(null)
    } catch (error) {
      console.error('Failed to delete exchange config:', error)
      const contractErr = isStopContractError(error)
      if (contractErr?.code === 'RESPONSIBILITY_PENDING') {
        const detail =
          contractErr.blocking.length > 0
            ? ` (${contractErr.blocking.join(', ')})`
            : ''
        toast.error(`${contractErr.message}${detail}`)
        return
      }
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t('deleteExchangeConfigFailed', language)
      )
    }
  }

  const handleSaveExchangeConfig = async (
    exchangeId: string | null,
    exchangeType: string,
    accountName: string,
    apiKey: string,
    secretKey?: string,
    passphrase?: string,
    testnet?: boolean,
    asterUser?: string,
    asterSigner?: string,
    asterPrivateKey?: string,
    lighterWalletAddr?: string,
    lighterPrivateKey?: string,
    lighterApiKeyPrivateKey?: string,
    lighterApiKeyIndex?: number
  ) => {
    try {
      if (exchangeId) {
        const existingExchange = allExchanges?.find((e) => e.id === exchangeId)
        if (!existingExchange) {
          toast.error(t('exchangeNotExist', language))
          return
        }

        const request = {
          exchanges: {
            [exchangeId]: {
              enabled: true,
              api_key: apiKey || '',
              secret_key: secretKey || '',
              passphrase: passphrase || '',
              testnet: testnet || false,
              aster_user: asterUser || '',
              aster_signer: asterSigner || '',
              aster_private_key: asterPrivateKey || '',
              lighter_wallet_addr: lighterWalletAddr || '',
              lighter_private_key: lighterPrivateKey || '',
              lighter_api_key_private_key: lighterApiKeyPrivateKey || '',
              lighter_api_key_index: lighterApiKeyIndex || 0,
            },
          },
        }

        await api.updateExchangeConfigsEncrypted(request)
        toast.success(t('aiTradersToast.exchangeConfigUpdated', language))
      } else {
        const createRequest = {
          exchange_type: exchangeType,
          account_name: accountName,
          enabled: true,
          api_key: apiKey || '',
          secret_key: secretKey || '',
          passphrase: passphrase || '',
          testnet: testnet || false,
          aster_user: asterUser || '',
          aster_signer: asterSigner || '',
          aster_private_key: asterPrivateKey || '',
          lighter_wallet_addr: lighterWalletAddr || '',
          lighter_private_key: lighterPrivateKey || '',
          lighter_api_key_private_key: lighterApiKeyPrivateKey || '',
          lighter_api_key_index: lighterApiKeyIndex || 0,
        }

        await api.createExchangeEncrypted(createRequest)
        toast.success(t('aiTradersToast.exchangeCreated', language))
      }

      const refreshedExchanges = await api.getExchangeConfigs()
      setAllExchanges(refreshedExchanges)

      setShowExchangeModal(false)
      setEditingExchange(null)
    } catch (error) {
      console.error('Failed to save exchange config:', error)
      toast.error(t('saveConfigFailed', language))
    }
  }

  const handleAddModel = () => {
    setEditingModel(null)
    setModelSaveError(null)
    setShowModelModal(true)
  }

  const handleAddExchange = () => {
    setEditingExchange(null)
    setShowExchangeModal(true)
  }

  const handleRefresh = () => {
    loadConfigs().catch((error) => {
      console.error('Failed to refresh configs:', error)
    })
    void mutateTraders()
  }

  const runningCount = (traders || []).filter((tr) => isTraderActive(tr)).length
  const tradersStatus = isTradersLoading
    ? t('tradersWorkbench.checkingTraders', language)
    : runningCount === 0
      ? t('tradersWorkbench.noTraderRunning', language)
      : runningCount === 1
        ? t('tradersWorkbench.oneTraderRunning', language)
        : t('tradersWorkbench.tradersRunning', language, {
            count: runningCount,
          })

  return (
    <div className="traders-workbench bg-background px-4 pb-12 pt-6 text-foreground sm:px-8">
      <header className="mx-auto mb-5 max-w-[1600px]">
        <h1 className="text-xl font-semibold text-foreground">{t('tradersWorkbench.title', language)}</h1>
      </header>
      <div className="mx-auto max-w-[1600px]">
        {stopFlow.pendingOps.length > 0 ? (
          <div className="mb-3">
            <PendingStopBanner
              items={stopFlow.pendingOps}
              language={language}
              onCheckNow={stopFlow.checkPendingNow}
              onDismiss={stopFlow.dismissPending}
            />
          </div>
        ) : null}
        <ConfigStatusGrid
          configuredModels={configuredModels}
          configuredExchanges={configuredExchanges}
          exchangeAccountStates={exchangeAccountStates}
          isExchangeAccountStatesLoading={isExchangeAccountStatesLoading}
          visibleExchangeAddresses={visibleExchangeAddresses}
          copiedId={copiedId}
          language={language}
          isModelInUse={isModelInUse}
          getModelUsageInfo={getModelUsageInfo}
          isExchangeInUse={isExchangeInUse}
          getExchangeUsageInfo={getExchangeUsageInfo}
          onModelClick={handleModelClick}
          onExchangeClick={handleExchangeClick}
          onToggleExchangeAddress={toggleExchangeAddressVisibility}
          onCopyAddress={handleCopyAddress}
          onAddModel={handleAddModel}
          onAddExchange={handleAddExchange}
        />
        <div className="mb-4 mt-5 flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-base font-semibold text-foreground">{t('tradersWorkbench.yourTraders', language)}</h2>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setShowTelegramModal(true)}
            >
              <MessageCircle size={14} />{' '}
              {t('tradersWorkbench.telegram', language)}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={isExchangeAccountStatesLoading}
              onClick={handleRefresh}
            >
              <RefreshCw size={14} />{' '}
              {isExchangeAccountStatesLoading
                ? t('tradersWorkbench.refreshing', language)
                : t('tradersWorkbench.refresh', language)}
            </Button>
          </div>
        </div>

        {traders?.some((trader) => strategyHints.has(trader.trader_id)) && (
          <div className="mb-3 rounded-lg border border-border bg-card px-4 py-3 text-card-foreground">
            {traders
              .filter((trader) => strategyHints.has(trader.trader_id))
              .map((trader) => {
                const hint = strategyHints.get(trader.trader_id)!
                return (
                  <StrategyVersionHint
                    key={trader.trader_id}
                    version={hint.version}
                    affected={hint.affected}
                    language={language}
                  />
                )
              })}
          </div>
        )}

        {/* Traders List */}
        <TradersList
          traders={traders}
          isLoading={isTradersLoading}
          allExchanges={allExchanges}
          configuredModelsCount={configuredModels.length}
          configuredExchangesCount={configuredExchanges.length}
          status={tradersStatus}
          summary={t('tradersWorkbench.connectionsSummary', language, {
            models: configuredModels.length,
            exchanges: configuredExchanges.length,
          })}
          action={
            <Button
              type="button"
              onClick={() => setShowCreateModal(true)}
              disabled={
                configuredModels.length === 0 ||
                configuredExchanges.length === 0
              }
            >
              <Plus size={14} /> {t('createTrader', language)}
            </Button>
          }
          visibleTraderAddresses={visibleTraderAddresses}
          copiedId={copiedId}
          togglingTraderIds={togglingTraderIds}
          language={language}
          onTraderSelect={onTraderSelect}
          onNavigate={(path) => navigate(path)}
          onEditTrader={handleEditTrader}
          onToggleTrader={handleToggleTrader}
          onDeleteTrader={handleDeleteTrader}
          onToggleTraderAddress={toggleTraderAddressVisibility}
          onCopyAddress={handleCopyAddress}
        />
      </div>

      {/* Create Trader Modal */}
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

      {/* Edit Trader Modal */}
      {showEditModal && editingTrader && (
        <TraderConfigModal
          // 换交易员时强制重新挂载，避免同 ID 缺字段或复用实例时沿用上一个表单
          key={editingTrader.trader_id}
          isOpen={showEditModal}
          isEditMode={true}
          traderData={editingTrader}
          availableModels={enabledModels}
          availableExchanges={enabledExchanges}
          onSave={handleSaveEditTrader}
          onClose={() => {
            setShowEditModal(false)
            setEditingTrader(null)
          }}
        />
      )}

      {/* Model Configuration Modal */}
      {showModelModal && (
        <ModelConfigModal
          allModels={supportedModels}
          configuredModels={allModels}
          editingModelId={editingModel}
          onSave={handleSaveModelConfig}
          onDelete={handleDeleteModelConfig}
          onClose={() => {
            setModelSaveError(null)
            setShowModelModal(false)
            setEditingModel(null)
          }}
          language={language}
          serverError={modelSaveError}
        />
      )}

      {/* Exchange Configuration Modal */}
      {showExchangeModal && (
        <ExchangeConfigModal
          allExchanges={allExchanges}
          editingExchangeId={editingExchange}
          onSave={handleSaveExchangeConfig}
          onDelete={handleDeleteExchangeConfig}
          onClose={() => {
            setShowExchangeModal(false)
            setEditingExchange(null)
          }}
          language={language}
        />
      )}

      {/* Telegram Bot Modal */}
      {showTelegramModal && (
        <TelegramConfigModal
          onClose={() => setShowTelegramModal(false)}
          language={language}
        />
      )}

      {handoverState && (
        <StartHandoverModal
          isOpen={true}
          traderName={handoverState.traderName}
          context={handoverState.context}
          language={language}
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
