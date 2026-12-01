import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { LanguageProvider } from '../../contexts/LanguageContext'
import { api } from '../../lib/api'
import { ModelUsagePanel } from './ModelUsagePanel'

vi.mock('../../lib/api', () => ({
  api: { getAIUsage: vi.fn() },
}))

describe('ModelUsagePanel R5', () => {
  beforeEach(() => {
    vi.mocked(api.getAIUsage).mockResolvedValue({
      trader_id: 'trader-1',
      usage_records: [
        {
          id: 1,
          trader_id: 'trader-1',
          decision_id: 176,
          cycle_number: 171,
          call_id: 'call-1',
          model: 'deepseek-v4.1-flash',
          provider: 'deepseek',
          request_id: 'chatcmpl-1',
          total_tokens: 141287,
          prompt_tokens: 140000,
          completion_tokens: 1287,
          usage_present: true,
          usage_source: 'provider',
          started_at: '2026-11-28T16:55:08Z',
          duration_ms: 900,
          result: 'success',
        },
        {
          id: 2,
          trader_id: 'trader-1',
          decision_id: 0,
          cycle_number: 172,
          call_id: 'call-2',
          model: 'deepseek-v4.1-flash',
          provider: 'deepseek',
          total_tokens: 0,
          usage_present: false,
          usage_source: 'unavailable',
          started_at: '2026-11-28T16:56:08Z',
          duration_ms: 700,
          result: 'error',
          error_message: 'upstream timeout',
        },
      ],
      usage_attempts: [
        {
          id: 1,
          call_id: 'call-1',
          trader_id: 'trader-1',
          attempt: 1,
          total_tokens: 141287,
          usage_present: true,
          usage_source: 'provider',
          started_at: '2026-11-28T16:55:08Z',
          duration_ms: 900,
          result: 'success',
        },
        {
          id: 2,
          call_id: 'call-1',
          trader_id: 'trader-1',
          attempt: 2,
          total_tokens: 0,
          usage_present: false,
          usage_source: 'unavailable',
          started_at: '2026-11-28T16:55:09Z',
          duration_ms: 700,
          result: 'timeout',
          error_message: 'deadline exceeded',
        },
      ],
      charges: [
        {
          id: 1,
          trader_id: 'trader-1',
          decision_id: 176,
          model: 'deepseek-v4.1-flash',
          provider: 'deepseek',
          cost_usd: 0.003,
          source: 'estimate',
          pricing_rule: 'fixed per-call estimate',
          created_at: '2026-11-28T16:55:09Z',
        },
        {
          id: 2,
          trader_id: 'trader-1',
          decision_id: 177,
          model: 'deepseek-v4.1-flash',
          provider: 'deepseek',
          cost_usd: 0.003,
          source: 'estimate',
          pricing_rule: 'fixed per-call estimate',
          created_at: '2026-11-28T16:56:09Z',
        },
      ],
      charges_total_usd: 0.006,
      charges_source: 'estimate',
      currency: 'USD',
      note: 'Model cost is tracked separately from trade gross/net PnL',
    })
  })

  it('展示 usage/attempts/charges、来源与未记录状态', async () => {
    render(
      <LanguageProvider>
        <ModelUsagePanel traderId="trader-1" />
      </LanguageProvider>
    )

    expect(await screen.findByText('Model Usage & Fees')).toBeDefined()
    expect(screen.getByText(/0\.006000 USD/)).toBeDefined()
    // 费用来源是固定估价，不是 provider 账单。
    expect(
      screen.getAllByText('fixed estimate (not a bill)').length
    ).toBeGreaterThan(0)
    // provider 未返回 usage 的调用必须显示未记录，不能显示 0。
    expect(screen.getAllByText('not recorded').length).toBeGreaterThan(0)
    // 实际调用可定位：request ID、决策/周期与耗时。
    expect(screen.getByText(/chatcmpl-1/)).toBeDefined()
    expect(screen.getByText(/#176 \/ 171/)).toBeDefined()
    // 逐 attempt 留痕（折叠内容仍在 DOM 中）。
    expect(screen.getAllByText('call-1').length).toBe(2)
    expect(screen.getByText('deadline exceeded')).toBeDefined()
    expect(screen.getByText('HTTP attempts (2)')).toBeDefined()
    expect(screen.getByText('Recorded charges (2)')).toBeDefined()
  })
})
