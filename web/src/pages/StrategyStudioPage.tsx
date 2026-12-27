import { useState, useEffect, useCallback, useRef } from 'react'
import { useAuth } from '../contexts/AuthContext'
import { useLanguage } from '../contexts/LanguageContext'
import {
  Plus,
  Copy,
  Trash2,
  ChevronDown,
  ChevronRight,
  Settings,
  BarChart3,
  Target,
  Shield,
  Zap,
  Activity,
  Save,
  Loader2,
  Bot,
  Download,
  Upload,
} from 'lucide-react'
import type {
  Strategy,
  StrategyConfig,
  AIStrategyConfig,
  GridStrategyConfig,
} from '../types'
import { confirmToast, notify } from '../lib/notify'
import { CoinSourceEditor } from '../components/strategy/CoinSourceEditor'
import { IndicatorEditor } from '../components/strategy/IndicatorEditor'
import { RiskControlEditor } from '../components/strategy/RiskControlEditor'

import {
  GridConfigEditor,
  defaultGridConfig,
} from '../components/strategy/GridConfigEditor'
import { MarketContextEditor } from '../components/strategy/MarketContextEditor'
import { TokenEstimateBar } from '../components/strategy/TokenEstimateBar'
import { StrategyVersionHint } from '../components/strategy/StrategyVersionHint'
import { t } from '../i18n/translations'

const API_BASE = import.meta.env.VITE_API_BASE || ''

const strategyPromptTemplates = [
  '只做强势美股',
  '低波动稳健做多',
  '突破新高买入',
  '回调到均线买入',
  '只交易大盘股',
  '避开财报日',
  '外汇顺势交易',
  '黄金回调做多',
  'PreIPO强者恒强',
  '亏损立即降仓',
]

const strategyPromptTemplatesEn = [
  'Buy strong US stocks',
  'Low-vol steady longs',
  'Buy fresh breakouts',
  'Buy MA pullbacks',
  'Trade mega caps only',
  'Avoid earnings days',
  'Follow FX trends',
  'Buy gold pullbacks',
  'Pre-IPO momentum',
  'Cut losers fast',
]

const getAIConfig = (config: StrategyConfig): AIStrategyConfig | null => {
  if (config.ai_config) return config.ai_config
  return null
}

const normalizeStrategyConfig = (config: StrategyConfig): StrategyConfig => {
  const aiConfig = getAIConfig(config)
  const strategyType = config.strategy_type || 'ai_trading'
  return {
    schema_version: config.schema_version,
    strategy_type: strategyType,
    language: config.language,
    market_reference: config.market_reference,
    ai_config: aiConfig || undefined,
    grid_config: config.grid_config,
  }
}

export function StrategyStudioPage() {
  const { token } = useAuth()
  const { language } = useLanguage()

  const [strategies, setStrategies] = useState<Strategy[]>([])
  const [selectedStrategy, setSelectedStrategy] = useState<Strategy | null>(
    null
  )
  const [editingConfig, setEditingConfig] = useState<StrategyConfig | null>(
    null
  )
  const [isLoading, setIsLoading] = useState(true)
  const [isSaving, setIsSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [hasChanges, setHasChanges] = useState(false)

  // Accordion states for left panel
  const [expandedSections, setExpandedSections] = useState({
    gridConfig: true,
    coinSource: false,
    indicators: false,
    riskControl: false,
    customPrompt: false,
  })

  const gridConfigCacheRef = useRef<Record<string, GridStrategyConfig>>({})
  const aiConfigCacheRef = useRef<Record<string, AIStrategyConfig>>({})
  const selectedStrategyIDRef = useRef<string>('')
  const hasChangesRef = useRef(false)

  const toggleSection = (section: keyof typeof expandedSections) => {
    setExpandedSections((prev) => ({
      ...prev,
      [section]: !prev[section],
    }))
  }

  // Fetch strategies
  const fetchStrategies = useCallback(async () => {
    if (!token) return
    try {
      const response = await fetch(`${API_BASE}/api/strategies`, {
        headers: { Authorization: `Bearer ${token}` },
      })
      if (!response.ok) throw new Error('Failed to fetch strategies')
      const data = await response.json()
      const nextStrategies: Strategy[] = data.strategies || []
      setStrategies(nextStrategies)

      const preservedSelection = selectedStrategyIDRef.current
        ? nextStrategies.find((s) => s.id === selectedStrategyIDRef.current)
        : null
      const firstUserStrategy = nextStrategies.find((s) => !s.is_default)
      const nextSelected =
        preservedSelection || firstUserStrategy || nextStrategies[0] || null

      setSelectedStrategy(nextSelected)
      selectedStrategyIDRef.current = nextSelected?.id || ''

      if (!hasChangesRef.current || !preservedSelection) {
        setEditingConfig(
          nextSelected?.config
            ? normalizeStrategyConfig(nextSelected.config)
            : null
        )
      }
      if (!nextSelected) {
        setEditingConfig(null)
        setHasChanges(false)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unknown error')
    } finally {
      setIsLoading(false)
    }
  }, [token])

  useEffect(() => {
    fetchStrategies()
  }, [fetchStrategies])

  useEffect(() => {
    selectedStrategyIDRef.current = selectedStrategy?.id || ''
  }, [selectedStrategy?.id])

  useEffect(() => {
    hasChangesRef.current = hasChanges
  }, [hasChanges])

  useEffect(() => {
    if (!token) return

    const refreshIfVisible = () => {
      if (document.visibilityState === 'visible') {
        void fetchStrategies()
      }
    }

    window.addEventListener('focus', refreshIfVisible)
    document.addEventListener('visibilitychange', refreshIfVisible)
    return () => {
      window.removeEventListener('focus', refreshIfVisible)
      document.removeEventListener('visibilitychange', refreshIfVisible)
    }
  }, [fetchStrategies, token])

  useEffect(() => {
    if (!selectedStrategy?.id || !editingConfig?.grid_config) return

    gridConfigCacheRef.current[selectedStrategy.id] = {
      ...editingConfig.grid_config,
    }
  }, [selectedStrategy?.id, editingConfig?.grid_config])

  useEffect(() => {
    if (!selectedStrategy?.id || !editingConfig?.ai_config) return

    aiConfigCacheRef.current[selectedStrategy.id] = {
      ...editingConfig.ai_config,
    }
  }, [selectedStrategy?.id, editingConfig?.ai_config])

  // Create new strategy
  const handleCreateStrategy = async () => {
    if (!token) return
    try {
      const configResponse = await fetch(
        `${API_BASE}/api/strategies/default-config?lang=${language}`,
        { headers: { Authorization: `Bearer ${token}` } }
      )
      if (!configResponse.ok) throw new Error('Failed to fetch default config')
      const defaultConfig = normalizeStrategyConfig(await configResponse.json())

      const response = await fetch(`${API_BASE}/api/strategies`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Authorization: `Bearer ${token}`,
        },
        body: JSON.stringify({
          name: tr('newStrategyName'),
          description: '',
          config: defaultConfig,
        }),
      })
      if (!response.ok) throw new Error('Failed to create strategy')
      const result = await response.json()
      await fetchStrategies()
      // Auto-select the newly created strategy
      if (result.id) {
        const now = new Date().toISOString()
        const newStrategy = {
          id: result.id,
          name: tr('newStrategyName'),
          description: '',
          is_default: false,
          config: defaultConfig,
          version: 1,
          affected_traders: [],
          created_at: now,
          updated_at: now,
        }
        setSelectedStrategy(newStrategy)
        setEditingConfig(defaultConfig)
        setHasChanges(false)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unknown error')
    }
  }

  // Delete strategy
  const handleDeleteStrategy = async (id: string) => {
    if (!token) return

    // Check if strategy is in use by any trader before showing dialog
    try {
      const tradersResp = await fetch(`${API_BASE}/api/my-traders`, {
        headers: { Authorization: `Bearer ${token}` },
      })
      if (tradersResp.ok) {
        const traderList = await tradersResp.json()
        const using = traderList.filter((t: any) => t.strategy_id === id)
        if (using.length > 0) {
          const names = using.map((t: any) => t.trader_name).join(', ')
          notify.error(`Strategy is in use by: ${names}`)
          return
        }
      }
    } catch {
      // fetch failed — proceed, backend will guard
    }

    const confirmed = await confirmToast(tr('confirmDeleteStrategy'), {
      title: tr('confirmDelete'),
      okText: tr('delete'),
      cancelText: tr('cancel'),
    })
    if (!confirmed) return

    try {
      const response = await fetch(`${API_BASE}/api/strategies/${id}`, {
        method: 'DELETE',
        headers: { Authorization: `Bearer ${token}` },
      })
      if (!response.ok) {
        const data = await response.json().catch(() => ({}))
        notify.error(data.error || 'Failed to delete strategy')
        return
      }
      notify.success(tr('strategyDeleted'))
      if (selectedStrategy?.id === id) {
        setSelectedStrategy(null)
        setEditingConfig(null)
        setHasChanges(false)
      }
      await fetchStrategies()
    } catch (err) {
      notify.error(err instanceof Error ? err.message : 'Unknown error')
    }
  }

  // Duplicate strategy
  const handleDuplicateStrategy = async (id: string) => {
    if (!token) return
    try {
      const response = await fetch(
        `${API_BASE}/api/strategies/${id}/duplicate`,
        {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            Authorization: `Bearer ${token}`,
          },
          body: JSON.stringify({
            name: tr('strategyCopy'),
          }),
        }
      )
      if (!response.ok) throw new Error('Failed to duplicate strategy')
      await fetchStrategies()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unknown error')
    }
  }

  // Export strategy as JSON file
  const handleExportStrategy = (strategy: Strategy) => {
    const exportData = {
      name: strategy.name,
      description: strategy.description,
      config: strategy.config,
      exported_at: new Date().toISOString(),
      version: '1.0',
    }
    const blob = new Blob([JSON.stringify(exportData, null, 2)], {
      type: 'application/json',
    })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `strategy_${strategy.name.replace(/\s+/g, '_')}_${new Date().toISOString().split('T')[0]}.json`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(url)
    notify.success(tr('strategyExported'))
  }

  // Import strategy from JSON file
  const handleImportStrategy = async (
    event: React.ChangeEvent<HTMLInputElement>
  ) => {
    const file = event.target.files?.[0]
    if (!file || !token) return

    try {
      const text = await file.text()
      const importData = JSON.parse(text)

      // Validate imported data
      if (!importData.config || !importData.name) {
        throw new Error(tr('invalidStrategyFile'))
      }

      // Create new strategy with imported config
      const response = await fetch(`${API_BASE}/api/strategies`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Authorization: `Bearer ${token}`,
        },
        body: JSON.stringify({
          name: `${importData.name} (${tr('imported')})`,
          description: importData.description || '',
          config: importData.config,
        }),
      })
      if (!response.ok) throw new Error('Failed to import strategy')

      notify.success(tr('strategyImported'))
      await fetchStrategies()
    } catch (err) {
      const errorMsg = err instanceof Error ? err.message : 'Unknown error'
      notify.error(errorMsg)
    } finally {
      // Reset file input
      event.target.value = ''
    }
  }

  // Save strategy
  const handleSaveStrategy = async () => {
    if (!token || !selectedStrategy || !editingConfig) return
    setIsSaving(true)
    try {
      // Always sync the config language with the current interface language
      const configWithLanguage = {
        ...normalizeStrategyConfig(editingConfig),
        language: language as 'zh' | 'en',
      }
      const response = await fetch(
        `${API_BASE}/api/strategies/${selectedStrategy.id}`,
        {
          method: 'PUT',
          headers: {
            'Content-Type': 'application/json',
            Authorization: `Bearer ${token}`,
          },
          body: JSON.stringify({
            name: selectedStrategy.name,
            description: selectedStrategy.description,
            config: configWithLanguage,
            expected_version: selectedStrategy.version,
          }),
        }
      )
      let payload: {
        error?: string
        error_key?: string
        error_params?: { field?: string; reason?: string }
        warnings?: string[]
      } | null = null
      try {
        payload = await response.json()
      } catch {
        payload = null
      }
      if (
        !response.ok &&
        payload?.error_key === 'STRATEGY_VERSION_CONFLICT'
      ) {
        // An older page never overwrites a newer save: reload the latest
        // version and let the user review it.
        await fetchStrategies()
        setError(t('strategy.version.refreshRequired', language))
        return
      }
      if (!response.ok) {
        const field = payload?.error_params?.field
        const reason = payload?.error_params?.reason
        throw new Error(
          field && reason
            ? `${field}: ${reason}`
            : payload?.error || 'Failed to save strategy'
        )
      }
      setHasChanges(false)
      notify.success(tr('strategySaved'))
      if (Array.isArray(payload?.warnings) && payload.warnings.length > 0) {
        notify.warning(payload.warnings.join('；'))
      }
      await fetchStrategies()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unknown error')
    } finally {
      setIsSaving(false)
    }
  }

  // Update config section
  const updateConfig = <K extends keyof StrategyConfig>(
    section: K,
    value: StrategyConfig[K]
  ) => {
    setEditingConfig((prev) => {
      if (!prev) return prev
      return {
        ...prev,
        [section]: value,
      }
    })
    setHasChanges(true)
  }

  const updateAIConfig = <K extends keyof AIStrategyConfig>(
    section: K,
    value: AIStrategyConfig[K]
  ) => {
    setEditingConfig((prev) => {
      if (!prev || !prev.ai_config) return prev
      return {
        ...prev,
        ai_config: {
          ...prev.ai_config,
          [section]: value,
        },
      }
    })
    setHasChanges(true)
  }

  const handleStrategyTypeChange = (
    strategyType: NonNullable<StrategyConfig['strategy_type']>
  ) => {
    if (selectedStrategy?.is_default) return

    const strategyId = selectedStrategy?.id || ''
    const cachedGridConfig = strategyId
      ? gridConfigCacheRef.current[strategyId]
      : null
    // 切走前先解析当前可用的 ai_config：缓存优先，其次遗留的平铺字段。
    const restorableAIConfig =
      (strategyId ? aiConfigCacheRef.current[strategyId] : undefined) ??
      (editingConfig ? getAIConfig(editingConfig) : null) ??
      editingConfig?.ai_config

    setEditingConfig((prev) => {
      if (!prev) return prev

      if (strategyType === 'ai_trading') {
        if (strategyId && prev.grid_config) {
          gridConfigCacheRef.current[strategyId] = {
            ...prev.grid_config,
          }
        }

        return {
          ...prev,
          strategy_type: 'ai_trading',
          ai_config: restorableAIConfig,
          // Use null so the field is preserved in JSON and backend merge can actually clear it.
          grid_config: null,
        }
      }

      if (strategyId && prev.ai_config) {
        aiConfigCacheRef.current[strategyId] = {
          ...prev.ai_config,
        }
      }

      return {
        ...prev,
        strategy_type: 'grid_trading',
        ai_config: undefined,
        grid_config: cachedGridConfig ??
          prev.grid_config ?? { ...defaultGridConfig },
      }
    })

    setHasChanges(true)
  }

  // ai_trading 策略缺少 ai_config 时（类型切换后无可恢复配置、遗留平铺字段被
  // normalize 剥离、或导入的配置不完整），币种来源等分区会渲染成空且不可编辑。
  // 这里统一拉取后端默认配置补齐，与新建策略走同一条路径。
  useEffect(() => {
    if (!token) return
    if (editingConfig?.strategy_type !== 'ai_trading') return
    if (editingConfig.ai_config) return

    let cancelled = false
    void (async () => {
      try {
        const response = await fetch(
          `${API_BASE}/api/strategies/default-config?lang=${language}`,
          { headers: { Authorization: `Bearer ${token}` } }
        )
        if (!response.ok) return
        const defaultConfig = normalizeStrategyConfig(await response.json())
        if (cancelled || !defaultConfig.ai_config) return
        setEditingConfig((prev) =>
          prev && prev.strategy_type === 'ai_trading' && !prev.ai_config
            ? { ...prev, ai_config: defaultConfig.ai_config }
            : prev
        )
      } catch (err) {
        console.error('Failed to fill default ai_config:', err)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [token, language, editingConfig?.strategy_type, editingConfig?.ai_config])

  const tr = (key: string) => t(`strategyStudio.${key}`, language)

  if (isLoading) {
    return (
      <div className="flex items-center justify-center py-24">
        <Loader2 className="h-6 w-6 animate-spin text-nofx-gold" />
      </div>
    )
  }

  // Get current strategy type (default to ai_trading if not set)
  const currentStrategyType = editingConfig?.strategy_type || 'ai_trading'
  const currentAIConfig = editingConfig ? getAIConfig(editingConfig) : null

  const configSections = [
    // Grid Config - only for grid_trading
    {
      key: 'gridConfig' as const,
      icon: Activity,
      iconClassName: 'text-nofx-success',
      title: tr('gridConfig'),
      forStrategyType: 'grid_trading' as const,
      content: editingConfig?.grid_config && (
        <GridConfigEditor
          config={editingConfig.grid_config}
          onChange={(gridConfig) => updateConfig('grid_config', gridConfig)}
          disabled={selectedStrategy?.is_default}
          language={language}
        />
      ),
    },
    // AI Trading sections
    {
      key: 'coinSource' as const,
      icon: Target,
      iconClassName: 'text-nofx-gold',
      title: tr('coinSource'),
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <CoinSourceEditor
          config={currentAIConfig.coin_source}
          onChange={(coinSource) => updateAIConfig('coin_source', coinSource)}
          disabled={selectedStrategy?.is_default}
          language={language}
        />
      ),
    },
    {
      key: 'indicators' as const,
      icon: BarChart3,
      iconClassName: 'text-nofx-success',
      title: tr('indicators'),
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <IndicatorEditor
          config={currentAIConfig.indicators}
          onChange={(indicators) => updateAIConfig('indicators', indicators)}
          disabled={selectedStrategy?.is_default}
          language={language}
        />
      ),
    },
    {
      key: 'riskControl' as const,
      icon: Shield,
      iconClassName: 'text-nofx-danger',
      title: tr('riskControl'),
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <RiskControlEditor
          config={currentAIConfig.risk_control}
          onChange={(riskControl) =>
            updateAIConfig('risk_control', riskControl)
          }
          disabled={selectedStrategy?.is_default}
          language={language}
        />
      ),
    },
    {
      key: 'customPrompt' as const,
      icon: Settings,
      iconClassName: 'text-nofx-text-muted',
      title: language === 'zh' ? '策略说明' : 'Strategy prompt',
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <div className="space-y-3">
          <p className="text-xs leading-5 text-nofx-text-muted">
            {language === 'zh'
              ? '写策略很简单：点一句话模板，或直接写一句你的交易想法。'
              : 'Strategy writing is simple: click a one-line template or type one trading idea.'}
          </p>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
            {(language === 'zh'
              ? strategyPromptTemplates
              : strategyPromptTemplatesEn
            ).map((template) => (
              <button
                key={template}
                type="button"
                disabled={selectedStrategy?.is_default}
                onClick={() => updateAIConfig('custom_prompt', template)}
                className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-deeper px-2 py-2 text-[11px] font-semibold text-nofx-text-muted transition hover:border-[rgba(25,36,52,0.28)] hover:text-nofx-text disabled:cursor-not-allowed disabled:opacity-50"
              >
                {template}
              </button>
            ))}
          </div>
          <textarea
            value={currentAIConfig.custom_prompt || ''}
            onChange={(e) => updateAIConfig('custom_prompt', e.target.value)}
            disabled={selectedStrategy?.is_default}
            placeholder={
              language === 'zh'
                ? '例如：只做强趋势突破；避开财报/重大新闻；优先选择成交额高、波动清晰的标的。'
                : 'Example: trade only strong trend breakouts; avoid major news; prefer high-volume clean setups.'
            }
            className="h-36 w-full resize-none rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg px-3 py-2 font-mono text-xs text-nofx-text outline-hidden placeholder:text-nofx-text-muted/50 disabled:opacity-50"
          />
        </div>
      ),
    },
  ].filter((section) => section.forStrategyType === currentStrategyType)

  return (
    <div className="nofx-strategy">
      <div className="nofx-strategy-heading">
        <h1 className="text-lg font-bold text-nofx-text">{tr('title')}</h1>
        <p className="mt-1 text-xs text-nofx-text-muted">{tr('subtitle')}</p>
      </div>

      {error && (
        <div className="mb-4 flex items-center justify-between gap-3 rounded-lg border border-nofx-danger/25 bg-nofx-danger/10 px-4 py-2 text-sm text-nofx-danger">
          <span>{error}</span>
          <button
            type="button"
            onClick={() => setError(null)}
            className="shrink-0 hover:underline"
          >
            ×
          </button>
        </div>
      )}

      <div className="grid items-start gap-4 lg:grid-cols-[224px_minmax(0,1fr)]">
        {/* Left Column - Strategy List */}
        <aside className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter p-3">
          <div className="mb-2 flex items-center justify-between px-1">
            <span className="text-xs font-medium uppercase tracking-wide text-nofx-text-muted">
              {tr('strategies')}
            </span>
            <div className="flex items-center gap-1">
              <label
                className="cursor-pointer rounded-md p-1.5 text-nofx-text-muted transition-colors hover:bg-[var(--panel-bg-hover)] hover:text-nofx-text"
                title={tr('importStrategy')}
              >
                <Upload className="h-4 w-4" />
                <input
                  type="file"
                  accept=".json"
                  onChange={handleImportStrategy}
                  className="hidden"
                />
              </label>
              <button
                type="button"
                onClick={handleCreateStrategy}
                className="rounded-md p-1.5 text-nofx-gold transition-colors hover:bg-nofx-gold/10"
                title={tr('newStrategyTooltip')}
              >
                <Plus className="h-4 w-4" />
              </button>
            </div>
          </div>

          <div className="space-y-2">
            {strategies.map((strategy) => (
              <div
                key={strategy.id}
                onClick={() => {
                  setSelectedStrategy(strategy)
                  setEditingConfig(normalizeStrategyConfig(strategy.config))
                  setHasChanges(false)
                }}
                className={`group cursor-pointer rounded-lg border px-3 py-2.5 transition ${
                  selectedStrategy?.id === strategy.id
                    ? 'border-nofx-gold bg-nofx-gold/10'
                    : 'border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter hover:border-[rgba(25,36,52,0.24)]'
                }`}
              >
                <div className="flex items-start justify-between gap-2">
                  <span className="line-clamp-2 text-sm text-nofx-text">
                    {strategy.name}
                  </span>
                  <div className="flex items-center gap-0.5 opacity-0 transition-opacity focus-within:opacity-100 group-hover:opacity-100">
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation()
                        handleExportStrategy(strategy)
                      }}
                      className="rounded-md p-1 text-nofx-text-muted transition-colors hover:bg-[var(--panel-bg-hover)] hover:text-nofx-text"
                      title={tr('export')}
                    >
                      <Download className="h-3 w-3" />
                    </button>
                    {!strategy.is_default && (
                      <>
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation()
                            handleDuplicateStrategy(strategy.id)
                          }}
                          className="rounded-md p-1 text-nofx-text-muted transition-colors hover:bg-[var(--panel-bg-hover)] hover:text-nofx-text"
                          title={tr('duplicate')}
                        >
                          <Copy className="h-3 w-3" />
                        </button>
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation()
                            handleDeleteStrategy(strategy.id)
                          }}
                          className="rounded-md p-1 text-nofx-danger transition-colors hover:bg-nofx-danger/10"
                          title={tr('deleteTooltip')}
                        >
                          <Trash2 className="h-3 w-3" />
                        </button>
                      </>
                    )}
                  </div>
                </div>
                {strategy.is_default && (
                  <div className="mt-1 flex flex-wrap items-center gap-1">
                    <span className="rounded-sm bg-nofx-gold/10 px-1.5 py-0.5 text-[10px] font-medium text-nofx-gold">
                      {tr('default')}
                    </span>
                  </div>
                )}
              </div>
            ))}
          </div>
        </aside>

        {/* Middle Column - Config Editor */}
        <div className="min-w-0 space-y-4">
          {selectedStrategy && editingConfig ? (
            <>
              <section className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter p-4">
                <div className="flex flex-wrap items-start justify-between gap-4">
                  <div className="min-w-0 flex-1">
                    <input
                      type="text"
                      value={selectedStrategy.name}
                      onChange={(e) => {
                        setSelectedStrategy({
                          ...selectedStrategy,
                          name: e.target.value,
                        })
                        setHasChanges(true)
                      }}
                      disabled={selectedStrategy.is_default}
                      className="w-full border-none bg-transparent text-lg font-bold text-nofx-text outline-hidden"
                    />
                    <textarea
                      value={selectedStrategy.description || ''}
                      onChange={(e) => {
                        setSelectedStrategy({
                          ...selectedStrategy,
                          description: e.target.value,
                        })
                        setHasChanges(true)
                      }}
                      disabled={selectedStrategy.is_default}
                      placeholder={tr('addDescription')}
                      rows={1}
                      className="mt-1 w-full resize-none overflow-hidden border-none bg-transparent text-xs leading-relaxed text-nofx-text-muted outline-hidden placeholder:text-nofx-text-muted/50 [field-sizing:content]"
                    />
                    {hasChanges && (
                      <div className="mt-2 text-xs text-nofx-gold">
                        ● {tr('unsaved')}
                      </div>
                    )}
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {!selectedStrategy.is_default && (
                      <button
                        type="button"
                        onClick={handleSaveStrategy}
                        disabled={isSaving || !hasChanges}
                        className="inline-flex items-center gap-1 rounded-lg bg-nofx-gold px-3 py-1.5 text-xs font-medium text-nofx-bg hover:bg-nofx-gold-highlight disabled:cursor-not-allowed disabled:opacity-45"
                      >
                        {isSaving ? (
                          <Loader2 className="h-4 w-4 animate-spin" />
                        ) : (
                          <Save className="h-4 w-4" />
                        )}
                        {isSaving ? tr('saving') : tr('save')}
                      </button>
                    )}
                  </div>
                </div>
              </section>

              <StrategyVersionHint
                version={selectedStrategy.version}
                affected={selectedStrategy.affected_traders}
                language={language}
              />

              {currentStrategyType === 'ai_trading' && (
                <section className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter p-4">
                  <div className="mb-3 text-xs font-medium uppercase tracking-wide text-nofx-text-muted">
                    {tr('tokenEstimate')}
                  </div>
                  <TokenEstimateBar
                    config={editingConfig}
                    language={language}
                    strategyId={selectedStrategy?.id}
                  />
                </section>
              )}

              {editingConfig && (
                <section className="rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter p-4">
                  <div className="mb-3 flex items-center gap-2 text-sm font-medium text-nofx-text">
                    <Zap className="h-4 w-4 text-nofx-gold" />
                    {tr('strategyType')}
                  </div>
                  <div className="grid gap-3 sm:grid-cols-2">
                    <button
                      type="button"
                      onClick={() => handleStrategyTypeChange('ai_trading')}
                      disabled={selectedStrategy?.is_default}
                      className={`rounded-lg border p-4 text-left transition disabled:cursor-not-allowed disabled:opacity-50 ${
                        !editingConfig.strategy_type ||
                        editingConfig.strategy_type === 'ai_trading'
                          ? 'border-nofx-gold bg-nofx-gold/10'
                          : 'border-[rgba(25,36,52,0.14)] hover:border-[rgba(25,36,52,0.28)]'
                      }`}
                    >
                      <div className="mb-1 flex items-center gap-2">
                        <Bot className="h-4 w-4 text-nofx-gold" />
                        <span className="text-sm font-medium text-nofx-text">
                          {tr('aiTrading')}
                        </span>
                      </div>
                      <p className="text-left text-xs text-nofx-text-muted">
                        {tr('aiTradingDesc')}
                      </p>
                    </button>
                    <button
                      type="button"
                      onClick={() => handleStrategyTypeChange('grid_trading')}
                      disabled={selectedStrategy?.is_default}
                      className={`rounded-lg border p-4 text-left transition disabled:cursor-not-allowed disabled:opacity-50 ${
                        editingConfig.strategy_type === 'grid_trading'
                          ? 'border-nofx-gold bg-nofx-gold/10'
                          : 'border-[rgba(25,36,52,0.14)] hover:border-[rgba(25,36,52,0.28)]'
                      }`}
                    >
                      <div className="mb-1 flex items-center gap-2">
                        <Activity className="h-4 w-4 text-nofx-success" />
                        <span className="text-sm font-medium text-nofx-text">
                          {tr('gridTrading')}
                        </span>
                      </div>
                      <p className="text-left text-xs text-nofx-text-muted">
                        {tr('gridTradingDesc')}
                      </p>
                    </button>
                  </div>
                </section>
              )}

              <MarketContextEditor
                key={selectedStrategy.id}
                config={editingConfig.market_reference ?? []}
                onChange={(next) => updateConfig('market_reference', next)}
                disabled={selectedStrategy.is_default}
                language={language}
              />

              <div className="space-y-2">
                {configSections.map(
                  ({ key, icon: Icon, iconClassName, title, content }) => (
                    <div
                      key={key}
                      className="overflow-hidden rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter"
                    >
                      <button
                        type="button"
                        onClick={() => toggleSection(key)}
                        className="flex w-full items-center justify-between px-4 py-3 text-left transition-colors hover:bg-[var(--panel-bg-hover)]"
                      >
                        <div className="flex items-center gap-2">
                          <Icon className={`h-4 w-4 ${iconClassName}`} />
                          <span className="text-sm font-medium text-nofx-text">
                            {title}
                          </span>
                        </div>
                        {expandedSections[key] ? (
                          <ChevronDown className="h-4 w-4 text-nofx-text-muted" />
                        ) : (
                          <ChevronRight className="h-4 w-4 text-nofx-text-muted" />
                        )}
                      </button>
                      {expandedSections[key] && (
                        <div className="border-t border-[rgba(25,36,52,0.08)] px-4 py-4">
                          {content}
                        </div>
                      )}
                    </div>
                  )
                )}
              </div>
            </>
          ) : (
            <div className="flex min-h-[320px] items-center justify-center rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter">
              <div className="text-center">
                <Activity className="mx-auto mb-2 h-12 w-12 text-nofx-text-muted opacity-30" />
                <p className="text-sm text-nofx-text-muted">
                  {tr('selectOrCreate')}
                </p>
              </div>
            </div>
          )}
        </div>

      </div>
    </div>
  )
}

export default StrategyStudioPage
