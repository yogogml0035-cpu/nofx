import { useState, useEffect } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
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
import {
  describeForceWriteFailure,
  describeModelConfigError,
} from '../lib/modelConfigErrors'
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
  ExchangeAccountStatus,
  ReasoningEffort,
} from '../types'
import { formatTokenLimit } from '../lib/tokenLimits'
import { buildModelConfigPayload } from '../lib/modelConfigPayload'
import {
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/tabs'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Card } from '@/components/ui/card'

const TAB_KEYS = ['account', 'models', 'exchanges', 'telegram'] as const
type Tab = (typeof TAB_KEYS)[number]

// The URL is the single source of truth so /settings?tab=models and browser
// navigation land on the same tab; anything unknown opens Account.
function tabFromParam(value: string | null): Tab {
  return TAB_KEYS.find((tab) => tab === value) ?? 'account'
}

function configBadge(label: string, active: boolean) {
  return (
    <span
      className={`rounded-md border px-2 py-0.5 text-[11px] ${
        active
          ? 'border-border bg-accent text-accent-foreground'
          : 'border-border bg-muted text-muted-foreground'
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

const EXCHANGE_ACCOUNT_STATUS_KEYS: Record<ExchangeAccountStatus, string> = {
  ok: 'settings.active',
  disabled: 'settings.accountStatusDisabled',
  missing_credentials: 'settings.modelMissingCredentials',
  invalid_credentials: 'settings.accountStatusInvalidCredentials',
  permission_denied: 'settings.accountStatusPermissionDenied',
  unavailable: 'settings.accountStatusUnavailable',
}
function exchangeStatusLabelKey(status: ExchangeAccountStatus): string {
  const key: string | undefined = EXCHANGE_ACCOUNT_STATUS_KEYS[status]
  return key || 'settings.accountStatusUnknown'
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
  const [modelSaveError, setModelSaveError] = useState<{
    error: unknown
    kind: 'save' | 'force'
  } | null>(null)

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
  }, [activeTab])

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
        throw new Error(t('settings.passwordUpdateFailed', language))
      }
      toast.success(t('settings.passwordUpdated', language))
      setNewPassword('')
    } catch {
      toast.error(t('settings.passwordUpdateFailed', language))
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
    setModelSaveError(null)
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
      setModelSaveError(null)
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
        const nameList = affected
          .map((item) =>
            typeof item.trader_name === 'string' ? item.trader_name.trim() : ''
          )
          .filter(Boolean)
        const genericName = t('modelCapability.affectedGeneric', language)
        const names = (
          nameList.length < affected.length
            ? [...nameList, genericName]
            : nameList
        ).join(', ')
        const ok = await confirmToast(
          t('modelCapability.forceMessage', language, {
            count: affected.length,
            traders: names || genericName,
          }),
          {
            title: t('modelCapability.forceTitle', language),
            okText: t('modelCapability.forceOk', language),
            cancelText: t('modelCapability.forceCancel', language),
          }
        )
        if (!ok) {
          toast.error(describeModelConfigError(error, language))
          return
        }
        try {
          const outcome = await api.updateModelConfigs({
            ...pendingRequest,
            force: true,
          })
          const stopped = outcome?.stopped_traders ?? affected.length
          toast.warning(
            t('modelCapability.forceSuccess', language, {
              count: stopped,
            })
          )
          await refreshModelConfigs()
          setModelSaveError(null)
          setShowModelModal(false)
          setEditingModel(null)
        } catch (forceError) {
          const failure = describeForceWriteFailure(forceError, language)
          toast.error(failure.title)
          setModelSaveError({ error: forceError, kind: 'force' })
        }
        return
      }
      toast.error(describeModelConfigError(error, language))
      setModelSaveError({ error, kind: 'save' })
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
      setModelSaveError(null)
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
    <div className="nofx-settings min-h-screen bg-background px-4 pb-12 text-foreground">
      <div className="mx-auto max-w-3xl">
        <div className="mb-6 flex flex-wrap items-center justify-between gap-3">
          <h1 className="text-xl font-semibold text-foreground">
            {t('settings.title', language)}
          </h1>
          <Button variant="outline" size="sm" asChild>
            <Link to="/faq#about">{t('settings.aboutAndNotices', language)}</Link>
          </Button>
        </div>

        <Tabs
          value={activeTab}
          onValueChange={(value) => selectTab(value as Tab)}
          className="w-full"
        >
          <TabsList className="mb-4 grid h-auto w-full grid-cols-4 gap-1 rounded-lg border border-border bg-muted p-1">
            {tabs.map((tab) => (
              <TabsTrigger
                key={tab.key}
                value={tab.key}
                aria-label={tab.label}
                onClick={() => {
                  if (activeTab === tab.key) selectTab(tab.key)
                }}
                className="h-auto min-w-0 flex-col gap-1 whitespace-normal rounded-md border border-transparent px-2 py-2 text-xs data-[state=active]:border-primary data-[state=active]:bg-primary data-[state=active]:font-semibold data-[state=active]:text-primary-foreground sm:flex-row sm:text-sm"
              >
                {tab.icon}
                <span>{tab.label}</span>
              </TabsTrigger>
            ))}
          </TabsList>

          <TabsContent value="account" className="mt-0">
            <Card className="rounded-lg border-border p-4 sm:p-6">
              <div className="mb-6">
                <span className="block text-xs text-muted-foreground">
                  {t('settings.email', language)}
                </span>
                <span className="block text-sm font-medium text-foreground">
                  {user?.email}
                </span>
              </div>
              <div className="border-t border-border pt-6">
                <h3 className="mb-4 text-sm font-semibold text-foreground">
                  {t('settings.changePassword', language)}
                </h3>
                <form onSubmit={handleChangePassword} className="space-y-4">
                  <div>
                    <Label
                      htmlFor="settings-new-password"
                      className="mb-2 block text-xs text-muted-foreground"
                    >
                      {t('settings.newPassword', language)}
                    </Label>
                    <div className="relative">
                      <Input
                        id="settings-new-password"
                        type={showPassword ? 'text' : 'password'}
                        value={newPassword}
                        onChange={(e) => setNewPassword(e.target.value)}
                        className="pr-11"
                        placeholder={t('settings.passwordPlaceholder', language)}
                        required
                      />
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        onClick={() => setShowPassword(!showPassword)}
                        aria-label={
                          showPassword
                            ? language === 'zh'
                              ? '隐藏密码'
                              : 'Hide password'
                            : language === 'zh'
                              ? '显示密码'
                              : 'Show password'
                        }
                        title={
                          showPassword
                            ? language === 'zh'
                              ? '隐藏密码'
                              : 'Hide password'
                            : language === 'zh'
                              ? '显示密码'
                              : 'Show password'
                        }
                        className="absolute right-1 top-1/2 h-8 w-8 -translate-y-1/2"
                      >
                        {showPassword ? <EyeOff size={16} /> : <Eye size={16} />}
                      </Button>
                    </div>
                  </div>
                  <Button
                    type="submit"
                    disabled={changingPassword || newPassword.length < 8}
                    className="w-full"
                  >
                    {changingPassword
                      ? t('settings.updating', language)
                      : t('settings.updatePassword', language)}
                  </Button>
                </form>
              </div>
            </Card>
          </TabsContent>

          <TabsContent value="models" className="mt-0">
            <Card className="rounded-lg border-border p-4 sm:p-6">
              <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
                <p className="text-sm text-muted-foreground">
                  {t(
                    configuredModels.length === 1
                      ? 'settings.modelsConfiguredOne'
                      : 'settings.modelsConfiguredOther',
                    language,
                    { count: configuredModels.length }
                  )}
                </p>
                <Button
                  type="button"
                  size="sm"
                  onClick={() => {
                    setEditingModel(null)
                    setModelSaveError(null)
                    setShowModelModal(true)
                  }}
                >
                  <Plus size={14} />
                  {t('settings.addModel', language)}
                </Button>
              </div>
              {configuredModels.length === 0 ? (
                <div className="py-8 text-center text-sm text-muted-foreground">
                  {t('settings.noModels', language)}
                </div>
              ) : (
                <div className="space-y-2">
                  {configuredModels.map((model) => (
                    <button
                      key={model.id}
                      type="button"
                      data-testid="model-config-row"
                      onClick={() => {
                        setEditingModel(model.id)
                        setModelSaveError(null)
                        setShowModelModal(true)
                      }}
                      className="flex w-full flex-col items-stretch justify-between gap-3 rounded-lg border border-border bg-background px-3 py-3 text-left transition-colors hover:bg-accent sm:flex-row sm:items-center sm:px-4"
                    >
                      <span className="flex min-w-0 items-center gap-3">
                        <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-muted text-foreground">
                          <Cpu size={14} />
                        </span>
                        <span className="min-w-0 flex-1">
                          <span className="block truncate text-sm font-medium text-foreground">
                            {model.name}
                          </span>
                          <span className="mt-1 flex flex-wrap items-center gap-1.5">
                            <span className="text-xs text-muted-foreground">
                              {model.provider}
                            </span>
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
                              ? configBadge(t('settings.badgeCustomModel', language), true)
                              : null}
                            {model.customApiUrl
                              ? configBadge(t('settings.badgeBaseUrl', language), true)
                              : null}
                          </span>
                          {(model.contextWindow || model.maxOutputTokens) && (
                            <span
                              className="mt-1 block text-[11px] text-muted-foreground"
                              data-testid="model-capability-summary"
                            >
                              {t('settings.capabilitySummary', language, {
                                context: formatTokenLimit(model.contextWindow),
                                output: formatTokenLimit(model.maxOutputTokens),
                              })}
                            </span>
                          )}
                        </span>
                      </span>
                      <span className="flex shrink-0 flex-wrap items-center gap-2 self-start sm:self-center">
                        <span className="whitespace-nowrap rounded-md border border-border bg-muted px-2 py-0.5 text-xs text-foreground">
                          {missingCredentials(model)
                            ? t('settings.modelMissingCredentials', language)
                            : model.enabled
                              ? t('settings.active', language)
                              : t('settings.inactive', language)}
                        </span>
                        <Pencil size={14} className="text-muted-foreground" />
                      </span>
                    </button>
                  ))}
                </div>
              )}
            </Card>
          </TabsContent>

          <TabsContent value="exchanges" className="mt-0">
            <Card className="rounded-lg border-border p-4 sm:p-6">
              <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
                <p className="text-sm text-muted-foreground">
                  {t(
                    exchanges.length === 1
                      ? 'settings.exchangesConnectedOne'
                      : 'settings.exchangesConnectedOther',
                    language,
                    { count: exchanges.length }
                  )}
                </p>
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={refreshExchangeStates}
                    disabled={exchangeStatesLoading}
                  >
                    {exchangeStatesLoading
                      ? t('settings.refreshing', language)
                      : t('settings.refreshBalances', language)}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    onClick={() => {
                      setEditingExchange(null)
                      setShowExchangeModal(true)
                    }}
                  >
                    <Plus size={14} />
                    {t('settings.addExchange', language)}
                  </Button>
                </div>
              </div>
              {exchanges.length === 0 ? (
                <div className="py-8 text-center text-sm text-muted-foreground">
                  {t('settings.noExchanges', language)}
                </div>
              ) : (
                <div className="space-y-2">
                  {exchanges.map((exchange) => {
                    const accountState = exchangeStates[exchange.id]
                    return (
                      <button
                        key={exchange.id}
                        type="button"
                        onClick={() => {
                          setEditingExchange(exchange.id)
                          setShowExchangeModal(true)
                        }}
                        className="flex w-full items-center justify-between gap-3 rounded-lg border border-border bg-background px-3 py-3 text-left transition-colors hover:bg-accent sm:px-4"
                      >
                        <span className="min-w-0">
                          <span className="block truncate text-sm font-medium text-foreground">
                            {exchange.account_name || exchange.name}
                          </span>
                          <span className="mt-1 flex flex-wrap items-center gap-1.5">
                            <span className="text-xs capitalize text-muted-foreground">
                              {exchange.exchange_type || exchange.type}
                            </span>
                            {configBadge(t('settings.badgeApiKey', language), !!exchange.has_api_key)}
                            {configBadge(t('settings.badgeSecret', language), !!exchange.has_secret_key)}
                            {exchange.has_passphrase
                              ? configBadge(t('settings.badgePassphrase', language), true)
                              : null}
                            {exchange.has_aster_private_key
                              ? configBadge(t('settings.badgeAsterKey', language), true)
                              : null}
                            {(exchange.has_lighter_private_key ||
                              exchange.has_lighter_api_key_private_key) &&
                              configBadge(t('settings.badgeLighterKey', language), true)}
                          </span>
                          {accountState && (
                            <span className="mt-2 flex flex-wrap items-center gap-2 text-xs">
                              {accountState.status === 'ok' ? (
                                <>
                                  <span className="rounded-md border border-border bg-muted px-2 py-0.5">
                                    <span className="text-muted-foreground">
                                      {t('settings.balance', language)}
                                    </span>{' '}
                                    <span className="font-mono text-foreground">
                                      {accountState.display_balance ||
                                        `${accountState.total_equity?.toFixed(2) ?? '--'} ${accountState.asset || ''}`}
                                    </span>
                                  </span>
                                  {typeof accountState.available_balance === 'number' && (
                                    <span className="text-muted-foreground">
                                      {t('settings.available', language)}{' '}
                                      {accountState.available_balance.toFixed(2)}{' '}
                                      {accountState.asset || ''}
                                    </span>
                                  )}
                                </>
                              ) : (
                                <span className="rounded-md border border-border bg-muted px-2 py-0.5 text-foreground">
                                  {t('settings.balanceUnavailable', language)}{' '}
                                  {t(
                                    exchangeStatusLabelKey(accountState.status),
                                    language
                                  )}
                                </span>
                              )}
                            </span>
                          )}
                        </span>
                        <ChevronRight size={14} className="shrink-0 text-muted-foreground" />
                      </button>
                    )
                  })}
                </div>
              )}
            </Card>
          </TabsContent>

          <TabsContent value="telegram" className="mt-0">
            <Card className="rounded-lg border-border p-4 sm:p-6">
              <p className="mb-4 text-sm text-muted-foreground">
                {t('settings.telegramIntro', language)}
              </p>
              <Button
                type="button"
                variant="outline"
                onClick={() => setShowTelegramModal(true)}
                className="h-auto w-full justify-between gap-3 whitespace-normal px-4 py-3 text-left"
              >
                <span className="flex items-center gap-3">
                  <span className="flex h-8 w-8 items-center justify-center rounded-md bg-accent text-accent-foreground">
                    <MessageCircle size={14} />
                  </span>
                  <span className="text-sm font-medium text-foreground">
                    {t('settings.configureTelegram', language)}
                  </span>
                </span>
                <ChevronRight size={14} className="shrink-0 text-muted-foreground" />
              </Button>
            </Card>
          </TabsContent>
        </Tabs>
      </div>

      {showModelModal && (
        <ModelConfigModal
          allModels={supportedModels}
          configuredModels={configuredModels}
          editingModelId={editingModel}
          onSave={handleSaveModel}
          onDelete={handleDeleteModel}
          onClose={() => {
            setModelSaveError(null)
            setShowModelModal(false)
            setEditingModel(null)
          }}
          language={language}
          serverError={modelSaveError}
        />
      )}

      {showExchangeModal && (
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
        />
      )}

      {showTelegramModal && (
        <TelegramConfigModal
          onClose={() => setShowTelegramModal(false)}
          language={language}
        />
      )}
    </div>
  )
}
