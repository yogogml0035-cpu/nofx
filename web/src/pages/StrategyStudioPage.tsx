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
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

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
  const savingRef = useRef(false)
  const fileInputRef = useRef<HTMLInputElement>(null)

  const toggleSection = (section: keyof typeof expandedSections) => {
    setExpandedSections((prev) => ({
      ...prev,
      [section]: !prev[section],
    }))
  }

  // Fetch strategies
  const fetchStrategies = useCallback(async (options?: { forceReloadSelected?: boolean }) => {
    if (!token) return
    try {
      const response = await fetch(`${API_BASE}/api/strategies`, {
        headers: { Authorization: `Bearer ${token}` },
      })
      if (!response.ok) throw new Error('Failed to fetch strategies')
      const data = await response.json()
      const nextStrategies: Strategy[] = data.strategies || []
      const preservedSelection = selectedStrategyIDRef.current
        ? nextStrategies.find((s) => s.id === selectedStrategyIDRef.current)
        : null
      const firstUserStrategy = nextStrategies.find((s) => !s.is_default)
      const nextSelected =
        preservedSelection || firstUserStrategy || nextStrategies[0] || null
      const keepLocalDraft =
        !options?.forceReloadSelected &&
        hasChangesRef.current &&
        Boolean(preservedSelection)

      setStrategies(nextStrategies)
      if (!nextSelected) {
        selectedStrategyIDRef.current = ''
        setSelectedStrategy(null)
        setEditingConfig(null)
        hasChangesRef.current = false
        setHasChanges(false)
      } else if (!keepLocalDraft) {
        selectedStrategyIDRef.current = nextSelected.id
        setSelectedStrategy(nextSelected)
        setEditingConfig(
          nextSelected.config ? normalizeStrategyConfig(nextSelected.config) : null
        )
        if (options?.forceReloadSelected) {
          hasChangesRef.current = false
          setHasChanges(false)
        }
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
        selectedStrategyIDRef.current = newStrategy.id
        setEditingConfig(defaultConfig)
        hasChangesRef.current = false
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
          const names = using.map((t: any) => t.trader_name).filter(Boolean).join(', ')
          notify.error(
            t('strategyStudio.inUseBy', language, { names })
          )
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
        selectedStrategyIDRef.current = ''
        setSelectedStrategy(null)
        setEditingConfig(null)
        hasChangesRef.current = false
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
    if (selectedStrategy.is_default || isSaving || savingRef.current) return
    savingRef.current = true
    const boundTraders = selectedStrategy.affected_traders ?? []
    if (boundTraders.length > 1) {
      const names =
        boundTraders
          .map((item) => (typeof item.name === 'string' ? item.name.trim() : ''))
          .filter(Boolean)
          .join(language === 'zh' ? '、' : ', ') ||
        (language === 'zh' ? '受影响交易员' : 'bound traders')
      const ok = await confirmToast(
        t('strategyStudio.sharedSaveMessage', language, {
          traders: names,
          next: selectedStrategy.version + 1,
        }),
        {
          title: t('strategyStudio.sharedSaveTitle', language),
          okText: tr('save'),
          cancelText: tr('cancel'),
        }
      )
      if (!ok) {
        savingRef.current = false
        return
      }
    }
    setIsSaving(true)
    try {
      const configToSave = normalizeStrategyConfig(editingConfig)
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
            config: configToSave,
            expected_version: selectedStrategy.version,
          }),
        }
      )
      let payload: {
        error?: string
        error_key?: string
        code?: string
        current_version?: number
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
        (payload?.error_key === 'STRATEGY_VERSION_CONFLICT' ||
          payload?.code === 'STRATEGY_VERSION_CONFLICT')
      ) {
        // An older page never overwrites a newer save: reload the latest
        // version and let the user review it.
        hasChangesRef.current = false
        setHasChanges(false)
        await fetchStrategies({ forceReloadSelected: true })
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
      hasChangesRef.current = false
      setHasChanges(false)
      notify.success(tr('strategySaved'))
      if (Array.isArray(payload?.warnings) && payload.warnings.length > 0) {
        notify.warning(payload.warnings.join('；'))
      }
      await fetchStrategies()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unknown error')
    } finally {
      savingRef.current = false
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
    hasChangesRef.current = true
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
    hasChangesRef.current = true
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

    hasChangesRef.current = true
    setHasChanges(true)
  }

  const handleSelectStrategy = (strategy: Strategy) => {
    setSelectedStrategy(strategy)
    selectedStrategyIDRef.current = strategy.id
    setEditingConfig(
      strategy.config ? normalizeStrategyConfig(strategy.config) : null
    )
    hasChangesRef.current = false
    setHasChanges(false)
  }

  // ai_trading 策略缺少 ai_config 时（类型切换后无可恢复配置、遗留平铺字段被
  // normalize 剥离、或导入的配置不完整），币种来源等分区会渲染成空且不可编辑。
  // 这里统一拉取后端默认配置补齐，与新建策略走同一条路径。
  const needsAiConfig =
    Boolean(token) &&
    !selectedStrategy?.is_default &&
    editingConfig?.strategy_type === 'ai_trading' &&
    !editingConfig.ai_config

  useEffect(() => {
    if (!needsAiConfig || !token) return
    let cancelled = false
    const strategyLang = editingConfig?.language === 'en' ? 'en' : 'zh'
    void (async () => {
      try {
        const response = await fetch(
          `${API_BASE}/api/strategies/default-config?lang=${strategyLang}`,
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
  }, [needsAiConfig, token, editingConfig?.language])

  const tr = (key: string) => t(`strategyStudio.${key}`, language)

  if (isLoading) {
    return (
      <div className="flex items-center justify-center py-24">
        <Loader2 className="h-6 w-6 animate-spin text-primary" />
      </div>
    )
  }

  // Get current strategy type (default to ai_trading if not set)
  const currentStrategyType = editingConfig?.strategy_type || 'ai_trading'
  const currentAIConfig = editingConfig ? getAIConfig(editingConfig) : null

  const configSections = [
    {
      key: 'gridConfig' as const,
      icon: Activity,
      iconClassName: 'text-primary',
      title: tr('gridConfig'),
      forStrategyType: 'grid_trading' as const,
      content: editingConfig?.grid_config && (
        <GridConfigEditor config={editingConfig.grid_config} onChange={(gridConfig) => updateConfig('grid_config', gridConfig)} disabled={selectedStrategy?.is_default} language={language} />
      ),
    },
    {
      key: 'coinSource' as const,
      icon: Target,
      iconClassName: 'text-primary',
      title: tr('coinSource'),
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <CoinSourceEditor config={currentAIConfig.coin_source} onChange={(coinSource) => updateAIConfig('coin_source', coinSource)} disabled={selectedStrategy?.is_default} language={language} />
      ),
    },
    {
      key: 'indicators' as const,
      icon: BarChart3,
      iconClassName: 'text-primary',
      title: tr('indicators'),
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <IndicatorEditor config={currentAIConfig.indicators} onChange={(indicators) => updateAIConfig('indicators', indicators)} disabled={selectedStrategy?.is_default} language={language} />
      ),
    },
    {
      key: 'riskControl' as const,
      icon: Shield,
      iconClassName: 'text-muted-foreground',
      title: tr('riskControl'),
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <RiskControlEditor config={currentAIConfig.risk_control} onChange={(riskControl) => updateAIConfig('risk_control', riskControl)} disabled={selectedStrategy?.is_default} language={language} />
      ),
    },
    {
      key: 'customPrompt' as const,
      icon: Settings,
      iconClassName: 'text-muted-foreground',
      title: language === 'zh' ? '策略说明' : 'Strategy prompt',
      forStrategyType: 'ai_trading' as const,
      content: currentAIConfig && (
        <div className="space-y-3">
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
            {(language === 'zh' ? strategyPromptTemplates : strategyPromptTemplatesEn).map((template) => (
              <Button key={template} type="button" variant="outline" size="sm" disabled={selectedStrategy?.is_default} onClick={() => updateAIConfig('custom_prompt', template)} className="h-auto whitespace-normal break-words px-2 py-2 text-[11px]">
                {template}
              </Button>
            ))}
          </div>
          <Textarea
            value={currentAIConfig.custom_prompt || ''}
            onChange={(e) => updateAIConfig('custom_prompt', e.target.value)}
            disabled={selectedStrategy?.is_default}
            placeholder={language === 'zh' ? '例如：只做强趋势突破；避开财报/重大新闻；优先选择成交额高、波动清晰的标的。' : 'Example: trade only strong trend breakouts; avoid major news; prefer high-volume clean setups.'}
            aria-label={tr('customPrompt')}
            className="h-36 resize-none bg-background font-mono text-xs"
          />
        </div>
      ),
    },
  ].filter((section) => section.forStrategyType === currentStrategyType)

  const boundTraders = selectedStrategy?.affected_traders ?? []
  const boundNames = boundTraders.map((item) => item.name).filter((name): name is string => Boolean(name && name.trim()))

  return (
    <div className="nofx-strategy bg-background pb-12 text-foreground">
      <div className="nofx-strategy-heading">
        <h1 className="text-lg font-semibold text-foreground">{tr('title')}</h1>
      </div>

      {error && (
        <div className="mb-4 flex items-center justify-between gap-3 rounded-lg border border-destructive/40 bg-destructive/5 px-4 py-2 text-sm text-foreground">
          <span className="min-w-0 break-words">{error}</span>
          <button type="button" onClick={() => setError(null)} aria-label={tr('closeError')} title={tr('closeError')} className="shrink-0 rounded px-1.5 py-0.5 text-xs font-medium text-foreground hover:bg-accent">
            <span aria-hidden="true">×</span>
          </button>
        </div>
      )}

      <div className="grid items-start gap-4 lg:grid-cols-[224px_minmax(0,1fr)]">
        <aside className="min-w-0 rounded-lg border border-border bg-card p-3 text-card-foreground">
          <div className="mb-2 flex items-center justify-between px-1">
            <span className="text-xs font-medium text-muted-foreground">{tr('strategies')}</span>
            <div className="flex items-center gap-1">
              <Button type="button" variant="ghost" size="icon" onClick={() => fileInputRef.current?.click()} title={tr('importStrategy')} aria-label={tr('importStrategy')} className="h-8 w-8">
                <Upload className="h-4 w-4" />
              </Button>
              <input ref={fileInputRef} type="file" accept=".json" onChange={handleImportStrategy} className="sr-only" tabIndex={-1} />
              <Button type="button" variant="ghost" size="icon" onClick={handleCreateStrategy} title={tr('newStrategyTooltip')} aria-label={tr('newStrategyTooltip')} className="h-8 w-8">
                <Plus className="h-4 w-4" />
              </Button>
            </div>
          </div>

          <div className="space-y-2">
            {strategies.map((strategy) => (
              <div
                key={strategy.id}
                className={`rounded-lg border px-3 py-2.5 transition-colors ${selectedStrategy?.id === strategy.id ? 'border-primary bg-accent/50' : 'border-border bg-background hover:bg-accent/20'}`}
              >
                <div className="flex items-start justify-between gap-2">
                  <button
                    type="button"
                    aria-pressed={selectedStrategy?.id === strategy.id}
                    onClick={() => handleSelectStrategy(strategy)}
                    className="min-w-0 flex-1 rounded text-left"
                  >
                    <span className={`line-clamp-2 block break-words text-sm ${selectedStrategy?.id === strategy.id ? 'font-semibold text-foreground' : 'text-foreground'}`}>{strategy.name}</span>
                  </button>
                  <div className="flex shrink-0 items-center gap-0.5">
                    <Button type="button" variant="ghost" size="icon" onClick={() => handleExportStrategy(strategy)} title={tr('export')} aria-label={language === 'zh' ? '导出策略' : 'Export strategy'} className="h-7 w-7">
                      <Download className="h-3.5 w-3.5" />
                    </Button>
                    {!strategy.is_default && (
                      <>
                        <Button type="button" variant="ghost" size="icon" onClick={() => handleDuplicateStrategy(strategy.id)} title={tr('duplicate')} aria-label={language === 'zh' ? '复制策略' : 'Duplicate strategy'} className="h-7 w-7">
                          <Copy className="h-3.5 w-3.5" />
                        </Button>
                        <Button type="button" variant="ghost" size="icon" onClick={() => { void handleDeleteStrategy(strategy.id) }} title={tr('deleteTooltip')} aria-label={language === 'zh' ? '删除策略' : 'Delete strategy'} className="h-7 w-7">
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </>
                    )}
                  </div>
                </div>
                {strategy.is_default && (
                  <div className="mt-1">
                    <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">{tr('default')}</span>
                  </div>
                )}
              </div>
            ))}
          </div>
        </aside>

        <div className="min-w-0 space-y-4">
          {selectedStrategy && editingConfig ? (
            <>
              <section className="rounded-lg border border-border bg-card p-4 text-card-foreground">
                <div className="flex flex-wrap items-start justify-between gap-4">
                  <div className="min-w-0 flex-1 space-y-2">
                    <Input
                      type="text"
                      value={selectedStrategy.name}
                      onChange={(e) => {
                        setSelectedStrategy({ ...selectedStrategy, name: e.target.value })
                        hasChangesRef.current = true
                        setHasChanges(true)
                      }}
                      disabled={selectedStrategy.is_default}
                      aria-label={language === 'zh' ? '策略名称' : 'Strategy name'}
                      className="bg-background text-lg font-semibold"
                    />
                    <Textarea
                      value={selectedStrategy.description || ''}
                      onChange={(e) => {
                        setSelectedStrategy({ ...selectedStrategy, description: e.target.value })
                        hasChangesRef.current = true
                        setHasChanges(true)
                      }}
                      disabled={selectedStrategy.is_default}
                      placeholder={tr('addDescription')}
                      aria-label={language === 'zh' ? '策略描述' : 'Strategy description'}
                      rows={1}
                      className="resize-none overflow-hidden bg-background text-xs text-muted-foreground [field-sizing:content]"
                    />
                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      <Label htmlFor="strategy-config-language" className="text-xs font-medium text-muted-foreground">
                        {t('strategyStudio.configLanguage', language)}
                      </Label>
                      <Select
                        value={editingConfig.language ?? 'zh'}
                        onValueChange={(value) => updateConfig('language', value as 'zh' | 'en')}
                        disabled={selectedStrategy.is_default}
                      >
                        <SelectTrigger id="strategy-config-language" size="sm" disabled={selectedStrategy.is_default} aria-label={t('strategyStudio.configLanguage', language)} className="w-32 bg-card">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="zh">中文</SelectItem>
                          <SelectItem value="en">English</SelectItem>
                        </SelectContent>
                      </Select>
                    </div>
                    {hasChanges && (
                      <div className="text-xs font-medium text-primary">● {tr('unsaved')}</div>
                    )}
                    {boundTraders.length > 1 && (
                      <div data-testid="shared-strategy-notice" className="flex flex-wrap items-center gap-1.5 rounded-md border border-border bg-muted px-3 py-2 text-xs text-foreground">
                        <span className="font-medium text-muted-foreground">
                          {t('strategyStudio.sharedBadge', language, { count: boundTraders.length })}
                        </span>
                        <span className="break-words">{boundNames.join(language === 'zh' ? '、' : ', ')}</span>
                      </div>
                    )}
                  </div>
                  <div className="flex shrink-0 flex-wrap items-center gap-2">
                    {!selectedStrategy.is_default && (
                      <Button type="button" size="sm" onClick={() => { void handleSaveStrategy() }} disabled={isSaving || !hasChanges} aria-busy={isSaving}>
                        {isSaving ? <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" /> : <Save className="h-4 w-4" aria-hidden="true" />}
                        {isSaving ? tr('saving') : tr('save')}
                      </Button>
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
                <section className="rounded-lg border border-border bg-card p-4 text-card-foreground">
                  <div className="mb-3 text-xs font-medium text-muted-foreground">{tr('tokenEstimate')}</div>
                  <TokenEstimateBar config={editingConfig} language={language} strategyId={selectedStrategy?.id} />
                </section>
              )}

              {editingConfig && (
                <section className="rounded-lg border border-border bg-card p-4 text-card-foreground">
                  <div className="mb-3 flex items-center gap-2 text-sm font-medium text-foreground">
                    <Zap className="h-4 w-4 text-primary" aria-hidden="true" />
                    {tr('strategyType')}
                  </div>
                  <div className="grid gap-3 sm:grid-cols-2">
                    <Button type="button" variant="outline" onClick={() => handleStrategyTypeChange('ai_trading')} disabled={selectedStrategy?.is_default} aria-pressed={!editingConfig.strategy_type || editingConfig.strategy_type === 'ai_trading'} className={`h-auto flex-col items-start gap-1 whitespace-normal p-4 text-left ${!editingConfig.strategy_type || editingConfig.strategy_type === 'ai_trading' ? 'border-primary bg-accent/50' : 'border-border bg-card'}`}>
                      <span className="block text-sm font-medium text-foreground">{tr('aiTrading')}</span>
                      <span className="mt-1 block text-xs font-normal text-muted-foreground">{tr('aiTradingDesc')}</span>
                    </Button>
                    <Button type="button" variant="outline" onClick={() => handleStrategyTypeChange('grid_trading')} disabled={selectedStrategy?.is_default} aria-pressed={editingConfig.strategy_type === 'grid_trading'} className={`h-auto flex-col items-start gap-1 whitespace-normal p-4 text-left ${editingConfig.strategy_type === 'grid_trading' ? 'border-primary bg-accent/50' : 'border-border bg-card'}`}>
                      <span className="block text-sm font-medium text-foreground">{tr('gridTrading')}</span>
                      <span className="mt-1 block text-xs font-normal text-muted-foreground">{tr('gridTradingDesc')}</span>
                    </Button>
                  </div>
                </section>
              )}

              <div className="space-y-2">
                <MarketContextEditor
                  key={selectedStrategy.id}
                  config={editingConfig.market_reference ?? []}
                  onChange={(next) => updateConfig('market_reference', next)}
                  disabled={selectedStrategy.is_default}
                  language={language}
                />
                {configSections.map(({ key, icon: Icon, iconClassName, title, content }) => (
                  <div key={key} className="overflow-hidden rounded-lg border border-border bg-card">
                    <button type="button" onClick={() => toggleSection(key)} aria-expanded={expandedSections[key]} className="flex w-full items-center justify-between px-4 py-3 text-left transition-colors hover:bg-accent/50">
                      <span className="flex items-center gap-2">
                        <Icon className={`h-4 w-4 ${iconClassName}`} aria-hidden="true" />
                        <span className="text-sm font-medium text-foreground">{title}</span>
                      </span>
                      {expandedSections[key] ? <ChevronDown className="h-4 w-4 text-muted-foreground" aria-hidden="true" /> : <ChevronRight className="h-4 w-4 text-muted-foreground" aria-hidden="true" />}
                    </button>
                    {expandedSections[key] && <div className="border-t border-border px-4 py-4">{content}</div>}
                  </div>
                ))}
              </div>
            </>
          ) : (
            <div className="flex min-h-[320px] items-center justify-center rounded-lg border border-border bg-card">
              <div className="text-center">
                <Activity className="mx-auto mb-2 h-12 w-12 text-muted-foreground" aria-hidden="true" />
                <p className="text-sm text-muted-foreground">{tr('selectOrCreate')}</p>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

export default StrategyStudioPage
