import { describe, expect, it } from 'vitest'
import {
  buildWorkspacePath,
  findTraderBySlug,
  getCurrentPageForPath,
  getTraderSlug,
  LEGACY_HASH_ROUTES,
  ROUTES,
} from './paths'

describe('router paths helpers', () => {
  it('maps pathname to current navigation page', () => {
    expect(getCurrentPageForPath(ROUTES.home)).toBeUndefined()
    expect(getCurrentPageForPath(ROUTES.workspace)).toBe('workspace')
    expect(getCurrentPageForPath(ROUTES.traders)).toBe('traders')
    expect(getCurrentPageForPath(ROUTES.strategy)).toBe('strategy')
    expect(getCurrentPageForPath(ROUTES.faq)).toBe('faq')
    expect(getCurrentPageForPath('/agent')).toBeUndefined()
    expect(getCurrentPageForPath('/data')).toBeUndefined()
  })

  it('builds workspace path with optional view or trader query', () => {
    expect(buildWorkspacePath()).toBe('/workspace')
    expect(buildWorkspacePath({ view: 'overview' })).toBe(
      '/workspace?view=overview'
    )
    expect(buildWorkspacePath({ traderSlug: 'alpha-1234' })).toBe(
      '/workspace?trader=alpha-1234'
    )
    expect(
      buildWorkspacePath({ view: 'trader', traderSlug: 'alpha beta' })
    ).toBe('/workspace?trader=alpha%20beta')
  })

  it('generates and resolves full stable IDs for duplicate names with shared 4-char prefixes across reorders', () => {
    const first = { trader_id: 'abcd-1111-first', trader_name: 'Alpha' }
    const second = { trader_id: 'abcd-2222-second', trader_name: 'Alpha' }
    const solo = { trader_id: 'wxyz-9999-solo', trader_name: 'Solo' }

    const firstSlug = getTraderSlug(first)
    const secondSlug = getTraderSlug(second)
    expect(firstSlug).toBe('abcd-1111-first')
    expect(secondSlug).toBe('abcd-2222-second')
    expect(firstSlug).not.toBe(secondSlug)

    const orderA = [first, second, solo]
    const orderB = [solo, second, first]

    expect(findTraderBySlug(firstSlug, orderA)).toBe(first)
    expect(findTraderBySlug(secondSlug, orderA)).toBe(second)
    expect(findTraderBySlug(firstSlug, orderB)).toBe(first)
    expect(findTraderBySlug(secondSlug, orderB)).toBe(second)

    // Ambiguous legacy prefix or bare name never falls back to the first match
    expect(findTraderBySlug('Alpha-abcd', orderA)).toBeUndefined()
    expect(findTraderBySlug('Alpha-abcd', orderB)).toBeUndefined()
    expect(findTraderBySlug('Alpha', orderA)).toBeUndefined()

    // Uniquely locatable legacy links remain supported
    expect(findTraderBySlug('Solo-wxyz', orderA)).toBe(solo)
    expect(findTraderBySlug('Solo', orderA)).toBe(solo)

    // Deleted, empty, or malformed slugs return undefined
    expect(findTraderBySlug('missing-id', orderA)).toBeUndefined()
    expect(findTraderBySlug('', orderA)).toBeUndefined()
    expect(findTraderBySlug('Alpha-', orderA)).toBeUndefined()
  })

  it('keeps legacy hash redirects aligned with unified workspace routes', () => {
    expect(LEGACY_HASH_ROUTES.agent).toBeUndefined()
    expect(LEGACY_HASH_ROUTES.trader).toBe('/workspace')
    expect(LEGACY_HASH_ROUTES.details).toBe('/workspace')
    expect(LEGACY_HASH_ROUTES.competition).toBe('/workspace?view=overview')
    expect(LEGACY_HASH_ROUTES.traders).toBe(ROUTES.traders)
    expect(LEGACY_HASH_ROUTES.strategy).toBe(ROUTES.strategy)
    expect(LEGACY_HASH_ROUTES.data).toBeUndefined()
  })
})
