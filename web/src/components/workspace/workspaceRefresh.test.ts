import { describe, expect, it, vi } from 'vitest'
import type { ScopedMutator } from 'swr'
import {
  refreshWorkspaceScopes,
  sortTradersRunningFirst,
} from './workspaceRefresh'
import type { WorkspaceTraderSummary } from '../../types'

function collectMutateCalls(spy: ReturnType<typeof vi.fn>) {
  const exactKeys: string[] = []
  const matchers: Array<(key: unknown) => boolean> = []
  for (const [arg] of spy.mock.calls) {
    if (typeof arg === 'string') {
      exactKeys.push(arg)
    } else if (typeof arg === 'function') {
      matchers.push(arg as (key: unknown) => boolean)
    }
  }
  return { exactKeys, matchers }
}

describe('refreshWorkspaceScopes', () => {
  it('deduplicates overlapping exact keys and prefixes, includes equity-history / exchanges / models, and skips dead keys', async () => {
    const mutateSpy = vi.fn().mockResolvedValue(undefined)

    await refreshWorkspaceScopes(
      [
        'workspace_summary',
        'traders',
        'strategies',
        'exchanges',
        'models',
        'status',
        'account',
        'positions',
        'decisions',
        'trader:tr-1',
      ],
      'tr-1',
      mutateSpy as unknown as ScopedMutator
    )

    const { exactKeys, matchers } = collectMutateCalls(mutateSpy)

    expect(exactKeys).toEqual(Array.from(new Set(exactKeys)))
    expect(exactKeys.filter((k) => k === 'workspace-summary')).toHaveLength(1)

    expect(exactKeys).toContain('workspace-summary')
    expect(exactKeys).toContain('traders')
    expect(exactKeys).toContain('traders-route')
    expect(exactKeys).toContain('exchanges-workspace')
    expect(exactKeys).toContain('models-workspace')
    expect(exactKeys).toContain('status-tr-1')
    expect(exactKeys).toContain('account-tr-1')
    expect(exactKeys).toContain('positions-tr-1')
    expect(exactKeys).toContain('equity-history-tr-1')

    expect(exactKeys).not.toContain('traders-workspace')
    expect(exactKeys).not.toContain('statistics-tr-1')
    expect(exactKeys).not.toContain('strategies')

    expect(matchers).toHaveLength(3)
    expect(
      matchers.filter((fn) => fn('equity-histories-tr-1-24'))
    ).toHaveLength(1)
    expect(
      matchers.filter((fn) => fn('workspace-contributions-u1-168-tr-1-3'))
    ).toHaveLength(1)
    expect(
      matchers.filter((fn) => fn('decisions/latest-tr-1-10'))
    ).toHaveLength(1)
    expect(matchers.some((fn) => fn('strategies-any'))).toBe(false)
  })

  it('uses prefix matchers without duplicate exact keys when selectedTraderId is absent', async () => {
    const mutateSpy = vi.fn().mockResolvedValue(undefined)

    await refreshWorkspaceScopes(
      ['status', 'account', 'positions', 'decisions', 'trader:tr-9'],
      undefined,
      mutateSpy as unknown as ScopedMutator
    )

    const { exactKeys, matchers } = collectMutateCalls(mutateSpy)

    expect(exactKeys).not.toContain('status-tr-9')
    expect(exactKeys).not.toContain('account-tr-9')
    expect(exactKeys).not.toContain('positions-tr-9')
    expect(exactKeys).toContain('equity-history-tr-9')
    expect(exactKeys).toContain('workspace-summary')

    expect(matchers.filter((fn) => fn('status-tr-9'))).toHaveLength(1)
    expect(matchers.filter((fn) => fn('account-tr-9'))).toHaveLength(1)
    expect(matchers.filter((fn) => fn('positions-tr-9'))).toHaveLength(1)
    expect(
      matchers.filter((fn) => fn('decisions/latest-tr-9-10'))
    ).toHaveLength(1)
    expect(
      matchers.filter((fn) => fn('equity-histories-tr-9-24'))
    ).toHaveLength(1)
    expect(
      matchers.filter((fn) => fn('workspace-contributions-u1-168-tr-9-3'))
    ).toHaveLength(1)
  })
})

describe('sortTradersRunningFirst', () => {
  it('places truly running traders ahead of recovering, restricted, failed, and stopped traders', () => {
    const mk = (
      trader_id: string,
      runtime_status: WorkspaceTraderSummary['runtime_status'],
      is_running: boolean
    ): WorkspaceTraderSummary => ({
      trader_id,
      trader_name: trader_id,
      is_running,
      runtime_status,
      ai_model: 'deepseek',
      exchange_id: 'ex-1',
      exchange_name: 'Gate',
      shared_account: false,
      strategy_id: 's-1',
      strategy_name: 'Strat',
      present: true,
      amount_known: true,
      state: 'known_zero',
      net: '0',
      known_subtotal: '0',
      complete: true,
      pending_review: false,
      gaps: [],
      total_equity: null,
      position_count: 0,
      margin_used_pct: null,
      safe_mode: false,
      open_blocked: false,
      snapshot_available: false,
      last_updated_at: null,
    })

    const ordered = sortTradersRunningFirst([
      mk('stopped-1', 'stopped', false),
      mk('recovering-1', 'recovering', true),
      mk('restricted-1', 'restricted', false),
      mk('failed-1', 'failed', false),
      mk('running-1', 'running', true),
    ])

    expect(ordered.map((t) => t.trader_id)).toEqual([
      'running-1',
      'recovering-1',
      'restricted-1',
      'failed-1',
      'stopped-1',
    ])
  })
})
