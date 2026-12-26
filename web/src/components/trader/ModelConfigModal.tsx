import React, { useState, useEffect } from 'react'
import {
  Trash2,
  Brain,
  Cable,
  ExternalLink,
  Maximize2,
  Minimize2,
} from 'lucide-react'
import type { AIModel, APIProtocol, ReasoningEffort } from '../../types'
import { REASONING_EFFORTS } from '../../types'
import type { Language } from '../../i18n/translations'
import { t } from '../../i18n/translations'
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

const FIELD_BORDER = 'border-[rgba(25,36,52,0.14)]'
const inputClass = `w-full rounded-xl border ${FIELD_BORDER} bg-nofx-bg px-4 py-3 text-nofx-text`
const labelClass =
  'flex items-center gap-2 text-sm font-semibold text-nofx-text'
const hintClass = 'text-xs text-nofx-text-muted'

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
  ) => void
  onDelete: (modelId: string) => void
  onClose: () => void
  language: Language
}

export function ModelConfigModal({
  allModels,
  configuredModels,
  editingModelId,
  onSave,
  onDelete,
  onClose,
  language,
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
  }

  const availableModels = allModels || []
  const configuredIds = new Set(configuredModels?.map((m) => m.id) || [])
  const stepLabels = [
    t('modelConfig.selectModel', language),
    t('modelConfig.configureApi', language),
  ]

  return (
    <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50 p-4 overflow-y-auto backdrop-blur-xs">
      <div
        className="rounded-2xl w-full max-w-208 relative my-8 shadow-2xl bg-nofx-bg-lighter"
        style={{ maxHeight: 'calc(100vh - 4rem)' }}
      >
        {/* Header */}
        <div className="flex items-center justify-between p-6 pb-2">
          <div className="flex items-center gap-3">
            {currentStep > 0 && !editingModelId && (
              <button
                type="button"
                onClick={handleBack}
                aria-label={t('modelConfig.back', language)}
                className="p-2 rounded-lg text-nofx-text-muted hover:bg-nofx-bg-deeper transition-colors"
              >
                <svg
                  className="w-5 h-5"
                  fill="none"
                  stroke="currentColor"
                  viewBox="0 0 24 24"
                >
                  <path
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    strokeWidth={2}
                    d="M15 19l-7-7 7-7"
                  />
                </svg>
              </button>
            )}
            <h3 className="text-xl font-bold text-nofx-text">
              {editingModelId
                ? t('editAIModel', language)
                : t('addAIModel', language)}
            </h3>
          </div>
          <div className="flex items-center gap-2">
            {editingModelId && (
              <button
                type="button"
                onClick={() => onDelete(editingModelId)}
                aria-label={t('modelConfigModal.delete', language)}
                className="p-2 rounded-lg text-nofx-danger hover:bg-nofx-danger/20 transition-colors"
              >
                <Trash2 className="w-4 h-4" />
              </button>
            )}
            <button
              type="button"
              onClick={onClose}
              aria-label={t('modelConfigModal.close', language)}
              className="p-2 rounded-lg text-nofx-text-muted hover:bg-nofx-bg-deeper transition-colors"
            >
              ✕
            </button>
          </div>
        </div>

        {/* Step Indicator */}
        {!editingModelId && (
          <div className="px-6">
            <ModelStepIndicator currentStep={currentStep} labels={stepLabels} />
          </div>
        )}

        {/* Content */}
        <div
          className="px-6 pb-6 overflow-y-auto"
          style={{ maxHeight: 'calc(100vh - 16rem)' }}
        >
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
            />
          )}
        </div>
      </div>
    </div>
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
      <div className="text-sm font-semibold text-nofx-text">
        {t('modelConfig.chooseProvider', language)}
      </div>

      <div className="grid grid-cols-3 sm:grid-cols-4 gap-3">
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
      <div className="text-xs text-center pt-2 text-nofx-text-muted">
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
}) {
  return (
    <form onSubmit={onSubmit} className="space-y-5">
      {/* Selected Model Header */}
      <div
        className={`p-4 rounded-xl flex items-center gap-4 border ${FIELD_BORDER} bg-nofx-bg`}
      >
        <div className="w-12 h-12 rounded-xl flex items-center justify-center bg-nofx-bg-deeper border border-nofx-gold/20">
          {getModelIcon(selectedModel.provider || selectedModel.id, {
            width: 32,
            height: 32,
          }) || (
            <span className="text-lg font-bold text-nofx-gold">
              {selectedModel.name[0]}
            </span>
          )}
        </div>
        <div className="flex-1">
          <div className="font-semibold text-lg text-nofx-text">
            {getShortName(selectedModel.name)}
          </div>
          <div className="text-xs text-nofx-text-muted">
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
            className="flex items-center gap-2 px-4 py-2 rounded-lg border border-nofx-gold/30 bg-nofx-gold/10 text-nofx-gold transition-all hover:scale-105"
          >
            <ExternalLink className="w-4 h-4" />
            <span className="text-sm font-medium">
              {t('modelConfig.getApiKey', language)}
            </span>
          </a>
        )}
      </div>

      {/* Kimi Warning */}
      {selectedModel.provider === 'kimi' && (
        <div className="p-4 rounded-xl border border-nofx-danger/30 bg-nofx-danger/10">
          <div className="flex items-start gap-2">
            <span style={{ fontSize: '16px' }}>⚠️</span>
            <div className="text-sm text-nofx-danger">
              {t('kimiApiNote', language)}
            </div>
          </div>
        </div>
      )}

      {/* API Key */}
      {editingModelId && selectedModel && 'has_api_key' in selectedModel && (
        <div className="p-3 rounded-xl text-xs border border-nofx-success/20 bg-nofx-success/8 text-nofx-success">
          {t('modelConfigModal.keyStatus', language)}
          {selectedModel.has_api_key
            ? t('modelConfigModal.keyConfigured', language)
            : t('modelConfigModal.keyMissing', language)}
        </div>
      )}

      <div className="space-y-2">
        <label className={labelClass}>
          <svg
            className="w-4 h-4 text-nofx-gold"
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
          API Key{!hasStoredKey && ' *'}
        </label>
        <input
          type="password"
          value={apiKey}
          onChange={(e) => onApiKeyChange(e.target.value)}
          placeholder={
            hasStoredKey
              ? t('modelConfigModal.savedKeyPlaceholder', language)
              : t('enterAPIKey', language)
          }
          className={inputClass}
          required={!hasStoredKey}
        />
      </div>

      {/* Custom Base URL */}
      <div className="space-y-2">
        <label className={labelClass}>
          <svg
            className="w-4 h-4 text-nofx-gold"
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
        </label>
        <input
          type="url"
          value={baseUrl}
          onChange={(e) => onBaseUrlChange(e.target.value)}
          placeholder={t('customBaseURLPlaceholder', language)}
          className={inputClass}
        />
        <div className={hintClass}>{t('leaveBlankForDefault', language)}</div>
      </div>

      {/* Custom Model Name */}
      <div className="space-y-2">
        <label className={labelClass}>
          <svg
            className="w-4 h-4 text-nofx-gold"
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
        </label>
        <input
          type="text"
          value={modelName}
          onChange={(e) => onModelNameChange(e.target.value)}
          placeholder={t('customModelNamePlaceholder', language)}
          className={inputClass}
        />
        <div className={hintClass}>
          {t('leaveBlankForDefaultModel', language)}
        </div>
      </div>

      {/* API Protocol (Claude is fixed to Messages, so it has no choice here) */}
      {!isClaude(selectedModel) && (
        <div className="space-y-2">
          <label className={labelClass}>
            <Cable className="w-4 h-4 text-nofx-gold" />
            {t('settings.modelApiProtocol', language)}
          </label>
          <div
            className="grid grid-cols-2 gap-2"
            role="group"
            aria-label={t('settings.modelApiProtocol', language)}
          >
            {PROTOCOL_OPTIONS.map((option) => {
              const selected = apiProtocol === option.value
              return (
                <button
                  key={option.value}
                  type="button"
                  aria-pressed={selected}
                  onClick={() => onApiProtocolChange(option.value)}
                  className={`px-2 py-2 rounded-lg text-xs font-semibold border transition-all ${
                    selected
                      ? 'bg-nofx-gold/15 border-nofx-gold text-nofx-gold'
                      : `bg-nofx-bg ${FIELD_BORDER} text-nofx-text-muted`
                  }`}
                >
                  {t(option.labelKey, language)}
                </button>
              )
            })}
          </div>
        </div>
      )}

      {/* Context Window. Number inputs change on wheel while focused; blur on
          wheel so scrolling the modal to the save button cannot alter the value. */}
      <div className="space-y-2">
        <label className={labelClass}>
          <Maximize2 className="w-4 h-4 text-nofx-gold" />
          {t('modelConfig.contextWindow', language)}
        </label>
        <div className="relative">
          <input
            type="number"
            step={1}
            inputMode="numeric"
            value={contextWindow}
            onChange={(e) => onContextWindowChange(e.target.value)}
            onWheel={(e) => (e.target as HTMLInputElement).blur()}
            placeholder="1000000"
            aria-label={t('modelConfig.contextWindow', language)}
            data-testid="model-context-window-input"
            className={`${inputClass} pr-20`}
          />
          <span className="absolute right-4 top-1/2 -translate-y-1/2 text-xs text-nofx-text-muted">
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
          <Minimize2 className="w-4 h-4 text-nofx-gold" />
          {t('modelConfig.maxOutputTokens', language)}
        </label>
        <div className="relative">
          <input
            type="number"
            step={1}
            inputMode="numeric"
            value={maxOutputTokens}
            onChange={(e) => onMaxOutputTokensChange(e.target.value)}
            onWheel={(e) => (e.target as HTMLInputElement).blur()}
            placeholder="65536"
            aria-label={t('modelConfig.maxOutputTokens', language)}
            data-testid="model-max-output-input"
            className={`${inputClass} pr-20`}
          />
          <span className="absolute right-4 top-1/2 -translate-y-1/2 text-xs text-nofx-text-muted">
            tokens
          </span>
        </div>
        <div className={hintClass}>
          {t('modelConfig.maxOutputTokensHint', language)}
        </div>
      </div>

      {capabilityError && (
        <div
          className="p-3 rounded-xl text-xs border border-nofx-danger/30 bg-nofx-danger/10 text-nofx-danger"
          role="alert"
          data-testid="model-capability-error"
        >
          {capabilityError}
        </div>
      )}

      {/* Reasoning Effort */}
      <div className="space-y-2">
        <label className={labelClass}>
          <Brain className="w-4 h-4 text-nofx-gold" />
          {t('reasoningEffort', language)}
        </label>
        <div
          className="grid grid-cols-5 gap-2"
          role="group"
          aria-label={t('reasoningEffort', language)}
        >
          {REASONING_EFFORTS.map((effort) => {
            const selected = reasoningEffort === effort
            return (
              <button
                key={effort}
                type="button"
                aria-pressed={selected}
                onClick={() => onReasoningEffortChange(effort)}
                className={`px-2 py-2 rounded-lg text-xs font-semibold border transition-all ${
                  selected
                    ? 'bg-nofx-gold/15 border-nofx-gold text-nofx-gold'
                    : `bg-nofx-bg ${FIELD_BORDER} text-nofx-text-muted`
                }`}
              >
                {t(EFFORT_LABEL_KEYS[effort], language)}
              </button>
            )
          })}
        </div>
        <div className={hintClass}>{t('reasoningEffortHint', language)}</div>
      </div>

      {/* Info Box */}
      <div className="p-4 rounded-xl border border-nofx-gold/20 bg-nofx-gold/8">
        <div className="text-sm font-semibold mb-2 flex items-center gap-2 text-nofx-gold">
          <Brain className="w-4 h-4" />
          {t('information', language)}
        </div>
        <div className={`text-xs space-y-1 ${hintClass}`}>
          <div>• {t('modelConfigInfo1', language)}</div>
          <div>• {t('modelConfigInfo2', language)}</div>
          <div>• {t('modelConfigInfo3', language)}</div>
        </div>
      </div>

      {/* Buttons */}
      <div className="flex gap-3 pt-4">
        <button
          type="button"
          onClick={onBack}
          className="flex-1 px-4 py-3 rounded-xl text-sm font-semibold bg-nofx-bg-deeper text-nofx-text-muted transition-all hover:bg-nofx-bg"
        >
          {editingModelId
            ? t('cancel', language)
            : t('modelConfig.back', language)}
        </button>
        <button
          type="submit"
          disabled={!selectedModel || (!apiKey.trim() && !hasStoredKey)}
          className="flex-1 flex items-center justify-center gap-2 px-4 py-3 rounded-xl text-sm font-bold bg-nofx-gold text-white transition-all hover:scale-[1.02] disabled:opacity-50 disabled:cursor-not-allowed"
        >
          {t('saveConfig', language)}
          <svg
            className="w-4 h-4"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
          >
            <path
              strokeLinecap="round"
              strokeLinejoin="round"
              strokeWidth={2}
              d="M14 5l7 7m0 0l-7 7m7-7H3"
            />
          </svg>
        </button>
      </div>
    </form>
  )
}
