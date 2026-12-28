import { describe, expect, it } from 'vitest'
import {
  buildWorkspacePath,
  getCurrentPageForPath,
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
