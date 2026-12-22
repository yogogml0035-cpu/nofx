import { useState, useEffect, useRef } from 'react'
import { Loader2, Info } from 'lucide-react'
import type { StrategyConfig } from '../../types'
import { t, type Language } from '../../i18n/translations'

const API_BASE = import.meta.env.VITE_API_BASE || ''

interface ModelLimit {
  id?: string
  name: string
  context_limit: number
  desired_output_budget?: number
  output_budget: number
  output_capped?: boolean
  context_exceeded?: boolean
  invalid_capability?: boolean
  required: number
  usage_pct: number
  level: string
}

interface TokenEstimateResult {
  total: number
  prompt_total?: number
  prompt_basis?: string
  model_limits: ModelLimit[]
  suggestions: string[]
  notices?: string[]
  // Global fallbacks come from the backend's single default constant; the UI
  // must not carry a second hardcoded 1M.
  default_context_limit?: number
  default_output_budget?: number
}

interface TokenEstimateBarProps {
  config: StrategyConfig | null
  language: Language
  strategyId?: string
  onTokenCountChange?: (total: number) => void
}

export function TokenEstimateBar({
  config,
  language,
  strategyId,
  onTokenCountChange,
}: TokenEstimateBarProps) {
  const [estimate, setEstimate] = useState<TokenEstimateResult | null>(null)
  const [isLoading, setIsLoading] = useState(false)
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  const tr = (key: string) => t(`strategyStudio.${key}`, language)

  useEffect(() => {
    if (!config) {
      setEstimate(null)
      return
    }

    if (debounceRef.current) {
      clearTimeout(debounceRef.current)
    }

    debounceRef.current = setTimeout(async () => {
      setIsLoading(true)
      try {
        const token =
          typeof localStorage !== 'undefined'
            ? localStorage.getItem('auth_token')
            : null
        const headers: Record<string, string> = {
          'Content-Type': 'application/json',
        }
        if (token) headers.Authorization = `Bearer ${token}`
        const response = await fetch(
          `${API_BASE}/api/strategies/estimate-tokens`,
          {
            method: 'POST',
            headers,
            body: JSON.stringify({
              config,
              strategy_id: strategyId || undefined,
            }),
          }
        )
        if (response.ok) {
          const data = await response.json()
          setEstimate(data)
          onTokenCountChange?.(data.total)
        }
      } catch {
        // silently ignore — non-critical UI element
      } finally {
        setIsLoading(false)
      }
    }, 800)

    return () => {
      if (debounceRef.current) {
        clearTimeout(debounceRef.current)
      }
    }
  }, [config, strategyId])

  if (!config) return null

  if (isLoading && !estimate) {
    return (
      <div className="flex items-center gap-1.5 text-xs text-nofx-text-muted">
        <Loader2 className="w-3 h-3 animate-spin" />
        <span>{tr('tokenEstimating')}</span>
      </div>
    )
  }

  if (!estimate) return null

  // The bar represents the strictest available model (highest usage). With no
  // configured model it uses the backend's default window and output budget.
  const limits = estimate.model_limits || []
  const strictest = limits.length
    ? limits.reduce((worst, limit) =>
        limit.usage_pct > worst.usage_pct ? limit : worst
      )
    : null
  const referenceLimit =
    strictest?.context_limit ?? estimate.default_context_limit ?? 0
  const basis = estimate.prompt_total ?? estimate.total
  const required =
    strictest?.required ?? basis + (estimate.default_output_budget ?? 0)
  // A5-07: with no bound trader the backend renders the MaxPositions
  // conservative upper bound. It is the right hard-gate basis but must be
  // labeled as an upper bound, not presented as the current live estimate.
  const upperBound = estimate.prompt_basis === 'conservative_upper_bound'
  // A5-15: the gate basis may be the last real runtime prompt input, which is
  // larger than the rendered estimate. Never label that value as a render.
  const observedRuntime = estimate.prompt_basis === 'observed_runtime_prompt'
  const pct =
    referenceLimit > 0 ? Math.round((required * 100) / referenceLimit) : 0
  const barWidth = Math.min(pct, 100)

  let barColor = 'var(--color-nofx-success)'
  let textColor = 'var(--color-nofx-text-muted)'
  let level = 'ok'
  // Exactly 100% is allowed by the gate; only an overflow is red. The
  // save warning uses the same strict ">" comparison.
  if (pct > 100) {
    barColor = 'var(--color-nofx-danger)'
    textColor = 'var(--color-nofx-danger)'
    level = 'danger'
  } else if (pct >= 80) {
    // The Flow theme maps the "gold" token to the brand blue; warnings stay yellow.
    barColor = 'var(--color-amber-500)'
    textColor = 'var(--color-amber-500)'
    level = 'warning'
  }

  return (
    <div className="space-y-1">
      <div className="flex items-center gap-2">
        <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-nofx-bg-deeper">
          <div
            className="h-full rounded-full transition-all duration-500"
            data-testid="token-estimate-fill"
            data-level={level}
            style={{ width: `${barWidth}%`, background: barColor }}
          />
        </div>
        <span
          className="text-xs font-mono whitespace-nowrap"
          style={{ color: textColor }}
        >
          {isLoading ? (
            <Loader2 className="w-3 h-3 animate-spin inline" />
          ) : referenceLimit > 0 ? (
            `${pct}%`
          ) : (
            ''
          )}
        </span>
        <div className="relative group">
          <Info className="w-3 h-3 text-nofx-text-muted cursor-help" />
          <div className="absolute bottom-full right-0 mb-1.5 px-2.5 py-1.5 rounded-lg text-[10px] whitespace-nowrap opacity-0 group-hover:opacity-100 transition-opacity pointer-events-none z-50 border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter text-nofx-text-muted shadow-lg">
            {tr('tokenTooltip')} (~{required.toLocaleString()} /{' '}
            {referenceLimit > 0
              ? referenceLimit.toLocaleString()
              : estimate.total.toLocaleString()}
            ){strictest ? ` · ${strictest.name}` : ''}
            {strictest?.output_capped ? ` · ${tr('outputCapped')}` : ''}
            {upperBound
              ? ` · ${tr('upperBoundNote')}`
              : observedRuntime
                ? ` · ${tr('observedPromptNote')}`
                : estimate.prompt_total && estimate.prompt_total > 0
                  ? ` · ${tr('renderedPromptNote')}`
                  : ''}
          </div>
        </div>
      </div>
      {upperBound && (
        <div
          className="text-[10px] text-nofx-text-muted"
          data-testid="token-estimate-upper-bound"
        >
          {tr('upperBoundNotice')}
        </div>
      )}
      {observedRuntime && (
        <div
          className="text-[10px] text-nofx-text-muted"
          data-testid="token-estimate-observed"
        >
          {tr('observedPromptNotice')}
        </div>
      )}
      {(estimate.notices || []).length > 0 && (
        <div
          className="text-[10px] text-nofx-text-muted"
          data-testid="token-estimate-notice"
        >
          {estimate.notices?.join('；')}
        </div>
      )}
    </div>
  )
}
