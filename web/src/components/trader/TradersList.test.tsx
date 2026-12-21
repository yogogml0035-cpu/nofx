import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { TradersList } from './TradersList'
import type { TraderInfo } from '../../types'

const noop = vi.fn()

function renderList(trader: TraderInfo, language: 'zh' | 'en' = 'zh') {
  return render(
    <TradersList
      traders={[trader]}
      isLoading={false}
      allExchanges={[]}
      configuredModelsCount={1}
      configuredExchangesCount={1}
      status="1 个交易员运行中"
      visibleTraderAddresses={new Set()}
      copiedId={null}
      language={language}
      onNavigate={noop}
      onEditTrader={noop}
      onToggleTrader={noop}
      onToggleCompetition={noop}
      onDeleteTrader={noop}
      onToggleTraderAddress={noop}
      onCopyAddress={noop}
    />
  )
}

const stoppedTrader: TraderInfo = {
  trader_id: 'trader-1',
  trader_name: 'demo',
  ai_model: 'model-1',
  exchange_id: 'exchange-1',
  is_running: false,
  last_stop_reason: 'token_gate_blocked: 策略渲染 prompt 估算 561954 tokens',
}

// B4 P3-1: a 200 update that persisted a stopped state must surface the reason
// on the trader card, not only show "stopped".
describe('TradersList stop reason', () => {
  it('shows last_stop_reason for a stopped trader in zh/en', () => {
    for (const language of ['zh', 'en'] as const) {
      const { unmount } = renderList(stoppedTrader, language)
      expect(screen.getByText(/token_gate_blocked/)).toBeTruthy()
      unmount()
    }
  })

  it('does not show a stop reason for a running trader', () => {
    renderList({ ...stoppedTrader, is_running: true })
    expect(screen.queryByText(/token_gate_blocked/)).toBeNull()
  })
})
