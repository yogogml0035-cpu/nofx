import { Brain, Landmark, Eye, EyeOff, Copy, Check, Plus } from 'lucide-react'
import type { AIModel, Exchange, ExchangeAccountState } from '../../types'
import type { Language } from '../../i18n/translations'
import { t } from '../../i18n/translations'
import { getModelIcon } from '../common/ModelIcons'
import { formatTokenLimit } from '../../lib/tokenLimits'
import { getExchangeIcon } from '../common/ExchangeIcons'
import {
  AI_PROVIDER_CONFIG,
  getShortName,
  truncateAddress,
} from './model-constants'

interface UsageInfo {
  runningCount: number
  totalCount: number
}

interface ConfigStatusGridProps {
  configuredModels: AIModel[]
  configuredExchanges: Exchange[]
  exchangeAccountStates?: Record<string, ExchangeAccountState>
  isExchangeAccountStatesLoading?: boolean
  visibleExchangeAddresses: Set<string>
  copiedId: string | null
  language: Language
  isModelInUse: (modelId: string) => boolean | undefined
  getModelUsageInfo: (modelId: string) => UsageInfo
  isExchangeInUse: (exchangeId: string) => boolean | undefined
  getExchangeUsageInfo: (exchangeId: string) => UsageInfo
  onModelClick: (modelId: string) => void
  onExchangeClick: (exchangeId: string) => void
  onToggleExchangeAddress: (exchangeId: string) => void
  onCopyAddress: (id: string, address: string) => void
  onAddModel: () => void
  onAddExchange: () => void
}

// Sidebar status rows for the traders workbench. Each row is wrapped: a DEX
// account adds an address row with its own buttons, which cannot nest in the row button.
export function ConfigStatusGrid({
  configuredModels,
  configuredExchanges,
  exchangeAccountStates,
  isExchangeAccountStatesLoading,
  visibleExchangeAddresses,
  copiedId,
  language,
  isModelInUse,
  getModelUsageInfo,
  isExchangeInUse,
  getExchangeUsageInfo,
  onModelClick,
  onExchangeClick,
  onToggleExchangeAddress,
  onCopyAddress,
  onAddModel,
  onAddExchange,
}: ConfigStatusGridProps) {
  const usageBadge = (usageInfo: UsageInfo) =>
    usageInfo.totalCount > 0
      ? `${usageInfo.runningCount}/${usageInfo.totalCount}`
      : language === 'zh'
        ? '就绪'
        : 'STANDBY'

  // Balance or status text, and whether it is a healthy connection.
  const getExchangeState = (
    state: ExchangeAccountState | undefined
  ): { label: string; tone: 'ok' | 'warn' | 'muted' } => {
    if (!state) {
      return {
        label: isExchangeAccountStatesLoading
          ? language === 'zh'
            ? '检查中...'
            : 'CHECKING...'
          : language === 'zh'
            ? '未检查'
            : 'NOT CHECKED',
        tone: 'muted',
      }
    }
    switch (state.status) {
      case 'ok':
        return { label: state.display_balance || '0', tone: 'ok' }
      case 'disabled':
        return {
          label: language === 'zh' ? '已禁用' : 'DISABLED',
          tone: 'muted',
        }
      case 'missing_credentials':
        return {
          label: language === 'zh' ? '配置不完整' : 'INCOMPLETE',
          tone: 'warn',
        }
      case 'invalid_credentials':
        return {
          label: language === 'zh' ? '密钥无效' : 'INVALID KEYS',
          tone: 'warn',
        }
      case 'permission_denied':
        return {
          label: language === 'zh' ? '无余额权限' : 'NO PERMISSION',
          tone: 'warn',
        }
      default:
        return {
          label: language === 'zh' ? '暂时无法获取' : 'UNAVAILABLE',
          tone: 'muted',
        }
    }
  }

  return (
    <>
      <span className="config-nav-label">{t('aiModels', language)}</span>
      {configuredModels.map((model) => {
        const inUse = isModelInUse(model.id)
        const modelId =
          model.customModelName ||
          AI_PROVIDER_CONFIG[model.provider]?.defaultModel ||
          ''
        return (
          <div key={model.id} className="traders-workbench-item">
            <button
              type="button"
              onClick={() => onModelClick(model.id)}
              className={inUse ? 'opacity-80' : undefined}
              title={model.name}
            >
              {getModelIcon(model.provider || model.id, {
                width: 18,
                height: 18,
              }) || <Brain size={18} />}
              <span>
                {getShortName(model.name)}
                {modelId && <small>{modelId}</small>}
                {(model.contextWindow || model.maxOutputTokens) && (
                  <small>
                    {formatTokenLimit(model.contextWindow)} ctx ·{' '}
                    {formatTokenLimit(model.maxOutputTokens)} out
                  </small>
                )}
              </span>
              <b>{usageBadge(getModelUsageInfo(model.id))}</b>
            </button>
          </div>
        )
      })}
      {configuredModels.length === 0 && (
        <p className="px-3 py-1 text-xs text-nofx-text-muted">
          {t('noModelsConfigured', language)}
        </p>
      )}
      <button type="button" onClick={onAddModel}>
        <Plus size={17} />
        <span>{t('tradersWorkbench.addModel', language)}</span>
      </button>

      <span className="config-nav-label">{t('exchanges', language)}</span>
      {configuredExchanges.map((exchange) => {
        const inUse = isExchangeInUse(exchange.id)
        const state = exchangeAccountStates?.[exchange.id]
        const stateMeta = getExchangeState(state)
        const walletAddr = exchange.asterUser || exchange.lighterWalletAddr
        const isVisible = visibleExchangeAddresses.has(exchange.id)
        const isCopied = copiedId === `exchange-${exchange.id}`
        return (
          <div key={exchange.id} className="traders-workbench-item">
            <button
              type="button"
              onClick={() => onExchangeClick(exchange.id)}
              className={inUse ? 'opacity-80' : undefined}
              title={[exchange.name, exchange.account_name]
                .filter(Boolean)
                .join(' ')}
            >
              {getExchangeIcon(exchange.exchange_type || exchange.id, {
                width: 18,
                height: 18,
              }) || <Landmark size={18} />}
              <span>
                {exchange.exchange_type?.toUpperCase() ||
                  getShortName(exchange.name)}
                <small>
                  {exchange.account_name || 'DEFAULT'} ·{' '}
                  {exchange.type?.toUpperCase() || 'CEX'}
                </small>
                <small>
                  <span
                    className={
                      stateMeta.tone === 'ok'
                        ? 'text-nofx-success'
                        : stateMeta.tone === 'warn'
                          ? 'text-nofx-danger'
                          : undefined
                    }
                  >
                    {stateMeta.label}
                  </span>
                </small>
                {state?.status !== 'ok' && state?.error_message ? (
                  <small>
                    <span
                      className="text-nofx-danger"
                      title={state.error_message}
                    >
                      {state.error_message}
                    </span>
                  </small>
                ) : null}
              </span>
              <b>{usageBadge(getExchangeUsageInfo(exchange.id))}</b>
            </button>
            {exchange.type === 'dex' && walletAddr ? (
              <div
                className="flex items-center gap-1 px-3 pb-3"
                onClick={(e) => e.stopPropagation()}
              >
                <code className="text-[11px] font-mono text-nofx-text-muted">
                  {isVisible ? walletAddr : truncateAddress(walletAddr)}
                </code>
                <button
                  type="button"
                  onClick={() => onToggleExchangeAddress(exchange.id)}
                  className="p-0.5 text-nofx-text-muted hover:text-nofx-text"
                  title={
                    isVisible
                      ? language === 'zh'
                        ? '隐藏'
                        : 'Hide'
                      : language === 'zh'
                        ? '显示'
                        : 'Show'
                  }
                >
                  {isVisible ? <EyeOff size={11} /> : <Eye size={11} />}
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onCopyAddress(`exchange-${exchange.id}`, walletAddr)
                  }
                  className="p-0.5 text-nofx-text-muted hover:text-nofx-text"
                  title={language === 'zh' ? '复制' : 'Copy'}
                >
                  {isCopied ? (
                    <Check size={11} className="text-nofx-success" />
                  ) : (
                    <Copy size={11} />
                  )}
                </button>
              </div>
            ) : null}
          </div>
        )
      })}
      {configuredExchanges.length === 0 && (
        <p className="px-3 py-1 text-xs text-nofx-text-muted">
          {t('noExchangesConfigured', language)}
        </p>
      )}
      <button type="button" onClick={onAddExchange}>
        <Plus size={17} />
        <span>{t('addExchange', language)}</span>
      </button>
    </>
  )
}
