import './test-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { Tabs, TabsContent, TabsList, TabsTrigger } from './tabs'

afterEach(cleanup)

function renderTabs(onValueChange = vi.fn()) {
  render(
    <Tabs defaultValue="overview" onValueChange={onValueChange}>
      <TabsList aria-label="交易员视图">
        <TabsTrigger value="overview">总览</TabsTrigger>
        <TabsTrigger value="positions">持仓</TabsTrigger>
        <TabsTrigger value="history" disabled>
          历史不可用
        </TabsTrigger>
      </TabsList>
      <TabsContent value="overview">区间净值概览</TabsContent>
      <TabsContent value="positions">当前持仓列表</TabsContent>
      <TabsContent value="history">历史决策记录</TabsContent>
    </Tabs>
  )
  return onValueChange
}

describe('Tabs', () => {
  it('renders tablist and switches panels on click', () => {
    const onValueChange = renderTabs()
    expect(screen.getByRole('tablist')).toBeInTheDocument()

    const overview = screen.getByRole('tab', { name: '总览' })
    const positions = screen.getByRole('tab', { name: '持仓' })
    expect(overview).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel')).toHaveTextContent('区间净值概览')

    fireEvent.click(positions)
    expect(onValueChange).toHaveBeenCalledWith('positions')
    expect(positions).toHaveAttribute('aria-selected', 'true')
    expect(overview).toHaveAttribute('aria-selected', 'false')
    expect(screen.getByRole('tabpanel')).toHaveTextContent('当前持仓列表')
  })

  it('keeps disabled tab unselected on click and skips it during ArrowRight navigation', async () => {
    const onValueChange = renderTabs()
    const disabledTab = screen.getByRole('tab', { name: '历史不可用' })
    expect(disabledTab).toBeDisabled()
    fireEvent.click(disabledTab)
    expect(onValueChange).not.toHaveBeenCalledWith('history')

    const overview = screen.getByRole('tab', { name: '总览' })
    fireEvent.click(screen.getByRole('tab', { name: '持仓' }))
    onValueChange.mockClear()
    act(() => overview.focus())
    fireEvent.keyDown(overview, { key: 'ArrowRight' })
    const positions = screen.getByRole('tab', { name: '持仓' })
    await waitFor(() => expect(positions).toHaveFocus())
    expect(disabledTab).toHaveAttribute('aria-selected', 'false')
  })
})
