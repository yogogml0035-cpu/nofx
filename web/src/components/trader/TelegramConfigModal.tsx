import { useState, useEffect } from 'react'
import {
  Check,
  ChevronLeft,
  ExternalLink,
  MessageCircle,
  Unlink,
  ArrowRight,
} from 'lucide-react'
import { toast } from 'sonner'
import { api } from '../../lib/api'
import type { TelegramConfig, AIModel } from '../../types'
import { t, type Language } from '../../i18n/translations'
import { Combobox } from '@/components/ui/select'
import { ModelStepIndicator } from './ModelStepIndicator'

const FIELD_BORDER = 'border-[rgba(25,36,52,0.14)]'
const inputClass = `w-full rounded-xl border ${FIELD_BORDER} bg-nofx-bg px-4 py-3 text-nofx-text`
const primaryButtonClass =
  'flex items-center justify-center gap-2 px-4 py-3 rounded-xl text-sm font-bold bg-nofx-gold text-white transition-all hover:scale-[1.02] disabled:opacity-50 disabled:cursor-not-allowed'
const quietButtonClass =
  'flex-1 px-4 py-3 rounded-xl text-sm font-semibold bg-nofx-bg-deeper text-nofx-text-muted transition-all hover:bg-nofx-bg'
const cardClass = `rounded-xl border ${FIELD_BORDER} bg-nofx-bg`

interface TelegramConfigModalProps {
  onClose: () => void
  language: Language
}

export function TelegramConfigModal({
  onClose,
  language,
}: TelegramConfigModalProps) {
  const [step, setStep] = useState(0)
  const [token, setToken] = useState('')
  const [selectedModelId, setSelectedModelId] = useState('')
  const [isSaving, setIsSaving] = useState(false)
  const [config, setConfig] = useState<TelegramConfig | null>(null)
  const [models, setModels] = useState<AIModel[]>([])
  const [isLoading, setIsLoading] = useState(true)
  const [isUnbinding, setIsUnbinding] = useState(false)
  const [bindToken, setBindToken] = useState<{
    command: string
    expiresAt: string
  } | null>(null)
  const [isIssuingBindToken, setIsIssuingBindToken] = useState(false)

  // Load current config and available models
  useEffect(() => {
    Promise.all([
      api.getTelegramConfig().catch(() => null),
      api.getModelConfigs().catch(() => [] as AIModel[]),
    ])
      .then(([cfg, allModels]) => {
        const enabledModels = allModels.filter((m) => m.enabled)
        setModels(enabledModels)

        if (cfg) {
          setConfig(cfg)
          setSelectedModelId(cfg.model_id ?? '')
          if (cfg.is_bound) {
            setStep(2)
          } else if (cfg.token_masked && cfg.token_masked !== '') {
            setStep(1)
          }
        }
      })
      .finally(() => setIsLoading(false))
  }, [])

  const handleSaveToken = async () => {
    if (!token.trim()) return
    if (isSaving) return

    // Basic format validation: looks like "123456789:ABCdef..."
    if (!/^\d+:[A-Za-z0-9_-]{35,}$/.test(token.trim())) {
      toast.error(t('telegram.invalidTokenFormat', language))
      return
    }

    setIsSaving(true)
    try {
      await api.updateTelegramConfig(token.trim(), selectedModelId || undefined)
      toast.success(t('telegram.tokenSaved', language))
      const updated = await api.getTelegramConfig()
      setConfig(updated)
      setToken('')
      setStep(1)
    } catch (err) {
      toast.error(t('telegram.saveFailed', language))
    } finally {
      setIsSaving(false)
    }
  }

  const handleUnbind = async () => {
    if (isUnbinding) return
    setBindToken(null)
    setIsUnbinding(true)
    try {
      await api.unbindTelegram()
      toast.success(t('telegram.unbound', language))
      const updated = await api.getTelegramConfig()
      setConfig(updated)
      setStep(updated.token_masked ? 1 : 0)
    } catch {
      toast.error(t('telegram.unbindFailed', language))
    } finally {
      setIsUnbinding(false)
    }
  }

  const handleGenerateBindToken = async () => {
    if (isIssuingBindToken) return
    setIsIssuingBindToken(true)
    try {
      const res = await api.createTelegramBindToken()
      setBindToken({ command: res.command, expiresAt: res.expires_at })
    } catch {
      toast.error(t('telegram.bindTokenFailed', language))
    } finally {
      setIsIssuingBindToken(false)
    }
  }

  const stepLabels = [
    t('telegram.createBot', language),
    t('telegram.bindAccount', language),
    t('telegram.done', language),
  ]

  // Model selector shared between steps
  const renderModelSelector = () => (
    <div className="space-y-2">
      <label className="text-sm font-semibold text-nofx-text">
        {t('telegram.selectAiModel', language)}
      </label>
      {models.length === 0 ? (
        <div className={`px-4 py-3 text-xs text-nofx-text-muted ${cardClass}`}>
          {t('telegram.noEnabledModels', language)}
        </div>
      ) : (
        <Combobox
          value={selectedModelId}
          onValueChange={(val) => setSelectedModelId(val)}
          options={[
            { value: '', label: t('telegram.autoSelect', language) },
            ...models.map((m) => ({
              value: m.id,
              label: `${m.name} (${m.provider}${m.customModelName ? ` · ${m.customModelName}` : ''})`,
            })),
          ]}
          aria-label={t('telegram.selectAiModel', language)}
          searchPlaceholder={language === 'zh' ? '搜索模型…' : 'Search models…'}
          emptyText={language === 'zh' ? '无匹配模型' : 'No matching models'}
          className="w-full"
        />
      )}
      <div className="text-xs text-nofx-text-muted">
        {t('telegram.autoUseEnabled', language)}
      </div>
    </div>
  )

  return (
    <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50 p-4 overflow-y-auto backdrop-blur-xs">
      <div className="rounded-2xl w-full max-w-lg relative my-8 shadow-2xl bg-nofx-bg-lighter">
        {/* Header */}
        <div className="flex items-center justify-between p-6 pb-2">
          <div className="flex items-center gap-3">
            {step > 0 && !config?.is_bound && (
              <button
                type="button"
                onClick={() => setStep(step - 1)}
                aria-label={t('modelConfig.back', language)}
                className="p-2 rounded-lg text-nofx-text-muted hover:bg-nofx-bg-deeper transition-colors"
              >
                <ChevronLeft className="w-5 h-5" />
              </button>
            )}
            <div className="flex items-center gap-2">
              <MessageCircle className="w-6 h-6 text-nofx-gold" />
              <h3 className="text-xl font-bold text-nofx-text">
                {t('telegram.botSetup', language)}
              </h3>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label={t('modelConfigModal.close', language)}
            className="p-2 rounded-lg text-nofx-text-muted hover:bg-nofx-bg-deeper transition-colors"
          >
            ✕
          </button>
        </div>

        {/* Step Indicator */}
        <div className="px-6 pt-4">
          <ModelStepIndicator currentStep={step} labels={stepLabels} />
        </div>

        {/* Content */}
        <div className="px-6 pb-6 space-y-5">
          {isLoading ? (
            <div className="text-center py-8 text-sm font-mono text-nofx-text-muted">
              {t('telegram.loading', language)}
            </div>
          ) : (
            <>
              {/* Step 0: Create bot via BotFather */}
              {step === 0 && (
                <div className="space-y-5">
                  <div className="p-4 rounded-xl space-y-3 border border-nofx-gold/20 bg-nofx-gold/8">
                    <div className="flex items-start gap-3">
                      <span className="text-2xl">🤖</span>
                      <div>
                        <div className="font-semibold mb-1 text-nofx-gold">
                          {t('telegram.step1Title', language)}
                        </div>
                        <div className="text-xs space-y-1 text-nofx-text-muted">
                          <div>
                            1. {t('telegram.step1Desc1', language)}{' '}
                            <code className="text-nofx-gold">@BotFather</code>
                          </div>
                          <div>
                            2. {t('telegram.step1Desc2', language)}{' '}
                            <code className="text-nofx-gold">/newbot</code>{' '}
                            {t('telegram.step1Desc2Suffix', language)}
                          </div>
                          <div>3. {t('telegram.step1Desc3', language)}</div>
                          <div>4. {t('telegram.step1Desc4', language)}</div>
                        </div>
                      </div>
                    </div>
                  </div>

                  <a
                    href="https://t.me/BotFather"
                    target="_blank"
                    rel="noopener noreferrer"
                    className="w-full flex items-center justify-center gap-2 px-4 py-3 rounded-xl font-semibold bg-nofx-gold text-white transition-all hover:scale-[1.02]"
                  >
                    <ExternalLink className="w-4 h-4" />
                    {t('telegram.openBotFather', language)}
                  </a>

                  <div className="space-y-2">
                    <label className="text-sm font-semibold text-nofx-text">
                      {t('telegram.pasteToken', language)}
                    </label>
                    <input
                      type="password"
                      value={token}
                      onChange={(e) => setToken(e.target.value)}
                      placeholder="123456789:ABCdefGHIjklmNOPQRstuvwxYZ"
                      className={`${inputClass} font-mono text-sm`}
                    />
                    <div className="text-xs text-nofx-text-muted">
                      {t('telegram.tokenFormat', language)}
                    </div>
                  </div>

                  {renderModelSelector()}

                  <button
                    onClick={handleSaveToken}
                    disabled={isSaving || !token.trim()}
                    className={`w-full ${primaryButtonClass}`}
                  >
                    {isSaving ? (
                      t('telegram.savingToken', language)
                    ) : (
                      <>
                        {t('telegram.saveAndContinue', language)}{' '}
                        <ArrowRight className="w-4 h-4" />
                      </>
                    )}
                  </button>
                </div>
              )}

              {/* Step 1: Send /start to activate */}
              {step === 1 && (
                <div className="space-y-5">
                  <div className="p-4 rounded-xl space-y-3 border border-nofx-success/20 bg-nofx-success/8">
                    <div className="flex items-start gap-3">
                      <span className="text-2xl">📱</span>
                      <div>
                        <div className="font-semibold mb-1 text-nofx-success">
                          {t('telegram.step2Title', language)}
                        </div>
                        <div className="text-xs space-y-1 text-nofx-text-muted">
                          <div>1. {t('telegram.step2Desc1', language)}</div>
                          <div>
                            2. {t('telegram.step2Desc2', language)}{' '}
                            <code className="text-nofx-success">/start</code>
                          </div>
                          <div>3. {t('telegram.step2Desc3', language)}</div>
                        </div>
                      </div>
                    </div>
                  </div>

                  {config?.token_masked && (
                    <div
                      className={`p-3 rounded-xl flex items-center gap-3 ${cardClass}`}
                    >
                      <div className="w-2 h-2 rounded-full bg-nofx-gold animate-pulse flex-shrink-0" />
                      <div>
                        <div className="text-xs font-mono text-nofx-text-muted">
                          {t('telegram.currentToken', language)}
                        </div>
                        <div className="text-sm font-mono text-nofx-text">
                          {config.token_masked}
                        </div>
                      </div>
                    </div>
                  )}

                  <div className="p-3 rounded-xl text-center border border-nofx-gold/20 bg-nofx-gold/8">
                    <div className="text-xs text-nofx-gold">
                      {t('telegram.waitingForStart', language)}
                    </div>
                  </div>

                  <div className="flex gap-3">
                    <button
                      onClick={() => {
                        setStep(0)
                        setToken('')
                      }}
                      className={quietButtonClass}
                    >
                      {t('telegram.reconfigureToken', language)}
                    </button>
                    <button
                      onClick={async () => {
                        try {
                          const updated = await api.getTelegramConfig()
                          setConfig(updated)
                          if (updated.is_bound) {
                            setStep(2)
                            toast.success(t('telegram.bindSuccess', language))
                          } else {
                            toast.info(t('telegram.noStartReceived', language))
                          }
                        } catch {
                          toast.error(t('telegram.checkFailed', language))
                        }
                      }}
                      className="flex-1 flex items-center justify-center gap-2 px-4 py-3 rounded-xl text-sm font-bold bg-nofx-success text-white transition-all hover:scale-[1.02]"
                    >
                      <Check className="w-4 h-4" />
                      {t('telegram.checkStatus', language)}
                    </button>
                  </div>
                </div>
              )}

              {/* Step 2: Bound & active */}
              {step === 2 && (
                <div className="space-y-5">
                  <div className="p-5 rounded-xl text-center space-y-3 border border-nofx-success/20 bg-nofx-success/8">
                    <div className="text-4xl">🎉</div>
                    <div className="font-bold text-lg text-nofx-success">
                      {t('telegram.botActive', language)}
                    </div>
                    <div className="text-xs text-nofx-text-muted">
                      {t('telegram.botActiveDesc', language)}
                    </div>
                  </div>

                  {config?.token_masked && (
                    <div
                      className={`p-3 rounded-xl flex items-center gap-3 ${cardClass}`}
                    >
                      <div className="w-2 h-2 rounded-full bg-nofx-success flex-shrink-0" />
                      <div className="min-w-0">
                        <div className="text-xs font-mono text-nofx-text-muted">
                          Bot Token
                        </div>
                        <div className="text-sm font-mono truncate text-nofx-text">
                          {config.token_masked}
                        </div>
                      </div>
                    </div>
                  )}

                  {/* AI Model selector — works on active bot */}
                  <BoundModelSelector
                    language={language}
                    models={models}
                    currentModelId={config?.model_id ?? ''}
                    onSaved={(modelId) => {
                      setConfig((prev) =>
                        prev ? { ...prev, model_id: modelId } : prev
                      )
                    }}
                  />

                  {/* What you can do */}
                  <div className={`p-4 rounded-xl space-y-2 ${cardClass}`}>
                    <div className="text-xs font-semibold uppercase tracking-wide mb-2 text-nofx-text-muted">
                      {t('telegram.supportedCommands', language)}
                    </div>
                    {[
                      { cmd: '/help', desc: t('telegram.cmdHelp', language) },
                      {
                        cmd: t('telegram.cmdStatus', language),
                        desc: t('telegram.cmdNaturalLang', language),
                      },
                      {
                        cmd: t('telegram.cmdStartStop', language),
                        desc: t('telegram.cmdControl', language),
                      },
                      {
                        cmd: t('telegram.cmdPositions', language),
                        desc: t('telegram.cmdPositionsDesc', language),
                      },
                      {
                        cmd: t('telegram.cmdStrategy', language),
                        desc: t('telegram.cmdStrategyDesc', language),
                      },
                    ].map((item, i) => (
                      <div key={i} className="flex items-start gap-2 text-xs">
                        <code className="font-mono px-1.5 py-0.5 rounded flex-shrink-0 bg-nofx-bg-deeper text-nofx-gold">
                          {item.cmd}
                        </code>
                        <span className="text-nofx-text-muted">
                          {item.desc}
                        </span>
                      </div>
                    ))}
                  </div>

                  <div className="flex gap-3">
                    <button
                      onClick={handleUnbind}
                      disabled={isUnbinding}
                      className="flex-1 flex items-center justify-center gap-2 px-4 py-3 rounded-xl text-sm font-semibold border border-nofx-danger/20 bg-nofx-danger/10 text-nofx-danger transition-all disabled:opacity-50"
                    >
                      <Unlink className="w-4 h-4" />
                      {isUnbinding
                        ? t('telegram.unbinding', language)
                        : t('telegram.unbindAccount', language)}
                    </button>
                    <button
                      onClick={onClose}
                      className={`flex-1 ${primaryButtonClass}`}
                    >
                      {t('telegram.done', language)}
                    </button>
                  </div>
                </div>
              )}

              {step === 1 || step === 2 ? (
                <div className={`p-4 rounded-xl space-y-3 ${cardClass}`}>
                  <button
                    type="button"
                    onClick={handleGenerateBindToken}
                    disabled={isIssuingBindToken}
                    className={`w-full ${quietButtonClass}`}
                  >
                    {isIssuingBindToken
                      ? t('telegram.generatingBindToken', language)
                      : t('telegram.generateBindToken', language)}
                  </button>
                  {bindToken ? (
                    <div className="space-y-2">
                      <code
                        data-testid="telegram-bind-command"
                        className="block w-full break-all rounded px-3 py-2 text-xs font-mono bg-nofx-bg-deeper text-nofx-text select-all"
                      >
                        {bindToken.command}
                      </code>
                      <div className="text-xs text-nofx-text-muted">
                        {t('telegram.bindTokenExpires', language)}:{' '}
                        {new Date(bindToken.expiresAt).toLocaleTimeString()}
                      </div>
                      <div className="text-xs text-nofx-text-muted">
                        {t('telegram.bindTokenHint', language)}
                      </div>
                    </div>
                  ) : null}
                </div>
              ) : null}
            </>
          )}
        </div>
      </div>
    </div>
  )
}

// BoundModelSelector — lets the user change the AI model when the bot is already active.
// It updates the model_id without requiring re-entry of the bot token.
function BoundModelSelector({
  language,
  models,
  currentModelId,
  onSaved,
}: {
  language: Language
  models: AIModel[]
  currentModelId: string
  onSaved: (modelId: string) => void
}) {
  const [modelId, setModelId] = useState(currentModelId)
  const [isSaving, setIsSaving] = useState(false)

  // Keep in sync if parent updates
  useEffect(() => {
    setModelId(currentModelId)
  }, [currentModelId])

  const handleSave = async () => {
    setIsSaving(true)
    try {
      // POST /api/telegram/model — lightweight endpoint for model-only update
      await api.updateTelegramModel(modelId)
      onSaved(modelId)
      toast.success(t('telegram.modelUpdated', language))
    } catch {
      toast.error(t('telegram.modelUpdateFailed', language))
    } finally {
      setIsSaving(false)
    }
  }

  if (models.length === 0) return null

  return (
    <div className="space-y-2">
      <label className="text-sm font-semibold text-nofx-text">
        {t('telegram.aiModelLabel', language)}
      </label>
      <div className="flex gap-2">
        <Combobox
          value={modelId}
          onValueChange={(val) => setModelId(val)}
          options={[
            { value: '', label: t('telegram.aiModelAutoSelect', language) },
            ...models.map((m) => ({
              value: m.id,
              label: `${m.name}${m.customModelName ? ` · ${m.customModelName}` : ''}`,
            })),
          ]}
          aria-label={t('telegram.aiModelLabel', language)}
          searchPlaceholder={language === 'zh' ? '搜索模型…' : 'Search models…'}
          emptyText={language === 'zh' ? '无匹配模型' : 'No matching models'}
          className="flex-1"
        />
        <button
          onClick={handleSave}
          disabled={isSaving || modelId === currentModelId}
          className="px-4 py-2.5 rounded-xl text-sm font-bold bg-nofx-gold text-white whitespace-nowrap transition-all hover:scale-[1.02] disabled:opacity-40 disabled:cursor-not-allowed"
        >
          {isSaving ? '...' : t('telegram.save', language)}
        </button>
      </div>
    </div>
  )
}
