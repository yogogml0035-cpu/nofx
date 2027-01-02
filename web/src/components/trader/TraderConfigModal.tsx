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
import { isTraderActive } from '../../lib/api/traders'
import {
  Combobox,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { parseInitialBalance } from './traderUpdateRequest'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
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
  return strategy.config.ai_config || null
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

function formStateFromTrader(traderData: TraderConfigData): FormState {
  return {
    ...traderData,
    strategy_id: traderData.strategy_id || '',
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
  const isReadOnly = isEditMode && isTraderActive(traderData ?? undefined)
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
    <Dialog open={isOpen} onOpenChange={(open) => { if (!open) onClose() }}>
      <DialogContent
          ref={(node) => { const b = node ? Array.from(node.children).find((el) => el.tagName === "BUTTON" && el.classList.contains("absolute")) : undefined; if (b) (b as HTMLElement).style.display = "none" }}
          className="max-h-[85vh] w-[calc(100vw-2rem)] max-w-2xl gap-0 overflow-y-auto p-0">
        <DialogHeader className="flex-row items-center justify-between space-y-0 border-b border-border px-4 py-3 text-left sm:px-6 sm:py-4">
          <div className="flex min-w-0 items-center gap-3">
            <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary text-primary-foreground">
              {isReadOnly ? <Eye className="h-4 w-4" /> : isEditMode ? <Pencil className="h-4 w-4" /> : <Plus className="h-4 w-4" />}
            </div>
            <div className="min-w-0">
              <DialogTitle className="text-base font-semibold text-foreground sm:text-lg">
                {isReadOnly
                  ? t('traderConfigView.traderConfig', language)
                  : isEditMode
                    ? t('editTrader', language)
                    : t('createTrader', language)}
              </DialogTitle>
              <DialogDescription className="mt-1 text-xs text-muted-foreground">
                {isReadOnly
                  ? t('traderConfigView.configInfo', language, {
                      name: formData.trader_name,
                    })
                  : isEditMode
                    ? t('editTraderConfig', language)
                    : t('selectStrategyAndConfigParams', language)}
              </DialogDescription>
            </div>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={onClose}
            aria-label={language === 'zh' ? '关闭窗口' : 'Close window'}
            title={language === 'zh' ? '关闭窗口' : 'Close window'}
            className="shrink-0"
          >
            <IconX className="w-4 h-4" />
          </Button>
        </DialogHeader>

        {/* Content */}
        <fieldset
          disabled={isReadOnly}
          className="m-0 min-w-0 space-y-4 border-0 p-4 sm:p-6"
        >
          {isReadOnly && (
            <div
              role="status"
              className="flex items-start gap-2.5 rounded-sm border border-border bg-accent px-3.5 py-3 text-sm text-foreground"
            >
              <LockKeyhole className="mt-0.5 h-4 w-4 shrink-0 text-primary" />
              <span>{t('traderConfigView.runningReadOnly', language)}</span>
            </div>
          )}

          {/* Basic Info */}
          <div className="bg-muted border border-border rounded-lg p-5">
            <h3 className="text-lg font-semibold text-foreground mb-5 flex items-center gap-2">
              <span className="text-primary">1</span>{' '}
              {t('basicConfig', language)}
            </h3>
            <div className="space-y-4">
              <div>
                <Label htmlFor="trader-name-input" className="mb-2 block text-sm font-medium text-foreground">
                  {t('traderNameRequired', language)}
                </Label>
                <Input
                  id="trader-name-input"
                  type="text"
                  value={formData.trader_name}
                  onChange={(e) =>
                    handleInputChange('trader_name', e.target.value)
                  }
                  disabled={isReadOnly}
                  placeholder={t('enterTraderNamePlaceholder', language)}
                />
              </div>
              <div className="grid grid-cols-2 gap-4">
                <div>
                  <label className="text-sm text-foreground block mb-2">
                    {t('aiModelRequired', language)}
                  </label>
                  <Combobox
                    value={formData.ai_model}
                    onValueChange={(val) => handleInputChange('ai_model', val)}
                    disabled={isReadOnly}
                    placeholder={t('aiModelRequired', language)}
                    searchPlaceholder={
                      language === 'zh' ? '搜索模型…' : 'Search models…'
                    }
                    emptyText={
                      language === 'zh' ? '无匹配模型' : 'No matching models'
                    }
                    aria-label={t('aiModelRequired', language)}
                    className="w-full"
                    options={availableModels.map((model) => ({
                      value: model.id,
                      label: getShortName(model.name || model.id).toUpperCase(),
                    }))}
                  />
                </div>
                <div>
                  <label className="text-sm text-foreground block mb-2">
                    {t('exchangeRequired', language)}
                  </label>
                  <Select
                    value={formData.exchange_id}
                    onValueChange={handleExchangeChange}
                    disabled={isReadOnly}
                  >
                    <SelectTrigger
                      aria-label={t('exchangeRequired', language)}
                      className="w-full"
                    >
                      <SelectValue
                        placeholder={t('exchangeRequired', language)}
                      />
                    </SelectTrigger>
                    <SelectContent>
                      {availableExchanges.map((exchange) => (
                        <SelectItem key={exchange.id} value={exchange.id}>
                          {getShortName(
                            exchange.name ||
                              exchange.exchange_type ||
                              exchange.id
                          ).toUpperCase() +
                            (exchange.account_name
                              ? ` - ${exchange.account_name}`
                              : '')}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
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
                          className="mt-2 inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-primary transition-colors"
                        >
                          <UserPlus className="w-3.5 h-3.5" />
                          <span>{t('noExchangeAccount', language)}</span>
                          {regLink.hasReferral && (
                            <span className="px-1.5 py-0.5 bg-accent text-primary rounded-sm text-[10px]">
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
          <div className="bg-muted border border-border rounded-lg p-5">
            <h3 className="text-lg font-semibold text-foreground mb-5 flex items-center gap-2">
              <span className="text-primary">2</span>{' '}
              {t('selectTradingStrategy', language)}
              <Sparkles className="w-4 h-4 text-primary" />
            </h3>
            <div className="space-y-4">
              <div>
                <label className="text-sm text-foreground block mb-2">
                  {t('useStrategy', language)}
                </label>
                <Combobox
                  value={formData.strategy_id}
                  onValueChange={(val) => {
                    strategyTouched.current = true
                    handleInputChange('strategy_id', val)
                  }}
                  disabled={isReadOnly}
                  placeholder={t('noStrategyManual', language)}
                  searchPlaceholder={
                    language === 'zh' ? '搜索策略…' : 'Search strategies…'
                  }
                  emptyText={
                    language === 'zh' ? '无匹配策略' : 'No matching strategies'
                  }
                  aria-label={t('useStrategy', language)}
                  className="w-full"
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
                  <p className="text-xs text-muted-foreground mt-2">
                    {t('noStrategyHint', language)}
                  </p>
                )}
              </div>

              {/* Strategy Preview */}
              {selectedStrategy && (
                <div className="mt-3 p-4 bg-card border border-border rounded-lg">
                  <div className="flex items-center gap-2 mb-2">
                    <span className="text-primary text-sm font-medium">
                      {t('strategyDetails', language)}
                    </span>
                    {selectedStrategy.is_default && (
                      <span className="px-2 py-0.5 bg-accent text-primary text-xs rounded-sm">
                        {t('strategyStudio.default', language)}
                      </span>
                    )}
                  </div>
                  <p className="text-sm text-muted-foreground mb-2">
                    {selectedStrategy.description ||
                      (language === 'zh' ? '无描述' : 'No description')}
                  </p>
                  {selectedStrategy.config.strategy_type === 'grid_trading' &&
                  selectedStrategy.config.grid_config ? (
                    <div className="grid grid-cols-2 gap-2 text-xs text-muted-foreground">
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
                        <div className="grid grid-cols-2 gap-2 text-xs text-muted-foreground">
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
          <div className="bg-muted border border-border rounded-lg p-5">
            <h3 className="text-lg font-semibold text-foreground mb-5 flex items-center gap-2">
              <span className="text-primary">3</span>{' '}
              {t('tradingParams', language)}
            </h3>
            <div className="space-y-4">
              <div className="grid grid-cols-2 gap-4">
                <div>
                  <label className="text-sm text-foreground block mb-2">
                    {t('marginMode', language)}
                  </label>
                  <div className="flex gap-2">
                    <Button
                      type="button"
                      variant={formData.is_cross_margin ? 'default' : 'outline'}
                      aria-pressed={formData.is_cross_margin}
                      onClick={() => handleInputChange('is_cross_margin', true)}
                      disabled={isReadOnly}
                      className="h-auto flex-1 whitespace-normal"
                    >
                      {t('crossMargin', language)}
                    </Button>
                    <Button
                      type="button"
                      variant={!formData.is_cross_margin ? 'default' : 'outline'}
                      aria-pressed={!formData.is_cross_margin}
                      onClick={() =>
                        handleInputChange('is_cross_margin', false)
                      }
                      disabled={isReadOnly}
                      className="h-auto flex-1 whitespace-normal"
                    >
                      {t('isolatedMargin', language)}
                    </Button>
                  </div>
                </div>
                <div>
                  <label
                    htmlFor="trader-scan-interval"
                    className="text-sm text-foreground block mb-2"
                  >
                    {t('aiScanInterval', language)}
                  </label>
                  <Input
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
                    min={MIN_SCAN_INTERVAL_MINUTES}
                    max={MAX_SCAN_INTERVAL_MINUTES}
                    step="1"
                  />
                  <p className="text-xs text-muted-foreground mt-1">
                    {t('scanIntervalRecommend', language)}
                  </p>
                  {alignedScanTimeframe ? (
                    <p
                      className="text-xs text-primary mt-1"
                      data-testid="trader-scan-cadence"
                    >
                      {t('scanCadence', language, {
                        timeframe: alignedScanTimeframe,
                      })}
                    </p>
                  ) : (
                    <p
                      className="text-xs text-muted-foreground mt-1"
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

              {/* 初始余额：创建时由后端取交易所账户的当前本金（只提示）；编辑时可改，必须大于 0 */}
              {isEditMode ? (
                <div>
                  <label
                    htmlFor="trader-initial-balance"
                    className="text-sm text-foreground block mb-2"
                  >
                    {t('initialBalanceLabel', language)}
                  </label>
                  <Input
                    id="trader-initial-balance"
                    type="number"
                    value={formData.initial_balance}
                    onChange={(e) =>
                      handleInputChange('initial_balance', e.target.value)
                    }
                    disabled={isReadOnly}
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
                    className="text-xs text-muted-foreground mt-1"
                  >
                    {t('balanceUpdateHint', language)}
                  </p>
                  {!initialBalanceValid && (
                    <p
                      id="trader-initial-balance-error"
                      className="text-xs text-foreground mt-1"
                      role="alert"
                    >
                      {t('initialBalanceInvalid', language)}
                    </p>
                  )}
                </div>
              ) : (
                <div className="p-3 bg-card border border-border rounded-sm flex items-center gap-2">
                  <svg
                    xmlns="http://www.w3.org/2000/svg"
                    className="w-4 h-4 text-primary"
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
                  <span className="text-sm text-muted-foreground">
                    {t('autoFetchBalanceInfo', language)}
                  </span>
                </div>
              )}
            </div>
          </div>
        </fieldset>

        {/* Footer */}
        <div className="flex flex-wrap justify-end gap-3 border-t border-border bg-card px-4 py-3 sm:px-6">
          {isReadOnly ? (
            <Button
              type="button"
              variant="outline"
              onClick={onClose}
            >
              {t('traderConfigView.close', language)}
            </Button>
          ) : (
            <>
              <Button
                type="button"
                variant="outline"
                onClick={onClose}
              >
                {t('cancel', language)}
              </Button>
              {onSave && (
                <Button
                  type="button"
                  onClick={handleSave}
                  disabled={
                    isSaving ||
                    !formData.trader_name ||
                    !formData.ai_model ||
                    !formData.exchange_id ||
                    (isEditMode && !initialBalanceValid)
                  }
                >
                  {isSaving
                    ? t('saving', language)
                    : isEditMode
                      ? t('editTrader', language)
                      : t('createTraderButton', language)}
                </Button>
              )}
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
