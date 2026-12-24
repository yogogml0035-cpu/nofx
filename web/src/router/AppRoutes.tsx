import { type ReactNode, useEffect, useState } from 'react'
import { AnimatePresence, motion } from 'framer-motion'
import useSWR from 'swr'
import {
  Navigate,
  Route,
  Routes,
  useLocation,
  useNavigate,
  useSearchParams,
} from 'react-router-dom'
import HeaderBar from '../components/common/HeaderBar'
import { SiteFooter } from '../components/common/SiteFooter'
import { LoginRequiredOverlay } from '../components/auth/LoginRequiredOverlay'
import { LoginPage } from '../components/auth/LoginPage'
import { RegisterPage } from '../components/auth/RegisterPage'
import { ResetPasswordPage } from '../components/auth/ResetPasswordPage'
import { SetupPage } from '../components/modals/SetupPage'
import { AITradersPage } from '../components/trader/AITradersPage'
import { FAQPage } from '../pages/FAQPage'
import { LandingPage } from '../pages/LandingPage'
import { DataPage } from '../pages/DataPage'
import { SettingsPage } from '../pages/SettingsPage'
import { PageNotFound } from '../pages/PageNotFound'
import { StrategyStudioPage } from '../pages/StrategyStudioPage'
import { WorkspacePage } from '../pages/WorkspacePage'
import { useAuth } from '../contexts/AuthContext'
import { useLanguage } from '../contexts/LanguageContext'
import { useSystemConfig } from '../hooks/useSystemConfig'
import { t } from '../i18n/translations'
import { api } from '../lib/api'
import type { TraderInfo } from '../types'
import {
  buildWorkspacePath,
  getTraderSlug,
  LEGACY_HASH_ROUTES,
  ROUTES,
  type Page,
} from './paths'

function LoadingScreen() {
  const { language } = useLanguage()

  return (
    <div
      className="min-h-screen flex items-center justify-center"
      style={{ background: 'var(--canvas)' }}
    >
      <div className="text-center">
        <img
          src="/icons/nofx-flow.svg"
          alt="NoFx Logo"
          className="w-16 h-16 mx-auto mb-4 animate-pulse"
        />
        <p style={{ color: 'var(--ink)' }}>{t('loading', language)}</p>
      </div>
    </div>
  )
}

function resolveLegacyHashTarget(hash: string, search: string) {
  const hashRoute = LEGACY_HASH_ROUTES[hash.slice(1)]
  if (!hashRoute) return null
  const [pathname, targetQuery] = hashRoute.split('?')
  return {
    pathname,
    search: search || (targetQuery ? `?${targetQuery}` : ''),
  }
}

function LegacyHashRedirect() {
  const location = useLocation()
  const navigate = useNavigate()

  useEffect(() => {
    const target = resolveLegacyHashTarget(location.hash, location.search)
    if (!target) {
      return
    }

    if (
      target.pathname === location.pathname &&
      target.search === location.search &&
      location.hash === ''
    ) {
      return
    }

    navigate(target, { replace: true })
  }, [location.hash, location.pathname, location.search, navigate])

  return null
}

function HomeRoute({ isAuthenticated }: { isAuthenticated: boolean }) {
  const location = useLocation()
  const legacyTarget = resolveLegacyHashTarget(location.hash, location.search)
  if (legacyTarget) {
    return <Navigate to={legacyTarget} replace />
  }
  return isAuthenticated ? (
    <Navigate to={ROUTES.workspace} replace />
  ) : (
    <LandingPage />
  )
}

function DashboardRedirect() {
  const [searchParams] = useSearchParams()
  const traderSlug = searchParams.get('trader') || undefined
  return <Navigate to={buildWorkspacePath({ traderSlug })} replace />
}

interface AppChromeProps {
  children: ReactNode
  currentPage?: Page
  showFooter?: boolean
  wrapInMain?: boolean
  animateContent?: boolean
  extraContent?: ReactNode
}

function AppChrome({
  children,
  currentPage,
  showFooter = true,
  wrapInMain = true,
  animateContent = false,
  extraContent,
}: AppChromeProps) {
  const location = useLocation()
  const { language, setLanguage } = useLanguage()
  const { user, token, logout } = useAuth()
  const isAuthenticated = !!user && !!token
  const [loginOverlayOpen, setLoginOverlayOpen] = useState(false)
  const [loginOverlayFeature, setLoginOverlayFeature] = useState('')

  const handleLoginRequired = (featureName: string) => {
    setLoginOverlayFeature(featureName)
    setLoginOverlayOpen(true)
  }

  const content = animateContent ? (
    <AnimatePresence mode="wait">
      <motion.div
        key={`${location.pathname}${location.search}`}
        initial={{ opacity: 0, y: 8 }}
        animate={{ opacity: 1, y: 0 }}
        exit={{ opacity: 0, y: -8 }}
        transition={{ duration: 0.15, ease: 'easeOut' }}
      >
        {children}
      </motion.div>
    </AnimatePresence>
  ) : (
    children
  )

  return (
    <div className="nofx-shell min-h-screen" style={{ color: 'var(--ink)' }}>
      <HeaderBar
        isLoggedIn={isAuthenticated}
        currentPage={currentPage}
        language={language}
        onLanguageChange={setLanguage}
        user={user}
        onLogout={logout}
        onLoginRequired={handleLoginRequired}
      />

      {wrapInMain ? (
        <main className="min-h-screen pt-[72px]">{content}</main>
      ) : (
        content
      )}

      {showFooter ? <SiteFooter language={language} /> : null}

      <LoginRequiredOverlay
        isOpen={loginOverlayOpen}
        onClose={() => setLoginOverlayOpen(false)}
        featureName={loginOverlayFeature}
      />

      {extraContent}
    </div>
  )
}

function TradersRoute() {
  const navigate = useNavigate()
  const { user, token } = useAuth()
  const { data: traders } = useSWR<TraderInfo[]>(
    user && token ? 'traders-route' : null,
    api.getTraders,
    {
      refreshInterval: 5000,
      shouldRetryOnError: false,
    }
  )

  return (
    <AppChrome currentPage="traders" animateContent>
      <AITradersPage
        onTraderSelect={(traderId) => {
          const trader = traders?.find((item) => item.trader_id === traderId)
          navigate(
            buildWorkspacePath({
              traderSlug: trader ? getTraderSlug(trader) : undefined,
            })
          )
        }}
      />
    </AppChrome>
  )
}

function WorkspaceRoute() {
  return (
    <AppChrome currentPage="workspace" showFooter={false}>
      <WorkspacePage />
    </AppChrome>
  )
}

export function AppRoutes() {
  const { user, token, isLoading } = useAuth()
  const { config: systemConfig, loading: configLoading } = useSystemConfig()
  const isAuthenticated = !!user && !!token

  if (isLoading || configLoading) {
    return <LoadingScreen />
  }

  if (systemConfig && !systemConfig.initialized && !user) {
    return <SetupPage />
  }

  return (
    <>
      <LegacyHashRedirect />
      <Routes>
        <Route
          path={ROUTES.home}
          element={<HomeRoute isAuthenticated={isAuthenticated} />}
        />
        <Route
          path={ROUTES.workspace}
          element={isAuthenticated ? <WorkspaceRoute /> : <LandingPage />}
        />
        <Route path={ROUTES.login} element={<LoginPage />} />
        <Route path={ROUTES.register} element={<RegisterPage />} />
        <Route path={ROUTES.resetPassword} element={<ResetPasswordPage />} />
        <Route
          path={ROUTES.setup}
          element={
            user ? (
              <Navigate to={ROUTES.workspace} replace />
            ) : systemConfig?.initialized ? (
              <Navigate to={ROUTES.login} replace />
            ) : (
              <SetupPage />
            )
          }
        />
        <Route
          path={ROUTES.faq}
          element={
            <AppChrome currentPage="faq" showFooter={false} wrapInMain={false}>
              <FAQPage />
            </AppChrome>
          }
        />
        <Route
          path={ROUTES.agent}
          element={<Navigate to={ROUTES.workspace} replace />}
        />
        <Route
          path={ROUTES.data}
          element={
            <AppChrome currentPage="data" showFooter={false}>
              <DataPage />
            </AppChrome>
          }
        />
        <Route
          path={ROUTES.settings}
          element={
            isAuthenticated ? (
              <AppChrome showFooter={false}>
                <SettingsPage />
              </AppChrome>
            ) : (
              <Navigate to={ROUTES.login} replace />
            )
          }
        />
        <Route
          path={ROUTES.competition}
          element={
            <Navigate to={buildWorkspacePath({ view: 'overview' })} replace />
          }
        />
        <Route
          path={ROUTES.traders}
          element={isAuthenticated ? <TradersRoute /> : <LandingPage />}
        />
        <Route path={ROUTES.dashboard} element={<DashboardRedirect />} />
        <Route
          path={ROUTES.strategy}
          element={
            isAuthenticated ? (
              <AppChrome currentPage="strategy" animateContent>
                <StrategyStudioPage />
              </AppChrome>
            ) : (
              <LandingPage />
            )
          }
        />
        <Route
          path="*"
          element={
            <AppChrome showFooter={false}>
              <PageNotFound />
            </AppChrome>
          }
        />
      </Routes>
    </>
  )
}
