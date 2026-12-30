import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { StrategyVersionHint } from './StrategyVersionHint'
import type { StrategyAffectedTrader } from '../../types'

const pending: StrategyAffectedTrader = {
  id: 'trader-short',
  name: 'Short-term',
  running_version: 1,
  pending: true,
  can_start: true,
  reasons: [],
}

const blocked: StrategyAffectedTrader = {
  id: 'trader-tiny',
  name: 'Tiny',
  running_version: 1,
  pending: true,
  can_start: false,
  reasons: ['Tiny 14K (window 14000, output budget 12000, required 40000)'],
}

const settled: StrategyAffectedTrader = {
  ...pending,
  id: 'trader-settled',
  pending: false,
}

describe('StrategyVersionHint', () => {
  it('tells a runner that it keeps its version until an explicit start', () => {
    render(
      <StrategyVersionHint version={2} affected={[pending]} language="zh" />
    )
    expect(
      screen.getByText(
        '已保存。Short-term 仍按 v1 运行，下次主动启动才使用 v2。'
      )
    ).toBeTruthy()
  })

  it('names the next-start blocker of a trader that cannot adopt the save', () => {
    render(
      <StrategyVersionHint version={2} affected={[blocked]} language="en" />
    )
    expect(
      screen.getByText(
        'Saved. Tiny keeps running v1; the next explicit start would use v2.'
      )
    ).toBeTruthy()
    expect(
      screen.getByText(
        'Tiny cannot start on v2: Tiny 14K (window 14000, output budget 12000, required 40000)'
      )
    ).toBeTruthy()
  })

  it('shows nothing when every bound trader is on the saved version', () => {
    const { container } = render(
      <StrategyVersionHint version={2} affected={[settled]} language="en" />
    )
    expect(container.textContent).toBe('')
  })

  it('renders nothing without affected traders', () => {
    const { container } = render(
      <StrategyVersionHint version={1} affected={[]} language="en" />
    )
    expect(container.textContent).toBe('')
  })
})
