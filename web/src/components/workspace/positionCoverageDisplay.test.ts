import { describe, expect, it } from 'vitest'
import type { StartContextPosition } from '../../types'
import {
  buildPositionCoverageDisplay,
  type CoverageDisplayPosition,
} from './positionCoverageDisplay'

const NOW = 1_800_000_000_000

function makeLp(
  overrides: Partial<StartContextPosition> = {},
  protectionOverrides: Partial<StartContextPosition['protection']> = {},
  choices: StartContextPosition['handover']['choices'] = [
    'take_over',
    'manual_only',
    'close',
  ]
): StartContextPosition {
  return {
    lifecycle_id: 'lc-1',
    revision: 3,
    symbol: 'ETHUSDT',
    contract: 'ETHUSDT',
    side: 'short',
    quantity: 1.285,
    entry_price: 3100,
    mark_price: 3050,
    mark_time: NOW - 1000,
    origin: 'external',
    protection: {
      status: 'sl_only',
      stop_loss: 3300,
      take_profit: 0,
      coverage_valid: false,
      readable: true,
      position_quantity: 1.285,
      stop_loss_covered_quantity: 1.285,
      take_profit_covered_quantity: 0.64,
      observed_stop_loss_price: 3300,
      observed_take_profit_price: 2900,
      observed_stop_loss_quantity: 1.285,
      observed_take_profit_quantity: 0.64,
      issues: [{ code: 'coverage_short', params: { kind: 'take_profit' } }],
      ...protectionOverrides,
    },
    pending_orders: [],
    permissions: { visible: true, manage: true, add_risk: true },
    restriction: { type: '', until: 0, active: false },
    handover: { candidate: true, default: '', choices },
    exposure_known: true,
    conflict_pending: false,
    worst_case_exposure: 0,
    ...overrides,
  }
}

function partialTpPos(
  overrides: Partial<CoverageDisplayPosition> = {}
): CoverageDisplayPosition {
  return {
    symbol: 'ETHUSDT',
    side: 'short',
    quantity: 1.285,
    position_quantity: 1.285,
    stop_loss_covered_quantity: 1.285,
    take_profit_covered_quantity: 0.64,
    stop_loss: 3300,
    take_profit: 0,
    observed_stop_loss_price: 3300,
    observed_take_profit_price: 2900,
    protection_status: 'sl_only',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 2000,
    issues: [{ code: 'coverage_short', params: { kind: 'take_profit' } }],
    ...overrides,
  }
}

describe('buildPositionCoverageDisplay P4 partial take-profit 0.64 / 1.285', () => {
  it('renders exact zh partial TP coverage, unit ETH, partial price 2900, and never asks for stop-loss', () => {
    const view = buildPositionCoverageDisplay(partialTpPos(), {
      language: 'zh',
      nowMs: NOW,
      lp: makeLp(),
      hasAddProtectionHandler: true,
    })
    expect(view.tp.state).toBe('short')
    expect(view.tp.label).toBe('止盈覆盖不足 0.64 / 1.285 ETH')
    expect(view.tp.label).toContain('0.64 / 1.285')
    expect(view.tp.label).toContain('ETH')
    expect(view.tp.priceText).toBe('部分止盈价 2900.00')
    expect(view.tp.priceText).toContain('2900')
    expect(view.tp.priceText).not.toContain('部分止盈价 0')
    expect(view.sl.state).toBe('full')
    expect(view.sl.label).toBe('止损足额')
    expect(view.addProtectionAllowed).toBe(false)
    expect(view.tpEffectivePrice).not.toBe('0')
    expect(view.tpEffectivePrice).not.toBe('0.00')
    const all = JSON.stringify(view)
    expect(all).not.toContain('待补止损')
  })

  it('renders exact en TP coverage shortfall 0.64 / 1.285 ETH without Missing stop-loss / Needs stop-loss', () => {
    const view = buildPositionCoverageDisplay(partialTpPos(), {
      language: 'en',
      nowMs: NOW,
      lp: makeLp({
        handover: {
          candidate: true,
          default: '',
          choices: ['add_protection', 'take_over'],
        },
      }),
      hasAddProtectionHandler: true,
    })
    expect(view.tp.label).toBe('TP coverage shortfall 0.64 / 1.285 ETH')
    expect(view.tp.priceText).toBe('Partial TP price 2900.00')
    expect(view.sl.label).toBe('SL covered')
    expect(view.addProtectionAllowed).toBe(false)
    const all = JSON.stringify(view)
    expect(all).not.toContain('Missing stop-loss')
    expect(all).not.toContain('Needs stop-loss')
  })

  it('preserves numeric shortfall truth even when issues array is missing on partial TP', () => {
    const view = buildPositionCoverageDisplay(
      partialTpPos({ issues: [] }),
      { language: 'zh', nowMs: NOW }
    )
    expect(view.tp.state).toBe('short')
    expect(view.tp.label).toContain('0.64 / 1.285')
    expect(view.addProtectionAllowed).toBe(false)
  })

  it('never fabricates partial price when observed price is 0 or non-finite and takes take_profit fallback only when > 0', () => {
    const missingObs = buildPositionCoverageDisplay(
      partialTpPos({ observed_take_profit_price: 0, take_profit: 0 }),
      { language: 'zh', nowMs: NOW }
    )
    expect(missingObs.tp.priceText).toBe('部分保护价未采集')
    expect(missingObs.tpEffectivePrice).toBe('—')
    expect(missingObs.tpEffectivePrice).not.toBe('0')

    const fallbackPrice = buildPositionCoverageDisplay(
      partialTpPos({ observed_take_profit_price: 0, take_profit: 2950 }),
      { language: 'zh', nowMs: NOW }
    )
    expect(fallbackPrice.tpEffectivePrice).toBe('2950.00')
  })
})

describe('buildPositionCoverageDisplay P5/P6 addProtectionAllowed gate', () => {
  const trueSlMissingPos = partialTpPos({
    symbol: 'BTCUSDT',
    side: 'long',
    quantity: 0.25,
    position_quantity: 0.25,
    stop_loss_covered_quantity: 0,
    take_profit_covered_quantity: 0.25,
    stop_loss: 0,
    take_profit: 98000,
    observed_stop_loss_price: 0,
    observed_take_profit_price: 98000,
    protection_status: 'tp_only',
    issues: [{ code: 'missing', params: { kind: 'stop_loss' } }],
  })

  const slMissingLp = (
    protectionOverrides: Partial<StartContextPosition['protection']> = {}
  ) =>
    makeLp(
      { symbol: 'BTCUSDT' },
      { status: 'tp_only', coverage_valid: false, ...protectionOverrides },
      ['add_protection', 'close', 'manual_only']
    )

  it('allows add protection when SL is truly missing, readable, choices allow, and handler exists', () => {
    const view = buildPositionCoverageDisplay(trueSlMissingPos, {
      language: 'zh',
      nowMs: NOW,
      lp: slMissingLp(),
      hasAddProtectionHandler: true,
    })
    expect(view.sl.state).toBe('missing')
    expect(view.sl.label).toBe('待补止损')
    expect(view.addProtectionAllowed).toBe(true)
  })

  it('allows SL coverage_short (partial SL) when choices and readable allow', () => {
    const slShort = partialTpPos({
      stop_loss_covered_quantity: 0.5,
      take_profit_covered_quantity: 1.285,
      protection_status: 'tp_only',
      issues: [{ code: 'coverage_short', params: { kind: 'stop_loss' } }],
    })
    const view = buildPositionCoverageDisplay(slShort, {
      language: 'zh',
      nowMs: NOW,
      lp: makeLp(undefined, { status: 'tp_only' }, ['add_protection', 'close']),
      hasAddProtectionHandler: true,
    })
    expect(view.sl.state).toBe('short')
    expect(view.addProtectionAllowed).toBe(true)
  })

  const deniedCases: Array<{
    name: string
    basePos?: CoverageDisplayPosition
    pos?: Partial<CoverageDisplayPosition>
    lp?: StartContextPosition | null
    handler?: boolean
  }> = [
    {
      name: 'choices exclude add_protection',
      basePos: trueSlMissingPos,
      lp: makeLp(undefined, {}, ['take_over', 'manual_only', 'close']),
    },
    {
      name: 'missing handler callback',
      basePos: trueSlMissingPos,
      handler: false,
    },
    {
      name: 'missing lp',
      basePos: trueSlMissingPos,
      lp: null,
    },
    {
      name: 'lp.protection.readable is false (backend still offers add_protection)',
      basePos: trueSlMissingPos,
      pos: { protection_status: 'tp_only', issues: [] },
      lp: slMissingLp({ readable: false, status: 'unreadable' }),
    },
    {
      name: 'lp protection status unreadable',
      basePos: trueSlMissingPos,
      lp: slMissingLp({ readable: true, status: 'unreadable' }),
    },
    {
      name: 'pos protection_status not_captured',
      basePos: trueSlMissingPos,
      pos: {
        protection_status: 'not_captured',
        issues: [{ code: 'not_captured', params: {} }],
      },
    },
    {
      name: 'SL not_captured side issue',
      basePos: trueSlMissingPos,
      pos: {
        protection_status: 'sl_only',
        issues: [{ code: 'not_captured', params: { kind: 'stop_loss' } }],
      },
    },
    {
      name: 'SL wrong_side',
      basePos: trueSlMissingPos,
      pos: {
        protection_status: 'missing',
        stop_loss_covered_quantity: 0,
        issues: [{ code: 'wrong_side', params: { kind: 'stop_loss' } }],
      },
    },
    {
      name: 'SL stale snapshot',
      basePos: trueSlMissingPos,
      pos: { protection_captured_at_ms: NOW - 90_001 },
    },
    {
      name: 'only TP is short while SL full even with choices including add_protection',
      basePos: partialTpPos(),
      lp: makeLp(undefined, {}, ['add_protection', 'take_over']),
    },
  ]

  for (const tc of deniedCases) {
    it(`denies addProtectionAllowed when ${tc.name}`, () => {
      const view = buildPositionCoverageDisplay(
        { ...(tc.basePos ?? trueSlMissingPos), ...(tc.pos ?? {}) },
        {
          language: 'zh',
          nowMs: NOW,
          lp:
            tc.lp === undefined
              ? slMissingLp()
              : tc.lp,
          hasAddProtectionHandler: tc.handler ?? true,
        }
      )
      expect(view.addProtectionAllowed).toBe(false)
    })
  }
})

describe('buildPositionCoverageDisplay side states and legacy fixtures', () => {
  it('distinguishes unreadable, not_captured, stale, wrong_side, and two independent gaps without throwing on partial T03 fields', () => {
    const base = partialTpPos()
    const unreadable = buildPositionCoverageDisplay(
      { ...base, protection_status: 'unreadable', issues: [{ code: 'unreadable_quantity', params: { kind: 'stop_loss' } }] },
      { language: 'zh', nowMs: NOW }
    )
    expect(unreadable.sl.state).toBe('unreadable')
    expect(unreadable.sl.label).toBe('止损不可读')

    const notCaptured = buildPositionCoverageDisplay(
      { ...base, protection_status: 'not_captured', issues: [{ code: 'not_captured', params: {} }] },
      { language: 'zh', nowMs: NOW }
    )
    expect(notCaptured.sl.state).toBe('not_captured')
    expect(notCaptured.sl.label).toBe('尚未采集')
    expect(notCaptured.sl.label).not.toContain('待补止损')

    const stale = buildPositionCoverageDisplay(base, {
      language: 'zh',
      nowMs: NOW + 95_000,
    })
    expect(stale.sl.state).toBe('stale')
    expect(stale.sl.label).toBe('快照已过期')

    const customStaleAfter = buildPositionCoverageDisplay(
      { ...base, protection_stale_after_ms: 120_000 },
      { language: 'zh', nowMs: NOW + 95_000 }
    )
    expect(customStaleAfter.sl.state).not.toBe('stale')

    const bothMissing = buildPositionCoverageDisplay(
      {
        ...base,
        stop_loss_covered_quantity: 0,
        take_profit_covered_quantity: 0,
        issues: [
          { code: 'missing', params: { kind: 'stop_loss' } },
          { code: 'missing', params: { kind: 'take_profit' } },
        ],
      },
      { language: 'zh', nowMs: NOW }
    )
    expect(bothMissing.sl.state).toBe('missing')
    expect(bothMissing.tp.state).toBe('missing')
    expect(bothMissing.tp.label).toBe('止盈缺失')

    const bothWrongSide = buildPositionCoverageDisplay(
      {
        ...base,
        issues: [
          { code: 'wrong_side', params: { kind: 'stop_loss' } },
          { code: 'wrong_side', params: { kind: 'take_profit' } },
        ],
      },
      { language: 'zh', nowMs: NOW }
    )
    expect(bothWrongSide.sl.state).toBe('wrong_side')
    expect(bothWrongSide.tp.label).toBe('止盈触发价方向错误')
  })

  it('handles legacy fixtures without T03 fields without throwing or formatting undefined as 0', () => {
    const legacy: CoverageDisplayPosition = {
      symbol: 'BTCUSDT',
      side: 'long',
      quantity: 0.25,
      protection_status: 'tp_only',
      protection_captured_at_ms: NOW - 1000,
      stop_loss: 0,
      take_profit: 98000,
    }
    const view = buildPositionCoverageDisplay(legacy, {
      language: 'zh',
      nowMs: NOW,
    })
    expect(view.unit).toBe('BTC')
    expect(view.sl.state).toBe('missing')
    expect(view.sl.label).toBe('待补止损')
    expect(view.tp.state).toBe('full')
    expect(view.tpEffectivePrice).toBe('98000.00')
    expect(view.slEffectivePrice).toBe('—')
    expect(view.sl.coveredText).toBeNull()
    expect(JSON.stringify(view)).not.toContain('undefined')

    const unknownSymbol = buildPositionCoverageDisplay(
      { ...legacy, symbol: 'USDT', protection_status: 'unknown_enum' },
      { language: 'en', nowMs: NOW }
    )
    expect(unknownSymbol.unit).toBe('USDT')
    expect(unknownSymbol.sl.state).toBe('not_captured')
    expect(unknownSymbol.tp.state).toBe('not_captured')
  })

  it('extracts base unit for underscore pairs and BUSD/USD/USDC suffixes', () => {
    for (const [symbol, unit] of [
      ['BTC_USDT', 'BTC'],
      ['ETHUSDC', 'ETH'],
      ['SOLBUSD', 'SOL'],
      ['DOGEUSD', 'DOGE'],
    ] as const) {
      const view = buildPositionCoverageDisplay(
        { symbol, protection_status: 'both_active', protection_coverage_valid: true },
        { language: 'zh', nowMs: NOW }
      )
      expect(view.unit).toBe(unit)
      expect(view.sl.state).toBe('full')
      expect(view.tp.state).toBe('full')
    }
  })
})

describe('W-04 per-side unreadable with global protection_status', () => {
  it('keeps full SL proof when global unreadable comes from TP unreadable_quantity', () => {
    const pos: CoverageDisplayPosition = {
      symbol: 'ETHUSDT',
      side: 'short',
      quantity: 1.285,
      position_quantity: 1.285,
      stop_loss: 3500,
      stop_loss_covered_quantity: 1.285,
      take_profit_covered_quantity: 0,
      protection_status: 'unreadable',
      protection_coverage_valid: false,
      protection_captured_at_ms: NOW - 1000,
      issues: [
        { code: 'unreadable_quantity', params: { kind: 'take_profit' } },
      ],
    }
    const zh = buildPositionCoverageDisplay(pos, { language: 'zh', nowMs: NOW })
    expect(zh.sl.state).toBe('full')
    expect(zh.sl.label).toBe('止损足额')
    expect(zh.sl.coveredText).toBe('1.285 / 1.285 ETH')
    expect(zh.tp.state).toBe('unreadable')
    expect(zh.tp.label).toBe('止盈不可读')
    const en = buildPositionCoverageDisplay(pos, { language: 'en', nowMs: NOW })
    expect(en.sl.state).toBe('full')
    expect(en.tp.state).toBe('unreadable')
  })

  it('falls back to side unreadable without side proof and honors side coverage_short', () => {
    const noProof = buildPositionCoverageDisplay(
      {
        symbol: 'ETHUSDT',
        position_quantity: 1.285,
        protection_status: 'unreadable',
        issues: [
          { code: 'unreadable_quantity', params: { kind: 'take_profit' } },
        ],
      },
      { language: 'zh', nowMs: NOW }
    )
    expect(noProof.sl.state).toBe('unreadable')
    const partialSl = buildPositionCoverageDisplay(
      {
        symbol: 'ETHUSDT',
        position_quantity: 1.285,
        stop_loss: 3500,
        stop_loss_covered_quantity: 0.5,
        protection_status: 'unreadable',
        issues: [
          { code: 'coverage_short', params: { kind: 'stop_loss' } },
          { code: 'unreadable_quantity', params: { kind: 'take_profit' } },
        ],
      },
      { language: 'zh', nowMs: NOW }
    )
    expect(partialSl.sl.state).toBe('short')
    expect(partialSl.tp.state).toBe('unreadable')
  })
})

it('T11 R2 Case A: full SL proof stays full under global unreadable with empty issues', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 3500,
    stop_loss_covered_quantity: 1.285,
    take_profit: 0,
    take_profit_covered_quantity: 0,
    protection_status: 'unreadable',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [],
  }
  const zh = buildPositionCoverageDisplay(pos, { language: 'zh', nowMs: NOW })
  expect(zh.sl.state).toBe('full')
  expect(zh.sl.label).toBe('止损足额')
  expect(zh.sl.coveredText).toBe('1.285 / 1.285 ETH')
  expect(zh.tp.state).toBe('unreadable')
  const en = buildPositionCoverageDisplay(pos, { language: 'en', nowMs: NOW })
  expect(en.sl.state).toBe('full')
  expect(en.tp.state).toBe('unreadable')
})

it('T11 R2 Case B: full SL proof survives untyped global unreadable_quantity issue', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 3500,
    stop_loss_covered_quantity: 1.285,
    take_profit: 0,
    take_profit_covered_quantity: 0,
    protection_status: 'unreadable',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [{ code: 'unreadable_quantity', params: {} }],
  }
  const view = buildPositionCoverageDisplay(pos, { language: 'zh', nowMs: NOW })
  expect(view.sl.state).toBe('full')
  expect(view.sl.label).toBe('止损足额')
  expect(view.sl.coveredText).toBe('1.285 / 1.285 ETH')
  expect(view.tp.state).toBe('unreadable')
})

it('T11 R2 Case C: local SL coverage_short proof survives global unreadable without TP issue', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 3500,
    stop_loss_covered_quantity: 0.64,
    observed_stop_loss_price: 3450,
    take_profit: 2900,
    take_profit_covered_quantity: 1.285,
    protection_status: 'unreadable',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [{ code: 'coverage_short', params: { kind: 'stop_loss' } }],
  }
  const view = buildPositionCoverageDisplay(pos, { language: 'zh', nowMs: NOW })
  expect(view.sl.state).toBe('short')
  expect(view.sl.state).not.toBe('unreadable')
  expect(view.sl.coveredText).toBe('0.64 / 1.285 ETH')
  expect(view.sl.coveredText).toContain('0.64')
})

it('T11 R2 Case D: full TP proof stays full while proofless SL is unreadable', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 0,
    stop_loss_covered_quantity: 0,
    take_profit: 2900,
    take_profit_covered_quantity: 1.285,
    protection_status: 'unreadable',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [],
  }
  const zh = buildPositionCoverageDisplay(pos, { language: 'zh', nowMs: NOW })
  expect(zh.tp.state).toBe('full')
  expect(zh.tp.coveredText).toBe('1.285 / 1.285 ETH')
  expect(zh.sl.state).toBe('unreadable')
  const en = buildPositionCoverageDisplay(pos, { language: 'en', nowMs: NOW })
  expect(en.tp.state).toBe('full')
  expect(en.sl.state).toBe('unreadable')
})

it('T11 R2 positive control: typed SL unreadable_quantity wins over full SL qty', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 3500,
    stop_loss_covered_quantity: 1.285,
    take_profit: 2900,
    take_profit_covered_quantity: 1.285,
    protection_status: 'unreadable',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [{ code: 'unreadable_quantity', params: { kind: 'stop_loss' } }],
  }
  const lp = makeLp({}, { status: 'unreadable' }, ['take_over', 'add_protection', 'close'])
  const view = buildPositionCoverageDisplay(pos, {
    language: 'zh', nowMs: NOW, lp, hasAddProtectionHandler: true,
  })
  expect(view.sl.state).toBe('unreadable')
  expect(view.sl.label).toBe('止损不可读')
  expect(view.addProtectionAllowed).toBe(false)
})

it('T11 R2 positive control: global unreadable without side proof stays unreadable', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 0,
    stop_loss_covered_quantity: 0,
    take_profit: 0,
    take_profit_covered_quantity: 0,
    protection_status: 'unreadable',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [],
  }
  const lp = makeLp({}, { status: 'unreadable' }, ['take_over', 'add_protection', 'close'])
  const view = buildPositionCoverageDisplay(pos, {
    language: 'en', nowMs: NOW, lp, hasAddProtectionHandler: true,
  })
  expect(view.sl.state).toBe('unreadable')
  expect(view.sl.label).toBe('SL unreadable')
  expect(view.addProtectionAllowed).toBe(false)
})

it('T11 R2 positive control: lp readable false keeps side unreadable and blocks add', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 3500,
    stop_loss_covered_quantity: 0.64,
    take_profit: 2900,
    take_profit_covered_quantity: 1.285,
    protection_status: 'both_active',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [{ code: 'coverage_short', params: { kind: 'stop_loss' } }],
  }
  const lp = makeLp({}, { readable: false, status: 'unreadable' }, ['take_over', 'add_protection', 'close'])
  const view = buildPositionCoverageDisplay(pos, {
    language: 'zh', nowMs: NOW, lp, hasAddProtectionHandler: true,
  })
  expect(view.sl.state).toBe('unreadable')
  expect(view.addProtectionAllowed).toBe(false)
})

it('T11 R2 positive control: partial TP 0.64 of 1.285 keeps short evidence and blocks add', () => {
  const pos: CoverageDisplayPosition = {
    symbol: 'ETHUSDT',
    side: 'short',
    position_quantity: 1.285,
    stop_loss: 3500,
    stop_loss_covered_quantity: 1.285,
    take_profit: 2900,
    take_profit_covered_quantity: 0.64,
    observed_take_profit_price: 2900,
    protection_status: 'sl_only',
    protection_coverage_valid: false,
    protection_captured_at_ms: NOW - 1000,
    issues: [{ code: 'coverage_short', params: { kind: 'take_profit' } }],
  }
  const lp = makeLp({}, {}, ['take_over', 'add_protection', 'close'])
  const view = buildPositionCoverageDisplay(pos, {
    language: 'zh', nowMs: NOW, lp, hasAddProtectionHandler: true,
  })
  expect(view.tp.state).toBe('short')
  expect(view.tp.coveredText).toBe('0.64 / 1.285 ETH')
  expect(view.sl.state).toBe('full')
  expect(view.addProtectionAllowed).toBe(false)
})
