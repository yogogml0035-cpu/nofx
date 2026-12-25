import { useState, useEffect } from 'react'
import { createPortal } from 'react-dom'
import { useSearchParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  User,
  Cpu,
  Building2,
  MessageCircle,
  Eye,
  EyeOff,
  ChevronRight,
  Plus,
  Pencil,
} from 'lucide-react'
import { useAuth } from '../contexts/AuthContext'
import { useLanguage } from '../contexts/LanguageContext'
import { api } from '../lib/api'
import { ApiError } from '../lib/httpClient'
import { describeForceWriteFailure } from '../lib/modelConfigErrors'
import { confirmToast } from '../lib/notify'
import { t } from '../i18n/translations'
import { ExchangeConfigModal } from '../components/trader/ExchangeConfigModal'
import { TelegramConfigModal } from '../components/trader/TelegramConfigModal'
import { ModelConfigModal } from '../components/trader/ModelConfigModal'
import type {
  Exchange,
  AIModel,
  APIProtocol,
  ExchangeAccountState,
  ReasoningEffort,
} from '../types'
import { formatTokenLimit } from '../lib/tokenLimits'
import { buildModelConfigPayload } from '../lib/modelConfigPayload'

const TAB_KEYS = ['account', 'models', 'exchanges', 'telegram'] as const
type Tab = (typeof TAB_KEYS)[number]

// The URL is the single source of truth so /settings?tab=models and browser
// navigation land on the same tab; anything unknown opens Account.
function tabFromParam(value: string | null): Tab {
  return TAB_KEYS.find((tab) => tab === value) ?? 'account'
}

// Keep the modals inside the app shell for its typography, but outside
// `.nofx-settings`, whose `> div` max-width would clip the fixed overlay.
function modalPortalRoot() {
  return document.querySelector('.nofx-shell') ?? document.body
}

function configBadge(label: string, active: boolean) {
  return (
    <span
      className={`text-[11px] px-2 py-0.5 rounded-full ${
        active
          ? 'bg-nofx-success/10 text-nofx-success'
          : 'bg-nofx-bg-deeper text-nofx-text-muted'
      }`}
    >
      {label}
    </span>
  )
}

const PROTOCOL_BADGE_KEYS: Record<APIProtocol, string> = {
  openai_responses: 'settings.modelProtocolBadgeResponses',
  openai_chat_completions: 'settings.modelProtocolBadgeChatCompletions',
  anthropic_messages: 'settings.modelProtocolBadgeMessages',
}

// Same verdict as NOFXi: an absent usable flag is not usable, so an enabled
// row never reads as available on its own.
function missingCredentials(model: AIModel): boolean {
  return model.enabled && model.usable !== true
}

export function SettingsPage() {
  const { user } = useAuth()
  const { language } = useLanguage()
  const [searchParams, setSearchParams] = useSearchParams()
  const activeTab = tabFromParam(searchParams.get('tab'))
  const selectTab = (tab: Tab) =>
    setSearchParams(
      (prev) => {
        prev.set('tab', tab)
        return prev
      },
      { replace: true }
    )

  // Account state
  const [newPassword, setNewPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [changingPassword, setChangingPassword] = useState(false)

  // AI Models state
  const [configuredModels, setConfiguredModels] = useState<AIModel[]>([])
  const [supportedModels, setSupportedModels] = useState<AIModel[]>([])
  const [showModelModal, setShowModelModal] = useState(false)
  const [editingModel, setEditingModel] = useState<string | null>(null)

  // Exchanges state
  const [exchanges, setExchanges] = useState<Exchange[]>([])
  const [exchangeStates, setExchangeStates] = useState<
    Record<string, ExchangeAccountState>
  >({})
  const [exchangeStatesLoading, setExchangeStatesLoading] = useState(false)
  const [showExchangeModal, setShowExchangeModal] = useState(false)
  const [editingExchange, setEditingExchange] = useState<string | null>(null)

  // Telegram state
  const [showTelegramModal, setShowTelegramModal] = useState(false)

  const refreshModelConfigs = async () => {
    const [configs, supported] = await Promise.all([
      api.getModelConfigs(),
      api.getSupportedModels(),
    ])
    setConfiguredModels(configs)
    setSupportedModels(supported)
  }

  const refreshExchangeConfigs = async () => {
    const [refreshed, accountStateResponse] = await Promise.all([
      api.getExchangeConfigs(),
      api.getExchangeAccountState().catch(() => ({ states: {} })),
    ])
    setExchanges(refreshed)
    setExchangeStates(accountStateResponse.states || {})
  }

  const refreshExchangeStates = async () => {
    setExchangeStatesLoading(true)
    try {
      const response = await api.getExchangeAccountState()
      setExchangeStates(response.states || {})
    } catch {
      toast.error(t('settings.loadBalancesFailed', language))
    } finally {
      setExchangeStatesLoading(false)
    }
  }

  // Fetch data when tabs are visited
  useEffect(() => {
    if (activeTab === 'models') {
      refreshModelConfigs().catch(() =>
        toast.error(t('settings.loadModelsFailed', language))
      )
    }
    if (activeTab === 'exchanges') {
      refreshExchangeConfigs().catch(() =>
        toast.error(t('settings.loadExchangesFailed', language))
      )
    }
  }, [activeTab, language])

  useEffect(() => {
    const handleRefresh = () => {
      refreshModelConfigs().catch(() => {})
      refreshExchangeConfigs().catch(() => {})
    }
    window.addEventListener('agent-config-refresh', handleRefresh)
    return () =>
      window.removeEventListener('agent-config-refresh', handleRefresh)
  }, [])

  const handleChangePassword = async (e: React.FormEvent) => {
    e.preventDefault()
    if (newPassword.length < 8) {
      toast.error(t('settings.passwordTooShort', language))
      return
    }
    setChangingPassword(true)
    try {
      const res = await fetch('/api/user/password', {
        method: 'PUT',
        headers: {
          'Content-Type': 'application/json',
          Authorization: `Bearer ${localStorage.getItem('auth_token') || ''}`,
        },
        body: JSON.stringify({ new_password: newPassword }),
      })
      if (!res.ok) {
        const data = await res.json().catch(() => ({}))
        throw new Error(
          data.error || t('settings.passwordUpdateFailed', language)
        )
      }
      toast.success(t('settings.passwordUpdated', language))
      setNewPassword('')
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t('settings.passwordUpdateFailed', language)
      )
    } finally {
      setChangingPassword(false)
    }
  }

  const handleSaveModel = async (
    modelId: string,
    apiKey: string,
    customApiUrl?: string,
    customModelName?: string,
    reasoningEffort?: ReasoningEffort,
    contextWindow?: number,
    maxOutputTokens?: number,
    apiProtocol?: APIProtocol
  ) => {
    // Kept outside the try so the capability-conflict catch can retry with force.
    let pendingRequest: ReturnType<typeof buildModelConfigPayload> | null = null
    try {
      const existingModel = configuredModels.find((m) => m.id === modelId)
      const modelTemplate = supportedModels.find((m) => m.id === modelId)
      const modelToUpdate = existingModel || modelTemplate
      if (!modelToUpdate) {
        toast.error(t('settings.modelNotFound', language))
        return
      }

      let updatedModels: AIModel[]
      if (existingModel) {
        updatedModels = configuredModels.map((m) =>
          m.id === modelId
            ? {
                ...m,
                apiKey,
                customApiUrl: customApiUrl || '',
                customModelName: customModelName || '',
                reasoningEffort: reasoningEffort || m.reasoningEffort || 'low',
                contextWindow: contextWindow ?? m.contextWindow,
                maxOutputTokens: maxOutputTokens ?? m.maxOutputTokens,
                api_protocol: apiProtocol ?? m.api_protocol,
                enabled: true,
              }
            : m
        )
      } else {
        updatedModels = [
          ...configuredModels,
          {
            ...modelToUpdate,
            apiKey,
            customApiUrl: customApiUrl || '',
            customModelName: customModelName || '',
            reasoningEffort: reasoningEffort || 'low',
            contextWindow: contextWindow ?? modelToUpdate.contextWindow,
            maxOutputTokens: maxOutputTokens ?? modelToUpdate.maxOutputTokens,
            api_protocol: apiProtocol,
            enabled: true,
          },
        ]
      }

      const request = buildModelConfigPayload(updatedModels)
      pendingRequest = request
      await api.updateModelConfigs(request)
      toast.success(t('settings.modelSaved', language))
      await refreshModelConfigs()
      setShowModelModal(false)
      setEditingModel(null)
    } catch (error) {
      // A3-01: the backend refuses to shrink a window/max-output that would
      // overflow a running trader. Show the affected traders and offer the
      // explicit force path, which stops them before applying the change.
      if (
        error instanceof ApiError &&
        error.statusCode === 409 &&
        error.details?.code === 'MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS' &&
        pendingRequest
      ) {
        const affected = (error.details.affected_traders || []) as Array<{
          trader_name?: string
          trader_id?: string
        }>
        const names = affected
          .map((item) => item.trader_name || item.trader_id || '')
          .filter(Boolean)
          .join(', ')
        const ok = await confirmToast(
          t('modelCapability.forceMessage', language, {
            count: affected.length,
            traders: names,
          }),
          {
            title: t('modelCapability.forceTitle', language),
            okText: t('modelCapability.forceOk', language),
            cancelText: t('modelCapability.forceCancel', language),
          }
        )
        if (!ok) {
          toast.error(error.message)
          return
        }
        try {
          await api.updateModelConfigs({ ...pendingRequest, force: true })
          toast.warning(
            t('modelCapability.forceSuccess', language, {
              count: affected.length,
            })
          )
          await refreshModelConfigs()
          setShowModelModal(false)
          setEditingModel(null)
        } catch (forceError) {
          // A5-05: the backend may have stopped affected traders before the
          // write failed. Show its warning (already localized) instead of only
          // the generic error message.
          const failure = describeForceWriteFailure(forceError, language)
          if (failure.description) {
            toast.error(failure.title, { description: failure.description })
          } else {
            toast.error(failure.title)
          }
        }
        return
      }
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t('settings.modelSaveFailed', language)
      )
    }
  }

  const handleDeleteModel = async (modelId: string) => {
    try {
      const updatedModels = configuredModels.map((m) =>
        m.id === modelId
          ? {
              ...m,
              apiKey: '',
              customApiUrl: '',
              customModelName: '',
              enabled: false,
            }
          : m
      )
      const request = buildModelConfigPayload(updatedModels)
      await api.updateModelConfigs(request)
      await refreshModelConfigs()
      setShowModelModal(false)
      setEditingModel(null)
      toast.success(t('settings.modelRemoved', language))
    } catch {
      toast.error(t('settings.modelRemoveFailed', language))
    }
  }

  const handleSaveExchange = async (
    exchangeId: string | null,
    exchangeType: string,
    accountName: string,
    apiKey: string,
    secretKey?: string,
    passphrase?: string,
    testnet?: boolean,
    asterUser?: string,
    asterSigner?: string,
    asterPrivateKey?: string,
    lighterWalletAddr?: string,
    lighterPrivateKey?: string,
    lighterApiKeyPrivateKey?: string,
    lighterApiKeyIndex?: number
  ) => {
    try {
      if (exchangeId) {
        const request = {
          exchanges: {
            [exchangeId]: {
              enabled: true,
              api_key: apiKey || '',
              secret_key: secretKey || '',
              passphrase: passphrase || '',
              testnet: testnet || false,
              aster_user: asterUser || '',
              aster_signer: asterSigner || '',
              aster_private_key: asterPrivateKey || '',
              lighter_wallet_addr: lighterWalletAddr || '',
              lighter_private_key: lighterPrivateKey || '',
              lighter_api_key_private_key: lighterApiKeyPrivateKey || '',
              lighter_api_key_index: lighterApiKeyIndex || 0,
            },
          },
        }
        await api.updateExchangeConfigsEncrypted(request)
        toast.success(t('settings.exchangeUpdated', language))
      } else {
        const createRequest = {
          exchange_type: exchangeType,
          account_name: accountName,
          enabled: true,
          api_key: apiKey || '',
          secret_key: secretKey || '',
          passphrase: passphrase || '',
          testnet: testnet || false,
          aster_user: asterUser || '',
          aster_signer: asterSigner || '',
          aster_private_key: asterPrivateKey || '',
          lighter_wallet_addr: lighterWalletAddr || '',
          lighter_private_key: lighterPrivateKey || '',
          lighter_api_key_private_key: lighterApiKeyPrivateKey || '',
          lighter_api_key_index: lighterApiKeyIndex || 0,
        }
        await api.createExchangeEncrypted(createRequest)
        toast.success(t('settings.exchangeCreated', language))
      }
      await refreshExchangeConfigs()
      setShowExchangeModal(false)
      setEditingExchange(null)
    } catch {
      toast.error(t('settings.exchangeSaveFailed', language))
    }
  }

  const handleDeleteExchange = async (exchangeId: string) => {
    try {
      await api.deleteExchange(exchangeId)
      toast.success(t('settings.exchangeDeleted', language))
      await refreshExchangeConfigs()
      setShowExchangeModal(false)
      setEditingExchange(null)
    } catch {
      toast.error(t('settings.exchangeDeleteFailed', language))
    }
  }

  const tabs: { key: Tab; label: string; icon: React.ReactNode }[] = [
    {
      key: 'account',
      label: t('settings.tabAccount', language),
      icon: <User size={16} />,
    },
    {
      key: 'models',
      label: t('settings.tabModels', language),
      icon: <Cpu size={16} />,
    },
    {
      key: 'exchanges',
      label: t('settings.tabExchanges', language),
      icon: <Building2 size={16} />,
    },
    {
      key: 'telegram',
      label: t('settings.tabTelegram', language),
      icon: <MessageCircle size={16} />,
    },
  ]

  return (
    <div className="nofx-settings min-h-screen pb-12 px-4 bg-nofx-bg">
      <div className="max-w-2xl mx-auto">
        <h1 className="text-xl font-bold text-nofx-text mb-6">
          {t('settings.title', language)}
        </h1>

        {/* Tabs */}
        <div
          role="tablist"
          className="flex gap-1 mb-6 bg-nofx-bg-lighter border border-[rgba(25,36,52,0.14)] rounded-xl p-1"
        >
          {tabs.map((tab) => (
            <button
              key={tab.key}
              type="button"
              role="tab"
              aria-selected={activeTab === tab.key}
              aria-label={tab.label}
              onClick={() => selectTab(tab.key)}
              className={`flex-1 flex items-center justify-center gap-2 px-3 py-2 rounded-lg text-sm font-medium transition-all
                ${
                  activeTab === tab.key
                    ? 'bg-nofx-gold text-nofx-bg'
                    : 'text-nofx-text-muted hover:text-nofx-text'
                }`}
            >
              {tab.icon}
              <span className="hidden sm:inline">{tab.label}</span>
            </button>
          ))}
        </div>

        {/* Tab Content */}
        <div className="bg-nofx-bg-lighter backdrop-blur-xl border border-[rgba(25,36,52,0.14)] rounded-2xl p-6">
          {/* Account Tab */}
          {activeTab === 'account' && (
            <div className="space-y-6">
              <div>
                <p className="text-xs text-nofx-text-muted mb-1">
                  {t('settings.email', language)}
                </p>
                <p className="text-sm text-nofx-text font-medium">
                  {user?.email}
                </p>
              </div>

              <div className="border-t border-[rgba(25,36,52,0.14)] pt-6">
                <h3 className="text-sm font-semibold text-nofx-text mb-4">
                  {t('settings.changePassword', language)}
                </h3>
                <form onSubmit={handleChangePassword} className="space-y-4">
                  <div>
                    <label className="block text-xs font-medium text-nofx-text-muted mb-2">
                      {t('settings.newPassword', language)}
                    </label>
                    <div className="relative">
                      <input
                        type={showPassword ? 'text' : 'password'}
                        value={newPassword}
                        onChange={(e) => setNewPassword(e.target.value)}
                        className="w-full bg-nofx-bg-deeper border border-[rgba(25,36,52,0.14)] rounded-xl px-4 py-3 pr-11 text-sm text-nofx-text placeholder-nofx-text-muted focus:outline-hidden focus:border-nofx-gold/60 focus:ring-1 focus:ring-nofx-gold/30 transition-all"
                        placeholder={t(
                          'settings.passwordPlaceholder',
                          language
                        )}
                        required
                      />
                      <button
                        type="button"
                        onClick={() => setShowPassword(!showPassword)}
                        className="absolute right-3.5 top-1/2 -translate-y-1/2 text-nofx-text-muted hover:text-nofx-text transition-colors"
                      >
                        {showPassword ? (
                          <EyeOff size={16} />
                        ) : (
                          <Eye size={16} />
                        )}
                      </button>
                    </div>
                  </div>
                  <button
                    type="submit"
                    disabled={changingPassword || newPassword.length < 8}
                    className="w-full bg-nofx-gold hover:bg-nofx-gold-highlight active:scale-[0.98] text-nofx-bg font-semibold py-3 rounded-xl text-sm transition-all disabled:opacity-50 disabled:cursor-not-allowed"
                  >
                    {changingPassword
                      ? t('settings.updating', language)
                      : t('settings.updatePassword', language)}
                  </button>
                </form>
              </div>
            </div>
          )}

          {/* AI Models Tab */}
          {activeTab === 'models' && (
            <div className="space-y-4">
              <div className="flex items-center justify-between">
                <p className="text-sm text-nofx-text-muted">
                  {t(
                    configuredModels.length === 1
                      ? 'settings.modelsConfiguredOne'
                      : 'settings.modelsConfiguredOther',
                    language,
                    { count: configuredModels.length }
                  )}
                </p>
                <button
                  onClick={() => {
                    setEditingModel(null)
                    setShowModelModal(true)
                  }}
                  className="flex items-center gap-1.5 text-xs font-medium bg-nofx-gold/10 hover:bg-nofx-gold/20 text-nofx-gold px-3 py-1.5 rounded-lg transition-colors"
                >
                  <Plus size={14} />
                  {t('settings.addModel', language)}
                </button>
              </div>

              {configuredModels.length === 0 ? (
                <div className="text-center py-8 text-nofx-text-muted text-sm">
                  {t('settings.noModels', language)}
                </div>
              ) : (
                <div className="space-y-2">
                  {configuredModels.map((model) => (
                    <button
                      key={model.id}
                      data-testid="model-config-row"
                      onClick={() => {
                        setEditingModel(model.id)
                        setShowModelModal(true)
                      }}
                      className="w-full flex items-center justify-between px-4 py-3 rounded-xl bg-nofx-bg-deeper hover:bg-nofx-bg-deeper border border-[rgba(25,36,52,0.14)] transition-colors group"
                    >
                      <div className="flex items-center gap-3">
                        <div className="w-8 h-8 rounded-lg bg-nofx-bg-deeper flex items-center justify-center">
                          <Cpu size={14} className="text-nofx-text" />
                        </div>
                        <div className="text-left">
                          <p className="text-sm font-medium text-nofx-text">
                            {model.name}
                          </p>
                          <div className="flex flex-wrap items-center gap-1.5 mt-1">
                            <p className="text-xs text-nofx-text-muted">
                              {model.provider}
                            </p>
                            {model.api_protocol &&
                              configBadge(
                                t(
                                  PROTOCOL_BADGE_KEYS[model.api_protocol],
                                  language
                                ),
                                false
                              )}
                            {configBadge(
                              t('settings.badgeApiKey', language),
                              !!model.has_api_key
                            )}
                            {model.customModelName
                              ? configBadge(
                                  t('settings.badgeCustomModel', language),
                                  true
                                )
                              : null}
                            {model.customApiUrl
                              ? configBadge(
                                  t('settings.badgeBaseUrl', language),
                                  true
                                )
                              : null}
                          </div>
                          {(model.contextWindow || model.maxOutputTokens) && (
                            <p
                              className="text-[11px] text-nofx-text-muted mt-1"
                              data-testid="model-capability-summary"
                            >
                              {t('settings.capabilitySummary', language, {
                                context: formatTokenLimit(model.contextWindow),
                                output: formatTokenLimit(model.maxOutputTokens),
                              })}
                            </p>
                          )}
                        </div>
                      </div>
                      <div className="flex items-center gap-2 shrink-0">
                        <span
                          className={`whitespace-nowrap text-xs px-2 py-0.5 rounded-full ${
                            missingCredentials(model)
                              ? 'bg-nofx-gold/10 text-nofx-gold'
                              : model.enabled
                                ? 'bg-nofx-success/10 text-nofx-success'
                                : 'bg-nofx-bg-deeper text-nofx-text-muted'
                          }`}
                        >
                          {missingCredentials(model)
                            ? t('settings.modelMissingCredentials', language)
                            : model.enabled
                              ? t('settings.active', language)
                              : t('settings.inactive', language)}
                        </span>
                        <Pencil
                          size={14}
                          className="text-nofx-text-muted group-hover:text-nofx-text-muted transition-colors"
                        />
                      </div>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          {/* Exchanges Tab */}
          {activeTab === 'exchanges' && (
            <div className="space-y-4">
              <div className="flex items-center justify-between">
                <p className="text-sm text-nofx-text-muted">
                  {t(
                    exchanges.length === 1
                      ? 'settings.exchangesConnectedOne'
                      : 'settings.exchangesConnectedOther',
                    language,
                    { count: exchanges.length }
                  )}
                </p>
                <div className="flex items-center gap-2">
                  <button
                    onClick={refreshExchangeStates}
                    disabled={exchangeStatesLoading}
                    className="text-xs font-medium bg-nofx-bg-deeper hover:bg-nofx-bg-deeper disabled:opacity-60 text-nofx-text px-3 py-1.5 rounded-lg transition-colors"
                  >
                    {exchangeStatesLoading
                      ? t('settings.refreshing', language)
                      : t('settings.refreshBalances', language)}
                  </button>
                  <button
                    onClick={() => {
                      setEditingExchange(null)
                      setShowExchangeModal(true)
                    }}
                    className="flex items-center gap-1.5 text-xs font-medium bg-nofx-gold/10 hover:bg-nofx-gold/20 text-nofx-gold px-3 py-1.5 rounded-lg transition-colors"
                  >
                    <Plus size={14} />
                    {t('settings.addExchange', language)}
                  </button>
                </div>
              </div>

              {exchanges.length === 0 ? (
                <div className="text-center py-8 text-nofx-text-muted text-sm">
                  {t('settings.noExchanges', language)}
                </div>
              ) : (
                <div className="space-y-2">
                  {exchanges.map((exchange) => {
                    const accountState = exchangeStates[exchange.id]
                    return (
                      <button
                        key={exchange.id}
                        onClick={() => {
                          setEditingExchange(exchange.id)
                          setShowExchangeModal(true)
                        }}
                        className="w-full flex items-center justify-between px-4 py-3 rounded-xl bg-nofx-bg-deeper hover:bg-nofx-bg-deeper border border-[rgba(25,36,52,0.14)] transition-colors group"
                      >
                        <div className="flex items-center gap-3">
                          <div className="w-8 h-8 rounded-lg bg-nofx-bg-deeper flex items-center justify-center">
                            <Building2 size={14} className="text-nofx-text" />
                          </div>
                          <div className="text-left">
                            <p className="text-sm font-medium text-nofx-text">
                              {exchange.account_name || exchange.name}
                            </p>
                            <div className="flex flex-wrap items-center gap-1.5 mt-1">
                              <p className="text-xs text-nofx-text-muted capitalize">
                                {exchange.exchange_type || exchange.type}
                              </p>
                              {configBadge(
                                t('settings.badgeApiKey', language),
                                !!exchange.has_api_key
                              )}
                              {configBadge(
                                t('settings.badgeSecret', language),
                                !!exchange.has_secret_key
                              )}
                              {exchange.has_passphrase
                                ? configBadge(
                                    t('settings.badgePassphrase', language),
                                    true
                                  )
                                : null}
                              {exchange.has_aster_private_key
                                ? configBadge(
                                    t('settings.badgeAsterKey', language),
                                    true
                                  )
                                : null}
                              {exchange.has_lighter_private_key ||
                              exchange.has_lighter_api_key_private_key
                                ? configBadge(
                                    t('settings.badgeLighterKey', language),
                                    true
                                  )
                                : null}
                            </div>
                            {accountState && (
                              <div className="flex flex-wrap items-center gap-2 mt-2 text-xs">
                                {accountState.status === 'ok' ? (
                                  <>
                                    <span className="rounded-full bg-nofx-success/10 px-2 py-0.5 font-mono text-nofx-success">
                                      {t('settings.balance', language)}{' '}
                                      {accountState.display_balance ||
                                        `${accountState.total_equity?.toFixed(2) ?? '--'} ${accountState.asset || ''}`}
                                    </span>
                                    {typeof accountState.available_balance ===
                                      'number' && (
                                      <span className="text-nofx-text-muted">
                                        {t('settings.available', language)}{' '}
                                        {accountState.available_balance.toFixed(
                                          2
                                        )}{' '}
                                        {accountState.asset || ''}
                                      </span>
                                    )}
                                  </>
                                ) : (
                                  <span className="rounded-full bg-nofx-gold/10 px-2 py-0.5 text-nofx-gold">
                                    {t('settings.balanceUnavailable', language)}{' '}
                                    {accountState.error_message ||
                                      accountState.status}
                                  </span>
                                )}
                              </div>
                            )}
                          </div>
                        </div>
                        <ChevronRight
                          size={14}
                          className="text-nofx-text-muted group-hover:text-nofx-text-muted transition-colors"
                        />
                      </button>
                    )
                  })}
                </div>
              )}
            </div>
          )}

          {/* Telegram Tab */}
          {activeTab === 'telegram' && (
            <div className="space-y-4">
              <p className="text-sm text-nofx-text-muted">
                {t('settings.telegramIntro', language)}
              </p>
              <button
                onClick={() => setShowTelegramModal(true)}
                className="w-full flex items-center justify-between px-4 py-3 rounded-xl bg-nofx-bg-deeper hover:bg-nofx-bg-deeper border border-[rgba(25,36,52,0.14)] transition-colors group"
              >
                <div className="flex items-center gap-3">
                  <div className="w-8 h-8 rounded-lg bg-nofx-gold/10 flex items-center justify-center">
                    <MessageCircle size={14} className="text-nofx-gold" />
                  </div>
                  <span className="text-sm font-medium text-nofx-text">
                    {t('settings.configureTelegram', language)}
                  </span>
                </div>
                <ChevronRight
                  size={14}
                  className="text-nofx-text-muted group-hover:text-nofx-text-muted transition-colors"
                />
              </button>
            </div>
          )}
        </div>
      </div>

      {/* AI Model Modal */}
      {showModelModal &&
        createPortal(
          <ModelConfigModal
            allModels={supportedModels}
            configuredModels={configuredModels}
            editingModelId={editingModel}
            onSave={handleSaveModel}
            onDelete={handleDeleteModel}
            onClose={() => {
              setShowModelModal(false)
              setEditingModel(null)
            }}
            language={language}
          />,
          modalPortalRoot()
        )}

      {/* Exchange Modal */}
      {showExchangeModal &&
        createPortal(
          <ExchangeConfigModal
            allExchanges={exchanges}
            editingExchangeId={editingExchange}
            onSave={handleSaveExchange}
            onDelete={handleDeleteExchange}
            onClose={() => {
              setShowExchangeModal(false)
              setEditingExchange(null)
            }}
            language={language}
          />,
          modalPortalRoot()
        )}

      {/* Telegram Modal */}
      {showTelegramModal &&
        createPortal(
          <TelegramConfigModal
            onClose={() => setShowTelegramModal(false)}
            language={language}
          />,
          modalPortalRoot()
        )}
    </div>
  )
}
