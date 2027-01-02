import React, { useState, useEffect, useRef } from 'react'
import {
  Trash2,
  Brain,
  Cable,
  ExternalLink,
  Maximize2,
  Minimize2,
  ChevronLeft,
  ChevronDown,
  X,
} from 'lucide-react'
import type { AIModel, APIProtocol, ReasoningEffort } from '../../types'
import { REASONING_EFFORTS } from '../../types'
import type { Language } from '../../i18n/translations'
import { t } from '../../i18n/translations'
import {
  describeForceWriteFailure,
  describeModelConfigError,
  extractSafeModelErrorDetails,
} from '../../lib/modelConfigErrors'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { getModelIcon } from '../common/ModelIcons'
import { ModelStepIndicator } from './ModelStepIndicator'
import { ModelCard } from './ModelCard'
import { AI_PROVIDER_CONFIG, getShortName } from './model-constants'

const EFFORT_LABEL_KEYS: Record<ReasoningEffort, string> = {
  low: 'effortLow',
  medium: 'effortMedium',
  high: 'effortHigh',
  xhigh: 'effortXHigh',
  max: 'effortMax',
}

// Claude is fixed to anthropic_messages by the backend, so it never offers a
// cross-protocol choice.
const PROTOCOL_OPTIONS: { value: APIProtocol; labelKey: string }[] = [
  { value: 'openai_responses', labelKey: 'settings.modelProtocolResponses' },
  {
    value: 'openai_chat_completions',
    labelKey: 'settings.modelProtocolChatCompletions',
  },
]

function isClaude(model: AIModel): boolean {
  return model.provider?.trim().toLowerCase() === 'claude'
}

const labelClass =
  'flex items-center gap-2 text-sm font-medium text-foreground'
const hintClass = 'text-xs text-muted-foreground'

interface ModelConfigModalProps {
  allModels: AIModel[]
  configuredModels: AIModel[]
  editingModelId: string | null
  onSave: (
    modelId: string,
    apiKey: string,
    baseUrl?: string,
    modelName?: string,
    reasoningEffort?: ReasoningEffort,
    contextWindow?: number,
    maxOutputTokens?: number,
    apiProtocol?: APIProtocol
  ) => void | Promise<void>
  onDelete: (modelId: string) => void
  onClose: () => void
  language: Language
  serverError?: { error: unknown; kind?: 'save' | 'force' } | null
}

export function ModelConfigModal({
  allModels,
  configuredModels,
  editingModelId,
  onSave,
  onDelete,
  onClose,
  language,
  serverError,
}: ModelConfigModalProps) {
  const [currentStep, setCurrentStep] = useState(editingModelId ? 1 : 0)
  const [selectedModelId, setSelectedModelId] = useState(editingModelId || '')
  const [apiKey, setApiKey] = useState('')
  const [baseUrl, setBaseUrl] = useState('')
  const [modelName, setModelName] = useState('')
  const [reasoningEffort, setReasoningEffort] = useState<ReasoningEffort>('low')
  const [contextWindow, setContextWindow] = useState('')
  const [maxOutputTokens, setMaxOutputTokens] = useState('')
  const [capabilityError, setCapabilityError] = useState('')
  const [isSaving, setIsSaving] = useState(false)
  const submittingRef = useRef(false)
  const [apiProtocol, setApiProtocol] = useState<APIProtocol | undefined>()
  // A new row only sends a protocol the user actually chose; otherwise the
  // backend applies the provider default.
  const [apiProtocolTouched, setApiProtocolTouched] = useState(false)

  // Always prefer allModels (supportedModels) for provider/id lookup;
  // fall back to configuredModels for edit mode details (apiKey etc.)
  const configuredModel = configuredModels?.find(
    (m) => m.id === selectedModelId
  )
  const selectedModel =
    allModels?.find((m) => m.id === selectedModelId) || configuredModel
  // An existing model already has a stored key; a blank input means "keep it".
  const hasStoredKey = !!(editingModelId && configuredModel?.has_api_key)

  useEffect(() => {
    if (editingModelId) {
      // allModels is the static provider catalog and carries no per-user
      // settings; read the configured row for the saved effort.
      const configured = configuredModels?.find((m) => m.id === editingModelId)
      setApiKey(configured?.apiKey || selectedModel?.apiKey || '')
      setBaseUrl(configured?.customApiUrl ?? selectedModel?.customApiUrl ?? '')
      setModelName(
        configured?.customModelName ?? selectedModel?.customModelName ?? ''
      )
      setReasoningEffort(
        configured?.reasoningEffort || selectedModel?.reasoningEffort || 'low'
      )
      const configuredContext =
        configured?.contextWindow || selectedModel?.contextWindow
      const configuredMaxOutput =
        configured?.maxOutputTokens || selectedModel?.maxOutputTokens
      setContextWindow(configuredContext ? String(configuredContext) : '')
      setMaxOutputTokens(configuredMaxOutput ? String(configuredMaxOutput) : '')
      setApiProtocol(configured?.api_protocol ?? selectedModel?.api_protocol)
      setApiProtocolTouched(false)
    }
  }, [editingModelId, selectedModel, configuredModels])

  const handleSelectModel = (modelId: string) => {
    setSelectedModelId(modelId)
    setCapabilityError('')
    // New model: start from the provider's server-published defaults instead of
    // hardcoding 1M/65,536 in a second place.
    const template = allModels?.find((m) => m.id === modelId)
    setContextWindow(
      template?.contextWindow ? String(template.contextWindow) : ''
    )
    setMaxOutputTokens(
      template?.maxOutputTokens ? String(template.maxOutputTokens) : ''
    )
    setApiProtocol(template?.api_protocol ?? template?.default_api_protocol)
    setApiProtocolTouched(false)
    setCurrentStep(1)
  }

  const handleBack = () => {
    if (editingModelId) {
      onClose()
    } else {
      setCurrentStep(0)
      setSelectedModelId('')
    }
  }

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault()
    if (submittingRef.current) return
    if (!selectedModelId || (!apiKey.trim() && !hasStoredKey)) return

    const parsePositive = (value: string): number | undefined | null => {
      const trimmed = value.trim()
      if (trimmed === '') return undefined
      const parsed = Number(trimmed)
      return Number.isInteger(parsed) && parsed > 0 ? parsed : null
    }
    const parsedContext = parsePositive(contextWindow)
    const parsedMaxOutput = parsePositive(maxOutputTokens)
    if (parsedContext === null || parsedMaxOutput === null) {
      setCapabilityError(t('modelConfig.capabilityPositive', language))
      return
    }
    const fallbackContext =
      configuredModel?.contextWindow || selectedModel?.contextWindow
    const fallbackMaxOutput =
      configuredModel?.maxOutputTokens || selectedModel?.maxOutputTokens
    const effectiveContext = parsedContext ?? fallbackContext
    const effectiveMaxOutput = parsedMaxOutput ?? fallbackMaxOutput
    if (
      effectiveContext &&
      effectiveMaxOutput &&
      effectiveMaxOutput > effectiveContext
    ) {
      setCapabilityError(t('modelConfig.capabilityExceedsWindow', language))
      return
    }
    setCapabilityError('')
    const sendsProtocol =
      !!selectedModel &&
      !isClaude(selectedModel) &&
      (!!editingModelId || apiProtocolTouched)
    const resetSaving = () => {
      submittingRef.current = false
      setIsSaving(false)
    }
    submittingRef.current = true
    setIsSaving(true)
    try {
      void Promise.resolve(
        onSave(
          selectedModelId,
          apiKey.trim(),
          baseUrl.trim() || undefined,
          modelName.trim() || undefined,
          reasoningEffort,
          parsedContext,
          parsedMaxOutput,
          sendsProtocol ? apiProtocol : undefined
        )
      ).then(resetSaving, resetSaving)
    } catch (error) {
      resetSaving()
      throw error
    }
  }

  const availableModels = allModels || []
  const configuredIds = new Set(configuredModels?.map((m) => m.id) || [])
  const stepLabels = [
    t('modelConfig.selectModel', language),
    t('modelConfig.configureApi', language),
  ]

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
    >
      <DialogContent
          ref={(node) => { const b = node ? Array.from(node.children).find((el) => el.tagName === "BUTTON" && el.classList.contains("absolute")) : undefined; if (b) (b as HTMLElement).style.display = "none" }}
          className="max-h-[85vh] w-[calc(100vw-2rem)] max-w-2xl gap-0 overflow-y-auto p-0">
        <DialogHeader className="flex-row items-center justify-between space-y-0 border-b border-border px-4 py-3 text-left sm:px-6">
          <div className="flex min-w-0 items-center gap-2">
            {currentStep > 0 && !editingModelId && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={handleBack}
                aria-label={t('modelConfig.back', language)}
                title={t('modelConfig.back', language)}
              >
                <ChevronLeft className="h-4 w-4" />
              </Button>
            )}
            <DialogTitle className="truncate text-base sm:text-lg">
              {editingModelId
                ? t('editAIModel', language)
                : t('addAIModel', language)}
            </DialogTitle>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {editingModelId && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={() => onDelete(editingModelId)}
                aria-label={t('modelConfigModal.delete', language)}
                title={t('modelConfigModal.delete', language)}
              >
                <Trash2 className="h-4 w-4" />
              </Button>
            )}
            <Button
              type="button"
              variant="ghost"
              size="icon"
              onClick={onClose}
              aria-label={t('modelConfigModal.close', language)}
              title={t('modelConfigModal.close', language)}
            >
              <X className="h-4 w-4" />
            </Button>
          </div>
        </DialogHeader>
        <DialogDescription className="sr-only">
          {t('modelConfig.configureApi', language)}
        </DialogDescription>
        {!editingModelId && (
          <div className="px-4 pt-4 sm:px-6">
            <ModelStepIndicator currentStep={currentStep} labels={stepLabels} />
          </div>
        )}
        <div className="px-4 pb-4 sm:px-6 sm:pb-6">
          {/* Step 0: Select Model */}
          {currentStep === 0 && !editingModelId && (
            <ModelSelectionStep
              availableModels={availableModels}
              configuredIds={configuredIds}
              selectedModelId={selectedModelId}
              onSelectModel={handleSelectModel}
              language={language}
            />
          )}

          {/* Step 1: Configure */}
          {(currentStep === 1 || editingModelId) && selectedModel && (
            <StandardProviderConfigForm
              selectedModel={selectedModel}
              apiKey={apiKey}
              baseUrl={baseUrl}
              modelName={modelName}
              reasoningEffort={reasoningEffort}
              contextWindow={contextWindow}
              maxOutputTokens={maxOutputTokens}
              capabilityError={capabilityError}
              hasStoredKey={hasStoredKey}
              isSaving={isSaving}
              editingModelId={editingModelId}
              apiProtocol={apiProtocol}
              onApiKeyChange={setApiKey}
              onBaseUrlChange={setBaseUrl}
              onModelNameChange={setModelName}
              onReasoningEffortChange={setReasoningEffort}
              onContextWindowChange={(value) => {
                setContextWindow(value)
                setCapabilityError('')
              }}
              onMaxOutputTokensChange={(value) => {
                setMaxOutputTokens(value)
                setCapabilityError('')
              }}
              onApiProtocolChange={(value) => {
                setApiProtocol(value)
                setApiProtocolTouched(true)
              }}
              onBack={handleBack}
              onSubmit={handleSubmit}
              language={language}
              serverError={serverError}
            />
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

// --- Sub-components for ModelConfigModal ---

function ModelSelectionStep({
  availableModels,
  configuredIds,
  selectedModelId,
  onSelectModel,
  language,
}: {
  availableModels: AIModel[]
  configuredIds: Set<string>
  selectedModelId: string
  onSelectModel: (modelId: string) => void
  language: Language
}) {
  return (
    <div className="space-y-4">
      <div className="text-sm font-medium text-foreground">
        {t('modelConfig.chooseProvider', language)}
      </div>

      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        {availableModels.map((model) => (
          <ModelCard
            key={model.id}
            model={model}
            selected={selectedModelId === model.id}
            onClick={() => onSelectModel(model.id)}
            configured={configuredIds.has(model.id)}
          />
        ))}
      </div>
      <div className="pt-2 text-center text-xs text-muted-foreground">
        {t('modelConfig.modelsConfigured', language)}
      </div>
    </div>
  )
}

function StandardProviderConfigForm({
  selectedModel,
  apiKey,
  baseUrl,
  modelName,
  reasoningEffort,
  contextWindow,
  maxOutputTokens,
  capabilityError,
  hasStoredKey,
  isSaving,
  editingModelId,
  apiProtocol,
  onApiKeyChange,
  onBaseUrlChange,
  onModelNameChange,
  onReasoningEffortChange,
  onContextWindowChange,
  onMaxOutputTokensChange,
  onApiProtocolChange,
  onBack,
  onSubmit,
  language,
  serverError,
}: {
  selectedModel: AIModel
  apiKey: string
  baseUrl: string
  modelName: string
  reasoningEffort: ReasoningEffort
  contextWindow: string
  maxOutputTokens: string
  capabilityError: string
  hasStoredKey: boolean
  isSaving: boolean
  editingModelId: string | null
  apiProtocol: APIProtocol | undefined
  onApiKeyChange: (value: string) => void
  onBaseUrlChange: (value: string) => void
  onModelNameChange: (value: string) => void
  onReasoningEffortChange: (value: ReasoningEffort) => void
  onContextWindowChange: (value: string) => void
  onMaxOutputTokensChange: (value: string) => void
  onApiProtocolChange: (value: APIProtocol) => void
  onBack: () => void
  onSubmit: (e: React.FormEvent) => void
  language: Language
  serverError?: { error: unknown; kind?: 'save' | 'force' } | null
}) {
  return (
    <form onSubmit={onSubmit} className="space-y-5">
      {/* Selected Model Header */}
      <div className="flex items-center gap-4 rounded-lg border border-border bg-muted p-4">
        <div className="w-12 h-12 rounded-xl flex items-center justify-center bg-muted border border-border">
          {getModelIcon(selectedModel.provider || selectedModel.id, {
            width: 32,
            height: 32,
          }) || (
            <span className="text-lg font-bold text-primary">
              {selectedModel.name[0]}
            </span>
          )}
        </div>
        <div className="flex-1">
          <div className="font-semibold text-lg text-foreground">
            {getShortName(selectedModel.name)}
          </div>
          <div className="text-xs text-muted-foreground">
            {selectedModel.provider} •{' '}
            {AI_PROVIDER_CONFIG[selectedModel.provider]?.defaultModel ||
              selectedModel.id}
          </div>
        </div>
        {AI_PROVIDER_CONFIG[selectedModel.provider] && (
          <a
            href={AI_PROVIDER_CONFIG[selectedModel.provider].apiUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="flex h-auto shrink-0 items-center gap-1 rounded-md border border-border bg-background px-3 py-2 text-xs font-medium text-foreground transition-colors hover:bg-accent"
          >
            <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{t('modelConfig.getApiKey', language)}</span>
          </a>
        )}
      </div>

      {/* Kimi Warning */}
      {selectedModel.provider === 'kimi' && (
        <div className="p-4 rounded-xl border border-destructive/40 bg-destructive/5">
          <div className="flex items-start gap-2">
            <span style={{ fontSize: '16px' }}>⚠️</span>
            <div className="text-sm text-foreground">
              {t('kimiApiNote', language)}
            </div>
          </div>
        </div>
      )}

      {/* API Key */}
      {editingModelId && (
        <div className="rounded-md border border-border bg-muted p-3 text-xs text-foreground">
          {t('modelConfigModal.keyStatus', language)}
          {hasStoredKey
            ? t('modelConfigModal.keyConfigured', language)
            : t('modelConfigModal.keyMissing', language)}
        </div>
      )}

      <div className="space-y-2">
        <Label htmlFor="model-api-key" className={labelClass}>
          <svg
            className="w-4 h-4 text-primary"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
          >
            <path
              strokeLinecap="round"
              strokeLinejoin="round"
              strokeWidth={2}
              d="M15 7a2 2 0 012 2m4 0a6 6 0 01-7.743 5.743L11 17H9v2H7v2H4a1 1 0 01-1-1v-2.586a1 1 0 01.293-.707l5.964-5.964A6 6 0 1121 9z"
            />
          </svg>
          <span>API Key{!hasStoredKey && ' *'}</span>
        </Label>
        <Input
          id="model-api-key"
          type="password"
          value={apiKey}
          onChange={(e) => onApiKeyChange(e.target.value)}
          placeholder={
            hasStoredKey
              ? t('modelConfigModal.savedKeyPlaceholder', language)
              : t('enterAPIKey', language)
          }
          required={!hasStoredKey}
        />
      </div>

      {/* Custom Base URL */}
      <div className="space-y-2">
        <Label htmlFor="model-base-url" className={labelClass}>
          <svg
            className="w-4 h-4 text-primary"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
          >
            <path
              strokeLinecap="round"
              strokeLinejoin="round"
              strokeWidth={2}
              d="M13.828 10.172a4 4 0 00-5.656 0l-4 4a4 4 0 105.656 5.656l1.102-1.101m-.758-4.899a4 4 0 005.656 0l4-4a4 4 0 00-5.656-5.656l-1.1 1.1"
            />
          </svg>
          {t('customBaseURL', language)}
        </Label>
        <Input
          id="model-base-url"
          type="url"
          value={baseUrl}
          onChange={(e) => onBaseUrlChange(e.target.value)}
          placeholder={t('customBaseURLPlaceholder', language)}
        />
        <div className={hintClass}>{t('leaveBlankForDefault', language)}</div>
      </div>

      {/* Custom Model Name */}
      <div className="space-y-2">
        <Label htmlFor="model-custom-name" className={labelClass}>
          <svg
            className="w-4 h-4 text-primary"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
          >
            <path
              strokeLinecap="round"
              strokeLinejoin="round"
              strokeWidth={2}
              d="M7 7h.01M7 3h5c.512 0 1.024.195 1.414.586l7 7a2 2 0 010 2.828l-7 7a2 2 0 01-2.828 0l-7-7A1.994 1.994 0 013 12V7a4 4 0 014-4z"
            />
          </svg>
          {t('customModelName', language)}
        </Label>
        <Input
          id="model-custom-name"
          type="text"
          value={modelName}
          onChange={(e) => onModelNameChange(e.target.value)}
          placeholder={t('customModelNamePlaceholder', language)}
        />
        <div className={hintClass}>
          {t('leaveBlankForDefaultModel', language)}
        </div>
      </div>

      {/* API Protocol (Claude is fixed to Messages, so it has no choice here) */}
      {!isClaude(selectedModel) && (
        <div className="space-y-2">
          <div className={labelClass}>
            <Cable className="w-4 h-4 text-primary" />
            {t('settings.modelApiProtocol', language)}
          </div>
          <div
            className="grid grid-cols-2 gap-2"
            role="group"
            aria-label={t('settings.modelApiProtocol', language)}
          >
            {PROTOCOL_OPTIONS.map((option) => {
              const selected = apiProtocol === option.value
              return (
                <Button
                  key={option.value}
                  type="button"
                  variant={selected ? 'default' : 'outline'}
                  aria-pressed={selected}
                  onClick={() => onApiProtocolChange(option.value)}
                  className="h-auto whitespace-normal px-2 py-2 text-xs"
                >
                  {t(option.labelKey, language)}
                </Button>
              )
            })}
          </div>
        </div>
      )}

      {/* Context Window. Number inputs change on wheel while focused; blur on
          wheel so scrolling the modal to the save button cannot alter the value. */}
      <div className="space-y-2">
        <label className={labelClass}>
          <Maximize2 className="w-4 h-4 text-primary" />
          {t('modelConfig.contextWindow', language)}
        </label>
        <div className="relative">
          <Input
            type="number"
            step={1}
            inputMode="numeric"
            value={contextWindow}
            onChange={(e) => onContextWindowChange(e.target.value)}
            onWheel={(e) => (e.target as HTMLInputElement).blur()}
            placeholder="1000000"
            aria-label={t('modelConfig.contextWindow', language)}
            data-testid="model-context-window-input"
            className="pr-14"
          />
          <span className="absolute right-4 top-1/2 -translate-y-1/2 text-xs text-muted-foreground">
            tokens
          </span>
        </div>
        <div className={hintClass}>
          {t('modelConfig.contextWindowHint', language)}
        </div>
      </div>

      {/* Max Output Tokens */}
      <div className="space-y-2">
        <label className={labelClass}>
          <Minimize2 className="w-4 h-4 text-primary" />
          {t('modelConfig.maxOutputTokens', language)}
        </label>
        <div className="relative">
          <Input
            type="number"
            step={1}
            inputMode="numeric"
            value={maxOutputTokens}
            onChange={(e) => onMaxOutputTokensChange(e.target.value)}
            onWheel={(e) => (e.target as HTMLInputElement).blur()}
            placeholder="65536"
            aria-label={t('modelConfig.maxOutputTokens', language)}
            data-testid="model-max-output-input"
            className="pr-14"
          />
          <span className="absolute right-4 top-1/2 -translate-y-1/2 text-xs text-muted-foreground">
            tokens
          </span>
        </div>
        <div className={hintClass}>
          {t('modelConfig.maxOutputTokensHint', language)}
        </div>
      </div>

      {capabilityError && (
        <div
          className="p-3 rounded-xl text-xs border border-destructive/40 bg-destructive/5 text-foreground"
          role="alert"
          data-testid="model-capability-error"
        >
          {capabilityError}
        </div>
      )}

      {/* Reasoning Effort */}
      <div className="space-y-2">
        <div className={labelClass}>
          <Brain className="w-4 h-4 text-primary" />
          {t('reasoningEffort', language)}
        </div>
        <div
          className="grid grid-cols-3 sm:grid-cols-5 gap-2"
          role="group"
          aria-label={t('reasoningEffort', language)}
        >
          {REASONING_EFFORTS.map((effort) => {
            const selected = reasoningEffort === effort
            return (
              <Button
                key={effort}
                type="button"
                variant={selected ? 'default' : 'outline'}
                aria-pressed={selected}
                onClick={() => onReasoningEffortChange(effort)}
                className="h-auto whitespace-normal px-1 py-2 text-xs"
              >
                {t(EFFORT_LABEL_KEYS[effort], language)}
              </Button>
            )
          })}
        </div>
        <div className={hintClass}>{t('reasoningEffortHint', language)}</div>
      </div>

      {/* Info Box */}
      <div className="p-4 rounded-xl border border-border bg-muted">
        <div className="text-sm font-semibold mb-2 flex items-center gap-2 text-primary">
          <Brain className="w-4 h-4" />
          {t('information', language)}
        </div>
        <div className={`text-xs space-y-1 ${hintClass}`}>
          <div>• {t('modelConfigInfo1', language)}</div>
          <div>• {t('modelConfigInfo2', language)}</div>
          <div>• {t('modelConfigInfo3', language)}</div>
        </div>
      </div>

      {serverError && (
        <ServerErrorAlert serverError={serverError} language={language} />
      )}

      {/* Buttons */}
      <div className="flex gap-3 pt-2">
        <Button
          type="button"
          variant="outline"
          onClick={onBack}
          className="flex-1"
        >
          {editingModelId
            ? t('cancel', language)
            : t('modelConfig.back', language)}
        </Button>
        <Button
          type="submit"
          disabled={
            isSaving || !selectedModel || (!apiKey.trim() && !hasStoredKey)
          }
          aria-busy={isSaving || undefined}
          className="h-auto flex-1 whitespace-normal"
        >
          {isSaving ? t('saving', language) : t('saveConfig', language)}
        </Button>
      </div>
    </form>
  )
}

function ServerErrorAlert({
  serverError,
  language,
}: {
  serverError: { error: unknown; kind?: 'save' | 'force' }
  language: Language
}) {
  const reason =
    serverError.kind === 'force'
      ? describeForceWriteFailure(serverError.error, language).title
      : describeModelConfigError(serverError.error, language)
  const details = extractSafeModelErrorDetails(serverError.error)
  return (
    <div
      role="alert"
      data-testid="model-save-error"
      className="rounded-md border border-destructive/40 bg-destructive/5 p-3 text-xs text-foreground"
    >
      <p className="leading-5">{reason}</p>
      {(details.code || details.operationId) && (
        <Collapsible className="mt-2">
          <div className="flex justify-end">
            <CollapsibleTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="model-error-details-trigger"
                className="h-7 px-2 text-xs text-muted-foreground"
              >
                {t('modelConfigModal.errorDetails', language)}
                <ChevronDown className="h-3 w-3" aria-hidden="true" />
              </Button>
            </CollapsibleTrigger>
          </div>
          <CollapsibleContent
            data-testid="model-error-details-content"
            className="mt-2 rounded border border-border bg-card p-2"
          >
            <dl className="space-y-1 text-xs">
              {details.code && (
                <div className="flex flex-wrap items-baseline gap-2">
                  <dt className="text-muted-foreground">
                    {t('modelConfigModal.errorCodeLabel', language)}
                  </dt>
                  <dd className="break-all font-mono text-foreground">
                    {details.code}
                  </dd>
                </div>
              )}
              {details.operationId && (
                <div className="flex flex-wrap items-baseline gap-2">
                  <dt className="text-muted-foreground">
                    {t('modelConfigModal.operationIdLabel', language)}
                  </dt>
                  <dd className="break-all font-mono text-foreground">
                    {details.operationId}
                  </dd>
                </div>
              )}
            </dl>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  )
}
