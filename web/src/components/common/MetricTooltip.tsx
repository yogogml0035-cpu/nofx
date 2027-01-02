import { useState, useRef, useEffect } from 'react'
import { HelpCircle } from 'lucide-react'
import katex from 'katex'
import 'katex/dist/katex.min.css'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { cn } from '@/lib/cn'
import { t, type Language } from '../../i18n/translations'

export interface MetricDefinition {
  key: string
  nameEn: string
  nameZh: string
  formula: string // LaTeX formula
  descriptionEn: string
  descriptionZh: string
}

// Metric definitions with formulas
export const METRIC_DEFINITIONS: Record<string, MetricDefinition> = {
  total_return: {
    key: 'total_return',
    nameEn: 'Total Return',
    nameZh: '总收益率',
    formula:
      'R_{total} = \\frac{V_{end} - V_{start}}{V_{start}} \\times 100\\%',
    descriptionEn: 'Measures overall portfolio performance from start to end',
    descriptionZh: '衡量投资组合从开始到结束的整体收益表现',
  },
  annualized_return: {
    key: 'annualized_return',
    nameEn: 'Annualized Return',
    nameZh: '年化收益率',
    formula: 'R_{ann} = \\left(1 + R_{total}\\right)^{\\frac{252}{n}} - 1',
    descriptionEn: 'Standardized yearly return rate (252 trading days)',
    descriptionZh: '标准化年度收益率（按252个交易日计算）',
  },
  max_drawdown: {
    key: 'max_drawdown',
    nameEn: 'Maximum Drawdown',
    nameZh: '最大回撤',
    formula:
      'MDD = \\max_{t} \\left( \\frac{Peak_t - Trough_t}{Peak_t} \\right)',
    descriptionEn: 'Largest peak-to-trough decline during the period',
    descriptionZh: '期间内从峰值到谷底的最大跌幅',
  },
  sharpe_ratio: {
    key: 'sharpe_ratio',
    nameEn: 'Sharpe Ratio',
    nameZh: '夏普比率',
    formula: 'SR = \\frac{\\bar{r} - r_f}{\\sigma}',
    descriptionEn:
      'Risk-adjusted return per unit of volatility (r̄=avg return, rf=risk-free rate, σ=std dev)',
    descriptionZh:
      '单位波动风险下的超额收益（r̄=平均收益，rf=无风险利率，σ=标准差）',
  },
  sortino_ratio: {
    key: 'sortino_ratio',
    nameEn: 'Sortino Ratio',
    nameZh: '索提诺比率',
    formula: 'Sortino = \\frac{\\bar{r} - r_f}{\\sigma_d}',
    descriptionEn: 'Return per unit of downside risk (σd=downside deviation)',
    descriptionZh: '单位下行风险的收益（σd=下行标准差）',
  },
  calmar_ratio: {
    key: 'calmar_ratio',
    nameEn: 'Calmar Ratio',
    nameZh: '卡玛比率',
    formula: 'Calmar = \\frac{R_{ann}}{|MDD|}',
    descriptionEn: 'Annualized return divided by maximum drawdown',
    descriptionZh: '年化收益率与最大回撤的比值',
  },
  win_rate: {
    key: 'win_rate',
    nameEn: 'Win Rate',
    nameZh: '胜率',
    formula: 'WinRate = \\frac{N_{win}}{N_{total}} \\times 100\\%',
    descriptionEn: 'Percentage of profitable trades',
    descriptionZh: '盈利交易占总交易数的百分比',
  },
  profit_factor: {
    key: 'profit_factor',
    nameEn: 'Profit Factor',
    nameZh: '盈亏比',
    formula: 'PF = \\frac{\\sum Profits}{|\\sum Losses|}',
    descriptionEn: 'Ratio of gross profit to gross loss',
    descriptionZh: '总盈利与总亏损的比值',
  },
  volatility: {
    key: 'volatility',
    nameEn: 'Volatility',
    nameZh: '波动率',
    formula: '\\sigma = \\sqrt{\\frac{1}{n}\\sum_{i=1}^{n}(r_i - \\bar{r})^2}',
    descriptionEn: 'Standard deviation of returns',
    descriptionZh: '收益率的标准差',
  },
  var_95: {
    key: 'var_95',
    nameEn: 'VaR (95%)',
    nameZh: '风险价值',
    formula: 'P(R < VaR_{95\\%}) = 5\\%',
    descriptionEn: '95% confidence level maximum expected loss',
    descriptionZh: '95%置信水平下的最大预期损失',
  },
  alpha: {
    key: 'alpha',
    nameEn: 'Alpha',
    nameZh: '超额收益',
    formula: '\\alpha = R_{portfolio} - R_{benchmark}',
    descriptionEn: 'Excess return over benchmark',
    descriptionZh: '相对于基准的超额收益',
  },
  beta: {
    key: 'beta',
    nameEn: 'Beta',
    nameZh: '贝塔系数',
    formula: '\\beta = \\frac{Cov(R_p, R_m)}{Var(R_m)}',
    descriptionEn: 'Portfolio sensitivity to market movements',
    descriptionZh: '投资组合对市场波动的敏感度',
  },
  information_ratio: {
    key: 'information_ratio',
    nameEn: 'Information Ratio',
    nameZh: '信息比率',
    formula: 'IR = \\frac{\\alpha}{\\sigma_{tracking}}',
    descriptionEn: 'Alpha per unit of tracking error',
    descriptionZh: '单位跟踪误差的超额收益',
  },
  avg_trade_pnl: {
    key: 'avg_trade_pnl',
    nameEn: 'Avg Trade PnL',
    nameZh: '平均盈亏',
    formula: '\\bar{PnL} = \\frac{\\sum PnL_i}{N}',
    descriptionEn: 'Average profit/loss per trade',
    descriptionZh: '每笔交易的平均盈亏',
  },
  expectancy: {
    key: 'expectancy',
    nameEn: 'Expectancy',
    nameZh: '期望收益',
    formula: 'E = (WinRate \\times \\bar{W}) - (LossRate \\times \\bar{L})',
    descriptionEn: 'Expected return per trade',
    descriptionZh: '每笔交易的期望收益',
  },
}

interface FormulaRendererProps {
  formula: string
  displayMode?: boolean
}

function FormulaRenderer({
  formula,
  displayMode = true,
}: FormulaRendererProps) {
  const containerRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (containerRef.current) {
      try {
        katex.render(formula, containerRef.current, {
          throwOnError: false,
          displayMode,
          output: 'html',
        })
      } catch (e) {
        console.error('KaTeX render error:', e)
        containerRef.current.textContent = formula
      }
    }
  }, [formula, displayMode])

  return <div ref={containerRef} className="formula-container" />
}

interface MetricTooltipProps {
  metricKey: string
  language?: string
  size?: number
  className?: string
}

export function MetricTooltip({
  metricKey,
  language = 'en',
  size = 14,
  className = '',
}: MetricTooltipProps) {
  const [open, setOpen] = useState(false)
  const pointerDownRef = useRef(false)
  const metric = METRIC_DEFINITIONS[metricKey]

  if (!metric) {
    return null
  }

  const lang: Language = language === 'zh' ? 'zh' : 'en'
  const name = lang === 'zh' ? metric.nameZh : metric.nameEn
  const description =
    lang === 'zh' ? metric.descriptionZh : metric.descriptionEn
  const formulaLabel = t('metricTooltip.formula', lang)
  const triggerLabel = lang === 'zh' ? `${name}说明` : `Info about ${name}`

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-label={triggerLabel}
          aria-expanded={open}
          onPointerDownCapture={() => {
            pointerDownRef.current = true
          }}
          onClickCapture={() => {
            pointerDownRef.current = false
          }}
          onFocus={() => {
            if (pointerDownRef.current) {
              pointerDownRef.current = false
              return
            }
            setOpen(true)
          }}
          className={cn(
            'h-auto w-auto rounded-full p-0.5 text-muted-foreground hover:bg-accent hover:text-accent-foreground [&_svg]:size-auto',
            className
          )}
        >
          <HelpCircle size={size} aria-hidden="true" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="center"
        sideOffset={6}
        aria-label={name}
        onOpenAutoFocus={(event) => event.preventDefault()}
        className="w-80 max-w-[calc(100vw-2rem)] space-y-3 p-4"
      >
        <div className="border-b border-border pb-2 text-sm font-semibold text-foreground">
          {name}
        </div>
        <div className="rounded-md bg-muted p-3 text-foreground">
          <div className="mb-2 text-xs text-muted-foreground">
            {formulaLabel}
          </div>
          <div className="flex max-w-full items-center justify-center overflow-x-auto py-1">
            <FormulaRenderer formula={metric.formula} displayMode={false} />
          </div>
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">
          {description}
        </p>
      </PopoverContent>
    </Popover>
  )
}

// Convenience component for inline metric label with tooltip
interface MetricLabelProps {
  metricKey: string
  label?: string
  language?: string
  className?: string
}

export function MetricLabel({
  metricKey,
  label,
  language = 'en',
  className = '',
}: MetricLabelProps) {
  const metric = METRIC_DEFINITIONS[metricKey]
  const displayLabel =
    label || (language === 'zh' ? metric?.nameZh : metric?.nameEn) || metricKey

  return (
    <span className={cn('inline-flex items-center gap-1', className)}>
      {displayLabel}
      <MetricTooltip metricKey={metricKey} language={language} size={12} />
    </span>
  )
}
