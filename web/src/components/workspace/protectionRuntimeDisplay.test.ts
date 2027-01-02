import { describe, expect, it } from 'vitest'
import {
  buildProtectionRuntimeDisplay,
  type ProtectionRuntimeInput,
} from './protectionRuntimeDisplay'

function baseInput(
  overrides: Partial<ProtectionRuntimeInput> = {}
): ProtectionRuntimeInput {
  return {
    isRunning: false,
    runtimeStatus: 'stopped',
    quietStopped: true,
    positionSnapshotKnown: true,
    positionCount: 0,
    pendingIntents: 0,
    pendingStopOps: 0,
    activeProtectionReplacements: 0,
    keeperState: 'active',
    protectionMonitorState: 'stopped',
    openBlocked: false,
    safeMode: false,
    alertReasons: [],
    ...overrides,
  }
}

describe('buildProtectionRuntimeDisplay P1 quiet-stopped strictness', () => {
  it('hides keeper and monitor noise only for verified quiet-stopped with zero counts', () => {
    const zh = buildProtectionRuntimeDisplay(baseInput(), 'zh')
    expect(zh.hideMonitorNoise).toBe(true)
    expect(zh.runtimeLabel).toBe('已停止')
    expect(zh.keeperLabel).toBeNull()
    expect(zh.riskItems).toEqual([])

    const en = buildProtectionRuntimeDisplay(baseInput(), 'en')
    expect(en.hideMonitorNoise).toBe(true)
    expect(en.runtimeLabel).toBe('Stopped')
    expect(en.keeperLabel).toBeNull()
    expect(en.riskItems).toEqual([])
  })

  it('allows legacy omitted numeric fields when quietStopped is strictly true and snapshot known', () => {
    const view = buildProtectionRuntimeDisplay(
      baseInput({
        positionCount: undefined,
        pendingIntents: undefined,
        pendingStopOps: undefined,
        activeProtectionReplacements: undefined,
      }),
      'zh'
    )
    expect(view.hideMonitorNoise).toBe(true)
  })

  const counterexamples: Array<{
    name: string
    overrides: Partial<ProtectionRuntimeInput>
  }> = [
    {
      name: 'quietStopped is undefined (legacy fixture omission)',
      overrides: { quietStopped: undefined },
    },
    {
      name: 'quietStopped is explicitly false',
      overrides: { quietStopped: false },
    },
    {
      name: 'positionCount > 0',
      overrides: {
        positionCount: 2,
        alertReasons: [{ code: 'position_count_nonzero', params: { count: '2' } }],
      },
    },
    {
      name: 'pendingIntents > 0',
      overrides: {
        pendingIntents: 1,
        alertReasons: [{ code: 'pending_intents', params: { count: '1' } }],
      },
    },
    {
      name: 'pendingStopOps > 0',
      overrides: {
        pendingStopOps: 1,
        alertReasons: [{ code: 'pending_stop_ops', params: { count: '1' } }],
      },
    },
    {
      name: 'activeProtectionReplacements > 0',
      overrides: {
        activeProtectionReplacements: 1,
        alertReasons: [
          { code: 'active_protection_replacements', params: { count: '1' } },
        ],
      },
    },
    {
      name: 'openBlocked is true even with zero positions',
      overrides: {
        openBlocked: true,
        alertReasons: [{ code: 'position_snapshot_unknown', params: {} }],
      },
    },
  ]

  for (const tc of counterexamples) {
    it(`does NOT hide monitor/keeper state when ${tc.name}`, () => {
      const view = buildProtectionRuntimeDisplay(
        baseInput(tc.overrides),
        'zh'
      )
      expect(view.hideMonitorNoise).toBe(false)
      expect(view.runtimeLabel).toBe('已停止')
      expect(view.keeperLabel).not.toBeNull()
    })
  }

  it('P1b: flat unknown-snapshot stop omits keeper label and injects snapshot-unknown reason without claiming quiet safety', () => {
    for (const keeperState of [undefined, '', 'active']) {
      const view = buildProtectionRuntimeDisplay(
        baseInput({
          quietStopped: false,
          positionCount: 0,
          positionSnapshotKnown: false,
          keeperState,
          alertReasons: [],
        }),
        'zh'
      )
      expect(view.keeperLabel).toBeNull()
      expect(view.keeperTone).toBe('neutral')
      expect(view.hideMonitorNoise).toBe(false)
      expect(view.runtimeLabel).toBe('已停止')
      expect(view.riskItems.map((i) => i.text)).toEqual(['持仓快照状态未知'])
    }

    const deduped = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 0,
        positionSnapshotKnown: false,
        keeperState: '',
        alertReasons: [{ code: 'position_snapshot_unknown', params: {} }],
      }),
      'zh'
    )
    expect(deduped.riskItems.map((i) => i.text)).toEqual(['持仓快照状态未知'])

    const blocked = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 0,
        positionSnapshotKnown: false,
        keeperState: '',
        openBlocked: true,
        safeMode: true,
        alertReasons: [],
      }),
      'zh'
    )
    expect(blocked.keeperLabel).toBeNull()
    expect(blocked.openBlockedLabel).toBe('禁开仓')
    expect(blocked.safeModeLabel).not.toBeNull()
    expect(blocked.riskItems.map((i) => i.text)).toContain('持仓快照状态未知')

    const en = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 0,
        positionSnapshotKnown: false,
        keeperState: undefined,
        alertReasons: [],
      }),
      'en'
    )
    expect(en.keeperLabel).toBeNull()
    expect(en.riskItems.map((i) => i.text)).toEqual(['Position snapshot unknown'])
  })

  it('P1b narrow scope: non-flat or interrupted/unknown keeper keeps keeper label and does not inject extra reason items', () => {
    const nonFlat = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 1,
        positionSnapshotKnown: false,
        keeperState: 'active',
        alertReasons: [],
      }),
      'zh'
    )
    expect(nonFlat.keeperLabel).toBe('守护状态未知')
    expect(nonFlat.keeperTone).toBe('warning')
    expect(nonFlat.riskItems).toEqual([])

    const unknownKeeper = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 0,
        positionSnapshotKnown: false,
        keeperState: 'unknown',
        alertReasons: [],
      }),
      'zh'
    )
    expect(unknownKeeper.keeperLabel).toBe('守护状态未知')
    expect(unknownKeeper.riskItems).toEqual([])

    const interruptedKeeper = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 0,
        positionSnapshotKnown: false,
        keeperState: 'interrupted',
        alertReasons: [],
      }),
      'zh'
    )
    expect(interruptedKeeper.keeperLabel).toBe('守护中断')
    expect(interruptedKeeper.riskItems).toEqual([])

    const knownSnapshotNoKeeper = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 0,
        positionSnapshotKnown: true,
        keeperState: '',
        alertReasons: [],
      }),
      'zh'
    )
    expect(knownSnapshotNoKeeper.keeperLabel).toBe('守护状态未知')
  })

  it('does not claim zero-position safety when pending intent appears after quiet stop', () => {
    const view = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        pendingIntents: 2,
        alertReasons: [{ code: 'pending_intents', params: { count: '2' } }],
      }),
      'zh'
    )
    expect(view.hideMonitorNoise).toBe(false)
    expect(view.riskItems.map((i) => i.text)).toContain('未决委托 2')
  })
})

describe('buildProtectionRuntimeDisplay P2 stopped keeper states', () => {
  it('shows stopped runtime label together with keeper active / interrupted / unknown labels', () => {
    const active = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 1,
        keeperState: 'active',
        alertReasons: [
          { code: 'position_count_nonzero', params: { count: '1' } },
        ],
      }),
      'zh'
    )
    expect(active.runtimeLabel).toBe('已停止')
    expect(active.keeperLabel).toBe('守护中')
    expect(active.keeperTone).toBe('neutral')
    expect(active.riskItems.map((i) => i.text)).toContain('持仓未平 1')
    expect(JSON.stringify(active)).not.toContain('保护正常')

    const interrupted = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 1,
        keeperState: 'interrupted',
        alertReasons: [
          { code: 'keeper_interrupted', params: { reason: 'exchange_unavailable' } },
          { code: 'keeper_interrupted', params: { reason: 'exchange_unavailable' } },
        ],
      }),
      'zh'
    )
    expect(interrupted.runtimeLabel).toBe('已停止')
    expect(interrupted.keeperLabel).toBe('守护中断')
    expect(interrupted.keeperTone).not.toBe('neutral')
    expect(interrupted.riskItems).toHaveLength(0)
    expect(JSON.stringify(interrupted)).not.toContain('exchange_unavailable')

    const unknownEn = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        positionCount: 1,
        keeperState: 'unknown',
      }),
      'en'
    )
    expect(unknownEn.runtimeLabel).toBe('Stopped')
    expect(unknownEn.keeperLabel).toBe('Keeper status unknown')
    expect(unknownEn.keeperTone).not.toBe('neutral')
  })

  it('maps missing keeperState to keeper unknown badge in non-quiet stop and distinguishes flat unknown snapshot', () => {
    for (const keeperState of [undefined, 'bogus_state']) {
      const view = buildProtectionRuntimeDisplay(
        baseInput({ quietStopped: false, keeperState, positionCount: 1 }),
        'zh'
      )
      expect(view.keeperLabel).toBe('守护状态未知')
      expect(JSON.stringify(view)).not.toContain('bogus_state')
    }
    const unknownSnapshot = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        keeperState: 'active',
        positionSnapshotKnown: false,
        positionCount: 0,
      }),
      'zh'
    )
    expect(unknownSnapshot.keeperLabel).toBeNull()
    expect(unknownSnapshot.riskItems.map((i) => i.text)).toContain('持仓快照状态未知')

    const nonFlatUnknownSnapshot = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        keeperState: 'active',
        positionSnapshotKnown: false,
        positionCount: 1,
      }),
      'zh'
    )
    expect(nonFlatUnknownSnapshot.keeperLabel).toBe('守护状态未知')
  })

  it('localizes risk codes, dedupes identical labels, and never falls back to raw code strings', () => {
    const view = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        keeperState: 'active',
        positionCount: 3,
        alertReasons: [
          { code: 'position_count_nonzero', params: { count: '3' } },
          { code: 'position_count_nonzero', params: { count: '3' } },
          { code: 'pending_stop_ops', params: { count: 'oops' } },
          { code: 'active_protection_replacements', params: { count: '2' } },
          { code: 'keeper_unknown', params: { reason: 'no_keeper_telemetry' } },
          { code: 'protection_read_failed', params: { symbol: 'ETHUSDT' } },
          { code: 'position_read_failed', params: {} },
          { code: 'future_unmapped_code_xyz', params: { secret: 'internal-detail' } },
          { code: 'future_second_code', params: {} },
        ],
      }),
      'zh'
    )
    const texts = view.riskItems.map((i) => i.text)
    expect(texts).toContain('持仓未平 3')
    expect(texts).toContain('未完成停止操作')
    expect(texts).not.toContain('未完成停止操作 {count}')
    expect(texts).not.toContain('未完成停止操作 oops')
    expect(texts).toContain('保护替换未决 2')
    expect(texts.filter((t) => t === '保护读取失败')).toHaveLength(1)
    expect(texts.filter((t) => t === '待核风险')).toHaveLength(1)
    const serialized = JSON.stringify(view)
    for (const raw of [
      'position_count_nonzero',
      'keeper_unknown',
      'future_unmapped_code_xyz',
      'internal-detail',
      'no_keeper_telemetry',
      '; ',
    ]) {
      expect(serialized).not.toContain(raw)
    }
  })

  it('maps per-side coverage alert reasons with kind and symbol without English code strings', () => {
    const view = buildProtectionRuntimeDisplay(
      baseInput({
        quietStopped: false,
        keeperState: 'active',
        positionCount: 1,
        alertReasons: [
          { code: 'coverage_short', params: { kind: 'take_profit', symbol: 'ETHUSDT', side: 'short' } },
          { code: 'missing', params: { kind: 'stop_loss', symbol: 'BTCUSDT', side: 'long' } },
          { code: 'wrong_side', params: { kind: 'stop_loss', symbol: 'SOLUSDT' } },
          { code: 'unreadable_quantity', params: { kind: 'take_profit' } },
          { code: 'not_captured', params: {} },
        ],
      }),
      'zh'
    )
    const texts = view.riskItems.map((i) => i.text).join(' | ')
    expect(texts).toContain('止盈覆盖不足')
    expect(texts).toContain('ETHUSDT')
    expect(texts).toContain('止损缺失')
    expect(texts).toContain('BTCUSDT')
    expect(texts).toContain('止损触发价方向错误')
    expect(texts).toContain('止盈不可读')
    expect(texts).not.toContain('coverage_short')
  })

  it('exposes localized openBlocked and safeMode labels without raw reason strings', () => {
    const view = buildProtectionRuntimeDisplay(
      baseInput({ openBlocked: true, safeMode: true }),
      'zh'
    )
    expect(view.openBlockedLabel).toBe('禁开仓')
    expect(view.safeModeLabel).toBe('安全模式')
    const en = buildProtectionRuntimeDisplay(
      baseInput({ openBlocked: true, safeMode: true }),
      'en'
    )
    expect(en.openBlockedLabel).toBeTruthy()
    expect(en.safeModeLabel).toBe('Safe Mode')
  })
})

describe('buildProtectionRuntimeDisplay P3 running states and runtime labels', () => {
  it('omits monitor noise on healthy running', () => {
    const view = buildProtectionRuntimeDisplay(
      baseInput({
        isRunning: true,
        runtimeStatus: 'running',
        protectionMonitorState: 'running',
        quietStopped: false,
      }),
      'zh'
    )
    expect(view.runtimeLabel).toBe('运行中')
    expect(view.keeperLabel).toBeNull()
    expect(view.riskItems).toEqual([])
    expect(view.hideMonitorNoise).toBe(false)
  })

  it('shows Monitor degraded (not WS text or cancellation claim) for push_disconnected only', () => {
    const view = buildProtectionRuntimeDisplay(
      baseInput({
        isRunning: true,
        runtimeStatus: 'running',
        protectionMonitorState: 'degraded',
        alertReasons: [
          { code: 'push_disconnected', params: {} },
          { code: 'push_disconnected', params: {} },
        ],
      }),
      'zh'
    )
    expect(view.keeperLabel).toBeNull()
    expect(view.riskItems.map((i) => i.text)).toEqual(['监控降级'])
    expect(JSON.stringify(view)).not.toMatch(/WS|disconnected|撤单/)

    const en = buildProtectionRuntimeDisplay(
      baseInput({
        isRunning: true,
        runtimeStatus: 'running',
        protectionMonitorState: 'degraded',
        alertReasons: [{ code: 'push_disconnected', params: {} }],
      }),
      'en'
    )
    expect(en.riskItems.map((i) => i.text)).toEqual(['Monitor degraded'])
  })

  it('distinguishes read failure and unknown monitor state from push-only degradation', () => {
    const readFailed = buildProtectionRuntimeDisplay(
      baseInput({
        isRunning: true,
        runtimeStatus: 'running',
        protectionMonitorState: 'unknown',
        alertReasons: [
          { code: 'protection_read_failed', params: { symbol: 'ETHUSDT' } },
          { code: 'push_disconnected', params: {} },
        ],
      }),
      'zh'
    )
    expect(readFailed.riskItems.map((i) => i.text)).toContain(
      '保护读取失败 · ETHUSDT'
    )
    expect(JSON.stringify(readFailed)).not.toContain('WS:')

    const staleCheck = buildProtectionRuntimeDisplay(
      baseInput({
        isRunning: true,
        runtimeStatus: 'running',
        protectionMonitorState: 'unknown',
        alertReasons: [],
      }),
      'zh'
    )
    expect(staleCheck.riskItems.map((i) => i.text)).toEqual(['保护状态未知'])
  })

  it('treats decision runtimeStatus failed as 运行异常/Abnormal without duplicating a protection alert', () => {
    const zh = buildProtectionRuntimeDisplay(
      baseInput({
        isRunning: true,
        runtimeStatus: 'failed',
        protectionMonitorState: 'running',
        alertReasons: [],
      }),
      'zh'
    )
    expect(zh.runtimeLabel).toBe('运行异常')
    expect(zh.riskItems).toEqual([])
    expect(zh.keeperLabel).toBeNull()

    const en = buildProtectionRuntimeDisplay(
      baseInput({
        isRunning: false,
        runtimeStatus: 'failed',
        protectionMonitorState: 'running',
        alertReasons: [],
        quietStopped: true,
        positionSnapshotKnown: true,
      }),
      'en'
    )
    expect(en.runtimeLabel).toBe('Abnormal')
  })

  it('maps running runtime labels cleanly and never leaves template braces in zh or en', () => {
    for (const language of ['zh', 'en'] as const) {
      for (const status of ['running', 'recovering', 'restricted', 'failed', 'stopped'] as const) {
        const view = buildProtectionRuntimeDisplay(
          baseInput({ runtimeStatus: status, isRunning: status === 'running' }),
          language
        )
        expect(view.runtimeLabel.length).toBeGreaterThan(0)
        expect(view.runtimeLabel).not.toContain('{')
      }
      const stoppedRich = buildProtectionRuntimeDisplay(
        baseInput({
          quietStopped: false,
          positionCount: 2,
          alertReasons: [
            { code: 'position_count_nonzero', params: { count: '2' } },
            { code: 'pending_intents', params: { count: '1' } },
          ],
        }),
        language
      )
      expect(JSON.stringify(stoppedRich)).not.toContain('{count}')
    }
  })
})

describe('W-04 risk reason symbol preservation', () => {
  for (const code of [
    'protection_read_failed',
    'position_read_failed',
    'not_captured',
  ]) {
    it(`keeps distinct symbols and dedupes same symbol for ${code} in zh and en`, () => {
      const alertReasons = [
        { code, params: { symbol: 'BTCUSDT' } },
        { code, params: { symbol: 'ETHUSDT' } },
        { code, params: { symbol: 'BTCUSDT' } },
      ]
      for (const lang of ['zh', 'en'] as const) {
        const view = buildProtectionRuntimeDisplay(
          baseInput({ quietStopped: false, alertReasons }),
          lang
        )
        expect(view.riskItems).toHaveLength(2)
        const texts = view.riskItems.map((r) => r.text)
        expect(texts.some((t) => t.includes('BTCUSDT'))).toBe(true)
        expect(texts.some((t) => t.includes('ETHUSDT'))).toBe(true)
        for (const item of view.riskItems) {
          expect(item.text).not.toBe(code)
        }
      }
    })
  }
})
