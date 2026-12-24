import { useState, useEffect, useRef } from 'react'
import type {
  AIModel,
  Exchange,
  CreateTraderRequest,
  Strategy,
  TraderConfigData,
} from '../../types'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import {
  Pencil,
  Plus,
  X as IconX,
  Sparkles,
  ExternalLink,
  UserPlus,
  Eye,
  LockKeyhole,
} from 'lucide-react'
import { httpClient } from '../../lib/httpClient'
import { NofxSelect } from '../ui/select'
import { parseInitialBalance } from './traderUpdateRequest'
import {
  MAX_SCAN_INTERVAL_MINUTES,
  MIN_SCAN_INTERVAL_MINUTES,
  normalizeScanIntervalMinutes,
  scanTimeframeForMinutes,
} from './scanCadence'

// 提取下划线后面的名称部分
function getShortName(fullName: string): string {
  const parts = fullName.split('_')
  return parts.length > 1 ? parts[parts.length - 1] : fullName
}

function getStrategyAIConfig(strategy: Strategy) {
  return (
    strategy.config.ai_config ||
    (strategy.config.coin_source && strategy.config.risk_control
      ? {
          coin_source: strategy.config.coin_source,
          risk_control: strategy.config.risk_control,
        }
      : null)
  )
}

function strategyTimestamp(strategy: Strategy): number {
  const raw = strategy.updated_at || strategy.created_at
  if (!raw) return Number.NEGATIVE_INFINITY
  const parsed = Date.parse(raw)
  return Number.isNaN(parsed) ? Number.NEGATIVE_INFINITY : parsed
}

function pickDefaultCreateStrategy(
  strategies: Strategy[]
): Strategy | undefined {
  const userStrategies = strategies.filter((s) => !s.is_default)
  if (userStrategies.length > 0) {
    let latest = userStrategies[0]
    let latestTime = strategyTimestamp(latest)
    for (let i = 1; i < userStrategies.length; i++) {
      const candidate = userStrategies[i]
      const candidateTime = strategyTimestamp(candidate)
      if (candidateTime > latestTime) {
        latest = candidate
        latestTime = candidateTime
      }
    }
    return latest
  }
  return strategies.find((s) => s.is_default) || strategies[0]
}

// 交易所注册链接配置：仅 Gate 保留推荐位（D4），其余为官方注册页
const EXCHANGE_REGISTRATION_LINKS: Record<
  string,
  { url: string; hasReferral?: boolean }
> = {
  binance: { url: 'https://www.binance.com/join' },
  okx: { url: 'https://www.okx.com/join' },
  bybit: { url: 'https://www.bybit.com/register' },
  aster: { url: 'https://www.asterdex.com' },
  lighter: { url: 'https://app.lighter.xyz' },
}
// 表单内部状态类型
interface FormState {
  trader_id?: string
  trader_name: string
  ai_model: string
  exchange_id: string
  strategy_id: string
  is_cross_margin: boolean
  show_in_competition: boolean
  scan_interval_minutes: number
  // 初始余额按输入的原文保存，输入过程中不被强制改写；保存时再解析
  initial_balance: string
}

interface TraderConfigModalProps {
  isOpen: boolean
  onClose: () => void
  traderData?: TraderConfigData | null
  isEditMode?: boolean
  availableModels?: AIModel[]
  availableExchanges?: Exchange[]
  onSave?: (data: CreateTraderRequest) => Promise<void>
}

// formStateFromTrader 用配置接口的返回值初始化表单。存量/旧接口可能缺字段：
// 竞技场的默认值与后端一致为 true，扫描间隔默认 3 分钟。
function formStateFromTrader(traderData: TraderConfigData): FormState {
  return {
    ...traderData,
    strategy_id: traderData.strategy_id || '',
    show_in_competition: traderData.show_in_competition ?? true,
    scan_interval_minutes: normalizeScanIntervalMinutes(
      traderData.scan_interval_minutes
    ),
    initial_balance: String(traderData.initial_balance ?? ''),
  }
}

function createFormState(models: AIModel[], exchanges: Exchange[]): FormState {
  return {
    trader_name: '',
    ai_model: models[0]?.id || '',
    exchange_id: exchanges[0]?.id || '',
    strategy_id: '',
    is_cross_margin: true,
    show_in_competition: true,
    scan_interval_minutes: MIN_SCAN_INTERVAL_MINUTES,
    initial_balance: '',
  }
}

export function TraderConfigModal({
  isOpen,
  onClose,
  traderData,
  isEditMode = false,
  availableModels = [],
  availableExchanges = [],
  onSave,
}: TraderConfigModalProps) {
  const { language } = useLanguage()
  const isReadOnly = isEditMode && Boolean(traderData?.is_running)
  // 首屏就按真实配置初始化，避免隐藏中的交易员先闪一下“显示”再被 effect 改成“隐藏”。
  const [formData, setFormData] = useState<FormState>(() =>
    traderData
      ? formStateFromTrader(traderData)
      : createFormState(availableModels, availableExchanges)
  )
  const [isSaving, setIsSaving] = useState(false)
  const [strategies, setStrategies] = useState<Strategy[]>([])
  // 已用哪个 trader 初始化过表单；首屏由 useState 初始化器完成，effect 只处理切换/重开。
  const initializedTraderID = useRef<string | null>(
    traderData?.trader_id ?? null
  )
  // 用户是否亲手选过策略（包括“手动配置”的空选项）。空值与“还没选”必须区分，
  // 否则策略列表请求返回时会把用户明确选择的空策略覆盖成默认策略。
  const strategyTouched = useRef(false)

  // 获取用户的策略列表
  useEffect(() => {
    const fetchStrategies = async () => {
      try {
        const result = await httpClient.get<{ strategies: Strategy[] }>(
          '/api/strategies'
        )
        if (result.success && result.data?.strategies) {
          const strategyList = result.data.strategies
          setStrategies(strategyList)
          // 创建模式没有选策略时默认选中最近更新/创建的用户策略，无则回退系统内置模板。
          // 用函数式更新并检查当前值：请求返回前用户已经手动选过策略（包括空选项）时，不能覆盖用户的选择。
          if (!isEditMode) {
            setFormData((prev) => {
              if (strategyTouched.current || prev.strategy_id) return prev
              const fallbackStrategy = pickDefaultCreateStrategy(strategyList)
              return fallbackStrategy
                ? { ...prev, strategy_id: fallbackStrategy.id }
                : prev
            })
          }
        }
      } catch (error) {
        console.error('Failed to fetch strategies:', error)
      }
    }
    if (isOpen) {
      fetchStrategies()
    }
  }, [isOpen, isEditMode])

  // 关闭时清空初始化标记：再次打开（即使 trader_id 相同）要按最新配置重建表单。
  useEffect(() => {
    if (isOpen) return
    initializedTraderID.current = null
    strategyTouched.current = false
  }, [isOpen])

  // 只在打开弹窗或切换到另一个 trader 时重建表单。父页面每 5 秒轮询 trader 列表并重新
  // filter 出 availableModels / availableExchanges，如果把选项数组或 traderData 对象本身列为
  // 依赖，轮询会把用户还没保存的编辑（包括竞技场开关、扫描间隔）重置成服务端旧值。
  const editingTraderID = traderData?.trader_id ?? ''
  useEffect(() => {
    if (!isOpen || !traderData) return
    const nextTraderID = traderData.trader_id ?? null
    if (initializedTraderID.current === nextTraderID) return
    initializedTraderID.current = nextTraderID
    setFormData(formStateFromTrader(traderData))
  }, [isOpen, isEditMode, editingTraderID])

  // 创建模式下选项可能在弹窗打开后才加载：只填充仍然空着的选择，不覆盖用户已选的值。
  useEffect(() => {
    if (!isOpen || isEditMode) return
    setFormData((prev) => {
      const aiModel = prev.ai_model || availableModels[0]?.id || ''
      const exchangeID = prev.exchange_id || availableExchanges[0]?.id || ''
      if (aiModel === prev.ai_model && exchangeID === prev.exchange_id) {
        return prev
      }
      return { ...prev, ai_model: aiModel, exchange_id: exchangeID }
    })
  }, [isOpen, isEditMode, availableModels, availableExchanges])

  if (!isOpen) return null

  const handleInputChange = (field: keyof FormState, value: any) => {
    if (isReadOnly) return
    setFormData((prev) => ({ ...prev, [field]: value }))
  }

  const handleExchangeChange = (exchangeId: string) => {
    if (isReadOnly) return
    setFormData((prev) => ({ ...prev, exchange_id: exchangeId }))
  }

  // 初始余额只在编辑时可改：为空、不是十进制数字或不大于 0 都不能保存
  const parsedInitialBalance = parseInitialBalance(formData.initial_balance)
  const initialBalanceValid = parsedInitialBalance !== null
  // 用户没有改过初始余额时不发送这个字段。后端把「正值」当作明确给出，
  // 换绑交易所时要靠「没有给出」把旧账户的初始余额重置掉
  const initialBalanceChanged =
    isEditMode &&
    parsedInitialBalance !== null &&
    parsedInitialBalance !== traderData?.initial_balance

  const handleSave = async () => {
    if (isReadOnly) return
    if (!onSave) return
    // 保存按钮已按同样的条件禁用；这里再拦一次，别的入口触发保存时也绕不过校验
    if (isEditMode && !initialBalanceValid) return

    setIsSaving(true)
    try {
      const saveData: CreateTraderRequest = {
        name: formData.trader_name,
        ai_model_id: formData.ai_model,
        exchange_id: formData.exchange_id,
        strategy_id: formData.strategy_id,
        is_cross_margin: formData.is_cross_margin,
        // 显式归一成布尔值：undefined 会在 JSON.stringify 时被丢掉，后端只能保持旧值
        show_in_competition: formData.show_in_competition !== false,
        scan_interval_minutes: formData.scan_interval_minutes,
      }
      if (initialBalanceChanged) {
        saveData.initial_balance = parsedInitialBalance
      }

      await onSave(saveData)
    } catch (error) {
      console.error(t('saveFailed', language) + ':', error)
    } finally {
      setIsSaving(false)
    }
  }

  const selectedStrategy = strategies.find((s) => s.id === formData.strategy_id)
  // 扫描节奏由扫描间隔决定；只有间隔正好等于某个 K 线周期时才对收线对齐。
  // 主周期只用于分析取数，不再决定多久决策一次（2026-11-27 修订 D17）。
  // 网格策略的循环带着突破/回撤/日亏检查，后端固定封顶 5 分钟，这里显示实际生效的节奏。
  const isGridStrategy =
    selectedStrategy?.config.strategy_type === 'grid_trading'
  const normalizedScanMinutes = normalizeScanIntervalMinutes(
    formData.scan_interval_minutes
  )
  const effectiveScanMinutes = isGridStrategy
    ? Math.min(normalizedScanMinutes, 5)
    : normalizedScanMinutes
  const alignedScanTimeframe = scanTimeframeForMinutes(effectiveScanMinutes)

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 backdrop-blur-xs p-4 overflow-y-auto">
      <div
        className="bg-nofx-bg-lighter border border-nofx-gold/20 rounded-xl shadow-2xl max-w-2xl w-full my-8"
        style={{ maxHeight: 'calc(100vh - 4rem)' }}
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-center justify-between p-6 border-b border-nofx-gold/20 bg-nofx-bg-lighter sticky top-0 z-10 rounded-t-xl">
          <div className="flex items-center gap-3">
            <div className="w-10 h-10 rounded-lg bg-nofx-gold flex items-center justify-center text-white">
              {isReadOnly ? (
                <Eye className="w-5 h-5" />
              ) : isEditMode ? (
                <Pencil className="w-5 h-5" />
              ) : (
                <Plus className="w-5 h-5" />
              )}
            </div>
            <div>
              <h2 className="text-xl font-bold text-nofx-text">
                {isReadOnly
                  ? t('traderConfigView.traderConfig', language)
                  : isEditMode
                    ? t('editTrader', language)
                    : t('createTrader', language)}
              </h2>
              <p className="text-sm text-nofx-text-muted mt-1">
                {isReadOnly
                  ? t('traderConfigView.configInfo', language, {
                      name: formData.trader_name,
                    })
                  : isEditMode
                    ? t('editTraderConfig', language)
                    : t('selectStrategyAndConfigParams', language)}
              </p>
            </div>
          </div>
          <button
            onClick={onClose}
            className="w-8 h-8 rounded-lg text-nofx-text-muted hover:text-nofx-text hover:bg-nofx-bg-deeper transition-colors flex items-center justify-center"
          >
            <IconX className="w-4 h-4" />
          </button>
        </div>

        {/* Content */}
        <fieldset
          disabled={isReadOnly}
          className="m-0 min-w-0 border-0 p-6 space-y-6 overflow-y-auto"
          style={{ maxHeight: 'calc(100vh - 16rem)' }}
        >
          {isReadOnly && (
            <div
              role="status"
              className="flex items-start gap-2.5 rounded-sm border border-nofx-gold/25 bg-nofx-gold/10 px-3.5 py-3 text-sm text-nofx-text-main"
            >
              <LockKeyhole className="mt-0.5 h-4 w-4 shrink-0 text-nofx-gold" />
              <span>{t('traderConfigView.runningReadOnly', language)}</span>
            </div>
          )}

          {/* Basic Info */}
          <div className="bg-nofx-bg border border-nofx-gold/20 rounded-lg p-5">
            <h3 className="text-lg font-semibold text-nofx-text mb-5 flex items-center gap-2">
              <span className="text-nofx-gold">1</span>{' '}
              {t('basicConfig', language)}
            </h3>
            <div className="space-y-4">
              <div>
                <label className="text-sm text-nofx-text block mb-2">
                  {t('traderNameRequired', language)}
                </label>
                <input
                  type="text"
                  value={formData.trader_name}
                  onChange={(e) =>
                    handleInputChange('trader_name', e.target.value)
                  }
                  disabled={isReadOnly}
                  className="w-full px-3 py-2 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-sm text-nofx-text focus:border-nofx-gold focus:outline-hidden disabled:cursor-not-allowed disabled:opacity-70"
                  placeholder={t('enterTraderNamePlaceholder', language)}
                />
              </div>
              <div className="grid grid-cols-2 gap-4">
                <div>
                  <label className="text-sm text-nofx-text block mb-2">
                    {t('aiModelRequired', language)}
                  </label>
                  <NofxSelect
                    value={formData.ai_model}
                    onChange={(val) => handleInputChange('ai_model', val)}
                    disabled={isReadOnly}
                    className="w-full px-3 py-2 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-sm text-nofx-text"
                    options={availableModels.map((model) => ({
                      value: model.id,
                      label: getShortName(model.name || model.id).toUpperCase(),
                    }))}
                  />
                </div>
                <div>
                  <label className="text-sm text-nofx-text block mb-2">
                    {t('exchangeRequired', language)}
                  </label>
                  <NofxSelect
                    value={formData.exchange_id}
                    onChange={handleExchangeChange}
                    disabled={isReadOnly}
                    className="w-full px-3 py-2 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-sm text-nofx-text"
                    options={availableExchanges.map((exchange) => ({
                      value: exchange.id,
                      label:
                        getShortName(
                          exchange.name || exchange.exchange_type || exchange.id
                        ).toUpperCase() +
                        (exchange.account_name
                          ? ` - ${exchange.account_name}`
                          : ''),
                    }))}
                  />
                  {/* Exchange Registration Link */}
                  {formData.exchange_id &&
                    (() => {
                      // Find the selected exchange to get its type
                      const selectedExchange = availableExchanges.find(
                        (e) => e.id === formData.exchange_id
                      )
                      const exchangeType =
                        selectedExchange?.exchange_type?.toLowerCase() || ''
                      const regLink = EXCHANGE_REGISTRATION_LINKS[exchangeType]
                      if (!regLink) return null
                      return (
                        <a
                          href={regLink.url}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="mt-2 inline-flex items-center gap-1.5 text-xs text-nofx-text-muted hover:text-nofx-gold transition-colors"
                        >
                          <UserPlus className="w-3.5 h-3.5" />
                          <span>{t('noExchangeAccount', language)}</span>
                          {regLink.hasReferral && (
                            <span className="px-1.5 py-0.5 bg-nofx-gold/10 text-nofx-gold rounded-sm text-[10px]">
                              {t('discount', language)}
                            </span>
                          )}
                          <ExternalLink className="w-3 h-3" />
                        </a>
                      )
                    })()}
                </div>
              </div>
            </div>
          </div>

          {/* Strategy Selection */}
          <div className="bg-nofx-bg border border-nofx-gold/20 rounded-lg p-5">
            <h3 className="text-lg font-semibold text-nofx-text mb-5 flex items-center gap-2">
              <span className="text-nofx-gold">2</span>{' '}
              {t('selectTradingStrategy', language)}
              <Sparkles className="w-4 h-4 text-nofx-gold" />
            </h3>
            <div className="space-y-4">
              <div>
                <label className="text-sm text-nofx-text block mb-2">
                  {t('useStrategy', language)}
                </label>
                <NofxSelect
                  value={formData.strategy_id}
                  onChange={(val) => {
                    strategyTouched.current = true
                    handleInputChange('strategy_id', val)
                  }}
                  disabled={isReadOnly}
                  className="w-full px-3 py-2 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-sm text-nofx-text"
                  options={[
                    { value: '', label: t('noStrategyManual', language) },
                    ...strategies.map((strategy) => ({
                      value: strategy.id,
                      label:
                        strategy.name +
                        (strategy.is_default
                          ? t('strategyDefault', language)
                          : ''),
                    })),
                  ]}
                />
                {strategies.length === 0 && (
                  <p className="text-xs text-nofx-text-muted mt-2">
                    {t('noStrategyHint', language)}
                  </p>
                )}
              </div>

              {/* Strategy Preview */}
              {selectedStrategy && (
                <div className="mt-3 p-4 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-lg">
                  <div className="flex items-center gap-2 mb-2">
                    <span className="text-nofx-gold text-sm font-medium">
                      {t('strategyDetails', language)}
                    </span>
                    {selectedStrategy.is_default && (
                      <span className="px-2 py-0.5 bg-nofx-gold/10 text-nofx-gold text-xs rounded-sm">
                        {t('strategyStudio.default', language)}
                      </span>
                    )}
                  </div>
                  <p className="text-sm text-nofx-text-muted mb-2">
                    {selectedStrategy.description ||
                      (language === 'zh' ? '无描述' : 'No description')}
                  </p>
                  {selectedStrategy.config.strategy_type === 'grid_trading' &&
                  selectedStrategy.config.grid_config ? (
                    <div className="grid grid-cols-2 gap-2 text-xs text-nofx-text-muted">
                      <div>
                        {language === 'zh' ? '交易对' : 'Symbol'}:{' '}
                        {selectedStrategy.config.grid_config.symbol || '-'}
                      </div>
                      <div>
                        {language === 'zh' ? '网格数' : 'Grids'}:{' '}
                        {selectedStrategy.config.grid_config.grid_count}
                      </div>
                    </div>
                  ) : (
                    (() => {
                      const aiConfig = getStrategyAIConfig(selectedStrategy)
                      if (!aiConfig) return null
                      return (
                        <div className="grid grid-cols-2 gap-2 text-xs text-nofx-text-muted">
                          <div>
                            {t('coinSource', language)}:{' '}
                            {(aiConfig.coin_source.static_coins?.length || 0) >
                            0
                              ? language === 'zh'
                                ? `自选 ${aiConfig.coin_source.static_coins!.length} 个标的`
                                : `${aiConfig.coin_source.static_coins!.length} selected symbols`
                              : language === 'zh'
                                ? '自选标的'
                                : 'Selected symbols'}
                          </div>
                          <div>
                            {t('marginLimit', language)}:{' '}
                            {(
                              (aiConfig.risk_control?.max_margin_usage || 0.9) *
                              100
                            ).toFixed(0)}
                            %
                          </div>
                        </div>
                      )
                    })()
                  )}
                </div>
              )}
            </div>
          </div>

          {/* Trading Parameters */}
          <div className="bg-nofx-bg border border-nofx-gold/20 rounded-lg p-5">
            <h3 className="text-lg font-semibold text-nofx-text mb-5 flex items-center gap-2">
              <span className="text-nofx-gold">3</span>{' '}
              {t('tradingParams', language)}
            </h3>
            <div className="space-y-4">
              <div className="grid grid-cols-2 gap-4">
                <div>
                  <label className="text-sm text-nofx-text block mb-2">
                    {t('marginMode', language)}
                  </label>
                  <div className="flex gap-2">
                    <button
                      type="button"
                      onClick={() => handleInputChange('is_cross_margin', true)}
                      disabled={isReadOnly}
                      className={`flex-1 px-3 py-2 rounded text-sm disabled:cursor-not-allowed disabled:opacity-70 ${
                        formData.is_cross_margin
                          ? 'bg-nofx-gold text-white'
                          : 'bg-nofx-bg-lighter text-nofx-text-muted border border-nofx-gold/20'
                      }`}
                    >
                      {t('crossMargin', language)}
                    </button>
                    <button
                      type="button"
                      onClick={() =>
                        handleInputChange('is_cross_margin', false)
                      }
                      disabled={isReadOnly}
                      className={`flex-1 px-3 py-2 rounded text-sm disabled:cursor-not-allowed disabled:opacity-70 ${
                        !formData.is_cross_margin
                          ? 'bg-nofx-gold text-white'
                          : 'bg-nofx-bg-lighter text-nofx-text-muted border border-nofx-gold/20'
                      }`}
                    >
                      {t('isolatedMargin', language)}
                    </button>
                  </div>
                </div>
                <div>
                  <label
                    htmlFor="trader-scan-interval"
                    className="text-sm text-nofx-text block mb-2"
                  >
                    {t('aiScanInterval', language)}
                  </label>
                  <input
                    id="trader-scan-interval"
                    type="number"
                    value={formData.scan_interval_minutes}
                    onChange={(e) => {
                      handleInputChange(
                        'scan_interval_minutes',
                        normalizeScanIntervalMinutes(Number(e.target.value))
                      )
                    }}
                    disabled={isReadOnly}
                    className="w-full px-3 py-2 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-sm text-nofx-text focus:border-nofx-gold focus:outline-hidden disabled:cursor-not-allowed disabled:opacity-70"
                    min={MIN_SCAN_INTERVAL_MINUTES}
                    max={MAX_SCAN_INTERVAL_MINUTES}
                    step="1"
                  />
                  <p className="text-xs text-nofx-text-muted mt-1">
                    {t('scanIntervalRecommend', language)}
                  </p>
                  {alignedScanTimeframe ? (
                    <p
                      className="text-xs text-nofx-gold mt-1"
                      data-testid="trader-scan-cadence"
                    >
                      {t('scanCadence', language, {
                        timeframe: alignedScanTimeframe,
                      })}
                    </p>
                  ) : (
                    <p
                      className="text-xs text-nofx-text-muted mt-1"
                      data-testid="trader-scan-cadence"
                    >
                      {t('scanCadenceUnaligned', language, {
                        minutes: effectiveScanMinutes,
                      })}
                    </p>
                  )}
                  {isGridStrategy && normalizedScanMinutes > 5 && (
                    <p className="text-xs text-amber-700 mt-1">
                      {t('scanCadenceGridCap', language)}
                    </p>
                  )}
                </div>
              </div>

              {/* Competition visibility */}
              <div>
                <label
                  id="trader-competition-display-label"
                  className="text-sm text-nofx-text block mb-2"
                >
                  {t('competitionDisplay', language)}
                </label>
                <div
                  role="group"
                  aria-labelledby="trader-competition-display-label"
                  className="flex gap-2"
                >
                  <button
                    type="button"
                    aria-pressed={formData.show_in_competition}
                    onClick={() =>
                      handleInputChange('show_in_competition', true)
                    }
                    disabled={isReadOnly}
                    className={`flex-1 px-3 py-2 rounded text-sm disabled:cursor-not-allowed disabled:opacity-70 ${
                      formData.show_in_competition
                        ? 'bg-nofx-gold text-white'
                        : 'bg-nofx-bg-lighter text-nofx-text-muted border border-nofx-gold/20'
                    }`}
                  >
                    {t('show', language)}
                  </button>
                  <button
                    type="button"
                    aria-pressed={!formData.show_in_competition}
                    onClick={() =>
                      handleInputChange('show_in_competition', false)
                    }
                    disabled={isReadOnly}
                    className={`flex-1 px-3 py-2 rounded text-sm disabled:cursor-not-allowed disabled:opacity-70 ${
                      !formData.show_in_competition
                        ? 'bg-nofx-gold text-white'
                        : 'bg-nofx-bg-lighter text-nofx-text-muted border border-nofx-gold/20'
                    }`}
                  >
                    {t('hide', language)}
                  </button>
                </div>
                <p className="text-xs text-nofx-text-muted mt-1">
                  {t('hiddenInCompetition', language)}
                </p>
              </div>

              {/* 初始余额：创建时由后端取交易所账户的当前本金（只提示）；编辑时可改，必须大于 0 */}
              {isEditMode ? (
                <div>
                  <label
                    htmlFor="trader-initial-balance"
                    className="text-sm text-nofx-text block mb-2"
                  >
                    {t('initialBalanceLabel', language)}
                  </label>
                  <input
                    id="trader-initial-balance"
                    type="number"
                    value={formData.initial_balance}
                    onChange={(e) =>
                      handleInputChange('initial_balance', e.target.value)
                    }
                    disabled={isReadOnly}
                    className="w-full px-3 py-2 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-sm text-nofx-text focus:border-nofx-gold focus:outline-hidden disabled:cursor-not-allowed disabled:opacity-70"
                    min="0.01"
                    step="0.01"
                    aria-invalid={!initialBalanceValid}
                    aria-describedby={
                      initialBalanceValid
                        ? 'trader-initial-balance-hint'
                        : 'trader-initial-balance-hint trader-initial-balance-error'
                    }
                  />
                  <p
                    id="trader-initial-balance-hint"
                    className="text-xs text-nofx-text-muted mt-1"
                  >
                    {t('balanceUpdateHint', language)}
                  </p>
                  {!initialBalanceValid && (
                    <p
                      id="trader-initial-balance-error"
                      className="text-xs text-nofx-danger mt-1"
                      role="alert"
                    >
                      {t('initialBalanceInvalid', language)}
                    </p>
                  )}
                </div>
              ) : (
                <div className="p-3 bg-nofx-bg-lighter border border-nofx-gold/20 rounded-sm flex items-center gap-2">
                  <svg
                    xmlns="http://www.w3.org/2000/svg"
                    className="w-4 h-4 text-nofx-gold"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  >
                    <circle cx="12" cy="12" r="10" />
                    <line x1="12" x2="12" y1="8" y2="12" />
                    <line x1="12" x2="12.01" y1="16" y2="16" />
                  </svg>
                  <span className="text-sm text-nofx-text-muted">
                    {t('autoFetchBalanceInfo', language)}
                  </span>
                </div>
              )}
            </div>
          </div>
        </fieldset>

        {/* Footer */}
        <div className="flex justify-end gap-3 p-6 border-t border-nofx-gold/20 bg-nofx-bg-lighter sticky bottom-0 z-10 rounded-b-xl">
          {isReadOnly ? (
            <button
              onClick={onClose}
              className="px-6 py-3 bg-nofx-bg-deeper text-nofx-text rounded-lg hover:bg-nofx-bg transition-all duration-200 border border-nofx-gold/20"
            >
              {t('traderConfigView.close', language)}
            </button>
          ) : (
            <>
              <button
                onClick={onClose}
                className="px-6 py-3 bg-nofx-bg-deeper text-nofx-text rounded-lg hover:bg-nofx-bg transition-all duration-200 border border-nofx-gold/20"
              >
                {t('cancel', language)}
              </button>
              {onSave && (
                <button
                  onClick={handleSave}
                  disabled={
                    isSaving ||
                    !formData.trader_name ||
                    !formData.ai_model ||
                    !formData.exchange_id ||
                    (isEditMode && !initialBalanceValid)
                  }
                  className="px-8 py-3 bg-nofx-gold text-white rounded-lg hover:bg-nofx-gold/90 transition-all duration-200 disabled:bg-nofx-bg-deeper disabled:text-nofx-text-muted disabled:cursor-not-allowed font-medium shadow-lg"
                >
                  {isSaving
                    ? t('saving', language)
                    : isEditMode
                      ? t('editTrader', language)
                      : t('createTraderButton', language)}
                </button>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  )
}
