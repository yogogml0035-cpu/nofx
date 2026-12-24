import { describe, expect, it, vi } from 'vitest'
import type { ScopedMutator } from 'swr'
import { refreshWorkspaceScopes } from './workspaceRefresh'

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

    // No duplicate exact keys
    expect(exactKeys).toEqual(Array.from(new Set(exactKeys)))
    expect(exactKeys.filter((k) => k === 'workspace-summary')).toHaveLength(1)

    // Active keys present
    expect(exactKeys).toContain('workspace-summary')
    expect(exactKeys).toContain('traders')
    expect(exactKeys).toContain('traders-route')
    expect(exactKeys).toContain('exchanges-workspace')
    expect(exactKeys).toContain('models-workspace')
    expect(exactKeys).toContain('status-tr-1')
    expect(exactKeys).toContain('account-tr-1')
    expect(exactKeys).toContain('positions-tr-1')
    expect(exactKeys).toContain('equity-history-tr-1')

    // Dead keys absent
    expect(exactKeys).not.toContain('traders-workspace')
    expect(exactKeys).not.toContain('statistics-tr-1')
    expect(exactKeys).not.toContain('strategies')

    // Prefix matchers deduplicated: equity-histories- and decisions/latest-tr-1- each once
    expect(matchers).toHaveLength(2)
    expect(
      matchers.filter((fn) => fn('equity-histories-tr-1-24'))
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

    // Exact keys covered by broader prefixes are not mutated twice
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
  })
})
