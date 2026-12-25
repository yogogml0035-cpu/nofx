import type { AIModel, UpdateModelConfigRequest } from '../types'

// The API keys model updates by the stable ai_model_id. Using provider as the
// key silently collapses two models of the same provider and makes the backend
// resolve an arbitrary row; the exact id keeps each row independent.
export function buildModelConfigPayload(
  models: AIModel[]
): UpdateModelConfigRequest {
  return {
    models: Object.fromEntries(
      models.map((model) => [
        model.id,
        {
          enabled: model.enabled,
          api_key: model.apiKey || '',
          custom_api_url: model.customApiUrl || '',
          custom_model_name: model.customModelName || '',
          reasoning_effort: model.reasoningEffort || 'low',
          context_window: model.contextWindow,
          max_output_tokens: model.maxOutputTokens,
          api_protocol: model.api_protocol,
        },
      ])
    ),
  }
}
