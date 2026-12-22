import type { AgentStep } from '../../types/agent'
import { useLanguage } from '../../contexts/LanguageContext'

interface AgentStepPanelProps {
  steps?: AgentStep[]
  visible?: boolean
}

const statusStyles: Record<AgentStep['status'], { dot: string; text: string }> =
  {
    planning: { dot: '#295be8', text: '#324b76' },
    pending: { dot: '#c7d2e3', text: '#7b879a' },
    running: { dot: '#295be8', text: '#204bc4' },
    completed: { dot: '#2e8b57', text: '#268058' },
    replanned: { dot: '#0e7490', text: '#0e7490' },
  }

// Map raw backend tool names to friendly user-facing labels.
// Backend emits `step.label` like `tool:get_positions` and we render that as
// "📊 Checking your positions" instead of hiding it from the user.
const toolLabels: Record<string, { zh: string; en: string }> = {
  // Read-only state
  get_positions: { zh: '📊 检查持仓', en: '📊 Checking positions' },
  get_balance: { zh: '💰 查余额', en: '💰 Reading balance' },
  get_trade_history: { zh: '📜 查交易历史', en: '📜 Reading trade history' },
  get_decisions: { zh: '🤖 查 AI 决策记录', en: '🤖 Reading AI decisions' },
  get_strategies: { zh: '📋 查策略列表', en: '📋 Listing strategies' },
  get_candidate_coins: { zh: '🎯 查标的池', en: '🎯 Reading candidate pool' },
  get_exchange_configs: { zh: '🔌 查交易所配置', en: '🔌 Reading exchanges' },
  get_model_configs: { zh: '🧠 查 AI 模型', en: '🧠 Reading AI models' },
  get_preferences: { zh: '⚙️ 查偏好', en: '⚙️ Reading preferences' },
  get_backend_logs: { zh: '🪵 查后台日志', en: '🪵 Reading logs' },
  get_watchlist: { zh: '👁 查关注列表', en: '👁 Reading watchlist' },

  // Market data
  search_stock: { zh: '🔍 搜索股票', en: '🔍 Searching stocks' },
  get_market_price: { zh: '📈 查实时价格', en: '📈 Fetching price' },
  get_market_snapshot: {
    zh: '📈 查市场快照',
    en: '📈 Reading market snapshot',
  },
  get_kline: { zh: '📈 查 K 线', en: '📈 Reading candlesticks' },

  // Mutating
  manage_trader: { zh: '🤖 管理 Trader', en: '🤖 Managing trader' },
  manage_strategy: { zh: '📋 管理策略', en: '📋 Managing strategy' },
  manage_exchange_config: { zh: '🔌 管理交易所', en: '🔌 Managing exchange' },
  manage_model_config: { zh: '🧠 管理 AI 模型', en: '🧠 Managing AI model' },
  manage_preferences: { zh: '⚙️ 更新偏好', en: '⚙️ Updating preferences' },
  manage_watchlist: { zh: '👁 更新关注列表', en: '👁 Updating watchlist' },
  execute_trade: { zh: '⚡ 准备下单', en: '⚡ Preparing trade' },
}

function friendlyStepLabel(rawLabel: string, lang: 'zh' | 'en'): string {
  const trimmed = rawLabel.trim()
  if (trimmed.toLowerCase().startsWith('tool:')) {
    const toolName = trimmed.slice(5).trim().toLowerCase()
    const entry = toolLabels[toolName]
    if (entry) return entry[lang]
    // Unknown tool — surface a generic but still informative label
    const generic = {
      zh: `🔧 调用 ${toolName}`,
      en: `🔧 Calling ${toolName}`,
    }
    return generic[lang]
  }
  return rawLabel
}

export function AgentStepPanel({ steps, visible }: AgentStepPanelProps) {
  const { language } = useLanguage()
  const lang = language === 'zh' ? 'zh' : 'en'

  if (!visible || !steps || steps.length === 0) {
    return null
  }

  // Drop only the internal-routing chatter (central_brain); keep tool steps —
  // they are exactly what the user wants to see ("agent is actually doing something").
  const visibleSteps = steps.filter((step) => {
    const detail = (step.detail || '').trim().toLowerCase()
    return detail !== 'central_brain'
  })

  if (visibleSteps.length === 0) {
    return null
  }

  const liveRunHeading = lang === 'zh' ? 'AGENT 实时动作' : 'LIVE RUN'

  return (
    <div className="mb-3 rounded-xl border border-[var(--line)] bg-white px-3 py-2.5">
      <div className="mb-2.5 text-[11px] font-bold uppercase tracking-[0.08em] text-nofx-text-muted">
        {liveRunHeading}
      </div>
      <div className="flex flex-col gap-2">
        {visibleSteps.map((step) => {
          const style = statusStyles[step.status]
          const label = friendlyStepLabel(step.label, lang)
          return (
            <div
              key={step.id}
              className="grid grid-cols-[14px_1fr] items-start gap-2"
            >
              <span
                className="mt-[5px] h-2 w-2 rounded-full"
                style={{
                  background: style.dot,
                  boxShadow:
                    step.status === 'running'
                      ? '0 0 0 4px rgba(41,91,232,0.08)'
                      : 'none',
                }}
              />
              <div>
                <div
                  className={`text-[12.5px] leading-normal ${
                    step.status === 'running' ? 'font-semibold' : 'font-medium'
                  }`}
                  style={{ color: style.text }}
                >
                  {label}
                </div>
                {step.detail &&
                  step.detail.trim().toLowerCase() !== 'central_brain' && (
                    <div className="mt-0.5 text-[11.5px] leading-snug text-nofx-text-muted">
                      {step.detail}
                    </div>
                  )}
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
