import { describe, expect, it } from 'vitest'
import { buildModelConfigPayload } from './modelConfigPayload'
import type { AIModel } from '../types'

describe('buildModelConfigPayload', () => {
  it('keys models by exact id so two same-provider rows stay independent', () => {
    const models: AIModel[] = [
      {
        id: 'a_deepseek',
        name: 'A',
        provider: 'deepseek',
        enabled: true,
        reasoningEffort: 'low',
        contextWindow: 1_000_000,
        maxOutputTokens: 65_536,
      },
      {
        id: 'b_deepseek',
        name: 'B',
        provider: 'deepseek',
        enabled: true,
        reasoningEffort: 'high',
        contextWindow: 128_000,
        maxOutputTokens: 32_000,
      },
    ]

    const payload = buildModelConfigPayload(models)
    expect(Object.keys(payload.models).sort()).toEqual([
      'a_deepseek',
      'b_deepseek',
    ])
    expect(payload.models.a_deepseek.context_window).toBe(1_000_000)
    expect(payload.models.b_deepseek.context_window).toBe(128_000)
    expect(payload.models.a_deepseek.max_output_tokens).toBe(65_536)
    expect(payload.models.b_deepseek.max_output_tokens).toBe(32_000)
  })

  it('preserves omitted capabilities as undefined so the API keeps stored values', () => {
    const payload = buildModelConfigPayload([
      { id: 'legacy', name: 'legacy', provider: 'openai', enabled: true },
    ])
    expect(payload.models.legacy.context_window).toBeUndefined()
    expect(payload.models.legacy.max_output_tokens).toBeUndefined()
  })

  it('passes api_protocol through and leaves it off the wire when unset', () => {
    const payload = buildModelConfigPayload([
      {
        id: 'openai',
        name: 'OpenAI',
        provider: 'openai',
        enabled: true,
        api_protocol: 'openai_responses',
      },
      { id: 'legacy', name: 'legacy', provider: 'deepseek', enabled: true },
    ])
    expect(payload.models.openai.api_protocol).toBe('openai_responses')

    // An omitted key means "keep the stored protocol" to the backend.
    const wire = JSON.parse(JSON.stringify(payload))
    expect(wire.models.legacy).not.toHaveProperty('api_protocol')
  })
})

describe('buildModelConfigPayload secret masking preserve', () => {
  it('sends empty api_key for blank keys under exact model ids', () => {
    const payload = buildModelConfigPayload([
      { id: 'm_a', name: 'A', provider: 'deepseek', enabled: true },
      {
        id: 'm_b',
        name: 'B',
        provider: 'deepseek',
        enabled: true,
        apiKey: '',
      },
      {
        id: 'm_c',
        name: 'C',
        provider: 'openai',
        enabled: true,
        apiKey: 'sk-typed',
      },
    ])
    expect(Object.keys(payload.models).sort()).toEqual([
      'm_a',
      'm_b',
      'm_c',
    ])
    expect(payload.models.m_a.api_key).toBe('')
    expect(payload.models.m_b.api_key).toBe('')
    expect(payload.models.m_c.api_key).toBe('sk-typed')
  })
})
