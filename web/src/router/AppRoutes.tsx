import { type ReactNode, useState } from 'react'
import {
  Navigate,
  Route,
  Routes,
  useLocation,
  useNavigate,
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
import { SettingsPage } from '../pages/SettingsPage'
import { PageNotFound } from '../pages/PageNotFound'
import { StrategyStudioPage } from '../pages/StrategyStudioPage'
import { WorkspacePage } from '../pages/WorkspacePage'
import { useAuth } from '../contexts/AuthContext'
import { useLanguage } from '../contexts/LanguageContext'
import { useSystemConfig } from '../hooks/useSystemConfig'
import { t } from '../i18n/translations'
import {
  buildWorkspacePath,
  ROUTES,
  type Page,
} from './paths'

function LoadingScreen() {
  const { language } = useLanguage()

  return (
    <div className="min-h-screen flex items-center justify-center bg-background text-foreground">
      <div className="text-center">
        <img
          src="/icons/nofx-flow.svg"
          alt="NoFx Logo"
          className="w-16 h-16 mx-auto mb-4 animate-pulse"
        />
        <p>{t('loading', language)}</p>
      </div>
    </div>
  )
}

function HomeRoute({ isAuthenticated }: { isAuthenticated: boolean }) {
  return isAuthenticated ? (
    <Navigate to={buildWorkspacePath({ view: 'overview' })} replace />
  ) : (
    <LandingPage />
  )
}

interface AppChromeProps {
  children: ReactNode
  currentPage?: Page
  showFooter?: boolean
  wrapInMain?: boolean
}

function AppChrome({
  children,
  currentPage,
  showFooter = true,
  wrapInMain = true,
}: AppChromeProps) {
  const { language, setLanguage } = useLanguage()
  const { user, token, logout } = useAuth()
  const isAuthenticated = !!user && !!token
  const [loginOverlayOpen, setLoginOverlayOpen] = useState(false)
  const [loginOverlayFeature, setLoginOverlayFeature] = useState('')

  const handleLoginRequired = (featureName: string) => {
    setLoginOverlayFeature(featureName)
    setLoginOverlayOpen(true)
  }

  return (
    <div className="nofx-shell min-h-screen text-foreground">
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
        <main className="min-h-screen pt-[72px]">{children}</main>
      ) : (
        children
      )}

      {showFooter ? <SiteFooter language={language} /> : null}

      <LoginRequiredOverlay
        isOpen={loginOverlayOpen}
        onClose={() => setLoginOverlayOpen(false)}
        featureName={loginOverlayFeature}
      />

    </div>
  )
}

function TradersRoute() {
  const navigate = useNavigate()

  return (
    <AppChrome currentPage="traders">
      <AITradersPage
        onTraderSelect={(traderId) =>
          navigate(buildWorkspacePath({ traderId }))
        }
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
  const location = useLocation()
  const isAuthenticated = !!user && !!token
  const setupKnownUninitialized = systemConfig?.initialized === false
  const isFaqPath = location.pathname === ROUTES.faq

  if (isLoading || (configLoading && !systemConfig)) {
    return <LoadingScreen />
  }

  if (setupKnownUninitialized && !isAuthenticated && !isFaqPath) {
    return <SetupPage />
  }

  return (
    <Routes>
        <Route
          path={ROUTES.home}
          element={<HomeRoute isAuthenticated={isAuthenticated} />}
        />
        <Route
          path={ROUTES.workspace}
          element={isAuthenticated ? <WorkspaceRoute /> : <LandingPage />}
        />
        <Route
          path={ROUTES.login}
          element={
            isAuthenticated ? (
              <Navigate
                to={buildWorkspacePath({ view: 'overview' })}
                replace
              />
            ) : (
              <LoginPage />
            )
          }
        />
        <Route path={ROUTES.register} element={<RegisterPage />} />
        <Route path={ROUTES.resetPassword} element={<ResetPasswordPage />} />
        <Route
          path={ROUTES.setup}
          element={
            isAuthenticated ? (
              <Navigate
                to={buildWorkspacePath({ view: 'overview' })}
                replace
              />
            ) : systemConfig?.initialized === true ? (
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
          path={ROUTES.traders}
          element={isAuthenticated ? <TradersRoute /> : <LandingPage />}
        />
        <Route
          path={ROUTES.strategy}
          element={
            isAuthenticated ? (
              <AppChrome currentPage="strategy">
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
  )
}
