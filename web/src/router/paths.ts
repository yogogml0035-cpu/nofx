export type Page =
  | 'workspace'
  | 'agent'
  | 'competition'
  | 'traders'
  | 'trader'
  | 'strategy'
  | 'data'
  | 'faq'
  | 'login'
  | 'register'

export const ROUTES = {
  home: '/',
  workspace: '/workspace',
  agent: '/agent',
  login: '/login',
  register: '/register',
  setup: '/setup',
  faq: '/faq',
  resetPassword: '/reset-password',
  settings: '/settings',
  data: '/data',
  competition: '/competition',
  traders: '/traders',
  dashboard: '/dashboard',
  strategy: '/strategy',
} as const

export const PAGE_PATHS: Record<Page, string> = {
  workspace: ROUTES.workspace,
  agent: ROUTES.workspace,
  competition: `${ROUTES.workspace}?view=overview`,
  traders: ROUTES.traders,
  trader: ROUTES.workspace,
  strategy: ROUTES.strategy,
  data: ROUTES.data,
  faq: ROUTES.faq,
  login: ROUTES.login,
  register: ROUTES.register,
}

export const LEGACY_HASH_ROUTES: Record<string, string> = {
  agent: ROUTES.workspace,
  competition: `${ROUTES.workspace}?view=overview`,
  traders: ROUTES.traders,
  trader: ROUTES.workspace,
  details: ROUTES.workspace,
  strategy: ROUTES.strategy,
  data: ROUTES.data,
}

export function getCurrentPageForPath(pathname: string): Page | undefined {
  switch (pathname) {
    case ROUTES.workspace:
    case ROUTES.agent:
    case ROUTES.dashboard:
    case ROUTES.competition:
      return 'workspace'
    case ROUTES.traders:
      return 'traders'
    case ROUTES.strategy:
      return 'strategy'
    case ROUTES.data:
      return 'data'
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

export function buildDashboardPath(traderSlug?: string): string {
  return buildWorkspacePath({ traderSlug })
}

export function getTraderSlug(trader: {
  trader_id: string
  trader_name: string
}): string {
  const idPrefix = trader.trader_id.slice(0, 4)
  return `${trader.trader_name}-${idPrefix}`
}

export function findTraderBySlug<
  T extends { trader_id: string; trader_name: string },
>(slug: string, traderList: T[]): T | undefined {
  const lastDashIndex = slug.lastIndexOf('-')
  if (lastDashIndex === -1) {
    return traderList.find((trader) => trader.trader_name === slug)
  }

  const name = slug.slice(0, lastDashIndex)
  const idPrefix = slug.slice(lastDashIndex + 1)
  return traderList.find(
    (trader) =>
      trader.trader_name === name && trader.trader_id.startsWith(idPrefix)
  )
}
