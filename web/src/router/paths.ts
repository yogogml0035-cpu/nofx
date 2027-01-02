export type Page =
  | 'workspace'
  | 'traders'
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
  traders: '/traders',
  strategy: '/strategy',
} as const

export function getCurrentPageForPath(pathname: string): Page | undefined {
  switch (pathname) {
    case ROUTES.workspace:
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
  traderId?: string
}): string {
  if (options?.view === 'overview') {
    return `${ROUTES.workspace}?view=overview`
  }
  if (options?.traderId) {
    return `${ROUTES.workspace}?trader=${encodeURIComponent(options.traderId)}`
  }
  return ROUTES.workspace
}

export function findOwnedTraderByExactId<
  T extends { trader_id: string },
>(rawId: string, traderList: T[]): T | undefined {
  if (!rawId || rawId !== rawId.trim()) return undefined
  const matches = traderList.filter(
    (trader) => trader.trader_id === rawId
  )
  return matches.length === 1 ? matches[0] : undefined
}
