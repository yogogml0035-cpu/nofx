import './test-dom'
import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from './collapsible'

afterEach(cleanup)

describe('Collapsible', () => {
  it('toggles content visibility and aria-expanded from trigger', () => {
    render(
      <Collapsible>
        <CollapsibleTrigger>查看工具取证</CollapsibleTrigger>
        <CollapsibleContent>已读取交易员仓位快照</CollapsibleContent>
      </Collapsible>
    )

    const trigger = screen.getByRole('button', { name: '查看工具取证' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('已读取交易员仓位快照')).not.toBeInTheDocument()

    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('已读取交易员仓位快照')).toBeInTheDocument()

    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('已读取交易员仓位快照')).not.toBeInTheDocument()
  })

  it('does not expand when trigger is disabled', () => {
    render(
      <Collapsible>
        <CollapsibleTrigger disabled>错误详情</CollapsibleTrigger>
        <CollapsibleContent>MODEL_REQUEST_REJECTED</CollapsibleContent>
      </Collapsible>
    )

    const trigger = screen.getByRole('button', { name: '错误详情' })
    expect(trigger).toBeDisabled()
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('MODEL_REQUEST_REJECTED')).not.toBeInTheDocument()
  })
})
