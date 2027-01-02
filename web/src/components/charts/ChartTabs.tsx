import { useState, useEffect } from 'react'
import { EquityChart } from './EquityChart'
import { AdvancedChart } from './AdvancedChart'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import { strategyApi } from '../../lib/api/strategies'
import { Combobox } from '@/components/ui/select'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { BarChart3, CandlestickChart } from 'lucide-react'
import { motion, AnimatePresence } from 'framer-motion'

interface ChartTabsProps {
  traderId: string
  selectedSymbol?: string // Externally selected symbol
  updateKey?: number // Force update key
  strategyId?: string // 当前 trader 绑定策略，用于行情标的下拉选项
  onSymbolChange?: (symbol: string) => void
}

type ChartTab = 'equity' | 'kline'
type Interval = '1m' | '5m' | '15m' | '30m' | '1h' | '4h' | '1d'

const INTERVALS: { value: Interval; label: string }[] = [
  { value: '1m', label: '1m' },
  { value: '5m', label: '5m' },
  { value: '15m', label: '15m' },
  { value: '30m', label: '30m' },
  { value: '1h', label: '1h' },
  { value: '4h', label: '4h' },
  { value: '1d', label: '1d' },
]

export function ChartTabs({
  traderId,
  selectedSymbol,
  updateKey,
  strategyId,
  onSymbolChange,
}: ChartTabsProps) {
  const { language } = useLanguage()
  const [activeTab, setActiveTab] = useState<ChartTab>('equity')
  const [chartSymbol, setChartSymbol] = useState<string>('BTCUSDT')
  const [interval, setInterval] = useState<Interval>('5m')
  const [symbolInput, setSymbolInput] = useState('')
  // 策略自选标的（下拉选项数据源；无策略或读取失败时回退空，仅保留当前符号）
  const [strategySymbols, setStrategySymbols] = useState<string[]>([])

  // 拉取策略自选标的：ai_config.coin_source.static_coins（legacy 平铺）∪ 网格交易对
  useEffect(() => {
    let cancelled = false
    if (!strategyId) {
      setStrategySymbols([])
      return
    }
    strategyApi
      .getStrategy(strategyId, true)
      .then((strategy) => {
        if (cancelled) return
        const config = strategy.config ?? {}
        const coins = config.ai_config?.coin_source?.static_coins ?? []
        // 策略标的统一转紧凑形态（BTC_USDT → BTCUSDT），与图表 kline 请求一致
        const symbols = (
          config.grid_config?.symbol ? [config.grid_config.symbol] : []
        )
          .concat(coins)
          .map((s) => s.trim().toUpperCase().replace(/_/g, ''))
          .filter(Boolean)
        setStrategySymbols(Array.from(new Set(symbols)))
      })
      .catch(() => {
        if (!cancelled) setStrategySymbols([])
      })
    return () => {
      cancelled = true
    }
  }, [strategyId])

  // 下拉选项：当前图表符号恒在首位（受控值必须可选），策略标的去重追加
  const symbolOptions = Array.from(new Set([chartSymbol, ...strategySymbols]))

  const updateChartSymbol = (nextSymbol: string) => {
    const normalized = nextSymbol.trim().toUpperCase().replace(/_/g, '')
    if (!normalized) return
    setChartSymbol(normalized)
    onSymbolChange?.(normalized)
  }

  // Auto-switch to kline chart when symbol selected externally（统一紧凑形态）
  useEffect(() => {
    if (selectedSymbol) {
      const normalized = selectedSymbol.trim().toUpperCase().replace(/_/g, '')
      setChartSymbol(normalized)
      onSymbolChange?.(normalized)
      setActiveTab('kline')
    }
  }, [selectedSymbol, updateKey, onSymbolChange])

  // Handle manual symbol input
  const handleSymbolSubmit = (e: React.FormEvent) => {
    e.preventDefault()
    const symbol = symbolInput.trim().toUpperCase()
    if (symbol) {
      // 加密合约统一 USDT 计价，缺后缀自动补全
      updateChartSymbol(symbol.endsWith('USDT') ? symbol : symbol + 'USDT')
      setSymbolInput('')
    }
  }

  return (
    <div
      className={`relative z-10 flex w-full min-w-0 flex-col rounded-lg border border-border bg-card text-card-foreground transition-all duration-300 ${
        activeTab === 'kline'
          ? 'h-[460px] lg:h-full lg:min-h-0'
          : 'min-h-[460px] lg:h-full lg:min-h-0'
      }`}
    >
      {/*
        Premium Professional Toolbar
        Mobile: Single row, horizontal scroll with gradient mask
        Desktop: Standard flex-wrap/nowrap
      */}
      <div
        className="relative z-20 flex min-w-0 shrink-0 flex-wrap items-center justify-between gap-2 rounded-t-lg border-b border-border bg-muted/50 px-3 py-2"
      >
        <div className="flex flex-nowrap items-center gap-1 shrink-0">
          <Button
            type="button"
            size="sm"
            variant={activeTab === 'equity' ? 'secondary' : 'ghost'}
            aria-pressed={activeTab === 'equity'}
            onClick={() => setActiveTab('equity')}
            className={`h-7 gap-1.5 px-2.5 text-[11px] ${activeTab === 'equity' ? 'border border-primary/30 bg-accent text-accent-foreground' : 'text-muted-foreground'}`}
          >
            <BarChart3 className="h-3.5 w-3.5" aria-hidden="true" />
            <span className="hidden md:inline">
              {t('accountEquityCurve', language)}
            </span>
            <span className="md:hidden">Eq</span>
          </Button>

          <Button
            type="button"
            size="sm"
            variant={activeTab === 'kline' ? 'secondary' : 'ghost'}
            aria-pressed={activeTab === 'kline'}
            onClick={() => {
              setActiveTab('kline')
              onSymbolChange?.(chartSymbol)
            }}
            className={`h-7 gap-1.5 px-2.5 text-[11px] ${activeTab === 'kline' ? 'border border-primary/30 bg-accent text-accent-foreground' : 'text-muted-foreground'}`}
          >
            <CandlestickChart className="h-3.5 w-3.5" aria-hidden="true" />
            <span className="hidden md:inline">
              {t('marketChart', language)}
            </span>
            <span className="md:hidden">Kline</span>
          </Button>
        </div>

        {activeTab === 'kline' && (
          <div className="flex flex-wrap items-center gap-2 min-w-0 max-w-full">
            <Combobox
              value={chartSymbol}
              onValueChange={(val) => updateChartSymbol(val)}
              options={symbolOptions.map((s) => ({ value: s, label: s }))}
              size="sm"
              aria-label={t('symbol', language)}
              searchPlaceholder={t('symbol', language)}
              emptyText={
                language === 'zh' ? '无匹配交易对' : 'No matching symbols'
              }
              className="w-auto shrink-0 max-w-[140px] font-mono font-bold"
            />

            <div className="no-scrollbar flex max-w-[200px] shrink-0 items-center overflow-x-auto rounded border border-border bg-muted md:max-w-none">
              {INTERVALS.map((int) => (
                <Button
                  key={int.value}
                  type="button"
                  variant="ghost"
                  onClick={() => setInterval(int.value)}
                  aria-pressed={interval === int.value}
                  className={`h-6 shrink-0 rounded-none px-2 text-[10px] ${
                    interval === int.value
                      ? 'bg-accent font-semibold text-accent-foreground hover:bg-accent'
                      : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground'
                  }`}
                >
                  {int.label}
                </Button>
              ))}
            </div>

            {/* Quick Input */}
            <form
              onSubmit={handleSymbolSubmit}
              className="hidden md:flex items-center shrink-0"
            >
              <Input
                type="text"
                aria-label={t('symbol', language)}
                value={symbolInput}
                onChange={(e) => setSymbolInput(e.target.value)}
                placeholder="Sym"
                className="h-6 w-16 rounded-r-none border-border bg-card px-2 py-1 font-mono text-[10px]"
              />
              <Button
                type="submit"
                variant="outline"
                className="h-6 rounded-l-none border-border border-l-0 px-2 text-[10px] text-muted-foreground hover:text-foreground"
              >
                Go
              </Button>
            </form>
          </div>
        )}
      </div>

      {/* Tab Content - Chart autosizes to this container */}
      <div className="relative h-full min-h-0 flex-1 overflow-hidden rounded-b-lg bg-card">
        <AnimatePresence mode="wait">
          {activeTab === 'equity' ? (
            <motion.div
              key="equity"
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              transition={{ duration: 0.2 }}
              className="relative w-full lg:h-full lg:absolute lg:inset-0"
            >
              <EquityChart traderId={traderId} embedded />
            </motion.div>
          ) : (
            <motion.div
              key={`kline-${chartSymbol}-${interval}`}
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              transition={{ duration: 0.2 }}
              className="h-full w-full absolute inset-0"
            >
              <AdvancedChart
                symbol={chartSymbol}
                interval={interval}
                traderID={traderId}
                // Dynamic auto-sizing via ResizeObserver
                onSymbolChange={updateChartSymbol}
              />
            </motion.div>
          )}
        </AnimatePresence>
      </div>
    </div>
  )
}
