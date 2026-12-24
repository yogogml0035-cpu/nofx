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
      togglingTraderIds={new Set()}
      language={language}
      onNavigate={noop}
      onEditTrader={onEditTrader}
      onToggleTrader={noop}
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

describe('TradersList stop reason', () => {
  it('does not show last_stop_reason on the trader card in zh/en', () => {
    for (const language of ['zh', 'en'] as const) {
      const { unmount } = renderList(stoppedTrader, language)
      expect(
        screen.getByText(language === 'zh' ? '已停止' : 'STOPPED')
      ).toBeTruthy()
      expect(screen.queryByText(/token_gate_blocked/)).toBeNull()
      unmount()
    }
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

  it('keeps the edit entry for a stopped trader and hides competition toggle', () => {
    renderList(stoppedTrader)
    expect(screen.getByRole('button', { name: '编辑' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: '查看配置' })).toBeNull()
    expect(screen.queryByTitle('在竞技场显示')).toBeNull()
    expect(screen.queryByTitle('在竞技场隐藏')).toBeNull()
  })
})
