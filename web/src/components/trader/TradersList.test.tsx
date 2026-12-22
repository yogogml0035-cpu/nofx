import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { TradersList } from './TradersList'
import type { TraderInfo } from '../../types'

const noop = vi.fn()

function renderList(
  trader: TraderInfo,
  language: 'zh' | 'en' = 'zh',
  onEditTrader = noop
) {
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
      onEditTrader={onEditTrader}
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

describe('TradersList trader configuration', () => {
  it('lets a running trader open its configuration without enabling edits', () => {
    const onEditTrader = vi.fn()
    renderList({ ...stoppedTrader, is_running: true }, 'zh', onEditTrader)

    const configButton = screen.getByRole('button', { name: '查看配置' })
    expect(configButton).toBeEnabled()
    expect(screen.queryByRole('button', { name: '编辑' })).toBeNull()

    fireEvent.click(configButton)
    expect(onEditTrader).toHaveBeenCalledWith('trader-1')
  })

  it('keeps the edit entry for a stopped trader', () => {
    renderList(stoppedTrader)
    expect(screen.getByRole('button', { name: '编辑' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: '查看配置' })).toBeNull()
  })
})
