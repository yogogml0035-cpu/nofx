import '@/components/ui/test-dom'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { SWRConfig } from 'swr'
import { ConfirmDialogProvider } from '../components/common/ConfirmDialog'
import { WorkspacePage } from './WorkspacePage'
import { api } from '../lib/api'
import { useAgentChatStore } from '../stores/agentChatStore'
import type {
  AccountInfo,
  ActionProposal,
  DecisionRecord,
  Exchange,
  Position,
  SystemStatus,
  TraderInfo,
  WorkspaceCopilotSlotProps,
  WorkspaceSummary,
} from '../types'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  toastSuccess: vi.fn(),
  toastWarning: vi.fn(),
  toastError: vi.fn(),
  comparisonTraders: [] as Array<{ trader_id: string; trader_name: string }>,
}))

vi.mock('sonner', () => ({
  toast: {
    success: (...args: unknown[]) => h.toastSuccess(...args),
    warning: (...args: unknown[]) => h.toastWarning(...args),
    error: (...args: unknown[]) => h.toastError(...args),
    info: vi.fn(),
  },
}))

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    user: { id: 'u-1', email: 'trader@example.com' },
    token: 'jwt-token',
    isLoading: false,
    logout: vi.fn(),
  }),
}))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language, setLanguage: vi.fn() }),
}))

vi.mock('../lib/api', () => ({
  api: {
    getWorkspaceSummary: vi.fn(),
    getWorkspaceRecovery: vi.fn(),
    resolveWorkspaceRecoveryConflict: vi.fn(),
    getTraders: vi.fn(),
    getExchangeConfigs: vi.fn(),
    getModelConfigs: vi.fn(),
    getStatus: vi.fn(),
    getAccount: vi.fn(),
    getPositions: vi.fn(),
    getStartContext: vi.fn(),
    getStopContext: vi.fn(),
    getStopOperation: vi.fn(),
    getLatestDecisions: vi.fn(),
    startTrader: vi.fn(),
    stopTrader: vi.fn(),
    closePosition: vi.fn(),
    updatePositionManagement: vi.fn(),
    getTraderConfig: vi.fn(),
    createTrader: vi.fn(),
    updateTrader: vi.fn(),
    createAgentTask: vi.fn(),
    getAgentSession: vi.fn().mockResolvedValue({
      session_version: 0,
      channel: 'web',
      tasks: [],
    }),
    subscribeAgentTaskEvents: vi.fn(),
    getAgentTaskEvents: vi.fn(),
    cancelAgentTask: vi.fn(),
    confirmAgentProposal: vi.fn(),
    cancelAgentProposal: vi.fn(),
    clearAgentSession: vi.fn(),
  },
}))

vi.mock('../components/charts/ChartTabs', () => ({
  ChartTabs: ({
    traderId,
    selectedSymbol,
    onSymbolChange,
  }: {
    traderId: string
    selectedSymbol?: string
    onSymbolChange?: (symbol: string) => void
  }) => (
    <div data-testid="chart-tabs">
      <span>chart:{traderId}</span>
      {selectedSymbol && <span>symbol:{selectedSymbol}</span>}
      <button type="button" onClick={() => onSymbolChange?.('ETHUSDT')}>
        mock-switch-eth
      </button>
    </div>
  ),
}))

vi.mock('../components/charts/ComparisonChart', () => ({
  ComparisonChart: ({
    traders,
  }: {
    traders: Array<{ trader_id: string; trader_name: string }>
  }) => {
    h.comparisonTraders = traders
    return (
      <div data-testid="comparison-chart">
        Comparison ({traders.map((tr) => tr.trader_name).join(', ')})
      </div>
    )
  },
}))

vi.mock('../components/trader/PositionHistory', () => ({
  PositionHistory: ({ traderId }: { traderId: string }) => (
    <div data-testid="position-history">PositionHistory:{traderId}</div>
  ),
}))

vi.mock('../components/strategy/GridRiskPanel', () => ({
  GridRiskPanel: ({ traderId }: { traderId: string }) => (
    <div data-testid="grid-risk-panel">GridRisk:{traderId}</div>
  ),
}))

vi.mock('../components/trader/TraderConfigModal', () => ({
  TraderConfigModal: ({
    isOpen,
    isEditMode,
    traderData,
    onClose,
  }: {
    isOpen: boolean
    isEditMode?: boolean
    traderData?: { trader_name?: string; is_running?: boolean } | null
    onClose: () => void
  }) =>
    isOpen ? (
      <div data-testid="trader-config-modal">
        <span>{isEditMode ? 'edit-trader-modal' : 'create-trader-modal'}</span>
        {traderData?.trader_name && <span>{traderData.trader_name}</span>}
        {traderData?.is_running && <span>readonly-running</span>}
        <button type="button" onClick={onClose}>
          close-modal
        </button>
      </div>
    ) : null,
}))

const sampleSummary: WorkspaceSummary = {
  from: '2026-12-17T10:00:00Z',
  to: '2026-12-24T10:00:00Z',
  hours: 168,
  revision: 4,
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
    net: '450.5',
    known_subtotal: '450.5',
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
    known_subtotal: '450.5',
    pending_review: false,
    gaps: [],
  },
  conservation: [],
  managed_position_count: 1,
  manual_position_count: 0,
  pending_position_count: 0,
  traders: [
    {
      trader_id: 'stopped-1111',
      trader_name: 'Beta',
      is_running: false,
      ai_model: 'qwen',
      exchange_id: 'ex-1',
      exchange_name: 'Binance',
      shared_account: true,
      strategy_id: 'strat-2',
      strategy_name: 'MeanRev',
      present: false,
      amount_known: true,
      state: 'known_zero',
      net: '0',
      known_subtotal: '0',
      complete: true,
      pending_review: false,
      gaps: [],
      position_count: 0,
      safe_mode: false,
      protection_alert_level: 'warning',
      protection_alert_message: 'stale snapshot',
      open_blocked: false,
    },
    {
      trader_id: 'running-2222',
      trader_name: 'Alpha',
      is_running: true,
      ai_model: 'deepseek',
      exchange_id: 'ex-1',
      exchange_name: 'Binance',
      shared_account: true,
      strategy_id: 'strat-1',
      strategy_name: 'Momentum',
      present: true,
      amount_known: true,
      state: 'known',
      net: '450.5',
      known_subtotal: '450.5',
      complete: true,
      pending_review: false,
      gaps: [],
      return: 0.0375,
      position_count: 2,
      safe_mode: false,
      protection_alert_level: 'critical',
      protection_alert_message: 'SL missing',
      open_blocked: true,
      open_block_reason: 'protection unreadable',
    },
  ],
  total_equity: 12450.5,
  total_pnl: 450.5,
  equity_available: true,
  account_count: 1,
  running_count: 1,
  total_positions: 2,
  alert_count: 2,
  positions: [
    {
      trader_id: 'running-2222',
      trader_name: 'Alpha',
      symbol: 'BTCUSDT',
      side: 'long',
      quantity: 0.05,
      entry_price: 96000,
      leverage: 10,
      entry_time: 1760000000000,
      protection_status: 'both_active',
      protection_coverage_valid: true,
      protection_captured_at_ms: Date.now(),
      protection_stale_after_ms: 90000,
      stop_loss: 94000,
      take_profit: 101000,
    },
  ],
}

const sampleTraders: TraderInfo[] = [
  {
    trader_id: 'running-2222',
    trader_name: 'Alpha',
    ai_model: 'deepseek',
    exchange_id: 'ex-1',
    is_running: true,
    strategy_id: 'strat-1',
    strategy_name: 'Momentum',
  },
  {
    trader_id: 'stopped-1111',
    trader_name: 'Beta',
    ai_model: 'qwen',
    exchange_id: 'ex-1',
    is_running: false,
    strategy_id: 'strat-2',
    strategy_name: 'MeanRev',
  },
]

const sampleExchanges: Exchange[] = [
  {
    id: 'ex-1',
    name: 'Binance',
    exchange_type: 'binance',
    account_name: 'Main',
    enabled: true,
  } as Exchange,
]

const sampleStatus: SystemStatus = {
  trader_id: 'running-2222',
  trader_name: 'Alpha',
  ai_model: 'deepseek',
  is_running: true,
  start_time: '2026-12-24T09:00:00Z',
  runtime_minutes: 60,
  call_count: 14,
  initial_balance: 12000,
  scan_interval: '5m',
  stop_until: '',
  last_reset_time: '',
  ai_provider: 'deepseek',
  safe_mode: false,
  protection_monitor: {
    state: 'running',
    ws_state: 'connected',
    reconcile_interval_ms: 20000,
    last_reconcile_at_ms: 1760000000000,
    consecutive_read_errors: 0,
    open_blocked: false,
  },
}

const sampleAccount: AccountInfo = {
  total_equity: 12450.5,
  wallet_balance: 12400,
  unrealized_profit: 50.5,
  available_balance: 10100,
  total_pnl: 450.5,
  total_pnl_pct: 3.75,
  initial_balance: 12000,
  daily_pnl: 120,
  position_count: 1,
  margin_used: 2300,
  margin_used_pct: 18.5,
}

const samplePositions: Position[] = [
  {
    symbol: 'BTCUSDT',
    side: 'long',
    entry_price: 96000,
    mark_price: 97010,
    quantity: 0.05,
    leverage: 10,
    unrealized_pnl: 50.5,
    unrealized_pnl_pct: 1.05,
    liquidation_price: 87000,
    margin_used: 480,
    entry_time_ms: 1760000000000,
    holding_seconds: 1200,
    entry_time_source: 'db_position',
    protection_status: 'both_active',
    protection_coverage_valid: true,
    protection_captured_at_ms: Date.now(),
    stop_loss: 94000,
    take_profit: 101000,
  },
]

const sampleDecisions: DecisionRecord[] = [
  {
    timestamp: '2026-12-24T10:00:00Z',
    cycle_number: 14,
    system_prompt: '',
    input_prompt: '',
    cot_trace: '',
    decision_json: '',
    account_state: {
      total_balance: 12450.5,
      available_balance: 10100,
      total_unrealized_profit: 50.5,
      position_count: 1,
      margin_used_pct: 18.5,
    },
    positions: [],
    candidate_coins: ['BTCUSDT'],
    decisions: [
      {
        action: 'open_long',
        symbol: 'BTCUSDT',
        quantity: 0.05,
        leverage: 10,
        price: 96000,
        stop_loss: 94000,
        take_profit: 101000,
        order_id: 1,
        timestamp: '2026-12-24T10:00:00Z',
        success: true,
      },
    ],
    execution_log: [],
    success: true,
  },
]

function LocationProbe() {
  const location = useLocation()
  return (
    <div data-testid="workspace-location">
      {location.pathname}
      {location.search}
    </div>
  )
}

function renderWorkspace(options?: {
  initialPath?: string
  renderCopilot?: (props: WorkspaceCopilotSlotProps) => React.ReactNode
}) {
  const { initialPath = '/workspace', renderCopilot } = options ?? {}
  return render(
    <SWRConfig value={{ provider: () => new Map(), dedupingInterval: 0 }}>
      <MemoryRouter initialEntries={[initialPath]}>
        <ConfirmDialogProvider>
          <WorkspacePage renderCopilot={renderCopilot} />
          <LocationProbe />
        </ConfirmDialogProvider>
      </MemoryRouter>
    </SWRConfig>
  )
}

beforeAll(() => {
  window.HTMLElement.prototype.scrollIntoView = vi.fn()
})

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  useAgentChatStore.setState({
    activeUserId: undefined,
    messages: [],
    draftText: '',
    loading: false,
    hydrated: false,
  })
  h.language = 'en'
  h.comparisonTraders = []
  Object.defineProperty(window, 'innerWidth', {
    writable: true,
    configurable: true,
    value: 1440,
  })
  vi.mocked(api.getWorkspaceSummary).mockResolvedValue(sampleSummary)
  vi.mocked(api.getWorkspaceRecovery).mockResolvedValue(null)
  vi.mocked(api.resolveWorkspaceRecoveryConflict).mockResolvedValue({
    account_key: 'acct-a',
    kept_trader_id: 'tr-a',
    stopped_trader_ids: ['tr-b'],
    status: 'recovering',
  })
  vi.mocked(api.getTraders).mockResolvedValue(sampleTraders)
  vi.mocked(api.getExchangeConfigs).mockResolvedValue(sampleExchanges)
  vi.mocked(api.getModelConfigs).mockResolvedValue([])
  vi.mocked(api.getStatus).mockResolvedValue(sampleStatus)
  vi.mocked(api.getAccount).mockResolvedValue(sampleAccount)
  vi.mocked(api.getPositions).mockResolvedValue(samplePositions)
  vi.mocked(api.getStartContext).mockResolvedValue({
    trader_id: 'running-2222',
    context_id: 'ctx-empty',
    request_id: 'req-empty',
    created_at: Date.now(),
    expires_at: Date.now() + 60_000,
    valid_for_seconds: 60,
    strategy: { id: 'strat-1', version: 1 },
    positions: [],
    risk: {
      exposure_known: true,
      add_risk_allowed: true,
      position_notional: 0,
      pending_worst_case_notional: 0,
      total_notional: 0,
      by_symbol: {},
    },
    decisions_required: false,
    account: {
      account_key: 'gate:1',
      exposure_known: true,
      position_notional: 0,
      pending_worst_case_notional: 0,
      total_notional: 0,
      by_symbol: {},
    },
  })
  vi.mocked(api.getLatestDecisions).mockResolvedValue(sampleDecisions)
})

describe('WorkspacePage strip, overview, and empty state', () => {
  it('renders top overview strip running-first with PnL/fallback, positions, alerts, and quick create', async () => {
    renderWorkspace()

    const strip = await screen.findByTestId('workspace-overview-strip')
    const capsules = within(strip).getAllByTestId('workspace-trader-capsule')
    expect(capsules).toHaveLength(2)

    expect(capsules[0]).toHaveTextContent('Alpha')
    expect(within(capsules[0]).getByTestId('capsule-net')).toHaveTextContent(
      '+450.50'
    )
    expect(within(capsules[0]).queryByTestId('capsule-equity')).toBeNull()
    expect(capsules[0]).toHaveTextContent('2')
    expect(
      within(capsules[0]).getByTestId('capsule-alert-critical')
    ).toBeInTheDocument()

    expect(capsules[1]).toHaveTextContent('Beta')
    expect(within(capsules[1]).queryByTestId('capsule-equity')).toBeNull()
    expect(within(capsules[1]).getByTestId('capsule-net')).toHaveTextContent(
      '0.00'
    )
    expect(
      within(capsules[1]).getByTestId('capsule-alert-warning')
    ).toBeInTheDocument()

    expect(api.getTraders).not.toHaveBeenCalled()

    fireEvent.click(
      within(strip).getByRole('button', { name: /Create trader/i })
    )
    expect(await screen.findByTestId('trader-config-modal')).toHaveTextContent(
      'create-trader-modal'
    )
  })

  it('switches to All Overview, renders comparison chart + tables, and enters single trader on row click', async () => {
    renderWorkspace()

    const strip = await screen.findByTestId('workspace-overview-strip')
    fireEvent.click(
      within(strip).getByRole('button', { name: /All Overview/i })
    )

    await waitFor(() =>
      expect(screen.getByTestId('workspace-location')).toHaveTextContent(
        '/workspace?view=overview'
      )
    )

    expect(await screen.findByTestId('comparison-chart')).toHaveTextContent(
      'Alpha'
    )
    expect(h.comparisonTraders.map((tr) => tr.trader_id)).toEqual([
      'running-2222',
      'stopped-1111',
    ])

    const tradersTable = screen.getByTestId('overview-traders-table')
    expect(within(tradersTable).getByText('Momentum')).toBeInTheDocument()
    expect(within(tradersTable).getByText('MeanRev')).toBeInTheDocument()

    const positionsTable = screen.getByTestId('overview-positions-table')
    expect(within(positionsTable).getByText('BTCUSDT')).toBeInTheDocument()

    fireEvent.click(within(tradersTable).getByText('Beta'))
    await waitFor(() =>
      expect(screen.getByTestId('workspace-location')).toHaveTextContent(
        '/workspace?trader=stopped-1111'
      )
    )
  })

  it('defaults /workspace to overview with cleared focus without picking the first trader', async () => {
    const seenFocus: WorkspaceCopilotSlotProps['focusContext'][] = []
    renderWorkspace({
      initialPath: '/workspace',
      renderCopilot: (props) => {
        seenFocus.push(props.focusContext)
        return (
          <div data-testid="focus-probe">
            {props.focusContext.view_mode}|
            {props.focusContext.trader_id ?? 'none'}
          </div>
        )
      },
    })

    expect(
      await screen.findByTestId('overview-traders-table')
    ).toBeInTheDocument()
    expect(screen.queryByTestId('workspace-trader-stage')).toBeNull()
    expect(screen.getByTestId('focus-probe')).toHaveTextContent('overview|none')
    expect(seenFocus.at(-1)?.trader_id).toBeUndefined()
    expect(api.getStatus).not.toHaveBeenCalled()
  })

  it('falls back to overview silently and clears focus for deleted, unauthorized, or ambiguous deep links', async () => {
    const dupSummary: WorkspaceSummary = {
      ...sampleSummary,
      traders: [
        {
          ...sampleSummary.traders[1],
          trader_id: 'abcd-1111-first',
          trader_name: 'DupName',
          is_running: true,
        },
        {
          ...sampleSummary.traders[0],
          trader_id: 'abcd-2222-second',
          trader_name: 'DupName',
          is_running: false,
        },
      ],
    }
    vi.mocked(api.getWorkspaceSummary).mockResolvedValue(dupSummary)

    for (const badPath of [
      '/workspace?trader=other-user-secret-999',
      '/workspace?trader=DupName-abcd',
    ]) {
      const { unmount } = renderWorkspace({
        initialPath: badPath,
        renderCopilot: (props) => (
          <div data-testid="focus-probe">
            {props.focusContext.view_mode}|
            {props.focusContext.trader_id ?? 'none'}
          </div>
        ),
      })

      expect(
        await screen.findByTestId('overview-traders-table')
      ).toBeInTheDocument()
      await waitFor(() =>
        expect(screen.getByTestId('workspace-location')).toHaveTextContent(
          '/workspace?view=overview'
        )
      )
      expect(screen.queryByTestId('workspace-trader-stage')).toBeNull()
      expect(screen.getByTestId('focus-probe')).toHaveTextContent(
        'overview|none'
      )
      const workspaceRoot = screen.getByTestId('workspace-root')
      expect(
        within(workspaceRoot).queryByText(/other-user-secret-999/i)
      ).toBeNull()
      expect(
        within(workspaceRoot).queryByText(/not found|unauthorized|forbidden/i)
      ).toBeNull()
      unmount()
    }
  })

  it('routes duplicate-name traders with the same 4-char ID prefix accurately after start/stop reorder', async () => {
    const first = {
      ...sampleSummary.traders[1],
      trader_id: 'abcd-1111-first',
      trader_name: 'DupName',
      strategy_name: 'StrategyOne',
      is_running: true,
    }
    const second = {
      ...sampleSummary.traders[0],
      trader_id: 'abcd-2222-second',
      trader_name: 'DupName',
      strategy_name: 'StrategyTwo',
      is_running: false,
    }
    vi.mocked(api.getWorkspaceSummary).mockResolvedValue({
      ...sampleSummary,
      traders: [first, second],
    })
    vi.mocked(api.getStatus).mockResolvedValue({
      ...sampleStatus,
      trader_id: 'abcd-2222-second',
      trader_name: 'DupName',
      is_running: false,
    })

    const { unmount } = renderWorkspace({
      initialPath: '/workspace?trader=abcd-2222-second',
      renderCopilot: (props) => (
        <div data-testid="focus-probe">
          {props.focusContext.view_mode}|
          {props.focusContext.trader_id ?? 'none'}
        </div>
      ),
    })

    expect(
      await screen.findByTestId('workspace-trader-stage')
    ).toHaveTextContent('StrategyTwo')
    expect(screen.getByTestId('focus-probe')).toHaveTextContent(
      'trader|abcd-2222-second'
    )
    unmount()

    // Swap running state to force reorder
    vi.mocked(api.getWorkspaceSummary).mockResolvedValue({
      ...sampleSummary,
      traders: [
        { ...second, is_running: true },
        { ...first, is_running: false },
      ],
    })
    vi.mocked(api.getStatus).mockResolvedValue({
      ...sampleStatus,
      trader_id: 'abcd-1111-first',
      trader_name: 'DupName',
      is_running: false,
    })

    renderWorkspace({
      initialPath: '/workspace?trader=abcd-1111-first',
      renderCopilot: (props) => (
        <div data-testid="focus-probe">
          {props.focusContext.view_mode}|
          {props.focusContext.trader_id ?? 'none'}
        </div>
      ),
    })

    expect(
      await screen.findByTestId('workspace-trader-stage')
    ).toHaveTextContent('StrategyOne')
    expect(screen.getByTestId('focus-probe')).toHaveTextContent(
      'trader|abcd-1111-first'
    )
  })

  it('clears trader focus and active symbol when switching back to All Overview', async () => {
    renderWorkspace({
      initialPath: '/workspace?trader=running-2222',
      renderCopilot: (props) => (
        <div data-testid="focus-probe">
          {props.focusContext.view_mode}|
          {props.focusContext.trader_id ?? 'none'}|
          {props.focusContext.active_symbol ?? 'none'}
        </div>
      ),
    })

    expect(await screen.findByTestId('focus-probe')).toHaveTextContent(
      'trader|running-2222|none'
    )
    fireEvent.click(screen.getByRole('button', { name: 'mock-switch-eth' }))
    await waitFor(() =>
      expect(screen.getByTestId('focus-probe')).toHaveTextContent(
        'trader|running-2222|ETHUSDT'
      )
    )

    fireEvent.click(screen.getByRole('button', { name: /All Overview/i }))
    await waitFor(() =>
      expect(screen.getByTestId('focus-probe')).toHaveTextContent(
        'overview|none|none'
      )
    )
  })

  it('renders guided empty state when user has zero traders with no fabricated curve and opens copilot on Ask NOFXi', async () => {
    vi.mocked(api.getWorkspaceSummary).mockResolvedValue({
      ...sampleSummary,
      traders: [],
      total_equity: 0,
      total_pnl: 0,
      equity_available: false,
      account_count: 0,
      running_count: 0,
      total_positions: 0,
      alert_count: 0,
      positions: [],
    })
    vi.mocked(api.getTraders).mockResolvedValue([])

    const copilotSpy = vi.fn((props: WorkspaceCopilotSlotProps) => (
      <div data-testid="custom-copilot">
        {props.open ? 'open' : 'closed'} | {props.focusContext.view_mode} |{' '}
        {String(props.hasTraders)} | {props.pendingAsk?.prompt ?? 'none'}
      </div>
    ))

    renderWorkspace({ renderCopilot: copilotSpy })

    expect(
      await screen.findByRole('heading', { name: /Create your first trader/i })
    ).toBeInTheDocument()
    expect(screen.queryByTestId('comparison-chart')).toBeNull()
    expect(screen.getByTestId('custom-copilot')).toHaveTextContent(
      'open | overview | false | none'
    )

    fireEvent.click(
      screen.getByRole('button', { name: /Create first trader/i })
    )
    expect(await screen.findByTestId('trader-config-modal')).toHaveTextContent(
      'create-trader-modal'
    )
    fireEvent.click(screen.getByRole('button', { name: 'close-modal' }))

    fireEvent.click(screen.getByRole('button', { name: /Ask NOFXi/i }))
    await waitFor(() =>
      expect(screen.getByTestId('custom-copilot')).toHaveTextContent(
        /Help me set up my first trader/i
      )
    )
  })
})

async function openPositionRowAskNofxi(symbol: string) {
  let row: HTMLElement | undefined
  await waitFor(() => {
    row = screen
      .getAllByRole('row')
      .find(
        (r) =>
          r.textContent?.includes(symbol) &&
          within(r).queryByRole('button', {
            name: /^(More actions|更多操作)$/i,
          })
      )
    expect(row).toBeTruthy()
  })
  const trigger = within(row as HTMLElement).getByRole('button', {
    name: /^(More actions|更多操作)$/i,
  })
  fireEvent(
    trigger,
    new MouseEvent('pointerdown', {
      bubbles: true,
      cancelable: true,
      button: 0,
      ctrlKey: false,
    })
  )
  fireEvent.click(trigger)
  fireEvent.click(
    await screen.findByRole('menuitem', { name: /^(Ask NOFXi|问 NOFXi)$/i })
  )
}

describe('WorkspacePage single-trader detail, bottom 3 tabs, and copilot bridge', () => {
  it('renders identity header, operational alerts, 4 metrics, full-width ChartTabs, GridRiskPanel, and opens read-only config for running trader', async () => {
    vi.mocked(api.getStatus).mockResolvedValue({
      ...sampleStatus,
      strategy_type: 'grid_trading',
      grid_symbol: 'BTCUSDT',
      safe_mode: true,
      safe_mode_reason: 'exchange read error',
      alert_reasons: [{ code: 'push_disconnected', params: {} }],
      protection_monitor: {
        state: 'degraded',
        ws_state: 'reconnecting',
        reconcile_interval_ms: 20000,
        last_reconcile_at_ms: 1760000000000,
        consecutive_read_errors: 2,
        open_blocked: true,
        open_block_reason: 'protection unreadable',
        alert_level: 'critical',
      },
    })
    vi.mocked(api.getTraderConfig).mockResolvedValue({
      trader_id: 'running-2222',
      trader_name: 'Alpha',
      ai_model: 'deepseek',
      exchange_id: 'ex-1',
      is_cross_margin: true,
      scan_interval_minutes: 5,
      initial_balance: 12000,
      is_running: true,
    })

    const observedFocus: Array<WorkspaceCopilotSlotProps['focusContext']> = []
    renderWorkspace({
      initialPath: '/workspace?trader=running-2222',
      renderCopilot: (props) => {
        observedFocus.push(props.focusContext)
        return (
          <div data-testid="focus-probe">
            {props.focusContext.trader_name}|{props.focusContext.strategy_name}|
            {props.focusContext.active_symbol ?? 'none'}
          </div>
        )
      },
    })

    expect(
      await screen.findByRole('heading', { name: /Alpha/ })
    ).toBeInTheDocument()

    const statusBar = screen.getByTestId('workspace-status-bar')
    expect(statusBar).toHaveTextContent('Running')
    expect(statusBar).toHaveTextContent('Monitor degraded')
    expect(statusBar).toHaveTextContent('Safe Mode')
    expect(statusBar).toHaveTextContent('Opens Blocked')
    expect(statusBar).not.toHaveTextContent(
      /SAFE MODE|exchange read error|PROT:|WS:|OPENS BLOCKED|protection unreadable|push_disconnected/
    )

    for (const label of [
      'Total Equity',
      'Available Balance',
      'Total P&L',
      'Positions',
    ]) {
      expect(screen.getByText(label)).toBeInTheDocument()
    }

    expect(screen.getByTestId('chart-tabs')).toHaveTextContent(
      'chart:running-2222'
    )
    expect(screen.getByTestId('grid-risk-panel')).toHaveTextContent(
      'GridRisk:running-2222'
    )

    fireEvent.click(screen.getByRole('button', { name: 'mock-switch-eth' }))
    await waitFor(() =>
      expect(screen.getByTestId('focus-probe')).toHaveTextContent(
        'Alpha|Momentum|ETHUSDT'
      )
    )

    fireEvent.click(screen.getByRole('button', { name: /View Config/i }))
    await waitFor(() =>
      expect(api.getTraderConfig).toHaveBeenCalledWith('running-2222')
    )
    const modal = await screen.findByTestId('trader-config-modal')
    expect(modal).toHaveTextContent('edit-trader-modal')
    expect(modal).toHaveTextContent('readonly-running')
  })

  it('switches bottom 3 tabs and triggers Ask NOFXi from position row and decision card with context', async () => {
    const receivedAsks: Array<{
      prompt: string
      active_symbol?: string
    }> = []

    renderWorkspace({
      initialPath: '/workspace?trader=running-2222',
      renderCopilot: (props) => {
        if (props.pendingAsk) {
          receivedAsks.push({
            prompt: props.pendingAsk.prompt,
            active_symbol:
              props.pendingAsk.focus?.active_symbol ??
              props.focusContext.active_symbol,
          })
        }
        return (
          <div data-testid="copilot-slot">
            <span>{props.open ? 'open' : 'closed'}</span>
            <span>{props.focusContext.active_symbol ?? ''}</span>
            <span>{props.pendingAsk?.prompt ?? ''}</span>
          </div>
        )
      },
    })

    fireEvent.click(screen.getByRole('button', { name: /Close NOFXi/i }))
    expect(screen.queryByTestId('copilot-slot')).toBeNull()

    const positionsTab = await screen.findByRole('tab', {
      name: /Current Positions \(1\)/i,
    })
    expect(positionsTab).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('BTCUSDT')).toBeInTheDocument()

    await openPositionRowAskNofxi('BTCUSDT')

    const copilot = await screen.findByTestId('copilot-slot')
    expect(copilot).toHaveTextContent('BTCUSDT')
    expect(receivedAsks.at(-1)?.active_symbol).toBe('BTCUSDT')

    fireEvent.click(screen.getByRole('button', { name: /Close NOFXi/i }))
    expect(screen.queryByTestId('copilot-slot')).toBeNull()

    fireEvent.click(screen.getByRole('tab', { name: /Recent Decisions/i }))
    expect(await screen.findByText(/Cycle #14/i)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /Ask NOFXi/i }))
    const copilotAfterDecision = await screen.findByTestId('copilot-slot')
    expect(copilotAfterDecision).toHaveTextContent('#14')
    expect(receivedAsks.at(-1)?.active_symbol).toBe('BTCUSDT')

    fireEvent.click(screen.getByRole('tab', { name: /Position History/i }))
    expect(await screen.findByTestId('position-history')).toHaveTextContent(
      'PositionHistory:running-2222'
    )
  })

  it('toggles copilot panel via Cmd/Ctrl+K and closes narrow drawer on Escape', async () => {
    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    expect(await screen.findByTestId('workspace-copilot-panel')).toBeVisible()

    fireEvent.keyDown(window, { key: 'k', metaKey: true })
    expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()

    fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
    expect(await screen.findByTestId('workspace-copilot-panel')).toBeVisible()

    Object.defineProperty(window, 'innerWidth', {
      writable: true,
      configurable: true,
      value: 900,
    })
    fireEvent(window, new Event('resize'))

    const preventedEscape = new KeyboardEvent('keydown', {
      key: 'Escape',
      bubbles: true,
      cancelable: true,
    })
    preventedEscape.preventDefault()
    fireEvent(window, preventedEscape)
    expect(screen.getByTestId('workspace-copilot-panel')).toBeVisible()

    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
    )
  })

  it('hot-refreshes workspace summary, exchanges, and models when agent-config-refresh fires', async () => {
    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    await screen.findByRole('heading', { name: /Alpha/ })

    const summaryBefore = vi.mocked(api.getWorkspaceSummary).mock.calls.length
    const exchangesBefore = vi.mocked(api.getExchangeConfigs).mock.calls.length
    const modelsBefore = vi.mocked(api.getModelConfigs).mock.calls.length

    window.dispatchEvent(new CustomEvent('agent-config-refresh'))

    await waitFor(() => {
      expect(
        vi.mocked(api.getWorkspaceSummary).mock.calls.length
      ).toBeGreaterThan(summaryBefore)
      expect(
        vi.mocked(api.getExchangeConfigs).mock.calls.length
      ).toBeGreaterThan(exchangesBefore)
      expect(vi.mocked(api.getModelConfigs).mock.calls.length).toBeGreaterThan(
        modelsBefore
      )
    })
  })

  it('refuses to send from the real copilot while the workspace has zero usable models', async () => {
    vi.mocked(api.getModelConfigs).mockResolvedValue([
      {
        id: 'no-key',
        name: 'Qwen',
        provider: 'qwen',
        enabled: true,
        usable: false,
      },
      { id: 'legacy', name: 'Legacy', provider: 'openai', enabled: true },
    ])

    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    const input = (await screen.findByPlaceholderText(
      /Ask NOFXi anything/i
    )) as HTMLTextAreaElement

    fireEvent.change(input, { target: { value: 'Hello NOFXi' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    expect(api.getModelConfigs).toHaveBeenCalled()
    expect(api.createAgentTask).not.toHaveBeenCalled()
    expect(useAgentChatStore.getState().messages).toEqual([])
    expect(input).toHaveValue('Hello NOFXi')
  })

  it('exposes onRefreshScopes that revalidates targeted SWR scopes', async () => {
    let refreshFn: WorkspaceCopilotSlotProps['onRefreshScopes'] | undefined
    renderWorkspace({
      initialPath: '/workspace?trader=running-2222',
      renderCopilot: (props) => {
        refreshFn = props.onRefreshScopes
        return <div data-testid="refresh-slot" />
      },
    })

    await screen.findByRole('heading', { name: /Alpha/ })
    const summaryBefore = vi.mocked(api.getWorkspaceSummary).mock.calls.length
    const statusBefore = vi.mocked(api.getStatus).mock.calls.length
    const positionsBefore = vi.mocked(api.getPositions).mock.calls.length

    await refreshFn?.(['workspace_summary', 'status', 'positions'])

    await waitFor(() => {
      expect(
        vi.mocked(api.getWorkspaceSummary).mock.calls.length
      ).toBeGreaterThan(summaryBefore)
      expect(vi.mocked(api.getStatus).mock.calls.length).toBeGreaterThan(
        statusBefore
      )
      expect(vi.mocked(api.getPositions).mock.calls.length).toBeGreaterThan(
        positionsBefore
      )
    })
  })
})

describe('WorkspacePage safe start/stop controls', () => {
  it('shows the shared pre-stop notice, sends zero requests on cancel, submits once on double click, and merges InFlightOrderStopWarning into ONE toast', async () => {
    const inFlightWarning =
      'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.'
    vi.mocked(api.getStopContext).mockResolvedValue({
      trader_id: 'running-2222',
      operation_id: 'op-ws-1',
      desired_state: 'running',
      runtime_status: 'running',
      reason: '',
      run_id: 9,
      is_running: true,
      in_flight_may_fill: true,
      in_flight_warning: inFlightWarning,
      emergency_actions: [],
      positions_retained: true,
      protection_retained: true,
      grid_cancel_scope: null,
      cancel_changes_nothing: true,
      run_strategy_version: 2,
    })
    vi.mocked(api.stopTrader).mockResolvedValue({
      message: 'Trader stopped',
      warning: inFlightWarning,
      operation_id: 'op-ws-1',
      status: 'succeeded',
    } as never)

    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    const stopBtn = await screen.findByRole('button', { name: /^Stop$/i })

    fireEvent.click(stopBtn)
    const dialog = await screen.findByTestId('stop-trader-dialog')
    expect(dialog).toHaveTextContent(/grid traders/i)
    expect(dialog).toHaveTextContent(/may still fill/i)
    expect(dialog).toHaveTextContent(/not force-closed/i)
    expect(api.stopTrader).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: /^Cancel$/i }))
    await waitFor(() =>
      expect(screen.queryByTestId('stop-trader-dialog')).toBeNull()
    )
    expect(api.stopTrader).not.toHaveBeenCalled()

    const summaryCallsBefore = vi.mocked(api.getWorkspaceSummary).mock.calls
      .length
    fireEvent.click(stopBtn)
    await screen.findByTestId('stop-trader-dialog')
    const confirmBtn = screen.getByRole('button', { name: /^Confirm Stop$/i })
    fireEvent.click(confirmBtn)
    fireEvent.click(confirmBtn)

    await waitFor(() => expect(api.stopTrader).toHaveBeenCalledTimes(1))
    expect(api.stopTrader).toHaveBeenCalledWith('running-2222', {
      request_id: 'op-ws-1',
      run_id: 9,
    })
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(inFlightWarning, {
        id: 'stop-op-op-ws-1',
      })
    )
    expect(h.toastWarning).not.toHaveBeenCalled()
    expect(h.toastSuccess).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(
        vi.mocked(api.getWorkspaceSummary).mock.calls.length
      ).toBeGreaterThan(summaryCallsBefore)
    )
  })

  it('polls pending grid cancel by operation_id and updates the SAME toast id without emitting a second toast', async () => {
    vi.mocked(api.getStopContext).mockResolvedValue({
      trader_id: 'running-2222',
      operation_id: 'op-ws-grid',
      desired_state: 'running',
      runtime_status: 'running',
      reason: '',
      run_id: 4,
      is_running: true,
      in_flight_may_fill: true,
      in_flight_warning:
        'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.',
      emergency_actions: [],
      positions_retained: true,
      protection_retained: true,
      grid_cancel_scope: {
        trader_id: 'running-2222',
        run_id: 4,
        cancel_own_unfilled_risk_increasing_order_ids: ['g-1'],
        cancel_items: [],
        keeps_positions: true,
        keeps_protection: true,
        in_flight_may_still_fill: true,
      },
      cancel_changes_nothing: true,
      run_strategy_version: 1,
    })
    vi.mocked(api.stopTrader).mockResolvedValue({
      operation_id: 'op-ws-grid',
      status: 'succeeded',
      cancel_items: [{ order_id: 'g-1', status: 'pending' }],
      warning:
        'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.',
    } as never)
    vi.mocked(api.getStopOperation).mockResolvedValue({
      operation_id: 'op-ws-grid',
      trader_id: 'running-2222',
      status: 'succeeded',
      reason: 'manual',
      run_id: 4,
      intent_written: true,
      authority_revoked: true,
      mark_written: false,
      cancel_items: [{ order_id: 'g-1', status: 'cancelled' }],
      created_at: 1,
      updated_at: 2,
    })

    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    fireEvent.click(await screen.findByRole('button', { name: /^Stop$/i }))
    const dialog = await screen.findByTestId('stop-trader-dialog')
    expect(dialog).toHaveTextContent('g-1')
    fireEvent.click(screen.getByRole('button', { name: /^Confirm Stop$/i }))

    await waitFor(() =>
      expect(h.toastWarning).toHaveBeenCalledWith(
        expect.stringContaining('1 grid cancel(s) pending'),
        { id: 'stop-op-op-ws-grid' }
      )
    )
    expect(h.toastSuccess).not.toHaveBeenCalled()
    expect(await screen.findByTestId('pending-stop-banner')).toHaveTextContent(
      'op-ws-grid'
    )

    fireEvent.click(screen.getByRole('button', { name: /Check now/i }))
    await waitFor(() =>
      expect(api.getStopOperation).toHaveBeenCalledWith(
        'running-2222',
        'op-ws-grid',
        true
      )
    )
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(
        expect.stringContaining('1 cancelled'),
        { id: 'stop-op-op-ws-grid' }
      )
    )
    expect(screen.queryByTestId('pending-stop-banner')).toBeNull()
  })

  it('starts a stopped trader, surfaces warnings via toast.warning, and blocks rapid double-click via re-entrancy lock', async () => {
    let resolveStart: (() => void) | undefined
    vi.mocked(api.startTrader).mockReturnValue(
      new Promise((resolve) => {
        resolveStart = () =>
          resolve({ warnings: ['Context tight', 'Low balance'] })
      })
    )
    vi.mocked(api.getStatus).mockResolvedValue({
      ...sampleStatus,
      trader_id: 'stopped-1111',
      trader_name: 'Beta',
      is_running: false,
    })

    renderWorkspace({ initialPath: '/workspace?trader=stopped-1111' })
    const startBtn = await screen.findByRole('button', { name: /^Start$/i })

    fireEvent.click(startBtn)
    fireEvent.click(startBtn)

    expect(api.getStartContext).toHaveBeenCalledWith('stopped-1111', false, 'start')
    await waitFor(() => expect(api.startTrader).toHaveBeenCalledTimes(1))
    expect(api.startTrader).toHaveBeenCalledWith('stopped-1111')

    resolveStart?.()
    await waitFor(() =>
      expect(h.toastWarning).toHaveBeenCalledWith('Context tight；Low balance')
    )
    expect(h.toastSuccess).not.toHaveBeenCalled()
  })

  it('refuses cross-environment start at precheck with one toast, zero start calls, no modal and unlocked retry', async () => {
    vi.mocked(api.getStatus).mockResolvedValue({
      ...sampleStatus,
      trader_id: 'stopped-1111',
      trader_name: 'Beta',
      is_running: false,
    })
    vi.mocked(api.getStartContext).mockImplementation((_id, silent) => {
      if (silent) {
        return Promise.resolve({
          trader_id: 'stopped-1111',
          context_id: 'ctx-bg',
          request_id: 'req-bg',
          created_at: Date.now(),
          expires_at: Date.now() + 60_000,
          valid_for_seconds: 60,
          strategy: { id: 'strat-1', version: 1 },
          positions: [],
          risk: {
            exposure_known: true,
            add_risk_allowed: true,
            position_notional: 0,
            pending_worst_case_notional: 0,
            total_notional: 0,
            by_symbol: {},
          },
        } as Awaited<ReturnType<typeof api.getStartContext>>)
      }
      return Promise.reject(
        new Error('该交易所账户当前归属环境「owner-a」，本次未启动任何交易员。')
      )
    })

    renderWorkspace({ initialPath: '/workspace?trader=stopped-1111' })
    fireEvent.click(await screen.findByRole('button', { name: /^Start$/i }))

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1))
    expect(h.toastError).toHaveBeenCalledWith(expect.stringContaining('owner-a'))
    expect(api.startTrader).not.toHaveBeenCalled()
    expect(screen.queryByTestId('start-handover-modal')).toBeNull()

    await waitFor(() =>
      expect(screen.getByRole('button', { name: /^Start$/i })).toBeEnabled()
    )
    fireEvent.click(screen.getByRole('button', { name: /^Start$/i }))
    await waitFor(() => {
      const startPurposeCalls = vi
        .mocked(api.getStartContext)
        .mock.calls.filter((c) => c[2] === 'start')
      expect(startPurposeCalls).toHaveLength(2)
    })
    expect(api.startTrader).not.toHaveBeenCalled()
    expect(
      vi
        .mocked(api.getStartContext)
        .mock.calls.some(
          (c) => c[0] === 'stopped-1111' && c[1] === true && c[2] === undefined
        )
    ).toBe(true)
  })

  it('shows plain Started toast when starting succeeds with no warnings and supports manual close confirmation', async () => {
    vi.mocked(api.startTrader).mockResolvedValue({ message: 'started' })
    vi.mocked(api.getStatus).mockResolvedValue({
      ...sampleStatus,
      trader_id: 'stopped-1111',
      trader_name: 'Beta',
      is_running: false,
    })

    const { unmount } = renderWorkspace({
      initialPath: '/workspace?trader=stopped-1111',
    })
    fireEvent.click(await screen.findByRole('button', { name: /^Start$/i }))
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledWith('Started'))
    expect(h.toastWarning).not.toHaveBeenCalled()
    unmount()

    vi.mocked(api.getStatus).mockResolvedValue(sampleStatus)
    vi.mocked(api.closePosition).mockResolvedValue({ message: 'closed' })
    vi.mocked(api.getStartContext).mockResolvedValue({
      trader_id: 'running-2222',
      context_id: 'ctx-close',
      request_id: 'req-close',
      created_at: Date.now(),
      expires_at: Date.now() + 60_000,
      valid_for_seconds: 60,
      strategy: { id: 'strat-1', version: 1 },
      positions: [
        {
          lifecycle_id: 'lc-btc-running',
          revision: 4,
          symbol: 'BTCUSDT',
          contract: 'BTCUSDT',
          side: 'long',
          quantity: 0.05,
          entry_price: 96000,
          mark_price: 97010,
          mark_time: Date.now(),
          origin: 'self',
          protection: {
            status: 'both_active',
            stop_loss: 94000,
            take_profit: 101000,
            coverage_valid: true,
            readable: true,
          },
          pending_orders: [],
          permissions: { visible: true, manage: true, add_risk: false },
          restriction: { type: '', until: 0, active: false },
          handover: { candidate: false, default: '', choices: [] },
          exposure_known: true,
          conflict_pending: false,
          worst_case_exposure: 4850.5,
        },
      ],
      risk: {
        exposure_known: true,
        add_risk_allowed: true,
        position_notional: 4850.5,
        pending_worst_case_notional: 0,
        total_notional: 4850.5,
        by_symbol: { BTCUSDT: 4850.5 },
      },
      decisions_required: false,
      account: {
        account_key: 'gate:1',
        exposure_known: true,
        position_notional: 4850.5,
        pending_worst_case_notional: 0,
        total_notional: 4850.5,
        by_symbol: { BTCUSDT: 4850.5 },
      },
    })

    const { container } = renderWorkspace({
      initialPath: '/workspace?trader=running-2222',
    })
    expect(container.querySelectorAll('select')).toHaveLength(0)

    const closeBtn = await screen.findByRole('button', { name: /^Close$/i })
    fireEvent.click(closeBtn)
    expect(api.closePosition).not.toHaveBeenCalled()

    fireEvent.click(await screen.findByRole('button', { name: /^Confirm$/i }))
    await waitFor(() =>
      expect(api.closePosition).toHaveBeenCalledWith(
        'running-2222',
        expect.objectContaining({
          account_key: 'gate:1',
          lifecycle_id: 'lc-btc-running',
          lifecycle_revision: 4,
          quantity: 0.05,
          symbol: 'BTCUSDT',
          side: 'LONG',
        })
      )
    )
  })

  it('opens StartHandoverModal with add_protection pre-selected from Positions tab and warns when trader is running', async () => {
    vi.mocked(api.getStartContext).mockResolvedValue({
      trader_id: 'running-2222',
      context_id: 'ctx-add-prot',
      request_id: 'req-add-prot',
      created_at: Date.now(),
      expires_at: Date.now() + 60_000,
      valid_for_seconds: 60,
      strategy: { id: 'strat-1', version: 2 },
      positions: [
        {
          lifecycle_id: 'lc-btc-running',
          symbol: 'BTCUSDT',
          contract: 'BTCUSDT',
          side: 'long',
          quantity: 0.05,
          entry_price: 96000,
          mark_price: 96500,
          mark_time: Date.now(),
          origin: 'external',
          protection: {
            status: 'tp_only',
            stop_loss: 0,
            take_profit: 101000,
            coverage_valid: false,
            readable: true,
            reason: 'missing stop',
          },
          pending_orders: [],
          permissions: { visible: true, manage: false, add_risk: true },
          restriction: { type: '', until: 0, active: false },
          handover: {
            candidate: true,
            default: '',
            choices: ['add_protection', 'close', 'manual_only'],
          },
          exposure_known: true,
          conflict_pending: false,
          worst_case_exposure: 4825,
        },
      ],
      risk: {
        exposure_known: true,
        add_risk_allowed: true,
        position_notional: 4825,
        pending_worst_case_notional: 0,
        total_notional: 4825,
        by_symbol: { BTCUSDT: 4825 },
      },
      decisions_required: true,
      account: {
        account_key: 'gate:1',
        exposure_known: true,
        position_notional: 4825,
        pending_worst_case_notional: 0,
        total_notional: 4825,
        by_symbol: { BTCUSDT: 4825 },
      },
    })

    vi.mocked(api.getPositions).mockResolvedValue([
      {
        ...samplePositions[0],
        protection_status: 'tp_only',
        protection_coverage_valid: false,
        stop_loss: 0,
        issues: [{ code: 'missing', params: { kind: 'stop_loss' } }],
      },
    ])

    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    const addProtBtn = await screen.findByRole('button', {
      name: /^Add stop-loss & handover$/i,
    })
    fireEvent.click(addProtBtn)

    const modal = await screen.findByTestId('start-handover-modal')
    expect(modal).toHaveTextContent(/already running/i)
    const cancelButtons = within(modal).getAllByRole('button', {
      name: /^Cancel$/i,
    })
    fireEvent.click(cancelButtons[cancelButtons.length - 1])
    expect(api.startTrader).not.toHaveBeenCalled()
  })

  it('opens real WorkspaceCopilotPanel on Ask NOFXi with focus context and revalidates workspace SWR on proposal confirm', async () => {
    const proposal: ActionProposal = {
      proposal_id: 'prop_ws_1',
      action_kind: 'trader.stop',
      target_name: 'Alpha',
      diff: [
        {
          field: 'is_running',
          before: 'running',
          after: 'stopped',
        },
      ],
      warnings: [],
      params: {},
      affected_traders: [
        { trader_id: 'running-2222', trader_name: 'Alpha', is_running: true },
      ],
      options: [
        { key: 'confirm', style: 'danger' },
        { key: 'cancel', style: 'secondary' },
      ],
      expires_at: '2099-01-01T12:05:00Z',
      status: 'pending',
    }

    vi.mocked(api.getAgentSession).mockResolvedValue({
      session_version: 0,
      channel: 'web',
      tasks: [],
    })
    vi.mocked(api.createAgentTask).mockResolvedValue({
      task_id: 'task-ws-1',
      state: 'queued',
      session_version: 0,
    })
    vi.mocked(api.subscribeAgentTaskEvents).mockImplementation(
      async ({ taskId, onFrame }) => {
        onFrame({
          type: 'event',
          session_version: 0,
          event: {
            task_id: taskId,
            seq: 1,
            attempt: 1,
            source_seq: 1,
            type: 'tool_granted',
            payload: JSON.stringify({
              call_id: 'c-1',
              kind: 'protection_status',
              state: 'running',
            }),
            size_bytes: 50,
            created_at: '2026-12-28T10:00:00Z',
          },
        })
        onFrame({
          type: 'event',
          session_version: 0,
          event: {
            task_id: taskId,
            seq: 2,
            attempt: 1,
            source_seq: 2,
            type: 'action_proposal',
            payload: JSON.stringify(proposal),
            size_bytes: 200,
            created_at: '2026-12-28T10:00:00Z',
          },
        })
        onFrame({
          type: 'event',
          session_version: 0,
          event: {
            task_id: taskId,
            seq: 3,
            attempt: 1,
            source_seq: 3,
            type: 'delta',
            payload: JSON.stringify({
              text: 'Please confirm to stop Alpha.',
            }),
            size_bytes: 40,
            created_at: '2026-12-28T10:00:01Z',
          },
        })
        onFrame({
          type: 'terminal',
          task_id: taskId,
          session_version: 0,
          seq: 4,
          state: 'completed',
          terminal_committed_at: '2026-12-28T10:00:02Z',
        })
      }
    )
    vi.mocked(api.getModelConfigs).mockResolvedValue([
      {
        id: 'openai',
        name: 'OpenAI',
        provider: 'openai',
        enabled: true,
        usable: true,
      },
    ])
    vi.mocked(api.confirmAgentProposal).mockResolvedValue({
      proposal_id: 'prop_ws_1',
      status: 'confirmed',
      action_kind: 'trader.stop',
      option: 'confirm',
      refresh_scopes: [
        'workspace_summary',
        'traders',
        'status',
        'positions',
        'trader:running-2222',
      ],
    })

    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    await screen.findByRole('heading', { name: /Alpha/ })

    const strip = screen.getByTestId('workspace-overview-strip')
    fireEvent.click(within(strip).getByRole('button', { name: /Close NOFXi/i }))
    expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()

    await openPositionRowAskNofxi('BTCUSDT')

    const focusBar = await screen.findByTestId('copilot-focus-bar')
    expect(focusBar).toHaveTextContent('Alpha')
    expect(focusBar).toHaveTextContent('Momentum')
    expect(focusBar).toHaveTextContent('BTCUSDT')

    fireEvent.click(screen.getByRole('button', { name: 'mock-switch-eth' }))
    expect(focusBar).toHaveTextContent('ETHUSDT')
    expect(focusBar).not.toHaveTextContent('BTCUSDT')

    const input = screen.getByPlaceholderText(
      /Ask NOFXi anything/i
    ) as HTMLTextAreaElement
    await waitFor(() => expect(input.value).toContain('BTCUSDT'))

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))

    const card = await screen.findByTestId('action-proposal-card-prop_ws_1')
    expect(api.createAgentTask).toHaveBeenCalledWith(
      expect.objectContaining({
        message: expect.stringContaining('BTCUSDT'),
        model_id: 'openai',
      }),
      expect.any(Object)
    )
    const summaryBefore = vi.mocked(api.getWorkspaceSummary).mock.calls.length
    const statusBefore = vi.mocked(api.getStatus).mock.calls.length
    const positionsBefore = vi.mocked(api.getPositions).mock.calls.length

    fireEvent.click(within(card).getByRole('button', { name: /^Confirm$/i }))

    await waitFor(() =>
      expect(api.confirmAgentProposal).toHaveBeenCalledWith(
        'prop_ws_1',
        { session_version: 0, option: 'confirm', target_trader_id: undefined, lang: 'en' },
        { token: 'jwt-token' }
      )
    )
    await waitFor(() => expect(card).toHaveTextContent('Stopped'))

    await waitFor(() => {
      expect(
        vi.mocked(api.getWorkspaceSummary).mock.calls.length
      ).toBeGreaterThan(summaryBefore)
      expect(vi.mocked(api.getStatus).mock.calls.length).toBeGreaterThan(
        statusBefore
      )
      expect(vi.mocked(api.getPositions).mock.calls.length).toBeGreaterThan(
        positionsBefore
      )
    })
  })

  it('skips recovery endpoint when no trader is restricted/recovering/failed and renders explicit choice controls with zero autonomous writes when restricted', async () => {
    const { unmount } = renderWorkspace({ initialPath: '/workspace' })
    await screen.findByTestId('overview-traders-table')
    expect(api.getWorkspaceRecovery).not.toHaveBeenCalled()
    unmount()

    vi.mocked(api.getWorkspaceSummary).mockResolvedValue({
      ...sampleSummary,
      traders: [
        {
          ...sampleSummary.traders[1],
          trader_id: 'tr-a',
          trader_name: 'Alpha',
          is_running: false,
          runtime_status: 'restricted',
          reason: 'multiple_desired_running',
          restricted_impact: 'acct-a:new_risk',
        },
        {
          ...sampleSummary.traders[0],
          trader_id: 'tr-b',
          trader_name: 'Bravo',
          is_running: false,
          runtime_status: 'restricted',
          reason: 'multiple_desired_running',
          restricted_impact: 'acct-a:new_risk',
        },
      ],
    })
    vi.mocked(api.getWorkspaceRecovery).mockResolvedValue({
      status: 'restricted',
      restricted_count: 2,
      failed_count: 0,
      conflict_count: 1,
      pending_count: 0,
      items: [],
      conflicts: [
        {
          account_key: 'acct-a',
          exchange_name: 'Gate（sub）',
          conflict_kind: 'multiple_desired_running',
          reason: 'two traders marked running',
          impact: 'acct-a:new_risk',
          autonomous_writes_paused: true,
          candidates: [
            {
              trader_id: 'tr-a',
              trader_name: 'Alpha',
              desired_state: 'running',
              runtime_status: 'restricted',
              run_strategy_version: 2,
            },
            {
              trader_id: 'tr-b',
              trader_name: 'Bravo',
              desired_state: 'running',
              runtime_status: 'restricted',
              run_strategy_version: 1,
            },
          ],
        },
      ],
    })

    renderWorkspace({ initialPath: '/workspace' })
    const panel = await screen.findByTestId('workspace-recovery-panel')
    expect(api.getWorkspaceRecovery).toHaveBeenCalledWith(true)
    expect(panel).toHaveTextContent('Autonomous writes paused')
    expect(panel).toHaveTextContent('Alpha')
    expect(panel).toHaveTextContent('Bravo')
    expect(api.resolveWorkspaceRecoveryConflict).not.toHaveBeenCalled()
    expect(api.startTrader).not.toHaveBeenCalled()
    expect(api.stopTrader).not.toHaveBeenCalled()

    const confirmBtn = within(panel).getByTestId('recovery-confirm-btn')
    expect(confirmBtn).toBeDisabled()

    fireEvent.click(within(panel).getByLabelText(/Keep Alpha and stop others/i))
    expect(api.resolveWorkspaceRecoveryConflict).not.toHaveBeenCalled()
    expect(confirmBtn).toBeEnabled()

    fireEvent.click(confirmBtn)
    await waitFor(() =>
      expect(api.resolveWorkspaceRecoveryConflict).toHaveBeenCalledTimes(1)
    )
    expect(api.resolveWorkspaceRecoveryConflict).toHaveBeenCalledWith(
      expect.objectContaining({
        account_key: 'acct-a',
        keep_trader_id: 'tr-a',
        stop_trader_ids: ['tr-b'],
        request_id: expect.stringMatching(/^req-/),
      })
    )
  })

  it('fetches recovery endpoint when recovery_attention_needed is true even if all traders are stopped', async () => {
    vi.mocked(api.getWorkspaceSummary).mockResolvedValue({
      ...sampleSummary,
      recovery_attention_needed: true,
      traders: [
        {
          ...sampleSummary.traders[0],
          trader_id: 'stopped-1111',
          is_running: false,
          runtime_status: 'stopped',
        },
      ],
    })
    vi.mocked(api.getWorkspaceRecovery).mockResolvedValue({
      status: 'restricted',
      restricted_count: 0,
      failed_count: 0,
      conflict_count: 1,
      pending_count: 0,
      items: [],
      conflicts: [
        {
          account_key: 'acct-ver',
          exchange_name: 'Gate',
          conflict_kind: 'version_unverified',
          reason: 'strategy version missing',
          autonomous_writes_paused: true,
          candidates: [],
        },
      ],
    })

    renderWorkspace({ initialPath: '/workspace' })
    const panel = await screen.findByTestId('workspace-recovery-panel')
    expect(api.getWorkspaceRecovery).toHaveBeenCalledWith(true)
    expect(panel).toHaveTextContent(/version/i)
  })
})

describe('T09 two-tier workspace shell and floating copilot (AC-01 / AC-02)', () => {
  beforeAll(() => {
    if (!window.ResizeObserver) {
      class ResizeObserverStub {
        observe() {}
        unobserve() {}
        disconnect() {}
      }
      window.ResizeObserver =
        ResizeObserverStub as unknown as typeof window.ResizeObserver
      globalThis.ResizeObserver = window.ResizeObserver
    }
  })

  function setInnerWidth(width: number) {
    Object.defineProperty(window, 'innerWidth', {
      writable: true,
      configurable: true,
      value: width,
    })
  }

  const readCopilotSize = () => {
    const slot = document.querySelector(
      '[data-panel-id="workspace-copilot-panel-slot"]'
    ) as HTMLElement | null
    expect(slot).not.toBeNull()
    return Number(slot!.getAttribute('data-panel-size') || slot!.style.flexGrow)
  }

  it.each([1024, 1506])(
    'renders non-modal rounded floating Resizable panel at %ipx with localized keyboard clamp, no 1100 branch and clean header',
    async (width) => {
      setInnerWidth(width)
      vi.mocked(api.getModelConfigs).mockResolvedValue([
        {
          id: 'openai',
          name: 'OpenAI',
          provider: 'openai',
          enabled: true,
          usable: true,
        },
      ])

      renderWorkspace({ initialPath: '/workspace?trader=running-2222' })

      const aside = await screen.findByTestId('workspace-copilot-panel')
      expect(aside.tagName).toBe('ASIDE')
      expect(aside).not.toHaveAttribute('role', 'dialog')
      expect(aside).not.toHaveAttribute('aria-modal')
      expect(aside).toHaveClass('rounded-2xl', 'border-border', 'bg-card', 'shadow')
      expect(aside.className).toContain('m-3')
      expect(aside.className).not.toContain('1100')
      expect(aside.className).not.toContain('w-[380px]')
      expect(aside.className).not.toContain('xl:w-[400px]')
      expect(screen.queryByTestId('workspace-copilot-backdrop')).toBeNull()

      const inner = screen.getByTestId('workspace-copilot-inner')
      expect(
        within(inner).queryByText(/Context-bound trading copilot|上下文绑定的交易副驾驶/)
      ).toBeNull()
      expect(inner.querySelectorAll('.lucide-sparkles')).toHaveLength(0)
      expect(
        screen.queryByText(/NOFXi may make mistakes|NOFXi 可能会出错/)
      ).toBeNull()

      const strip = screen.getByTestId('workspace-overview-strip')
      expect(within(strip).getByText('All Overview')).toBeInTheDocument()
      expect(
        within(strip).getByRole('button', { name: 'Create trader' })
      ).toBeInTheDocument()

      const separator = screen.getByRole('separator', {
        name: 'Resize assistant panel',
      })
      expect(separator).toHaveAttribute('tabindex', '0')
      separator.focus()
      expect(separator).toHaveFocus()

      const initialSize = readCopilotSize()
      fireEvent.keyDown(separator, { key: 'ArrowLeft' })
      const widerSize = readCopilotSize()
      expect(widerSize).toBeGreaterThan(initialSize)

      for (let i = 0; i < 40; i += 1) {
        fireEvent.keyDown(separator, { key: 'ArrowLeft' })
      }
      const maxBound = readCopilotSize()
      for (let i = 0; i < 10; i += 1) {
        fireEvent.keyDown(separator, { key: 'ArrowLeft' })
      }
      expect(readCopilotSize()).toBeCloseTo(maxBound, 0)
      expect(maxBound).toBeLessThanOrEqual(50)

      fireEvent.keyDown(separator, { key: 'End' })
      const minBound = readCopilotSize()
      expect(minBound).toBeLessThan(maxBound)
      expect(minBound).toBeGreaterThan(0)
      for (let i = 0; i < 30; i += 1) {
        fireEvent.keyDown(separator, { key: 'ArrowRight' })
      }
      expect(readCopilotSize()).toBeCloseTo(minBound, 0)

      fireEvent.keyDown(separator, { key: 'Home' })
      expect(readCopilotSize()).toBeCloseTo(maxBound, 0)

      fireEvent.keyDown(window, { key: 'k', metaKey: true })
      expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
      expect(screen.queryByRole('separator')).toBeNull()
      const mainSlot = document.querySelector(
        '[data-panel-id="workspace-main"]'
      ) as HTMLElement | null
      expect(mainSlot).not.toBeNull()
      expect(document.querySelectorAll('[data-panel]')).toHaveLength(1)
      expect(mainSlot!.style.flexGrow).toBe('1')

      fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
      expect(await screen.findByTestId('workspace-copilot-panel')).toBeInTheDocument()
    }
  )

  it('folded desktop panel leaves zero hidden focusable copilot buttons in DOM', async () => {
    setInnerWidth(1440)
    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    await screen.findByTestId('workspace-copilot-panel')

    fireEvent.keyDown(window, { key: 'k', metaKey: true })
    expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
    expect(screen.queryByTestId('workspace-copilot-inner')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Close NOFXi' })).toBeNull()
  })

  it.each([1023, 390])(
    'renders labelled focus-managed Sheet below 1024 at %ipx with one localized close button and focus return to strip toggle',
    async (width) => {
      setInnerWidth(width)
      renderWorkspace({ initialPath: '/workspace?view=overview' })

      expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
      const strip = screen.getByTestId('workspace-overview-strip')
      const stripToggle = within(strip).getByRole('button', {
        name: 'Open NOFXi',
      }) as HTMLButtonElement
      expect(stripToggle).toBeEnabled()

      fireEvent.click(stripToggle)

      const dialog = await screen.findByRole('dialog', { name: 'NOFXi' })
      expect(dialog.getAttribute('data-testid')).toBe('workspace-copilot-panel')
      expect(dialog).toHaveAttribute('aria-modal', 'true')
      expect(
        within(dialog).getByRole('heading', { name: 'NOFXi' })
      ).toBeInTheDocument()
      expect(
        within(dialog).getAllByRole('button', { name: 'Close NOFXi' })
      ).toHaveLength(1)
      const directButtons = Array.from(dialog.children).filter(
        (el) => el.tagName === 'BUTTON' && el.classList.contains('absolute')
      )
      expect(directButtons).toHaveLength(1)
      expect(directButtons[0].textContent?.trim()).toBe('Close')
      expect(dialog.className).toContain('[&>button.absolute]:hidden')

      await waitFor(() =>
        expect(dialog.contains(document.activeElement)).toBe(true)
      )
      expect(stripToggle).toBeEnabled()
      expect(stripToggle.getAttribute('aria-expanded')).toBe('true')
    expect(strip.closest('[aria-hidden="true"]')).not.toBeNull()

    for (let i = 0; i < 12; i += 1) {
      fireEvent.keyDown(document.activeElement || document.body, {
        key: 'Tab',
      })
      expect(dialog.contains(document.activeElement)).toBe(true)
    }
    for (let i = 0; i < 5; i += 1) {
      fireEvent.keyDown(document.activeElement || document.body, {
        key: 'Tab',
        shiftKey: true,
      })
      expect(dialog.contains(document.activeElement)).toBe(true)
    }

    const textarea = within(dialog).getByRole('textbox')
    fireEvent.keyDown(textarea, {
      key: 'Escape',
      isComposing: true,
    })
    expect(dialog).toBeInTheDocument()
    fireEvent.keyDown(textarea, {
      key: 'Escape',
      keyCode: 229,
    })
    expect(dialog).toBeInTheDocument()

      fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
      await waitFor(() =>
        expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
      )
      await waitFor(() => expect(stripToggle).toHaveFocus())
      expect(stripToggle.getAttribute('aria-expanded')).toBe('false')
      expect(stripToggle).toBeEnabled()
    }
  )

  it('mouse pointer drag on separator changes copilot width and clamps to min/max preserving main area', async () => {
    setInnerWidth(1024)
    renderWorkspace({ initialPath: '/workspace?trader=running-2222' })
    await screen.findByTestId('workspace-copilot-panel')

    const group = document.querySelector(
      '[data-panel-group="true"], [data-panel-group]'
    ) as HTMLElement | null
    expect(group).not.toBeNull()
    group!.getBoundingClientRect = () =>
      ({
        width: 1024,
        height: 900,
        left: 0,
        top: 0,
        right: 1024,
        bottom: 900,
        x: 0,
        y: 0,
        toJSON() {},
      }) as DOMRect

    const separator = screen.getByRole('separator', {
      name: 'Resize assistant panel',
    })
    const handleCenterX = () => {
      const mainPanel = document.querySelector(
        '[data-panel-id="workspace-main"]'
      ) as HTMLElement | null
      const mainPct = Number(mainPanel?.getAttribute('data-panel-size') || '0')
      return (mainPct / 100) * 1024
    }
    separator.getBoundingClientRect = () => {
      const left = handleCenterX() - 4
      return {
        width: 8,
        height: 600,
        left,
        top: 124,
        right: left + 8,
        bottom: 724,
        x: left,
        y: 124,
        toJSON() {},
      } as DOMRect
    }

    const firePointer = (
      target: EventTarget,
      type: string,
      clientX: number,
      buttons: number
    ) => {
      act(() => {
        const ev = new MouseEvent(type, {
          bubbles: true,
          cancelable: true,
          clientX,
          clientY: 200,
          button: 0,
          buttons,
        })
        Object.defineProperty(ev, 'isPrimary', { value: true })
        target.dispatchEvent(ev)
      })
    }

    const startSize = readCopilotSize()
    const c0 = handleCenterX()
    firePointer(document.body, 'pointermove', c0, 0)
    firePointer(separator, 'pointerdown', c0, 1)
    firePointer(document.body, 'pointermove', c0 - 100, 1)
    firePointer(document.body, 'pointerup', c0 - 100, 0)

    const draggedSize = readCopilotSize()
    expect(draggedSize).toBeGreaterThan(startSize)

    const c1 = handleCenterX()
    firePointer(separator, 'pointerdown', c1, 1)
    firePointer(document.body, 'pointermove', c1 - 5000, 1)
    firePointer(document.body, 'pointerup', c1 - 5000, 0)
    const maxDragSize = readCopilotSize()
    expect(maxDragSize).toBeLessThanOrEqual(50)

    const c2 = handleCenterX()
    firePointer(separator, 'pointerdown', c2, 1)
    firePointer(document.body, 'pointermove', c2 + 5000, 1)
    firePointer(document.body, 'pointerup', c2 + 5000, 0)
    const minDragSize = readCopilotSize()
    expect(minDragSize).toBeLessThan(maxDragSize)
    expect(minDragSize).toBeGreaterThanOrEqual(30)

    // Cross-check pointer extremes against keyboard Home/End extremes.
    fireEvent.keyDown(separator, { key: 'End' })
    expect(readCopilotSize()).toBeCloseTo(minDragSize, 0)
    fireEvent.keyDown(separator, { key: 'Home' })
    expect(readCopilotSize()).toBeCloseTo(maxDragSize, 0)
  })

  it('ignores IME composition Escape on window and on narrow drawer', async () => {
    setInnerWidth(1023)
    renderWorkspace({ initialPath: '/workspace?view=overview' })
    const strip = screen.getByTestId('workspace-overview-strip')
    fireEvent.click(
      within(strip).getByRole('button', { name: 'Open NOFXi' })
    )
    await screen.findByRole('dialog', { name: 'NOFXi' })

    const composingEscape = new KeyboardEvent('keydown', {
      key: 'Escape',
      bubbles: true,
      cancelable: true,
      isComposing: true,
    })
    fireEvent(window, composingEscape)
    expect(screen.getByTestId('workspace-copilot-panel')).toBeInTheDocument()

    const key229 = new KeyboardEvent('keydown', {
      key: 'Escape',
      keyCode: 229,
      bubbles: true,
      cancelable: true,
    } as KeyboardEventInit)
    fireEvent(window, key229)
    expect(screen.getByTestId('workspace-copilot-panel')).toBeInTheDocument()
  })

  it.each([
    { width: 1205, zoom: '1506@125%' },
    { width: 1024, zoom: '1280@125%' },
    { width: 1004, zoom: '1506@150%' },
    { width: 853, zoom: '1280@150%' },
    { width: 753, zoom: '1506@200%' },
    { width: 640, zoom: '1280@200%' },
  ])(
    'adapts shell to live CSS innerWidth at $zoom (effective ${width}px)',
    async ({ width }) => {
      setInnerWidth(width)
      vi.mocked(api.getModelConfigs).mockResolvedValue([
        {
          id: 'openai',
          name: 'OpenAI',
          provider: 'openai',
          enabled: true,
          usable: true,
        },
      ])
      renderWorkspace({ initialPath: '/workspace?view=overview' })

      if (width >= 1024) {
        const aside = await screen.findByTestId('workspace-copilot-panel')
        expect(aside.tagName).toBe('ASIDE')
        expect(screen.getByRole('separator')).toBeInTheDocument()
        expect(screen.queryByRole('dialog')).toBeNull()
      } else {
        expect(screen.queryByTestId('workspace-copilot-panel')).toBeNull()
        const strip = screen.getByTestId('workspace-overview-strip')
        fireEvent.click(
          within(strip).getByRole('button', { name: 'Open NOFXi' })
        )
        const dialog = await screen.findByRole('dialog', { name: 'NOFXi' })
        expect(within(dialog).getByRole('textbox')).toBeInTheDocument()
        expect(
          within(dialog).getByRole('button', { name: 'Send' })
        ).toBeInTheDocument()
        expect(
          within(dialog).getByRole('button', { name: 'OpenAI' })
        ).toBeInTheDocument()
      }
    }
  )

  it.each([390, 1023])(
    'keeps narrow main content wrapper flex-grow contract so inline-size container cannot collapse at %ipx',
    async (width) => {
      setInnerWidth(width)
      renderWorkspace({ initialPath: '/workspace?trader=running-2222' })

      const stage = await screen.findByTestId('workspace-trader-stage')
      const mainWrapper = stage.closest(
        '.\\@container'
      ) as HTMLElement | null
      expect(mainWrapper).not.toBeNull()

      const strip = screen.getByTestId('workspace-overview-strip')
      const flexRow = strip?.parentElement
        ?.nextElementSibling as HTMLElement | null
      expect(flexRow).not.toBeNull()
      expect(flexRow!.classList.contains('flex')).toBe(true)
      expect(flexRow!.classList.contains('flex-col')).toBe(false)
      expect(mainWrapper!.parentElement).toBe(flexRow)
      expect(mainWrapper!.closest('[data-panel]')).toBeNull()

      // @container applies inline-size containment (zero intrinsic inline
      // width), so as a row flex item the main wrapper must grow and shrink.
      expect(mainWrapper!).toHaveClass('flex-1')
      expect(mainWrapper!).toHaveClass('min-w-0')
      expect(mainWrapper!.className).not.toMatch(
        /(?:^|\s)(?:flex-none|w-0|w-\[[^\]]+\])(?=\s|$)/
      )
    }
  )

  it('keeps narrow overview main content flex-grow contract inside row flex shell', async () => {
    setInnerWidth(390)
    renderWorkspace({ initialPath: '/workspace?view=overview' })

    const overviewHeading = await screen.findByRole('heading', {
      level: 1,
      name: 'Portfolio Overview',
    })
    const mainWrapper = overviewHeading.closest(
      '.\\@container'
    ) as HTMLElement | null
    expect(mainWrapper).not.toBeNull()
    const strip = screen.getByTestId('workspace-overview-strip')
    const flexRow = strip?.parentElement
      ?.nextElementSibling as HTMLElement | null
    expect(flexRow).not.toBeNull()
    expect(flexRow!.classList.contains('flex')).toBe(true)
    expect(mainWrapper!.parentElement).toBe(flexRow)
    expect(mainWrapper!).toHaveClass('flex-1')
    expect(mainWrapper!).toHaveClass('min-w-0')
    expect(mainWrapper!.className).not.toMatch(
      /(?:^|\s)(?:flex-none|w-0|w-\[[^\]]+\])(?=\s|$)/
    )
  })
})

describe('WorkspacePage T13 exact-id deep links', () => {
  function renderWithFocus(initialPath: string) {
    return renderWorkspace({
      initialPath,
      renderCopilot: (props) => (
        <div data-testid="focus-probe">
          {props.focusContext.view_mode}|{props.focusContext.trader_id ?? 'none'}
        </div>
      ),
    })
  }

  it('selects exact full ID among duplicate names and shared prefixes', async () => {
    const first = {
      ...sampleSummary.traders[1],
      trader_id: 'abcd-1111-first',
      trader_name: 'DupName',
      strategy_name: 'StrategyOne',
      is_running: true,
    }
    const second = {
      ...sampleSummary.traders[0],
      trader_id: 'abcd-2222-second',
      trader_name: 'DupName',
      strategy_name: 'StrategyTwo',
      is_running: false,
    }
    vi.mocked(api.getWorkspaceSummary).mockResolvedValue({
      ...sampleSummary,
      traders: [first, second],
    })

    renderWithFocus('/workspace?trader=abcd-2222-second')
    expect(
      await screen.findByTestId('workspace-trader-stage')
    ).toHaveTextContent('StrategyTwo')
    expect(screen.getByTestId('focus-probe')).toHaveTextContent(
      'trader|abcd-2222-second'
    )
    expect(screen.getByTestId('workspace-location').textContent).toBe(
      '/workspace?trader=abcd-2222-second'
    )
  })

  it('gives view=overview priority over valid trader param without rewriting URL', async () => {
    renderWithFocus('/workspace?view=overview&trader=stopped-1111')
    expect(
      await screen.findByTestId('overview-traders-table')
    ).toBeInTheDocument()
    expect(screen.queryByTestId('workspace-trader-stage')).toBeNull()
    expect(screen.getByTestId('focus-probe')).toHaveTextContent('overview|none')
    expect(screen.getByTestId('workspace-location').textContent).toBe(
      '/workspace?view=overview&trader=stopped-1111'
    )
    expect(api.getStatus).not.toHaveBeenCalled()
  })

  it.each([
    '/workspace?trader=Beta',
    '/workspace?trader=Beta-stop',
    '/workspace?trader=stopped-111',
    '/workspace?trader=%20stopped-1111%20',
    '/workspace?trader=stopped-1111%20',
    '/workspace?trader=',
    '/workspace?trader=%20%20',
    '/workspace?trader=stopped-1111&trader=running-2222',
    '/workspace?trader=other-user-secret-999',
  ])('resets invalid trader deep link to overview: %s', async (initialPath) => {
    renderWithFocus(initialPath)
    await waitFor(() =>
      expect(screen.getByTestId('workspace-location').textContent).toBe(
        '/workspace?view=overview'
      )
    )
    expect(screen.getByTestId('focus-probe')).toHaveTextContent('overview|none')
    expect(screen.queryByTestId('workspace-trader-stage')).toBeNull()
    expect(api.getStatus).not.toHaveBeenCalled()
    expect(api.getAccount).not.toHaveBeenCalled()
    expect(api.getPositions).not.toHaveBeenCalled()
    const rawParam = decodeURIComponent(
      initialPath.split('trader=')[1].split('&')[0]
    )
    expect(
      vi.mocked(api.getStatus).mock.calls.every((c) => !String(c[0]).includes(rawParam))
    ).toBe(true)
    expect(
      vi.mocked(api.getAccount).mock.calls.every((c) => !String(c[0]).includes(rawParam))
    ).toBe(true)
    expect(
      vi.mocked(api.getPositions).mock.calls.every((c) => !String(c[0]).includes(rawParam))
    ).toBe(true)
  })

  it('resets trader deep link when loaded summary has zero owned traders', async () => {
    vi.mocked(api.getWorkspaceSummary).mockResolvedValue({
      ...sampleSummary,
      traders: [],
    })
    renderWithFocus('/workspace?trader=stopped-1111')
    await waitFor(() =>
      expect(screen.getByTestId('workspace-location').textContent).toBe(
        '/workspace?view=overview'
      )
    )
    expect(screen.getByTestId('focus-probe')).toHaveTextContent('overview|none')
    expect(api.getStatus).not.toHaveBeenCalled()
  })

  it('does not reset a valid trader deep link while summary is still loading', async () => {
    let resolveSummary!: (value: WorkspaceSummary) => void
    vi.mocked(api.getWorkspaceSummary).mockReturnValue(
      new Promise<WorkspaceSummary>((res) => {
        resolveSummary = res
      })
    )
    renderWithFocus('/workspace?trader=stopped-1111')

    await act(async () => {
      await new Promise((r) => setTimeout(r, 30))
    })
    expect(screen.getByTestId('workspace-location').textContent).toBe(
      '/workspace?trader=stopped-1111'
    )
    expect(api.getStatus).not.toHaveBeenCalled()

    await act(async () => {
      resolveSummary(sampleSummary)
    })
    expect(
      await screen.findByTestId('workspace-trader-stage')
    ).toBeInTheDocument()
    expect(screen.getByTestId('workspace-location').textContent).toBe(
      '/workspace?trader=stopped-1111'
    )
    expect(screen.getByTestId('focus-probe')).toHaveTextContent(
      'trader|stopped-1111'
    )
  })
})
