import '../ui/test-dom'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { METRIC_DEFINITIONS, MetricLabel, MetricTooltip } from './MetricTooltip'

describe('MetricTooltip non-hover access', () => {
  it('reveals formula and description on keyboard focus without mouse hover, and closes on Escape keeping focus on trigger', async () => {
    const metric = METRIC_DEFINITIONS.sharpe_ratio
    render(<MetricTooltip metricKey="sharpe_ratio" language="en" />)

    const trigger = screen.getByRole('button', {
      name: 'Info about Sharpe Ratio',
    })
    expect(screen.queryByText(metric.descriptionEn)).toBeNull()

    act(() => {
      trigger.focus()
    })
    fireEvent.focusIn(trigger)

    const popup = await screen.findByRole('dialog', {
      name: 'Sharpe Ratio',
    })
    expect(popup).toHaveTextContent(metric.descriptionEn)
    expect(popup).toHaveTextContent('Formula')
    expect(popup.querySelector('.formula-container')?.innerHTML).toBeTruthy()
    expect(trigger).toHaveFocus()

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(trigger).toHaveFocus()
  })

  it('opens on touch tap sequence (pointerdown + focus + click) without hover, uses localized Chinese labels, and closes on second tap', async () => {
    const metric = METRIC_DEFINITIONS.max_drawdown
    render(<MetricTooltip metricKey="max_drawdown" language="zh" />)

    const trigger = screen.getByRole('button', { name: '最大回撤说明' })
    expect(screen.queryByText(metric.descriptionZh)).toBeNull()

    const tap = () => {
      fireEvent.pointerDown(trigger, { pointerType: 'touch', button: 0 })
      fireEvent.focusIn(trigger)
      fireEvent.pointerUp(trigger, { pointerType: 'touch', button: 0 })
      fireEvent.click(trigger)
    }

    tap()
    const popup = await screen.findByRole('dialog', { name: '最大回撤' })
    expect(popup).toHaveTextContent(metric.descriptionZh)
    expect(popup).toHaveTextContent('计算公式')

    tap()
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
  })

  it('renders nothing for unknown metric keys and keeps MetricLabel inline composition', () => {
    const { container } = render(
      <MetricTooltip metricKey="nonexistent_metric" language="en" />
    )
    expect(container).toBeEmptyDOMElement()

    render(<MetricLabel metricKey="win_rate" language="zh" />)
    expect(screen.getByText('胜率')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '胜率说明' })).toBeInTheDocument()
  })
})
