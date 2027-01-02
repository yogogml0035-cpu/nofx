import { describe, expect, it } from 'vitest'
import * as paths from './paths'
import { buildWorkspacePath, getCurrentPageForPath, ROUTES } from './paths'

type ExactFinder = <T extends { trader_id: string }>(
  rawId: string,
  list: T[]
) => T | undefined

const findExact = (
  paths as unknown as { findOwnedTraderByExactId?: ExactFinder }
).findOwnedTraderByExactId

describe('router paths helpers', () => {
  it('maps only canonical paths to navigation pages', () => {
    expect(getCurrentPageForPath(ROUTES.home)).toBeUndefined()
    expect(getCurrentPageForPath(ROUTES.workspace)).toBe('workspace')
    expect(getCurrentPageForPath(ROUTES.traders)).toBe('traders')
    expect(getCurrentPageForPath(ROUTES.strategy)).toBe('strategy')
    expect(getCurrentPageForPath(ROUTES.faq)).toBe('faq')
    expect(getCurrentPageForPath(ROUTES.login)).toBe('login')
    expect(getCurrentPageForPath(ROUTES.register)).toBe('register')
    for (const legacy of ['/dashboard', '/competition', '/agent', '/data']) {
      expect(getCurrentPageForPath(legacy)).toBeUndefined()
    }
  })

  it('builds workspace paths from traderId with overview priority', () => {
    expect(buildWorkspacePath()).toBe('/workspace')
    expect(buildWorkspacePath({ view: 'overview' })).toBe(
      '/workspace?view=overview'
    )
    expect(buildWorkspacePath({ traderId: 'alpha-1234' })).toBe(
      '/workspace?trader=alpha-1234'
    )
    expect(
      buildWorkspacePath({ view: 'trader', traderId: 'alpha beta' })
    ).toBe('/workspace?trader=alpha%20beta')
    expect(
      buildWorkspacePath({ view: 'overview', traderId: 'alpha-1234' })
    ).toBe('/workspace?view=overview')
    expect(buildWorkspacePath({ traderId: '' })).toBe('/workspace')
  })

  it('resolves only unique exact untrimmed trader IDs', () => {
    expect(findExact).toBeTypeOf('function')
    if (!findExact) return

    const first = { trader_id: 'abcd-1111-first', trader_name: 'Alpha' }
    const second = { trader_id: 'abcd-2222-second', trader_name: 'Alpha' }
    const solo = { trader_id: 'wxyz-9999-solo', trader_name: 'Solo' }
    const orderA = [first, second, solo]
    const orderB = [solo, second, first]

    expect(findExact('abcd-1111-first', orderA)).toBe(first)
    expect(findExact('abcd-2222-second', orderB)).toBe(second)
    expect(findExact('wxyz-9999-solo', orderA)).toBe(solo)

    expect(findExact('Solo', orderA)).toBeUndefined()
    expect(findExact('Solo-wxyz', orderA)).toBeUndefined()
    expect(findExact('Alpha-abcd', orderA)).toBeUndefined()
    expect(findExact('wxyz', orderA)).toBeUndefined()
    expect(findExact('abcd-1111-first ', orderA)).toBeUndefined()
    expect(findExact(' abcd-1111-first', orderA)).toBeUndefined()
    expect(findExact('', orderA)).toBeUndefined()
    expect(findExact('   ', orderA)).toBeUndefined()
    expect(findExact('other-user-secret-999', orderA)).toBeUndefined()
    expect(findExact('abcd-1111-first', [first, { ...first }])).toBeUndefined()
  })
})
