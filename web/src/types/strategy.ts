// Strategy Studio Types
// One bound trader's relationship to the latest saved version: what it runs,
// whether the save is pending for it, and whether an explicit start now would
// adopt that save (with the per-trader blockers when it would not).
export interface StrategyAffectedTrader {
  id: string
  name: string
  // The version of the current or last run batch; 0 means it never adopted one.
  running_version: number
  // The latest save differs from the running version.
  pending: boolean
  can_start: boolean
  reasons: string[]
  desired_state?: string
  runtime_status?: string
  is_running?: boolean
}

export interface Strategy {
  id: string
  name: string
  description: string
  is_default: boolean
  config: StrategyConfig
  // Monotonic revision of the saved config; every save increments it.
  version: number
  affected_traders?: StrategyAffectedTrader[]
  created_at: string
  updated_at: string
}

// PUT /api/strategies/:id response.
export interface StrategyUpdateResult {
  message: string
  version: number
  affected_traders: StrategyAffectedTrader[]
  warnings?: string[]
}

// 策略使用统计
export interface StrategyStats {
  clone_count: number // 被克隆次数
  active_users: number // 当前使用人数
  top_performers?: StrategyPerformer[] // 收益排行
}

// 策略使用者收益排行
export interface StrategyPerformer {
  user_id: string
  user_name: string // 脱敏后的用户名
  total_pnl_pct: number // 总收益率
  total_pnl: number // 总收益金额
  win_rate: number // 胜率
  trade_count: number // 交易次数
  using_since: string // 使用开始时间
  rank: number // 排名
}

export interface PromptSectionsConfig {
  role_definition?: string
  trading_frequency?: string
  entry_standards?: string
  decision_process?: string
}

export const MARKET_REFERENCE_KEYS = [
  'gainers',
  'losers',
  'turnover',
  'funding_positive',
  'funding_negative',
  'liquidations',
  'overview',
  'fear_greed',
  'btc_social',
  'btc_news',
  'market_announcements',
  'gate_announcements',
] as const

export type MarketReferenceKey = (typeof MARKET_REFERENCE_KEYS)[number]

export type MarketReferenceStatus = 'ok' | 'stale' | 'unknown' | 'failed'

// One ranking row. Null means the source had no value; 0 is a real zero.
export interface RankingItem {
  contract: string
  name: string
  change_24h_pct: number | null
  mark_price: number | null
  volume_24h: number | null
  funding_rate: number | null
}

export interface ExcludedItem {
  contract: string
  reason: string
}

export interface MarketReferenceExtra {
  source: string
  as_of: string | null
  status: MarketReferenceStatus
  items?: unknown[]
  error?: string
}

// GET /api/market/references/:key. The server assembles the same source,
// order, freshness and failure semantics that ticket 11's summary uses.
export interface MarketReference {
  key: MarketReferenceKey
  source: string
  as_of: string | null
  status: MarketReferenceStatus
  items: unknown[]
  extras?: Record<string, MarketReferenceExtra>
}

export const STRATEGY_CONFIG_INVALID = 'STRATEGY_CONFIG_INVALID' as const

export interface StrategyConfigErrorBody {
  error: string
  code: typeof STRATEGY_CONFIG_INVALID
  error_key: typeof STRATEGY_CONFIG_INVALID
  error_params: {
    field?: string
    reason: string
  }
}

export interface StrategyConfig {
  // v2 is the only accepted schema; the web never adds this to an old file.
  schema_version: 2
  // Strategy type: "ai_trading" (default) or "grid_trading"
  strategy_type?: 'ai_trading' | 'grid_trading'
  // Language setting: "zh" for Chinese, "en" for English
  // Determines the language used for data formatting and prompt generation
  language?: 'zh' | 'en'
  // Top-level market reference selection; empty array means all off.
  market_reference: MarketReferenceKey[]
  // AI trading configuration (nested under ai_config).
  ai_config?: AIStrategyConfig
  // Grid trading configuration (only used when strategy_type is 'grid_trading')
  grid_config?: GridStrategyConfig | null
}

export interface AIStrategyConfig {
  coin_source: CoinSourceConfig
  indicators: IndicatorConfig
  custom_prompt?: string
  risk_control: RiskControlConfig
  prompt_sections?: PromptSectionsConfig
}

// v1 三开关。v2 只用顶层 market_reference；此类型仅为 07 删除旧编辑器前保留。
export interface MarketContextConfig {
  overview?: boolean
  fear_greed?: boolean
  news_sentiment?: boolean
}

// Grid trading specific configuration
export interface GridStrategyConfig {
  // Trading pair (e.g., "BTCUSDT")
  symbol: string
  // Number of grid levels (5-50)
  grid_count: number
  // Total investment in USDT
  total_investment: number
  // Leverage (1-20)
  leverage: number
  // Upper price boundary (0 = auto-calculate from ATR)
  upper_price: number
  // Lower price boundary (0 = auto-calculate from ATR)
  lower_price: number
  // Use ATR to auto-calculate bounds
  use_atr_bounds: boolean
  // ATR multiplier for bound calculation (default 2.0)
  atr_multiplier: number
  // Position distribution: "uniform" | "gaussian" | "pyramid"
  distribution: 'uniform' | 'gaussian' | 'pyramid'
  // Maximum drawdown percentage before emergency exit
  max_drawdown_pct: number
  // Stop loss percentage per position
  stop_loss_pct: number
  // Daily loss limit percentage
  daily_loss_limit_pct: number
  // Use maker-only orders for lower fees
  use_maker_only: boolean
  // Enable automatic grid direction adjustment based on box breakouts
  enable_direction_adjust?: boolean
  // Direction bias ratio for long_bias/short_bias modes (default 0.7 = 70%/30%)
  direction_bias_ratio?: number
}

export interface CoinSourceConfig {
  static_coins?: string[]
  excluded_coins?: string[] // 排除的币种列表
}

export interface IndicatorConfig {
  klines: KlineConfig
  // Raw OHLCV kline data - required for AI analysis
  enable_raw_klines: boolean
  // Technical indicators (optional)
  enable_ema: boolean
  enable_macd: boolean
  enable_rsi: boolean
  enable_atr: boolean
  enable_boll: boolean
  enable_volume: boolean
  enable_oi: boolean
  enable_funding_rate: boolean
  ema_periods?: number[]
  rsi_periods?: number[]
  atr_periods?: number[]
  boll_periods?: number[]
  external_data_sources?: ExternalDataSource[]
}

export interface KlineConfig {
  primary_timeframe: string
  primary_count: number
  longer_timeframe?: string
  longer_count?: number
  enable_multi_timeframe: boolean
  // 新增：支持选择多个时间周期
  selected_timeframes?: string[]
}

export interface ExternalDataSource {
  name: string
  type: 'api' | 'webhook'
  url: string
  method: string
  headers?: Record<string, string>
  data_path?: string
  refresh_secs?: number
}

export interface RiskControlConfig {
  // Max number of coins held simultaneously (CODE ENFORCED)
  max_positions: number

  // Trading Leverage - exchange leverage for opening positions (AI guided)
  btc_eth_max_leverage: number // BTC/ETH max exchange leverage
  altcoin_max_leverage: number // Altcoin max exchange leverage

  // Open position notional = principal × this percent (1-20, step 0.1, default 10)
  position_percent: number

  // Risk Parameters
  max_margin_usage: number // Max margin utilization, e.g. 0.9 = 90% (CODE ENFORCED)
  min_risk_reward_ratio: number // Min take_profit / stop_loss ratio (AI guided)
  min_confidence: number // Min AI confidence to open position (AI guided)
}
