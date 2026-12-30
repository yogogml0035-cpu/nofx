export type Page =
  | 'workspace'
  | 'competition'
  | 'traders'
  | 'trader'
  | 'strategy'
  | 'faq'
  | 'login'
  | 'register'

export const ROUTES = {
  home: '/',
  workspace: '/workspace',
  login: '/login',
  register: '/register',
  setup: '/setup',
  faq: '/faq',
  resetPassword: '/reset-password',
  settings: '/settings',
  competition: '/competition',
  traders: '/traders',
  dashboard: '/dashboard',
  strategy: '/strategy',
} as const

export const PAGE_PATHS: Record<Page, string> = {
  workspace: ROUTES.workspace,
  competition: `${ROUTES.workspace}?view=overview`,
  traders: ROUTES.traders,
  trader: ROUTES.workspace,
  strategy: ROUTES.strategy,
  faq: ROUTES.faq,
  login: ROUTES.login,
  register: ROUTES.register,
}

export const LEGACY_HASH_ROUTES: Record<string, string> = {
  competition: `${ROUTES.workspace}?view=overview`,
  traders: ROUTES.traders,
  trader: ROUTES.workspace,
  details: ROUTES.workspace,
  strategy: ROUTES.strategy,
}

export function getCurrentPageForPath(pathname: string): Page | undefined {
  switch (pathname) {
    case ROUTES.workspace:
    case ROUTES.dashboard:
    case ROUTES.competition:
      return 'workspace'
    case ROUTES.traders:
      return 'traders'
    case ROUTES.strategy:
      return 'strategy'
    case ROUTES.faq:
      return 'faq'
    case ROUTES.login:
      return 'login'
    case ROUTES.register:
      return 'register'
    default:
      return undefined
  }
}

export function buildWorkspacePath(options?: {
  view?: 'overview' | 'trader'
  traderSlug?: string
}): string {
  if (options?.view === 'overview') {
    return `${ROUTES.workspace}?view=overview`
  }
  if (options?.traderSlug) {
    return `${ROUTES.workspace}?trader=${encodeURIComponent(options.traderSlug)}`
  }
  return ROUTES.workspace
}

export function getTraderSlug(trader: {
  trader_id: string
  trader_name: string
}): string {
  return trader.trader_id
}

export function findTraderBySlug<
  T extends { trader_id: string; trader_name: string },
>(slug: string, traderList: T[]): T | undefined {
  const normalized = slug.trim()
  if (!normalized) return undefined

  const exactMatches = traderList.filter(
    (trader) => trader.trader_id === normalized
  )
  if (exactMatches.length === 1) return exactMatches[0]
  if (exactMatches.length > 1) return undefined

  const lastDashIndex = normalized.lastIndexOf('-')
  if (lastDashIndex === -1) {
    const nameMatches = traderList.filter(
      (trader) => trader.trader_name === normalized
    )
    return nameMatches.length === 1 ? nameMatches[0] : undefined
  }

  const name = normalized.slice(0, lastDashIndex)
  const idPrefix = normalized.slice(lastDashIndex + 1)
  if (!name || !idPrefix) return undefined

  const prefixMatches = traderList.filter(
    (trader) =>
      trader.trader_name === name && trader.trader_id.startsWith(idPrefix)
  )
  return prefixMatches.length === 1 ? prefixMatches[0] : undefined
}
