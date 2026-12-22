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
    <div className="config-connections">
      <section className="config-card" aria-labelledby="config-models-title">
        <header>
          <div className="config-section-icon">
            <Brain size={20} />
          </div>
          <div>
            <h2 id="config-models-title">{t('aiModels', language)}</h2>
          </div>
          <button type="button" className="config-add" onClick={onAddModel}>
            <Plus size={14} /> {t('tradersWorkbench.addModel', language)}
          </button>
        </header>
        <div className="config-card-body">
          {configuredModels.map((model) => {
            const modelId =
              model.customModelName ||
              AI_PROVIDER_CONFIG[model.provider]?.defaultModel ||
              ''
            return (
              <article className="config-connection" key={model.id}>
                <button
                  type="button"
                  className="config-connection-main"
                  onClick={() => onModelClick(model.id)}
                  title={model.name}
                >
                  <span className="config-provider-icon">
                    {getModelIcon(model.provider || model.id, {
                      width: 22,
                      height: 22,
                    }) || <Brain size={20} />}
                  </span>
                  <span className="config-connection-name">
                    <strong>{getShortName(model.name)}</strong>
                    {modelId && <span>{modelId}</span>}
                    {(model.contextWindow || model.maxOutputTokens) && (
                      <span>
                        {formatTokenLimit(model.contextWindow)} ctx ·{' '}
                        {formatTokenLimit(model.maxOutputTokens)} out
                      </span>
                    )}
                  </span>
                  <span
                    className={
                      'config-status' +
                      (isModelInUse(model.id) ? ' positive' : '')
                    }
                  >
                    {usageBadge(getModelUsageInfo(model.id))}
                  </span>
                </button>
              </article>
            )
          })}
          {configuredModels.length === 0 && (
            <div className="config-empty">
              <Brain size={26} />
              <h3>{t('noModelsConfigured', language)}</h3>
            </div>
          )}
        </div>
      </section>

      <section className="config-card" aria-labelledby="config-exchanges-title">
        <header>
          <div className="config-section-icon">
            <Landmark size={20} />
          </div>
          <div>
            <h2 id="config-exchanges-title">{t('exchanges', language)}</h2>
          </div>
          <button type="button" className="config-add" onClick={onAddExchange}>
            <Plus size={14} /> {t('addExchange', language)}
          </button>
        </header>
        <div className="config-card-body">
          {configuredExchanges.map((exchange) => {
            const stateMeta = getExchangeState(
              exchangeAccountStates?.[exchange.id]
            )
            const walletAddr = exchange.asterUser || exchange.lighterWalletAddr
            const isVisible = visibleExchangeAddresses.has(exchange.id)
            const isCopied = copiedId === `exchange-${exchange.id}`
            return (
              <article className="config-connection" key={exchange.id}>
                <button
                  type="button"
                  className="config-connection-main"
                  onClick={() => onExchangeClick(exchange.id)}
                  title={[exchange.name, exchange.account_name]
                    .filter(Boolean)
                    .join(' ')}
                >
                  <span className="config-provider-icon">
                    {getExchangeIcon(exchange.exchange_type || exchange.id, {
                      width: 22,
                      height: 22,
                    }) || <Landmark size={20} />}
                  </span>
                  <span className="config-connection-name">
                    <strong>
                      {exchange.exchange_type?.toUpperCase() ||
                        getShortName(exchange.name)}
                    </strong>
                    <span>
                      {exchange.account_name || 'DEFAULT'} ·{' '}
                      {exchange.type?.toUpperCase() || 'CEX'}
                    </span>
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
                  </span>
                  <span
                    className={
                      'config-status' +
                      (isExchangeInUse(exchange.id) ? ' positive' : '')
                    }
                  >
                    {usageBadge(getExchangeUsageInfo(exchange.id))}
                  </span>
                </button>
                {exchange.type === 'dex' && walletAddr ? (
                  <div className="config-address">
                    <code>
                      {isVisible ? walletAddr : truncateAddress(walletAddr)}
                    </code>
                    <button
                      type="button"
                      onClick={() => onToggleExchangeAddress(exchange.id)}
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
                      {isVisible ? <EyeOff size={12} /> : <Eye size={12} />}
                    </button>
                    <button
                      type="button"
                      onClick={() =>
                        onCopyAddress(`exchange-${exchange.id}`, walletAddr)
                      }
                      title={language === 'zh' ? '复制' : 'Copy'}
                    >
                      {isCopied ? (
                        <Check size={12} className="text-nofx-success" />
                      ) : (
                        <Copy size={12} />
                      )}
                    </button>
                  </div>
                ) : null}
              </article>
            )
          })}
          {configuredExchanges.length === 0 && (
            <div className="config-empty">
              <Landmark size={26} />
              <h3>{t('noExchangesConfigured', language)}</h3>
            </div>
          )}
        </div>
      </section>
    </div>
  )
}
