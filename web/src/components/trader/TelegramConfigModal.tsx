import { useState, useEffect } from 'react'
import { Check, ChevronLeft, ExternalLink, MessageCircle, Unlink, ArrowRight } from 'lucide-react'
import { toast } from 'sonner'
import { api } from '../../lib/api'
import type { TelegramConfig, AIModel } from '../../types'
import { t, type Language } from '../../i18n/translations'
import { Combobox } from '@/components/ui/select'
import { ModelStepIndicator } from './ModelStepIndicator'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

interface TelegramConfigModalProps {
  onClose: () => void
  language: Language
}

export function TelegramConfigModal({ onClose, language }: TelegramConfigModalProps) {
  const [step, setStep] = useState(0)
  const [token, setToken] = useState('')
  const [selectedModelId, setSelectedModelId] = useState('')
  const [isSaving, setIsSaving] = useState(false)
  const [config, setConfig] = useState<TelegramConfig | null>(null)
  const [models, setModels] = useState<AIModel[]>([])
  const [isLoading, setIsLoading] = useState(true)
  const [isUnbinding, setIsUnbinding] = useState(false)
  const [bindToken, setBindToken] = useState<{ command: string; expiresAt: string } | null>(null)
  const [isIssuingBindToken, setIsIssuingBindToken] = useState(false)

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
          if (cfg.is_bound) setStep(2)
          else if (cfg.token_masked && cfg.token_masked !== '') setStep(1)
        }
      })
      .finally(() => setIsLoading(false))
  }, [])

  const handleSaveToken = async () => {
    if (!token.trim() || isSaving) return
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
    } catch {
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

  const stepLabels = [t('telegram.createBot', language), t('telegram.bindAccount', language), t('telegram.done', language)]

  const renderModelSelector = () => (
    <div className="space-y-2">
      <div className="text-sm font-medium text-foreground">{t('telegram.selectAiModel', language)}</div>
      {models.length === 0 ? (
        <div className="rounded-md border border-border bg-muted px-3 py-2 text-xs text-muted-foreground">{t('telegram.noEnabledModels', language)}</div>
      ) : (
        <Combobox
          value={selectedModelId}
          onValueChange={(val) => setSelectedModelId(val)}
          options={[
            { value: '', label: t('telegram.autoSelect', language) },
            ...models.map((m) => ({ value: m.id, label: `${m.name} (${m.provider}${m.customModelName ? ` · ${m.customModelName}` : ''})` })),
          ]}
          aria-label={t('telegram.selectAiModel', language)}
          searchPlaceholder={language === 'zh' ? '搜索模型…' : 'Search models…'}
          emptyText={language === 'zh' ? '无匹配模型' : 'No matching models'}
          className="w-full"
        />
      )}
      <div className="text-xs text-muted-foreground">{t('telegram.autoUseEnabled', language)}</div>
    </div>
  )

  const closeLabel = t('modelConfigModal.close', language)
  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose() }}>
      <DialogContent
          ref={(node) => { const b = node ? Array.from(node.children).find((el) => el.tagName === "BUTTON" && el.classList.contains("absolute")) : undefined; if (b) (b as HTMLElement).style.display = "none" }}
          className="max-h-[85vh] w-[calc(100vw-2rem)] max-w-lg gap-0 overflow-y-auto p-0">
        <DialogHeader className="flex-row items-center justify-between space-y-0 border-b border-border px-4 py-3 text-left sm:px-6">
          <div className="flex min-w-0 items-center gap-2">
            {step > 0 && !config?.is_bound && (
              <Button type="button" variant="ghost" size="icon" onClick={() => setStep(step - 1)} aria-label={t('modelConfig.back', language)} title={t('modelConfig.back', language)}>
                <ChevronLeft className="h-4 w-4" />
              </Button>
            )}
            <MessageCircle className="h-5 w-5 shrink-0 text-primary" aria-hidden="true" />
            <DialogTitle className="truncate text-base sm:text-lg">{t('telegram.botSetup', language)}</DialogTitle>
          </div>
          <Button type="button" variant="ghost" size="icon" onClick={onClose} aria-label={closeLabel} title={closeLabel}>
            <span aria-hidden="true">✕</span>
          </Button>
        </DialogHeader>
        <DialogDescription className="sr-only">{t('settings.telegramIntro', language)}</DialogDescription>
        <div className="px-4 pt-4 sm:px-6"><ModelStepIndicator currentStep={step} labels={stepLabels} /></div>

        <div className="space-y-4 px-4 pb-4 sm:px-6 sm:pb-6">
          {isLoading ? (
            <div className="py-8 text-center text-sm text-muted-foreground">{t('telegram.loading', language)}</div>
          ) : (
            <>
              {step === 0 && (
                <div className="space-y-4">
                  <div className="rounded-lg border border-border bg-muted p-3 text-xs">
                    <div className="mb-1 font-semibold text-foreground">🤖 {t('telegram.step1Title', language)}</div>
                    <div className="space-y-1 text-muted-foreground">
                      <div>1. {t('telegram.step1Desc1', language)} <code className="font-mono text-foreground">@BotFather</code></div>
                      <div>2. {t('telegram.step1Desc2', language)} <code className="font-mono text-foreground">/newbot</code> {t('telegram.step1Desc2Suffix', language)}</div>
                      <div>3. {t('telegram.step1Desc3', language)}</div>
                      <div>4. {t('telegram.step1Desc4', language)}</div>
                    </div>
                  </div>
                  <Button asChild className="w-full">
                    <a href="https://t.me/BotFather" target="_blank" rel="noopener noreferrer">
                      <ExternalLink className="h-4 w-4" />{t('telegram.openBotFather', language)}
                    </a>
                  </Button>
                  <div className="space-y-2">
                    <Label htmlFor="telegram-bot-token" className="text-sm font-medium text-foreground">{t('telegram.pasteToken', language)}</Label>
                    <Input
                      id="telegram-bot-token"
                      type="password"
                      value={token}
                      onChange={(e) => setToken(e.target.value)}
                      placeholder="123456789:ABCdefGHIjklmNOPQRstuvwxYZ"
                      className="font-mono text-sm"
                    />
                    <div className="text-xs text-muted-foreground">{t('telegram.tokenFormat', language)}</div>
                  </div>
                  {renderModelSelector()}
                  <Button type="button" onClick={handleSaveToken} disabled={isSaving || !token.trim()} className="w-full">
                    {isSaving ? t('telegram.savingToken', language) : t('telegram.saveAndContinue', language)} <ArrowRight className="h-4 w-4" />
                  </Button>
                </div>
              )}

              {step === 1 && (
                <div className="space-y-4">
                  <div className="rounded-lg border border-border bg-muted p-3 text-xs">
                    <div className="mb-1 font-semibold text-foreground">📱 {t('telegram.step2Title', language)}</div>
                    <div className="space-y-1 text-muted-foreground">
                      <div>1. {t('telegram.step2Desc1', language)}</div>
                      <div>2. {t('telegram.step2Desc2', language)} <code className="font-mono text-foreground">/start</code></div>
                      <div>3. {t('telegram.step2Desc3', language)}</div>
                    </div>
                  </div>
                  {config?.token_masked && (
                    <div className="rounded-md border border-border bg-muted p-3">
                      <div className="text-xs font-mono text-muted-foreground">{t('telegram.currentToken', language)}</div>
                      <div className="break-all text-sm font-mono text-foreground">{config.token_masked}</div>
                    </div>
                  )}
                  <div className="rounded-md border border-border bg-accent/40 p-3 text-center text-xs text-foreground">
                    {t('telegram.waitingForStart', language)}
                  </div>
                  <div className="flex flex-wrap gap-3">
                    <Button type="button" variant="outline" onClick={() => { setStep(0); setToken('') }} className="h-auto flex-1 whitespace-normal">
                      {t('telegram.reconfigureToken', language)}
                    </Button>
                    <Button type="button" onClick={async () => {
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
                    }} className="h-auto flex-1 whitespace-normal">
                      <Check className="h-4 w-4" />{t('telegram.checkStatus', language)}
                    </Button>
                  </div>
                </div>
              )}

              {step === 2 && (
                <div className="space-y-4">
                  <div className="space-y-2 rounded-lg border border-border bg-muted p-4 text-center">
                    <div className="text-2xl" aria-hidden="true">🎉</div>
                    <div className="text-base font-semibold text-foreground">{t('telegram.botActive', language)}</div>
                    <div className="text-xs text-muted-foreground">{t('telegram.botActiveDesc', language)}</div>
                  </div>
                  {config?.token_masked && (
                    <div className="rounded-md border border-border bg-muted p-3">
                      <div className="text-xs font-mono text-muted-foreground">Bot Token</div>
                      <div className="truncate font-mono text-sm text-foreground">{config.token_masked}</div>
                    </div>
                  )}
                  <BoundModelSelector
                    language={language}
                    models={models}
                    currentModelId={config?.model_id ?? ''}
                    onSaved={(modelId) => setConfig((prev) => (prev ? { ...prev, model_id: modelId } : prev))}
                  />
                  <div className="space-y-2 rounded-md border border-border bg-muted p-3">
                    <div className="text-xs font-semibold text-foreground">{t('telegram.supportedCommands', language)}</div>
                    {[
                      { cmd: '/help', desc: t('telegram.cmdHelp', language) },
                      { cmd: t('telegram.cmdStatus', language), desc: t('telegram.cmdNaturalLang', language) },
                      { cmd: t('telegram.cmdStartStop', language), desc: t('telegram.cmdControl', language) },
                      { cmd: t('telegram.cmdPositions', language), desc: t('telegram.cmdPositionsDesc', language) },
                      { cmd: t('telegram.cmdStrategy', language), desc: t('telegram.cmdStrategyDesc', language) },
                    ].map((item, i) => (
                      <div key={i} className="flex items-start gap-2 text-xs">
                        <code className="shrink-0 rounded bg-card px-1.5 py-0.5 font-mono text-foreground">{item.cmd}</code>
                        <span className="min-w-0 text-muted-foreground">{item.desc}</span>
                      </div>
                    ))}
                  </div>
                  <div className="flex flex-wrap gap-3">
                    <Button type="button" variant="destructive" onClick={handleUnbind} disabled={isUnbinding} className="h-auto flex-1 whitespace-normal">
                      <Unlink className="h-4 w-4" />{isUnbinding ? t('telegram.unbinding', language) : t('telegram.unbindAccount', language)}
                    </Button>
                    <Button type="button" onClick={onClose} className="flex-1">{t('telegram.done', language)}</Button>
                  </div>
                </div>
              )}

              {(step === 1 || step === 2) && (
                <div className="space-y-3 rounded-lg border border-border bg-card p-3">
                  <Button type="button" variant="outline" onClick={handleGenerateBindToken} disabled={isIssuingBindToken} className="w-full">
                    {isIssuingBindToken ? t('telegram.generatingBindToken', language) : t('telegram.generateBindToken', language)}
                  </Button>
                  {bindToken ? (
                    <div className="space-y-2">
                      <code data-testid="telegram-bind-command" className="block w-full select-all whitespace-pre-wrap break-all rounded border border-border bg-muted px-3 py-2 font-mono text-xs text-foreground">
                        {bindToken.command}
                      </code>
                      <div className="text-xs text-muted-foreground">{t('telegram.bindTokenExpires', language)}: {new Date(bindToken.expiresAt).toLocaleTimeString()}</div>
                      <div className="text-xs text-muted-foreground">{t('telegram.bindTokenHint', language)}</div>
                    </div>
                  ) : null}
                </div>
              )}
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function BoundModelSelector({ language, models, currentModelId, onSaved }: {
  language: Language
  models: AIModel[]
  currentModelId: string
  onSaved: (modelId: string) => void
}) {
  const [modelId, setModelId] = useState(currentModelId)
  const [isSaving, setIsSaving] = useState(false)

  useEffect(() => {
    setModelId(currentModelId)
  }, [currentModelId])

  const handleSave = async () => {
    setIsSaving(true)
    try {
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
      <div className="text-sm font-medium text-foreground">{t('telegram.aiModelLabel', language)}</div>
      <div className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
        <Combobox
          value={modelId}
          onValueChange={(val) => setModelId(val)}
          options={[
            { value: '', label: t('telegram.aiModelAutoSelect', language) },
            ...models.map((m) => ({ value: m.id, label: `${m.name}${m.customModelName ? ` · ${m.customModelName}` : ''}` })),
          ]}
          aria-label={t('telegram.aiModelLabel', language)}
          searchPlaceholder={language === 'zh' ? '搜索模型…' : 'Search models…'}
          emptyText={language === 'zh' ? '无匹配模型' : 'No matching models'}
          className="min-w-0 flex-1"
        />
        <Button type="button" onClick={handleSave} disabled={isSaving || modelId === currentModelId}>
          {isSaving ? '...' : t('telegram.save', language)}
        </Button>
      </div>
    </div>
  )
}
