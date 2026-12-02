import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { TokenEstimateBar } from './TokenEstimateBar'
import type { StrategyConfig } from '../../types'

const config = { strategy_type: 'ai_trading' } as StrategyConfig

function mockEstimate(payload: unknown) {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: true,
    json: async () => payload,
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

describe('TokenEstimateBar', () => {
  beforeEach(() => {
    vi.unstubAllGlobals()
  })

  it('uses the configured 128K model window instead of a fixed 200K reference', async () => {
    mockEstimate({
      total: 352_469,
      model_limits: [
        {
          id: 'small',
          name: 'Small 128K',
          context_limit: 128_000,
          output_budget: 10_000,
          required: 362_469,
          usage_pct: 283,
          level: 'danger',
        },
      ],
      suggestions: [],
      default_context_limit: 1_000_000,
      default_output_budget: 10_000,
    })

    render(<TokenEstimateBar config={config} language="en" />)

    await waitFor(() => expect(screen.getByText('283%')).toBeTruthy(), { timeout: 3000 })
  })

  it('falls back to the backend default window when no model is available', async () => {
    mockEstimate({
      total: 352_469,
      model_limits: [],
      suggestions: [],
      default_context_limit: 1_000_000,
      default_output_budget: 10_000,
    })

    render(<TokenEstimateBar config={config} language="en" />)

    // (352,469 + 10,000) / 1,000,000 = 36%
    await waitFor(() => expect(screen.getByText('36%')).toBeTruthy(), { timeout: 3000 })
  })
})