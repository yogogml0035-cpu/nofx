import { describe, expect, it } from 'vitest'
import type { HistoricalPosition, Position } from '../../types'
import {
  entrySourceLabel,
  feeView,
  firstSeenLabel,
  formatHoldingDuration,
  historicalAssociationView,
  marginBasisLabel,
  positionSourceCategory,
  positionSourceLabel,
  protectionView,
  statsWindowLabel,
} from './positionDisplay'

const currentPosition: Position = {
  symbol: 'BTCUSDT',
  side: 'long',
  entry_price: 59501.1,
  mark_price: 59528.2,
  quantity: 0.0001,
  leverage: 5,
  unrealized_pnl: 0.00271,
  unrealized_pnl_pct: 0.022,
  liquidation_price: 0,
  margin_used: 1.190022,
  entry_time_ms: 1795884704000,
  snapshot_time_ms: 1795884995000,
  holding_seconds: 204,
  entry_time_source: 'entry_fill',
  entry_fee: 0.002975055,
  exit_fee: 0.00297641,
  funding_fee: 0,
  funding_source: 'unavailable',
  funding_note: 'window=[...] pages=1 complete=false',
  stop_loss: 59430,
  take_profit: 60100,
  stop_order_id: '2126700339347329024',
  protection_status: 'both_active',
  protection_coverage_valid: true,
  protection_captured_at_ms: 1795884995000,
  protection_stale_after_ms: 90000,
  margin_basis: 'estimated',
  first_seen_ms: 1795884711845,
  first_seen_source: 'runtime',
}

const historyPosition: HistoricalPosition = {
  id: 10,
  trader_id: 'trader-1',
  exchange_id: 'ex-1',
  exchange_type: 'gate',
  symbol: 'BTCUSDT',
  side: 'LONG',
  quantity: 0.0001,
  entry_quantity: 0.0001,
  entry_price: 59501.1,
  entry_order_id: '899737058',
  entry_time: '2026-11-28T16:51:44Z',
  exit_price: 59528.2,
  exit_order_id: '899750000',
  exit_time: '2026-11-28T16:55:08Z',
  realized_pnl: -0.003241465,
  gross_pnl: 0.00271,
  net_pnl: -0.003241465,
  entry_fee: 0.002975055,
  exit_fee: 0.00297641,
  funding_fee: 0,
  funding_source: 'unavailable',
  pnl_source: 'exchange_fills',
  fee_source: 'fills',
  exit_source: 'model',
  open_decision_id: 175,
  close_decision_id: 176,
  stop_order_id: '2126700339347329024',
  stop_order_source: 'investigation_evidence',
  entry_time_source: 'entry_fill',
  run_id: 'run_1795707497343',
  source: 'model',
  source_note: '',
  leverage_source: 'decision',
  fee: 0.005951465,
  leverage: 5,
  status: 'CLOSED',
  close_reason: 'model',
  created_at: '2026-11-28T16:51:51Z',
  updated_at: '2026-11-28T16:55:09Z',
}

describe('position source classification', () => {
  it('按退出来源优先分类并给出可见标签', () => {
    expect(positionSourceCategory('model', 'model', '')).toBe('model')
    expect(positionSourceCategory('exchange_stop', 'model', '')).toBe(
      'exchange_stop'
    )
    expect(
      positionSourceCategory(
        'imported_legacy',
        'imported_legacy',
        'caller pending'
      )
    ).toBe('imported_legacy')
    expect(positionSourceCategory('dev_validation', 'dev_validation', '')).toBe(
      'dev_validation'
    )
    expect(positionSourceCategory('unattributed', 'model', '')).toBe(
      'unattributed'
    )
    expect(positionSourceCategory('', '', 'exit caller not identified')).toBe(
      'unattributed'
    )
    expect(positionSourceCategory('', '', '')).toBe('caller_pending')
    expect(positionSourceLabel('exchange_stop', 'model', '', 'en')).toBe(
      'Exchange stop'
    )
    expect(
      positionSourceLabel('imported_legacy', 'imported_legacy', '', 'zh')
    ).toBe('导入历史')
  })
})

describe('current position fields', () => {
  it('已付 entry/exit/funding 费用可见且保留小额精度', () => {
    const fees = feeView(currentPosition, 'en')
    expect(fees.entry).toBe('E 0.002975')
    expect(fees.exit).toBe('X 0.002976')
    expect(fees.funding).toBe('F 0')
  })

  it('保护状态严格区分全部 6 种状态与快照过期，绝不误报有效', () => {
    const freshNow = 1795884995000 + 10_000

    const both = protectionView(currentPosition, 'en', freshNow)
    expect(both.state).toBe('both_active')
    expect(both.tone).toBe('ok')
    expect(both.isFullyProtected).toBe(true)
    expect(both.stopLoss).toBe('59430')
    expect(both.takeProfit).toBe('60100')
    expect(both.status).toBe('both active')

    const slOnly = protectionView(
      {
        ...currentPosition,
        take_profit: 0,
        protection_status: 'sl_only',
        protection_coverage_valid: false,
        protection_reason: 'no open take-profit order for this side',
      },
      'en',
      freshNow
    )
    expect(slOnly.state).toBe('sl_only')
    expect(slOnly.tone).toBe('warn')
    expect(slOnly.isFullyProtected).toBe(false)
    expect(slOnly.status).toContain('SL only')
    expect(slOnly.status).not.toContain('both active')

    const tpOnly = protectionView(
      {
        ...currentPosition,
        stop_loss: 0,
        protection_status: 'tp_only',
        protection_coverage_valid: false,
        protection_reason: 'no open stop-loss order for this side',
      },
      'en',
      freshNow
    )
    expect(tpOnly.state).toBe('tp_only')
    expect(tpOnly.tone).toBe('danger')
    expect(tpOnly.isFullyProtected).toBe(false)
    expect(tpOnly.status).toContain('TP only')
    expect(tpOnly.status).not.toContain('both active')

    const missing = protectionView(
      {
        ...currentPosition,
        stop_loss: 0,
        take_profit: 0,
        protection_status: 'missing',
        protection_coverage_valid: false,
      },
      'en',
      freshNow
    )
    expect(missing.state).toBe('missing')
    expect(missing.tone).toBe('danger')
    expect(missing.isFullyProtected).toBe(false)
    expect(missing.status).toContain('missing')

    const unread = protectionView(
      {
        ...currentPosition,
        protection_status: 'unreadable',
        protection_coverage_valid: false,
        protection_reason: 'status unavailable',
      },
      'en',
      freshNow
    )
    expect(unread.state).toBe('unreadable')
    expect(unread.tone).toBe('danger')
    expect(unread.isFullyProtected).toBe(false)
    expect(unread.status).toContain('unreadable')
    expect(unread.status).toContain('status unavailable')

    const notCaptured = protectionView(
      {
        ...currentPosition,
        protection_captured_at_ms: undefined,
        protection_status: 'not_captured',
        protection_coverage_valid: false,
      },
      'en',
      freshNow
    )
    expect(notCaptured.state).toBe('not_captured')
    expect(notCaptured.tone).toBe('muted')
    expect(notCaptured.isFullyProtected).toBe(false)
    expect(notCaptured.status).toBe('not captured yet')

    const stale = protectionView(currentPosition, 'zh', 1795884995000 + 95_000)
    expect(stale.state).toBe('stale')
    expect(stale.tone).toBe('warn')
    expect(stale.isStale).toBe(true)
    expect(stale.isFullyProtected).toBe(false)
    expect(stale.status).toBe('快照已过期')

    const coverageInvalid = protectionView(
      {
        ...currentPosition,
        protection_status: 'both_active',
        protection_coverage_valid: false,
      },
      'en',
      freshNow
    )
    expect(coverageInvalid.isFullyProtected).toBe(false)
    expect(coverageInvalid.tone).toBe('danger')
  })

  it('保证金口径显示估算、首见时间与入场来源可见', () => {
    expect(marginBasisLabel(currentPosition, 'en')).toContain('estimated')
    expect(marginBasisLabel(currentPosition, 'zh')).toContain('估算')
    expect(firstSeenLabel(currentPosition, 'en')).toContain('runtime')
    expect(entrySourceLabel(currentPosition)).toBe('entry_fill')
  })

  it('formatHoldingDuration formats seconds, minutes, hours, and guards invalid inputs', () => {
    expect(formatHoldingDuration(undefined)).toBe('-')
    expect(formatHoldingDuration(-1)).toBe('-')
    expect(formatHoldingDuration(Number.NaN)).toBe('-')
    expect(formatHoldingDuration(42)).toBe('42s')
    expect(formatHoldingDuration(204)).toBe('3m24s')
    expect(formatHoldingDuration(3665)).toBe('1h01m05s')
  })
})

describe('historical position associations', () => {
  it('来源、开/平决策 ID 与订单/成交/条件单关联均可见', () => {
    const view = historicalAssociationView(historyPosition, 'en')
    expect(view.source).toBe('Model decision')
    expect(view.decisions).toBe('open #175 · close #176')
    expect(view.links).toEqual([
      'Entry trade: 899737058',
      'Exit order: 899750000',
      'Stop order: 2126700339347329024 (investigation_evidence)',
    ])
  })

  it('统计范围包含 trader、窗口起止与资金基线', () => {
    const text = statsWindowLabel(
      'trader-1',
      {
        scope: 'all_closed',
        window_start_ms: 1795884704000,
        window_end_ms: 1795914067000,
        initial_balance: 107.33652649,
        pnl_basis: 'net',
      },
      'en'
    )
    expect(text).toContain('trader-1')
    expect(text).toContain('all runs')
    expect(text).toContain('Baseline 107.33652649 USDT')
    expect(text).toContain('net')
  })
})
