export type ReasoningEffort = 'low' | 'medium' | 'high' | 'xhigh' | 'max'

export type APIProtocol =
  | 'openai_responses'
  | 'openai_chat_completions'
  | 'anthropic_messages'

export const REASONING_EFFORTS: ReasoningEffort[] = [
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
]

export interface AIModel {
  id: string
  name: string
  provider: string
  enabled: boolean
  has_api_key?: boolean
  apiKey?: string
  customApiUrl?: string
  customModelName?: string
  reasoningEffort?: ReasoningEffort
  contextWindow?: number
  maxOutputTokens?: number
  api_protocol?: APIProtocol
  // Same verdict as every backend gate; absent means false (fail closed).
  usable?: boolean
  // Provider template rows from /api/supported-models publish the protocol a
  // new row of that provider would get.
  default_api_protocol?: APIProtocol
}

export interface TelegramConfig {
  token_masked: string // Masked token like "123456:ABC***XYZ"
  is_bound: boolean // Whether a user has sent /start
  bound_chat_id?: number // The bound chat ID (if any)
  model_id?: string // AI model selected for Telegram replies
}

export interface Exchange {
  id: string // UUID (empty for supported exchange templates)
  exchange_type: string // "binance", "bybit", "okx", "aster", "lighter"
  account_name: string // User-defined account name
  name: string // Display name
  type: 'cex' | 'dex'
  enabled: boolean
  has_api_key?: boolean
  has_secret_key?: boolean
  has_passphrase?: boolean
  apiKey?: string
  secretKey?: string
  passphrase?: string // OKX specific
  testnet?: boolean
  // Aster specific
  asterUser?: string
  asterSigner?: string
  has_aster_private_key?: boolean
  asterPrivateKey?: string
  // LIGHTER specific
  lighterWalletAddr?: string
  has_lighter_private_key?: boolean
  has_lighter_api_key_private_key?: boolean
  lighterPrivateKey?: string
  lighterApiKeyPrivateKey?: string
  lighterApiKeyIndex?: number
}

export type ExchangeAccountStatus =
  | 'ok'
  | 'disabled'
  | 'missing_credentials'
  | 'invalid_credentials'
  | 'permission_denied'
  | 'unavailable'

export interface ExchangeAccountState {
  exchange_id: string
  status: ExchangeAccountStatus
  display_balance?: string
  asset?: string
  total_equity?: number
  available_balance?: number
  checked_at: string
  error_code?: string
  error_message?: string
}

export interface ExchangeAccountStateResponse {
  states: Record<string, ExchangeAccountState>
}

export interface CreateExchangeRequest {
  exchange_type: string // "binance", "bybit", "okx", "aster", "lighter"
  account_name: string // User-defined account name
  enabled: boolean
  api_key?: string
  secret_key?: string
  passphrase?: string
  testnet?: boolean
  aster_user?: string
  aster_signer?: string
  aster_private_key?: string
  lighter_wallet_addr?: string
  lighter_private_key?: string
  lighter_api_key_private_key?: string
  lighter_api_key_index?: number
}

export interface CreateTraderRequest {
  name: string
  ai_model_id: string
  exchange_id: string
  strategy_id?: string // 策略ID（新版，使用保存的策略配置）
  scan_interval_minutes?: number
  is_cross_margin?: boolean
  // 初始余额（盈亏统计的基准）。只在更新时发送且必须大于 0；创建时由后端取交易所账户的当前本金
  initial_balance?: number
  // 以下字段为向后兼容保留，新版使用策略配置
  btc_eth_leverage?: number
  altcoin_leverage?: number
  trading_symbols?: string
  custom_prompt?: string
  override_base_prompt?: boolean
  system_prompt_template?: string
}

export interface UpdateModelConfigRequest {
  // Explicit user/admin opt-in: stop affected running traders before applying a
  // capability change that would overflow their rendered prompt.
  force?: boolean
  models: {
    [key: string]: {
      enabled: boolean
      api_key: string
      custom_api_url?: string
      custom_model_name?: string
      reasoning_effort?: ReasoningEffort
      context_window?: number
      max_output_tokens?: number
      // Omitted keeps the stored protocol on update and applies the provider
      // default on create.
      api_protocol?: APIProtocol
    }
  }
}

export interface UpdateExchangeConfigRequest {
  exchanges: {
    [key: string]: {
      enabled: boolean
      api_key: string
      secret_key: string
      passphrase?: string
      testnet?: boolean
      // Aster 特定字段
      aster_user?: string
      aster_signer?: string
      aster_private_key?: string
      // LIGHTER 特定字段
      lighter_wallet_addr?: string
      lighter_private_key?: string
      lighter_api_key_private_key?: string
      lighter_api_key_index?: number
    }
  }
}
