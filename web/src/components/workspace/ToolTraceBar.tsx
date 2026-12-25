import { useState } from 'react'
import { Check, ChevronDown, ChevronRight, Loader2, Wrench } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { AgentStep } from '../../types/agent'
import type { AgentToolCallTrace } from '../../types'

interface ToolTraceBarProps {
  toolCalls?: AgentToolCallTrace[]
  steps?: AgentStep[]
  streaming?: boolean
  language: Language
}

const TOOL_LABELS: Record<string, { zh: string; en: string }> = {
  get_workspace_summary: { zh: '工作台总览', en: 'Workspace summary' },
  get_trader_protection_status: {
    zh: '保护监控状态',
    en: 'Protection status',
  },
  get_trader_memory: { zh: '跨周期交易记忆', en: 'Trader memory' },
  get_decisions: { zh: 'AI 决策记录', en: 'AI decisions' },
  get_backend_logs: { zh: '后台运行日志', en: 'Backend logs' },
  get_positions: { zh: '当前持仓', en: 'Positions' },
  get_balance: { zh: '账户余额', en: 'Account balance' },
  get_trade_history: { zh: '成交历史', en: 'Trade history' },
  get_strategies: { zh: '策略列表', en: 'Strategies' },
  get_exchange_configs: { zh: '交易所配置', en: 'Exchange configs' },
  get_model_configs: { zh: '模型配置', en: 'Model configs' },
  get_preferences: { zh: '长期偏好', en: 'Preferences' },
  get_candidate_coins: { zh: '候选标的池', en: 'Candidate coins' },
  get_watchlist: { zh: '关注列表', en: 'Watchlist' },
  get_market_price: { zh: '实时价格', en: 'Market price' },
  get_market_snapshot: { zh: '市场快照', en: 'Market snapshot' },
  get_kline: { zh: 'K 线数据', en: 'Kline data' },
  get_order_book_and_flow: { zh: '盘口与成交微结构', en: 'Order book & flow' },
  get_market_intelligence: { zh: '市场情报', en: 'Market intelligence' },
  analyze_trade_setup: { zh: '交易机会分析', en: 'Trade setup analysis' },
  simulate_trade_plan: { zh: '下单计划模拟', en: 'Trade plan simulation' },
  search_stock: { zh: '标的搜索', en: 'Symbol search' },
  manage_trader: { zh: '交易员管理', en: 'Manage trader' },
  manage_strategy: { zh: '策略管理', en: 'Manage strategy' },
  manage_exchange_config: { zh: '交易所管理', en: 'Manage exchange' },
  manage_model_config: { zh: '模型管理', en: 'Manage model' },
  manage_preferences: { zh: '更新偏好', en: 'Update preferences' },
  manage_watchlist: { zh: '更新关注列表', en: 'Update watchlist' },
  manage_watchpoints: { zh: '更新观察点位', en: 'Update watchpoints' },
  execute_trade: { zh: '交易执行检查', en: 'Trade execution' },
}

function formatToolLabel(name: string, language: Language): string {
  const key = name.trim().toLowerCase()
  const known = TOOL_LABELS[key]
  if (known) return known[language]
  return name
}

function meaningfulLegacySteps(steps?: AgentStep[]): AgentStep[] {
  if (!steps || steps.length === 0) return []
  return steps.filter((step) => {
    const detail = (step.detail || '').trim().toLowerCase()
    return detail !== 'central_brain' && step.status !== 'planning'
  })
}

export function ToolTraceBar({
  toolCalls,
  steps,
  streaming,
  language,
}: ToolTraceBarProps) {
  const [expanded, setExpanded] = useState(false)

  const calls = toolCalls ?? []
  const legacySteps = calls.length === 0 ? meaningfulLegacySteps(steps) : []

  const totalCount =
    calls.length > 0
      ? calls.reduce((sum, item) => sum + (item.count ?? 1), 0)
      : legacySteps.length

  if (totalCount === 0) return null

  const isRunning =
    Boolean(streaming) &&
    (calls.some((item) => item.status === 'running') ||
      legacySteps.some((item) => item.status === 'running'))

  const summaryText = isRunning
    ? t('workspace.toolTraceRunning', language, { count: totalCount })
    : totalCount === 1
      ? t('workspace.toolTraceOneDone', language)
      : t('workspace.toolTraceDone', language, { count: totalCount })

  return (
    <div
      data-testid="copilot-tool-trace"
      className="mb-2 rounded-lg border border-[var(--line)] bg-[#f8fafd] text-xs"
    >
      <button
        type="button"
        onClick={() => setExpanded((prev) => !prev)}
        aria-expanded={expanded}
        className="flex w-full items-center justify-between gap-2 px-2.5 py-1.5 text-left text-[11px] font-medium text-nofx-text-muted transition-colors hover:text-nofx-text-main"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          {isRunning ? (
            <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-[#295be8]" />
          ) : (
            <Wrench className="h-3 w-3 shrink-0 text-[#295be8]" />
          )}
          <span className="truncate">{summaryText}</span>
        </span>
        {expanded ? (
          <ChevronDown className="h-3.5 w-3.5 shrink-0" />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 shrink-0" />
        )}
      </button>

      {expanded && (
        <div className="space-y-1 border-t border-[var(--line)] px-2.5 py-2">
          {calls.length > 0
            ? calls.map((call, idx) => {
                const running = Boolean(streaming) && call.status === 'running'
                return (
                  <div
                    key={`${call.name}-${idx}`}
                    className="flex items-center justify-between gap-2 text-[11px]"
                  >
                    <div className="flex min-w-0 items-center gap-1.5">
                      {running ? (
                        <Loader2 className="h-3 w-3 shrink-0 animate-spin text-[#295be8]" />
                      ) : (
                        <Check className="h-3 w-3 shrink-0 text-nofx-success" />
                      )}
                      <span className="truncate font-medium text-nofx-text-main">
                        {formatToolLabel(call.name, language)}
                      </span>
                      <span className="truncate font-mono text-[10px] text-nofx-text-muted">
                        {call.name}
                      </span>
                    </div>
                    {call.count && call.count > 1 && (
                      <span className="shrink-0 rounded bg-white px-1 py-0.5 font-mono text-[10px] text-nofx-text-muted">
                        ×{call.count}
                      </span>
                    )}
                  </div>
                )
              })
            : legacySteps.map((step) => (
                <div
                  key={step.id}
                  className="flex items-center gap-1.5 text-[11px]"
                >
                  {step.status === 'running' && streaming ? (
                    <Loader2 className="h-3 w-3 shrink-0 animate-spin text-[#295be8]" />
                  ) : (
                    <Check className="h-3 w-3 shrink-0 text-nofx-success" />
                  )}
                  <span className="truncate text-nofx-text-main">
                    {step.label}
                  </span>
                </div>
              ))}
        </div>
      )}
    </div>
  )
}
