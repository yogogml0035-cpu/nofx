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

  it('renders restricted desired-running trader as Restricted, non-editable, and stoppable even when is_running is false', () => {
    const onToggleTrader = vi.fn()
    render(
      <TradersList
        traders={[
          {
            ...stoppedTrader,
            is_running: false,
            desired_state: 'running',
            runtime_status: 'restricted',
          },
        ]}
        isLoading={false}
        allExchanges={[]}
        configuredModelsCount={1}
        configuredExchangesCount={1}
        status="1 个交易员运行中"
        visibleTraderAddresses={new Set()}
        copiedId={null}
        togglingTraderIds={new Set()}
        language="zh"
        onNavigate={noop}
        onEditTrader={noop}
        onToggleTrader={onToggleTrader}
        onDeleteTrader={noop}
        onToggleTraderAddress={noop}
        onCopyAddress={noop}
      />
    )

    expect(screen.getByTestId('trader-status-badge-trader-1')).toHaveTextContent(
      '受限'
    )
    expect(screen.queryByText('已停止')).toBeNull()
    expect(screen.getByRole('button', { name: '查看配置' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: '编辑' })).toBeNull()

    const stopBtn = screen.getByRole('button', { name: '停止' })
    expect(screen.queryByRole('button', { name: '启动' })).toBeNull()
    fireEvent.click(stopBtn)
    expect(onToggleTrader).toHaveBeenCalledWith('trader-1', true)
  })
})

describe('TradersList shadcn and non-hover accessibility', () => {
  it('renders trader rows without pixel avatars and with working start and delete labels', () => {
    const onToggleTrader = vi.fn()
    const { container } = render(
      <TradersList
        traders={[stoppedTrader]}
        isLoading={false}
        allExchanges={[]}
        configuredModelsCount={1}
        configuredExchangesCount={1}
        status="No trader is running"
        visibleTraderAddresses={new Set()}
        copiedId={null}
        togglingTraderIds={new Set()}
        language="en"
        onNavigate={noop}
        onEditTrader={noop}
        onToggleTrader={onToggleTrader}
        onDeleteTrader={noop}
        onToggleTraderAddress={noop}
        onCopyAddress={noop}
      />
    )
    expect(
      container.querySelectorAll('svg[style*="pixelated"]')
    ).toHaveLength(0)
    expect(screen.getByText('demo')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Start' }))
    expect(onToggleTrader).toHaveBeenCalledWith('trader-1', false)
    const iconButtons = screen
      .getAllByRole('button')
      .filter((b) => !b.textContent?.trim())
    expect(iconButtons.length).toBeGreaterThan(0)
    for (const b of iconButtons) {
      expect(b.getAttribute('aria-label')).toBeTruthy()
      expect(b.getAttribute('title')).toBeTruthy()
    }
    expect(container.querySelector('.opacity-0')).toBeNull()
  })

  it('renders semantic skeleton without legacy skeleton class', () => {
    const { container } = render(
      <TradersList
        traders={[]}
        isLoading={true}
        allExchanges={[]}
        configuredModelsCount={1}
        configuredExchangesCount={1}
        status="Loading"
        visibleTraderAddresses={new Set()}
        copiedId={null}
        togglingTraderIds={new Set()}
        language="en"
        onNavigate={noop}
        onEditTrader={noop}
        onToggleTrader={noop}
        onDeleteTrader={noop}
        onToggleTraderAddress={noop}
        onCopyAddress={noop}
      />
    )
    expect(container.querySelector('.skeleton')).toBeNull()
    expect(container.querySelector('.animate-pulse')).not.toBeNull()
  })
})
