import React from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { SWRConfig } from 'swr'
import { ComparisonChart } from './ComparisonChart'
import { WorkspaceOverviewView } from '../workspace/WorkspaceOverviewView'
import { WorkspaceOverviewStrip } from '../workspace/WorkspaceOverviewStrip'
import { api } from '../../lib/api'
import { getTraderColor } from '../../utils/traderColors'
import type {
  WorkspaceEquityHistoryBatchResponse,
  WorkspaceSummary,
  WorkspaceTraderContributionSeries,
} from '../../types'

const h = vi.hoisted(() => ({
  language: 'zh' as 'zh' | 'en',
  lastChartData: [] as Array<Record<string, unknown>>,
  lastYAxisDomain: undefined as unknown,
  lastLines: [] as Array<{
    dataKey: string
    stroke: string
    name: string
    connectNulls: boolean
  }>,
  lastTooltipContent: null as
    | ((props: {
        active?: boolean
        payload?: Array<{ payload: Record<string, unknown> }>
      }) => React.ReactNode)
    | null,
  hoverTimestamp: undefined as string | undefined,
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language, setLanguage: vi.fn() }),
}))

vi.mock('../../lib/api', () => ({
  api: {
    getWorkspaceEquityHistoryBatch: vi.fn(),
  },
}))

vi.mock('recharts', () => ({
  ResponsiveContainer: ({ children }: { children: React.ReactNode }) => (
    <div data-testid="mock-responsive-container">{children}</div>
  ),
  ComposedChart: ({
    data,
    children,
  }: {
    data: Array<Record<string, unknown>>
    children: React.ReactNode
  }) => {
    h.lastChartData = data
    h.lastLines = []
    h.lastYAxisDomain = undefined
    h.lastTooltipContent = null
    return (
      <div
        data-testid="mock-composed-chart"
        data-point-count={String(data.length)}
      >
        {children}
      </div>
    )
  },
  CartesianGrid: () => null,
  ReferenceLine: () => null,
  XAxis: () => null,
  YAxis: ({ domain }: { domain?: unknown }) => {
    h.lastYAxisDomain = domain
    return (
      <div
        data-testid="mock-y-axis"
        data-domain={JSON.stringify(domain ?? 'auto')}
      />
    )
  },
  Tooltip: ({
    content,
  }: {
    content: (props: {
      active?: boolean
      payload?: Array<{ payload: Record<string, unknown> }>
    }) => React.ReactNode
  }) => {
    h.lastTooltipContent = content
    const targetRow = h.hoverTimestamp
      ? h.lastChartData.find(
          (row) =>
            Date.parse(String(row.timestamp)) === Date.parse(h.hoverTimestamp!)
        )
      : h.lastChartData[h.lastChartData.length - 1]
    if (!targetRow) return null
    return (
      <div data-testid="mock-tooltip">
        {content({ active: true, payload: [{ payload: targetRow }] })}
      </div>
    )
  },
  Line: (props: {
    dataKey: string
    stroke: string
    name: string
    connectNulls?: boolean
    data?: Array<{ ts: number; timestamp: string; value: number }>
  }) => {
    h.lastLines.push({
      dataKey: props.dataKey,
      stroke: props.stroke,
      name: props.name,
      connectNulls: Boolean(props.connectNulls),
    })
    return (
      <div
        data-testid="mock-chart-line"
        data-key={props.name + ':' + (props.data?.length ?? 0)}
        data-name={props.name}
        data-stroke={props.stroke}
        data-connect-nulls={String(Boolean(props.connectNulls))}
        data-point-count={String(props.data?.length ?? 0)}
      />
    )
  },
}))

function makeSeries(
  traderId: string,
  traderName: string,
  points: Array<{ timestamp: string; net: string }>,
  overrides: Partial<WorkspaceTraderContributionSeries> = {}
): WorkspaceTraderContributionSeries {
  return {
    trader_id: traderId,
    trader_name: traderName,
    exchange_id: 'ex-1',
    exchange_name: 'Gate（sub）',
    shared_account: true,
    complete: true,
    amount_known: points.length > 0,
    state: points.length > 0 ? 'known' : 'no_data',
    net: points.length > 0 ? points[points.length - 1].net : null,
    known_subtotal: points.length > 0 ? points[points.length - 1].net : '0',
    start: points.length > 0 ? points[0].timestamp : null,
    end: points.length > 0 ? points[points.length - 1].timestamp : null,
    gaps: [],
    segments:
      points.length > 0
        ? [
            {
              start: points[0].timestamp,
              end: points[points.length - 1].timestamp,
              account_key: 'acct-a',
              exchange_id: 'ex-1',
              exchange_name: 'Gate（sub）',
              shared_account: true,
              complete: true,
              amount_known: true,
              state: 'known',
              net: points[points.length - 1].net,
              known_subtotal: points[points.length - 1].net,
              gaps: [],
              points,
            },
          ]
        : [],
    ...overrides,
  }
}

function makeBatch(
  seriesList: WorkspaceTraderContributionSeries[],
  overrides: Partial<WorkspaceEquityHistoryBatchResponse> = {}
): WorkspaceEquityHistoryBatchResponse {
  const traders: Record<string, WorkspaceTraderContributionSeries> = {}
  for (const s of seriesList) traders[s.trader_id] = s
  return {
    from: '2026-12-22T00:00:00Z',
    to: '2026-12-29T00:00:00Z',
    hours: 168,
    revision: 11,
    count: seriesList.length,
    complete: true,
    known_subtotal: '0',
    pending_review: false,
    gaps: [],
    traders,
    ...overrides,
  }
}

function renderChart(ui: React.ReactElement) {
  return render(
    <SWRConfig value={{ provider: () => new Map(), dedupingInterval: 0 }}>
      {ui}
    </SWRConfig>
  )
}

beforeEach(() => {
  vi.clearAllMocks()
  h.language = 'zh'
  h.lastChartData = []
  h.lastLines = []
  h.lastYAxisDomain = undefined
  h.lastTooltipContent = null
  h.hoverTimestamp = undefined
})

describe('ComparisonChart per-trader toggle, all-off, and no-data handling (AC-01, AC-03)', () => {
  it('toggles only target trader across line, tooltip, and Y-axis scaling, and restores from all-off state', async () => {
    const traders = [
      { trader_id: 'tr-alpha', trader_name: 'Alpha' },
      { trader_id: 'tr-bravo', trader_name: 'Bravo' },
    ]
    vi.mocked(api.getWorkspaceEquityHistoryBatch).mockResolvedValue(
      makeBatch([
        makeSeries('tr-alpha', 'Alpha', [
          { timestamp: '2026-12-28T00:00:00Z', net: '0' },
          { timestamp: '2026-12-29T00:00:00Z', net: '100' },
        ]),
        makeSeries('tr-bravo', 'Bravo', [
          { timestamp: '2026-12-28T00:00:00Z', net: '0' },
          { timestamp: '2026-12-29T00:00:00Z', net: '-3.06' },
        ]),
      ])
    )

    renderChart(<ComparisonChart traders={traders} hours={168} />)

    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(2)
    )
    const alphaToggle = screen.getByRole('button', { name: /Alpha/ })
    const bravoToggle = screen.getByRole('button', { name: /Bravo/ })
    expect(alphaToggle).toHaveAttribute('aria-pressed', 'true')
    expect(bravoToggle).toHaveAttribute('aria-pressed', 'true')

    // Hide Alpha only -> line, tooltip, and Y-axis domain shrink to Bravo (-3.06..0)
    fireEvent.click(alphaToggle)
    expect(alphaToggle).toHaveAttribute('aria-pressed', 'false')
    expect(bravoToggle).toHaveAttribute('aria-pressed', 'true')

    const linesAfterHide = screen.getAllByTestId('mock-chart-line')
    expect(linesAfterHide).toHaveLength(1)
    expect(linesAfterHide[0]).toHaveAttribute('data-name', 'Bravo')

    const tooltipAfterHide = screen.getByTestId('mock-tooltip')
    expect(tooltipAfterHide).toHaveTextContent('Bravo')
    expect(tooltipAfterHide).not.toHaveTextContent('Alpha')

    const domainAfterHide = h.lastYAxisDomain as [number, number]
    expect(domainAfterHide[1]).toBeLessThan(10)
    expect(domainAfterHide[0]).toBeLessThanOrEqual(-3.06)

    // Hide Bravo -> all curves hidden -> restore entry shown
    fireEvent.click(bravoToggle)
    expect(screen.queryAllByTestId('mock-chart-line')).toHaveLength(0)
    const restoreBtn = screen.getByRole('button', { name: /恢复全显/ })
    expect(restoreBtn).toBeInTheDocument()

    // Click restore all -> both visible again
    fireEvent.click(restoreBtn)
    expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(2)
    expect(alphaToggle).toHaveAttribute('aria-pressed', 'true')
    expect(bravoToggle).toHaveAttribute('aria-pressed', 'true')
  })

  it('preserves hidden set when switching time range, resets on remount, and labels no-data traders with reason instead of hidden', async () => {
    const traders = [
      { trader_id: 'tr-alpha', trader_name: 'Alpha' },
      { trader_id: 'tr-bravo', trader_name: 'Bravo' },
      { trader_id: 'tr-empty', trader_name: 'EmptyBot' },
    ]
    vi.mocked(api.getWorkspaceEquityHistoryBatch).mockResolvedValue(
      makeBatch([
        makeSeries('tr-alpha', 'Alpha', [
          { timestamp: '2026-12-28T00:00:00Z', net: '5.88' },
        ]),
        makeSeries('tr-bravo', 'Bravo', [
          { timestamp: '2026-12-28T00:00:00Z', net: '-3.06' },
        ]),
        makeSeries('tr-empty', 'EmptyBot', [], {
          amount_known: false,
          state: 'unknown',
          gaps: [
            { code: 'no_fills', evidence_id: 'e-1', message: '无成交记录' },
          ],
        }),
      ])
    )

    const { unmount } = renderChart(<ComparisonChart traders={traders} />)
    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(2)
    )

    // EmptyBot shows reason and is NOT a hidden toggle pretending to be hidden
    const emptyItem = screen.getByTestId('chart-legend-nodata-tr-empty')
    expect(emptyItem).toHaveTextContent('EmptyBot')
    expect(emptyItem).toHaveTextContent('无成交记录')
    expect(emptyItem).not.toHaveAttribute('aria-pressed', 'false')

    // Hide Alpha, then switch range to 30d -> Alpha stays hidden
    fireEvent.click(screen.getByRole('button', { name: /Alpha/ }))
    expect(screen.getByRole('button', { name: /Alpha/ })).toHaveAttribute(
      'aria-pressed',
      'false'
    )

    fireEvent.click(screen.getByRole('button', { name: '30天' }))
    await waitFor(() =>
      expect(api.getWorkspaceEquityHistoryBatch).toHaveBeenLastCalledWith(
        ['tr-alpha', 'tr-bravo', 'tr-empty'],
        720,
        undefined,
        undefined
      )
    )
    expect(screen.getByRole('button', { name: /Alpha/ })).toHaveAttribute(
      'aria-pressed',
      'false'
    )
    expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(1)

    // Unmount and remount -> all visible again
    unmount()
    renderChart(<ComparisonChart traders={traders} />)
    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(2)
    )
    expect(screen.getByRole('button', { name: /Alpha/ })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
  })
})

describe('ComparisonChart compact picker, search, multi-select, and reorder stability (AC-02)', () => {
  it('shows compact 3/12 trigger, supports search, multi-select, show-all, and keeps identity-bound colors/selection after reorder', async () => {
    const traders = Array.from({ length: 12 }, (_, idx) => ({
      trader_id: `tr-${String(idx + 1).padStart(2, '0')}`,
      trader_name: `Trader-${String(idx + 1).padStart(2, '0')}`,
    }))
    const batch = makeBatch(
      traders.map((tr, idx) =>
        makeSeries(tr.trader_id, tr.trader_name, [
          { timestamp: '2026-12-28T00:00:00Z', net: String(idx + 1) },
        ])
      )
    )
    vi.mocked(api.getWorkspaceEquityHistoryBatch).mockResolvedValue(batch)

    const sharedCache = new Map()
    const { rerender } = render(
      <SWRConfig value={{ provider: () => sharedCache, dedupingInterval: 0 }}>
        <ComparisonChart traders={traders} />
      </SWRConfig>
    )
    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(12)
    )

    // Opens compact picker showing 12/12
    const trigger = screen.getByTestId('chart-legend-picker-trigger')
    expect(trigger).toHaveTextContent('12/12')
    fireEvent.click(trigger)

    const popover = screen.getByTestId('chart-legend-picker-popover')
    // Hide all, then select exactly 3 traders via search + checkboxes
    fireEvent.click(within(popover).getByRole('button', { name: /全部隐藏/ }))
    expect(trigger).toHaveTextContent('0/12')

    const search = within(popover).getByPlaceholderText(/搜索/)
    fireEvent.change(search, { target: { value: 'tr-02' } })
    fireEvent.click(
      within(popover).getByRole('checkbox', { name: /Trader-02/ })
    )

    fireEvent.change(search, { target: { value: 'Trader-07' } })
    fireEvent.click(
      within(popover).getByRole('checkbox', { name: /Trader-07/ })
    )

    fireEvent.change(search, { target: { value: 'Trader-11' } })
    fireEvent.click(
      within(popover).getByRole('checkbox', { name: /Trader-11/ })
    )

    expect(trigger).toHaveTextContent('3/12')
    expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(3)

    const expectedColors = {
      'Trader-02': getTraderColor(traders, 'tr-02'),
      'Trader-07': getTraderColor(traders, 'tr-07'),
      'Trader-11': getTraderColor(traders, 'tr-11'),
    }

    // Reverse trader order (simulating start/stop reorder)
    const reversed = [...traders].reverse()
    rerender(
      <SWRConfig value={{ provider: () => sharedCache, dedupingInterval: 0 }}>
        <ComparisonChart traders={reversed} />
      </SWRConfig>
    )

    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(3)
    )
    expect(trigger).toHaveTextContent('3/12')
    for (const line of screen.getAllByTestId('mock-chart-line')) {
      const name = line.getAttribute('data-name') as keyof typeof expectedColors
      expect(line.getAttribute('data-stroke')).toBe(expectedColors[name])
    }

    // Restore all from picker
    fireEvent.change(search, { target: { value: '' } })
    fireEvent.click(within(popover).getByRole('button', { name: /恢复全显/ }))
    expect(trigger).toHaveTextContent('12/12')
    expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(12)
  })
})

describe('ComparisonChart segments, extremes, return condition, cutoff sync, and removed legacy blocks (AC-04..07, AC-13)', () => {
  it('preserves first/last and peaks/troughs, displays actual start/end, splits gaps with connectNulls=false without zero-fill', async () => {
    const traders = [
      { trader_id: 'tr-1', trader_name: 'Alpha' },
      { trader_id: 'tr-2', trader_name: 'Bravo' },
    ]
    const alphaSeries: WorkspaceTraderContributionSeries = {
      trader_id: 'tr-1',
      trader_name: 'Alpha',
      exchange_id: 'ex-1',
      exchange_name: 'Gate（sub）',
      shared_account: true,
      complete: false,
      amount_known: true,
      state: 'known',
      net: '-3.06',
      known_subtotal: '-3.06',
      return: undefined,
      start: '2026-12-01T00:00:00Z',
      end: '2026-12-29T12:00:00Z',
      gaps: [
        { code: 'account_switch', evidence_id: 'g-1', message: '账户切换' },
      ],
      segments: [
        {
          start: '2026-12-01T00:00:00Z',
          end: '2026-12-10T00:00:00Z',
          account_key: 'acct-a',
          exchange_name: 'Gate A',
          shared_account: true,
          complete: true,
          amount_known: true,
          state: 'known',
          net: '12.50',
          known_subtotal: '12.50',
          gaps: [],
          points: [
            { timestamp: '2026-12-01T00:00:00Z', net: '0' },
            { timestamp: '2026-12-05T00:00:00Z', net: '18.75' },
            { timestamp: '2026-12-10T00:00:00Z', net: '-9.40' },
          ],
        },
        {
          start: '2026-12-20T00:00:00Z',
          end: '2026-12-29T12:00:00Z',
          account_key: 'acct-b',
          exchange_name: 'Gate B',
          shared_account: false,
          complete: true,
          amount_known: true,
          state: 'known',
          net: '-3.06',
          known_subtotal: '-3.06',
          gaps: [],
          points: [
            { timestamp: '2026-12-20T00:00:00Z', net: '-1.00' },
            { timestamp: '2026-12-29T12:00:00Z', net: '-3.06' },
          ],
        },
      ],
    }
    const bravoSeries = makeSeries(
      'tr-2',
      'Bravo',
      [
        { timestamp: '2026-12-01T00:00:00Z', net: '2.00' },
        { timestamp: '2026-12-29T12:00:00Z', net: '5.88' },
      ],
      { return: 0.0588 }
    )
    vi.mocked(api.getWorkspaceEquityHistoryBatch).mockResolvedValue(
      makeBatch([alphaSeries, bravoSeries], {
        revision: 21,
        to: '2026-12-29T12:00:00Z',
      })
    )

    h.hoverTimestamp = '2026-12-05T00:00:00Z'
    renderChart(
      <ComparisonChart
        traders={traders}
        hours={720}
        summaryRevision={21}
        summaryTo="2026-12-29T12:00:00Z"
      />
    )

    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(3)
    )

    // Passed exact cutoff/revision from summary
    expect(api.getWorkspaceEquityHistoryBatch).toHaveBeenCalledWith(
      ['tr-1', 'tr-2'],
      720,
      '2026-12-29T12:00:00Z',
      21
    )

    // Segment lines stay split with connectNulls=false and each segment owns its own unpadded points array
    const lines = screen.getAllByTestId('mock-chart-line')
    for (const line of lines) {
      expect(line).toHaveAttribute('data-connect-nulls', 'false')
    }
    expect(lines.map((l) => l.getAttribute('data-point-count'))).toEqual([
      '3',
      '2',
      '2',
    ])

    // Extremes & endpoints preserved verbatim
    const values = h.lastChartData.flatMap((row) =>
      Object.entries(row)
        .filter(([k]) => k.includes('__segment_'))
        .map(([, v]) => Number(v))
    )
    expect(values).toContain(18.75)
    expect(values).toContain(-9.4)
    expect(values).toContain(-3.06)
    expect(values).toContain(5.88)

    // At 2026-12-05, Bravo has no sample and must NOT be zero-filled in tooltip
    const tooltip = screen.getByTestId('mock-tooltip')
    expect(tooltip).toHaveTextContent('Alpha')
    expect(tooltip).toHaveTextContent('+18.75')
    expect(tooltip).not.toHaveTextContent('Bravo')

    // Actual range displayed
    const rangeMeta = screen.getByTestId('chart-actual-range')
    expect(rangeMeta).toHaveTextContent('2026/12/01')
    expect(rangeMeta).toHaveTextContent('2026/12/29')

    // Return % shown ONLY for Bravo (independent principal reliable), omitted for Alpha
    expect(screen.getByRole('button', { name: /Alpha/ })).not.toHaveTextContent(
      '%'
    )
    expect(screen.getByRole('button', { name: /Alpha/ })).toHaveTextContent(
      '-3.06 USDT'
    )
    expect(screen.getByRole('button', { name: /Bravo/ })).toHaveTextContent(
      '5.88%'
    )

    // Legacy 4 blocks, top-3 podium, duplicate legend are absent
    expect(
      screen.queryByText(/领先者|领先收益|当前差距|数据点数|前三名/)
    ).toBeNull()
    expect(screen.queryByTestId('chart-legend-bottom')).toBeNull()
  })

  it('keeps overview cards, table, and top-strip capsule identical at -3.06 when hiding curves and never truncates 501-point extremes (AC-01, AC-04, AC-06)', async () => {
    const points501 = Array.from({ length: 501 }, (_, idx) => {
      const ts = new Date(
        Date.UTC(2026, 11, 1, 0, 0, 0) + idx * 3600_000
      ).toISOString()
      const net =
        idx === 0
          ? '0'
          : idx === 17
            ? '42.50'
            : idx === 250
              ? '-19.25'
              : idx === 500
                ? '5.88'
                : String(((idx % 5) - 2) * 0.5)
      return { timestamp: ts, net }
    })
    const summary: WorkspaceSummary = {
      from: '2026-12-01T00:00:00Z',
      to: '2026-12-29T12:00:00Z',
      hours: 168,
      revision: 33,
      account_coverage: {
        covered: 1,
        total: 1,
        account_count: 1,
        coverage: '1/1',
        cold_start_fallback: false,
        unverified: 0,
      },
      trader_contribution: {
        present: true,
        complete: true,
        amount_known: true,
        state: 'known',
        net: '2.82',
        known_subtotal: '2.82',
        gaps: [],
      },
      known_unattributed: {
        present: false,
        complete: true,
        amount_known: true,
        state: 'known_zero',
        net: '0',
        known_subtotal: '0',
        gaps: [],
      },
      manual_only: {
        present: false,
        complete: true,
        amount_known: true,
        state: 'known_zero',
        net: '0',
        known_subtotal: '0',
        gaps: [],
      },
      manual_independent: {
        present: false,
        complete: true,
        amount_known: true,
        state: 'known_zero',
        net: '0',
        known_subtotal: '0',
        gaps: [],
      },
      completeness: {
        complete: true,
        known_subtotal: '2.82',
        pending_review: false,
        gaps: [],
      },
      conservation: [],
      traders: [
        {
          trader_id: 'tr-alpha',
          trader_name: 'Alpha',
          is_running: true,
          runtime_status: 'running',
          ai_model: 'deepseek',
          exchange_id: 'ex-shared',
          exchange_name: 'Gate（sub）',
          shared_account: true,
          strategy_id: 's-1',
          strategy_name: 'Momentum',
          present: true,
          amount_known: true,
          state: 'known',
          net: '5.88',
          known_subtotal: '5.88',
          complete: true,
          pending_review: false,
          gaps: [],
          total_equity: 1000,
          position_count: 0,
          margin_used_pct: 5,
          safe_mode: false,
          protection_monitor_state: 'running',
          open_blocked: false,
          snapshot_available: true,
          last_updated_at: null,
        },
        {
          trader_id: 'tr-bravo',
          trader_name: 'Bravo',
          is_running: false,
          runtime_status: 'stopped',
          ai_model: 'deepseek',
          exchange_id: 'ex-shared',
          exchange_name: 'Gate（sub）',
          shared_account: true,
          strategy_id: 's-2',
          strategy_name: 'Grid',
          present: true,
          amount_known: true,
          state: 'known',
          net: '-3.06',
          known_subtotal: '-3.06',
          complete: true,
          pending_review: false,
          gaps: [],
          total_equity: 1000,
          position_count: 0,
          margin_used_pct: 5,
          safe_mode: false,
          protection_monitor_state: 'stopped',
          open_blocked: false,
          snapshot_available: true,
          last_updated_at: null,
        },
      ],
      total_equity: 1000,
      total_pnl: 2.82,
      equity_available: true,
      account_count: 1,
      running_count: 1,
      total_positions: 0,
      managed_position_count: 0,
      manual_position_count: 0,
      pending_position_count: 0,
      alert_count: 0,
      positions: [],
    }
    vi.mocked(api.getWorkspaceEquityHistoryBatch).mockResolvedValue(
      makeBatch(
        [
          makeSeries('tr-alpha', 'Alpha', points501),
          makeSeries('tr-bravo', 'Bravo', [
            { timestamp: points501[0].timestamp, net: '0' },
            { timestamp: points501[500].timestamp, net: '-3.06' },
          ]),
        ],
        { revision: 33, to: '2026-12-29T12:00:00Z' }
      )
    )

    renderChart(
      <>
        <WorkspaceOverviewStrip
          traders={summary.traders}
          runningCount={1}
          viewMode="overview"
          copilotOpen={false}
          language="zh"
          onSelectOverview={vi.fn()}
          onSelectTrader={vi.fn()}
          onQuickCreateTrader={vi.fn()}
          onToggleCopilot={vi.fn()}
        />
        <WorkspaceOverviewView
          summary={summary}
          language="zh"
          onSelectTrader={vi.fn()}
        />
      </>
    )

    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(2)
    )

    // 501-point series keeps first, last, peak (42.50), trough (-19.25)
    const alphaVals = h.lastChartData
      .map((row) => row['tr-alpha__segment_0'])
      .filter((v): v is number => typeof v === 'number')
    expect(alphaVals).toHaveLength(501)
    expect(alphaVals[0]).toBe(0)
    expect(alphaVals).toContain(42.5)
    expect(alphaVals).toContain(-19.25)
    expect(alphaVals[alphaVals.length - 1]).toBe(5.88)

    // Same cutoff (-3.06) across strip capsule, chart legend, and overview table
    const bravoCapsule = screen
      .getAllByTestId('workspace-trader-capsule')
      .find((el) => el.textContent?.includes('Bravo'))!
    expect(within(bravoCapsule).getByTestId('capsule-net')).toHaveTextContent(
      '-3.06'
    )
    const table = screen.getByTestId('overview-traders-table')
    expect(table).toHaveTextContent('-3.06 USDT')
    const pnlCard = screen
      .getByText('区间交易员净盈亏')
      .closest('.nofx-workspace-card')!
    expect(pnlCard).toHaveTextContent('+2.82')

    // Hide Bravo -> card total (+2.82), table (-3.06), and capsule (-3.06) stay identical
    fireEvent.click(screen.getByRole('button', { name: /Bravo.*-3\.06 USDT/ }))
    expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(1)
    expect(pnlCard).toHaveTextContent('+2.82')
    expect(table).toHaveTextContent('-3.06 USDT')
    expect(within(bravoCapsule).getByTestId('capsule-net')).toHaveTextContent(
      '-3.06'
    )
  })
})

describe('ComparisonChart net tone colors and gap pluralization', () => {
  it('colors missing or non-finite net neutral muted in both non-compact pills and compact popover', async () => {
    h.language = 'en'
    const pillTraders = [
      { trader_id: 'tr-pos', trader_name: 'PosBot' },
      { trader_id: 'tr-zero', trader_name: 'ZeroBot' },
      { trader_id: 'tr-neg', trader_name: 'NegBot' },
      { trader_id: 'tr-null', trader_name: 'NullBot' },
      { trader_id: 'tr-nan', trader_name: 'NanBot' },
    ]
    const makeNeutralSeries = (
      id: string,
      name: string,
      net: string | null | undefined,
      gapCount: number
    ) =>
      makeSeries(id, name, [{ timestamp: '2026-12-28T00:00:00Z', net: '0' }], {
        net: net as string | null,
        gaps: Array.from({ length: gapCount }, (_, idx) => ({
          code: `gap_${idx}`,
          evidence_id: `ev-${id}-${idx}`,
          message: `Gap ${idx}`,
        })),
      })

    vi.mocked(api.getWorkspaceEquityHistoryBatch).mockResolvedValueOnce(
      makeBatch([
        makeNeutralSeries('tr-pos', 'PosBot', '5.88', 1),
        makeNeutralSeries('tr-zero', 'ZeroBot', '0', 2),
        makeNeutralSeries('tr-neg', 'NegBot', '-3.06', 0),
        makeNeutralSeries('tr-null', 'NullBot', null, 0),
        makeNeutralSeries('tr-nan', 'NanBot', 'NaN', 0),
      ])
    )

    const { unmount } = renderChart(<ComparisonChart traders={pillTraders} />)
    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(5)
    )

    const posBtn = screen.getByRole('button', { name: /PosBot/ })
    const zeroBtn = screen.getByRole('button', { name: /ZeroBot/ })
    const negBtn = screen.getByRole('button', { name: /NegBot/ })
    const nullBtn = screen.getByRole('button', { name: /NullBot/ })
    const nanBtn = screen.getByRole('button', { name: /NanBot/ })

    expect(within(posBtn).getByText('+5.88 USDT')).toHaveStyle({
      color: '#2E8B57',
    })
    expect(within(zeroBtn).getByText('+0.00 USDT')).toHaveStyle({
      color: '#2E8B57',
    })
    expect(within(negBtn).getByText('-3.06 USDT')).toHaveStyle({
      color: '#D6433A',
    })
    expect(within(nullBtn).getByText('Unknown')).toHaveStyle({
      color: '#707e92',
    })
    expect(within(nanBtn).getByText('Unknown')).toHaveStyle({
      color: '#707e92',
    })
    expect(posBtn).toHaveTextContent('1 gap')
    expect(posBtn).not.toHaveTextContent('1 gaps')
    expect(zeroBtn).toHaveTextContent('2 gaps')

    unmount()

    const compactTraders = Array.from({ length: 7 }, (_, idx) => ({
      trader_id: `tr-c-${idx}`,
      trader_name: `Compact-${idx}`,
    }))
    vi.mocked(api.getWorkspaceEquityHistoryBatch).mockResolvedValueOnce(
      makeBatch([
        makeNeutralSeries('tr-c-0', 'Compact-0', '1.25', 0),
        makeNeutralSeries('tr-c-1', 'Compact-1', '-2.50', 0),
        makeNeutralSeries('tr-c-2', 'Compact-2', null, 0),
        makeNeutralSeries('tr-c-3', 'Compact-3', undefined, 0),
        makeNeutralSeries('tr-c-4', 'Compact-4', '   ', 0),
        makeNeutralSeries('tr-c-5', 'Compact-5', 'Infinity', 0),
        makeNeutralSeries('tr-c-6', 'Compact-6', '0', 0),
      ])
    )

    renderChart(<ComparisonChart traders={compactTraders} />)
    await waitFor(() =>
      expect(screen.getAllByTestId('mock-chart-line')).toHaveLength(7)
    )
    fireEvent.click(screen.getByTestId('chart-legend-picker-trigger'))
    const popover = screen.getByTestId('chart-legend-picker-popover')
    expect(within(popover).getByText('+1.25 USDT')).toHaveStyle({
      color: '#2E8B57',
    })
    expect(within(popover).getByText('+0.00 USDT')).toHaveStyle({
      color: '#2E8B57',
    })
    expect(within(popover).getByText('-2.50 USDT')).toHaveStyle({
      color: '#D6433A',
    })
    const unknowns = within(popover).getAllByText('Unknown')
    expect(unknowns).toHaveLength(4)
    for (const el of unknowns) {
      expect(el).toHaveStyle({ color: '#707e92' })
    }
  })
})
