import './test-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import {
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from './resizable'

afterEach(cleanup)

describe('Resizable', () => {
  it('renders panels and exposes a keyboard-focusable separator handle', () => {
    render(
      <ResizablePanelGroup direction="horizontal">
        <ResizablePanel defaultSize={70}>
          <div>工作台主区</div>
        </ResizablePanel>
        <ResizableHandle withHandle aria-label="调整助手面板宽度" />
        <ResizablePanel defaultSize={30}>
          <div>NOFXi 面板</div>
        </ResizablePanel>
      </ResizablePanelGroup>
    )

    expect(screen.getByText('工作台主区')).toBeInTheDocument()
    expect(screen.getByText('NOFXi 面板')).toBeInTheDocument()

    const handle = screen.getByRole('separator', {
      name: '调整助手面板宽度',
    })
    expect(handle).toHaveAttribute('tabindex', '0')
    handle.focus()
    expect(handle).toHaveFocus()
  })

  it('changes panel layout via keyboard ArrowRight on the separator', () => {
    const onLayout = vi.fn()
    render(
      <ResizablePanelGroup direction="horizontal" onLayout={onLayout}>
        <ResizablePanel defaultSize={50}>左侧主区</ResizablePanel>
        <ResizableHandle aria-label="分隔条" />
        <ResizablePanel defaultSize={50}>右侧助手</ResizablePanel>
      </ResizablePanelGroup>
    )

    onLayout.mockClear()
    const handle = screen.getByRole('separator', { name: '分隔条' })
    fireEvent.keyDown(handle, { key: 'ArrowRight' })

    expect(onLayout).toHaveBeenCalled()
    const lastLayout = onLayout.mock.lastCall?.[0] as number[]
    expect(lastLayout[0]).toBeGreaterThan(50)
    expect(lastLayout[0] + lastLayout[1]).toBeCloseTo(100)
  })
})
