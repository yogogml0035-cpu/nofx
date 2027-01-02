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

  it('sends the selected strategy id so warnings use bound models', async () => {
    const fetchMock = mockEstimate({
      total: 1_000,
      model_limits: [],
      suggestions: [],
      default_context_limit: 1_000_000,
      default_output_budget: 10_000,
    })
    render(
      <TokenEstimateBar config={config} language="en" strategyId="strategy-1" />
    )
    await waitFor(() => expect(fetchMock).toHaveBeenCalled(), { timeout: 3000 })
    const body = JSON.parse(String(fetchMock.mock.calls[0][1]?.body))
    expect(body.strategy_id).toBe('strategy-1')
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

    await waitFor(() => expect(screen.getByText('283%')).toBeTruthy(), {
      timeout: 3000,
    })
  })

  it('shows exactly 100% as warning, not danger, because the gate allows equality', async () => {
    mockEstimate({
      total: 90_000,
      model_limits: [
        {
          id: 'exact',
          name: 'Exact 100K',
          context_limit: 100_000,
          desired_output_budget: 10_000,
          output_budget: 10_000,
          output_capped: false,
          context_exceeded: false,
          required: 100_000,
          usage_pct: 100,
          level: 'warning',
        },
      ],
      suggestions: [],
      default_context_limit: 1_000_000,
      default_output_budget: 10_000,
    })

    render(<TokenEstimateBar config={config} language="en" />)

    await waitFor(() => expect(screen.getByText('100%')).toBeTruthy(), {
      timeout: 3000,
    })
    const fill = screen.getByTestId('token-estimate-fill')
    expect(fill.getAttribute('data-level')).toBe('warning')
    // 100% is promised as a yellow warning, not the brand blue or the danger red.
    expect(fill.getAttribute('style')).toContain('var(--color-amber-500)')
    expect(fill.getAttribute('style')).toContain('background: var(--color-amber-500)')
  })

  it('shows the all-disabled notice and rendered prompt basis note', async () => {
    mockEstimate({
      total: 1_000,
      prompt_total: 1_200,
      prompt_basis: 'rendered_prompt',
      model_limits: [],
      suggestions: [],
      notices: [
        'All bound models are disabled; evaluating with the default 1M window; saving is not blocked',
      ],
      default_context_limit: 1_000_000,
      default_output_budget: 10_000,
    })

    render(<TokenEstimateBar config={config} language="en" />)

    await waitFor(
      () =>
        expect(
          screen.getByTestId('token-estimate-notice').textContent
        ).toContain('All bound models are disabled'),
      { timeout: 3000 }
    )
    expect(screen.getByText(/rendered prompt estimate/)).toBeTruthy()
  })

  it('labels the no-bound-trader estimate as a conservative upper bound (A5-07)', async () => {
    mockEstimate({
      total: 352_469,
      prompt_total: 932_813,
      prompt_basis: 'conservative_upper_bound',
      model_limits: [],
      suggestions: [],
      default_context_limit: 1_000_000,
      default_output_budget: 10_000,
    })

    render(<TokenEstimateBar config={config} language="en" />)

    const notice = await screen.findByTestId(
      'token-estimate-upper-bound',
      {},
      { timeout: 3000 }
    )
    expect(notice.textContent).toContain('conservative upper bound')
    expect(
      screen.getByText(/conservative upper bound: no trader is bound yet/)
    ).toBeTruthy()
  })

  it('labels an observed-dominated estimate as a runtime observation, not a render (A5-15)', async () => {
    mockEstimate({
      total: 75_001,
      prompt_total: 900_000,
      prompt_basis: 'observed_runtime_prompt',
      observed_input_tokens: 900_000,
      model_limits: [
        {
          id: 'small',
          name: 'Small 128K',
          context_limit: 128_000,
          output_budget: 10_000,
          required: 910_000,
          usage_pct: 711,
          level: 'danger',
        },
      ],
      suggestions: [],
      default_context_limit: 1_000_000,
      default_output_budget: 10_000,
    })

    render(<TokenEstimateBar config={config} language="en" />)

    const notice = await screen.findByTestId(
      'token-estimate-observed',
      {},
      { timeout: 3000 }
    )
    expect(notice.textContent).toContain('last real runtime prompt')
    expect(notice.textContent).toContain('configuration estimate')
    expect(
      screen.getByText(/last real runtime prompt observation/)
    ).toBeTruthy()
    expect(screen.queryByText(/render/i)).toBeNull()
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
    await waitFor(() => expect(screen.getByText('36%')).toBeTruthy(), {
      timeout: 3000,
    })
  })
})
