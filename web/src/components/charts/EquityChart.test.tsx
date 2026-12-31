import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import type {
  AccountInfo,
  WorkspaceEquityHistoryBatchResponse,
} from '../../types'
import { EquityChart } from './EquityChart'

const h = vi.hoisted(() => ({
  language: 'zh' as 'zh' | 'en',
  batch: undefined as WorkspaceEquityHistoryBatchResponse | undefined,
  account: undefined as AccountInfo | undefined,
  error: undefined as Error | undefined,
  isLoading: false,
}))

vi.mock('swr', () => ({
  default: (key: string | null) => {
    if (!key) return { data: undefined, error: undefined, isLoading: false }
    if (key.startsWith('equity-history-')) {
      return { data: h.batch, error: h.error, isLoading: h.isLoading }
    }
    if (key.startsWith('account-')) {
      return { data: h.account, error: undefined, isLoading: false }
    }
    return { data: undefined, error: undefined, isLoading: false }
  },
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ user: { id: 'user-1' }, token: 'token-1' }),
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language, setLanguage: vi.fn() }),
}))

vi.mock('../../lib/api', () => ({
  api: {
    getWorkspaceEquityHistoryBatch: vi.fn(),
    getAccount: vi.fn(),
  },
}))

vi.mock('recharts', () => ({
  ResponsiveContainer: ({ children }: { children: React.ReactNode }) => (
    <div data-testid="equity-responsive-container">{children}</div>
  ),
  LineChart: ({ children }: { children: React.ReactNode }) => (
    <div data-testid="equity-line-chart">{children}</div>
  ),
  Line: () => null,
  XAxis: () => null,
  YAxis: () => null,
  CartesianGrid: () => null,
  Tooltip: () => null,
  ReferenceLine: () => null,
}))

function makeBatch(): WorkspaceEquityHistoryBatchResponse {
  return {
    from: '2026-12-22T10:00:00Z',
    to: '2026-12-29T10:00:00Z',
    hours: 168,
    revision: 1,
    count: 1,
    complete: true,
    known_subtotal: '12.50',
    pending_review: false,
    gaps: [],
    traders: {
      'trader-1': {
        trader_id: 'trader-1',
        trader_name: 'Alpha',
        shared_account: false,
        complete: true,
        amount_known: true,
        state: 'known',
        net: '12.50',
        known_subtotal: '12.50',
        return: 0.0125,
        start: '2026-12-22T10:00:00Z',
        end: '2026-12-29T10:00:00Z',
        gaps: [],
        segments: [
          {
            start: '2026-12-22T10:00:00Z',
            end: '2026-12-29T10:00:00Z',
            shared_account: false,
            complete: true,
            amount_known: true,
            state: 'known',
            net: '12.50',
            known_subtotal: '12.50',
            gaps: [],
            points: [
              { timestamp: '2026-12-22T10:00:00Z', net: '0' },
              { timestamp: '2026-12-29T10:00:00Z', net: '12.50' },
            ],
          },
        ],
      },
    },
  }
}

function accountWith(totalEquity: unknown): AccountInfo {
  return {
    total_equity: totalEquity as number,
    wallet_balance: 10000,
    unrealized_profit: 0,
    available_balance: 9000,
    total_pnl: 12.5,
    total_pnl_pct: 0.12,
    initial_balance: 10000,
    daily_pnl: 12.5,
    position_count: 0,
    margin_used: 0,
    margin_used_pct: 0,
  }
}

describe('EquityChart unknown equity truth and localized error', () => {
  beforeEach(() => {
    h.language = 'zh'
    h.batch = makeBatch()
    h.account = accountWith(10000)
    h.error = undefined
    h.isLoading = false
  })

  it('shows -- instead of 0.00 when account is missing, partial, or non-finite', () => {
    for (const acct of [
      undefined,
      {} as AccountInfo,
      accountWith(NaN),
      accountWith(Number.POSITIVE_INFINITY),
    ]) {
      h.account = acct
      const { unmount, container } = render(<EquityChart traderId="trader-1" />)
      expect(container.textContent).not.toContain('0.00')
      expect(container.textContent).toContain('--')
      unmount()
    }
  })

  it('renders 0.00 for a verified real zero equity and 10000.00 for real equity', () => {
    h.account = accountWith(0)
    const { container, unmount } = render(<EquityChart traderId="trader-1" />)
    expect(container.textContent).toContain('0.00')
    unmount()

    h.account = accountWith(10000)
    const real = render(<EquityChart traderId="trader-1" />)
    expect(real.container.textContent).toContain('10000.00')
  })

  it('renders localized loading error without raw error.message internals', () => {
    h.error = new Error('dial tcp 10.0.0.9:443 i/o timeout ECONNRESET')
    render(<EquityChart traderId="trader-1" />)
    expect(screen.getByText('图表数据加载失败')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('dial tcp')
    expect(document.body.textContent).not.toContain('10.0.0.9')
    expect(document.body.textContent).not.toContain('ECONNRESET')
  })
})
