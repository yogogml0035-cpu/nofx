import React, { useEffect, useRef, useState } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import { useLocation, useNavigate } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuth } from '../../contexts/AuthContext'
import { invalidateSystemConfig } from '../../lib/config'
import { useSystemConfig } from '../../hooks/useSystemConfig'
import { InsecureOriginWarning } from '../auth/InsecureOriginWarning'
import { RegistrationDisabled } from '../auth/RegistrationDisabled'
import { useLanguage } from '../../contexts/LanguageContext'
import { LanguageSwitcher } from '../common/LanguageSwitcher'
import { t } from '../../i18n/translations'
import { ROUTES } from '../../router/paths'

export function SetupPage() {
  const { language } = useLanguage()
  const { register } = useAuth()
  const navigate = useNavigate()
  const location = useLocation()
  const {
    config,
    loading: configLoading,
    error: configError,
    refresh,
  } = useSystemConfig()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [setupToken, setSetupToken] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [closed, setClosed] = useState(false)
  const submittingRef = useRef(false)

  const setupTokenRequired = config?.setup_token_required === true

  useEffect(() => {
    localStorage.removeItem('auth_token')
    localStorage.removeItem('auth_user')
    localStorage.removeItem('user_id')
  }, [])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (submittingRef.current || loading) return
    setError('')
    if (config?.initialized !== false) {
      setError(t('registrationClosed', language))
      return
    }
    if (password.length < 8) {
      setError(t('setupPasswordError', language))
      return
    }
    if (setupTokenRequired && !setupToken.trim()) {
      setError(t('setupTokenRequiredError', language))
      return
    }
    submittingRef.current = true
    setLoading(true)
    try {
      const result = await register(
        email,
        password,
        undefined,
        setupToken.trim() || undefined
      )
      if (result.success) {
        invalidateSystemConfig()
      } else {
        const raw = result.message || t('setupFailed', language)
        const lower = raw.toLowerCase()
        if (lower.includes('permission denied') || lower.includes('already initialized')) {
          setClosed(true)
          if (location.pathname !== ROUTES.register) {
            navigate(ROUTES.register, { replace: true })
          }
          refresh()
          return
        }
        setError(raw)
      }
    } catch {
      setError(t('setupFailed', language))
    } finally {
      submittingRef.current = false
      setLoading(false)
    }
  }

  if (closed || config?.initialized === true) {
    return <RegistrationDisabled />
  }

  if (configLoading) {
    return (
      <div className="flex min-h-screen w-full items-center justify-center bg-background p-4 text-foreground">
        <Card
          data-testid="setup-config-loading"
          className="w-full max-w-sm border-border bg-card p-8 text-center"
        >
          <p className="text-sm text-muted-foreground">{t('loading', language)}</p>
        </Card>
      </div>
    )
  }

  if (configError || !config || config.initialized !== false) {
    return (
      <div className="flex min-h-screen w-full items-center justify-center bg-background p-4 text-foreground">
        <Card
          data-testid="setup-config-retry"
          className="w-full max-w-md space-y-4 border-border bg-card p-8 text-center"
        >
          <h1 className="text-xl font-semibold text-foreground">
            {t('setupWelcome', language)}
          </h1>
          <p className="text-sm text-muted-foreground">
            {t('setupConfigUnavailable', language)}
          </p>
          <Button type="button" onClick={refresh}>
            {t('setupConfigRetry', language)}
          </Button>
        </Card>
      </div>
    )
  }

  return (
    <div className="min-h-screen w-full bg-background text-foreground">
      <LanguageSwitcher />
      <div className="mx-auto flex min-h-screen max-w-md flex-col justify-center px-4 py-16">
        <Card className="border-border bg-card p-8 shadow-sm">
          <div className="mb-6 text-center">
            <img
              src="/icons/nofx-flow.svg"
              alt="NOFX"
              className="mx-auto mb-4 h-12 w-12"
            />
            <h1 className="mb-1 text-2xl font-bold text-foreground">
              {t('setupWelcome', language)}
            </h1>
            <p className="text-sm text-muted-foreground">
              {t('setupSubtitle', language)}
            </p>
          </div>

          <InsecureOriginWarning language={language} />
          <form
            data-testid="setup-form"
            onSubmit={handleSubmit}
            className="space-y-5"
          >
            <div className="space-y-1.5">
              <Label htmlFor="setup-email">{t('setupEmail', language)}</Label>
              <Input
                id="setup-email"
                type="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder={t('setupEmailPlaceholder', language)}
                required
                autoFocus
                autoComplete="email"
              />
            </div>

            <div className="space-y-1.5">
              <Label htmlFor="setup-password">
                {t('setupPassword', language)}
              </Label>
              <div className="relative">
                <Input
                  id="setup-password"
                  type={showPassword ? 'text' : 'password'}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder={t('setupPasswordPlaceholder', language)}
                  required
                  autoComplete="new-password"
                  className="pr-10"
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  onClick={() => setShowPassword(!showPassword)}
                  className="absolute right-1 top-1/2 h-8 w-8 -translate-y-1/2"
                  aria-label={
                    showPassword
                      ? t('authHidePassword', language)
                      : t('authShowPassword', language)
                  }
                >
                  {showPassword ? (
                    <EyeOff className="h-4 w-4" aria-hidden="true" />
                  ) : (
                    <Eye className="h-4 w-4" aria-hidden="true" />
                  )}
                </Button>
              </div>
            </div>

            {setupTokenRequired && (
              <div className="space-y-1.5">
                <Label htmlFor="setup-token">
                  {t('setupTokenLabel', language)}
                </Label>
                <Input
                  id="setup-token"
                  type="text"
                  value={setupToken}
                  onChange={(e) => setSetupToken(e.target.value)}
                  placeholder={t('setupTokenPlaceholder', language)}
                  autoComplete="off"
                  spellCheck={false}
                  required
                />
                <p className="text-xs text-muted-foreground">
                  {t('setupTokenHelp', language)}
                </p>
              </div>
            )}

            {error && (
              <div
                role="alert"
                className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-foreground"
              >
                {error}
              </div>
            )}

            <Button
              type="submit"
              disabled={loading}
              className="w-full"
            >
              {loading ? t('setupSubmitting', language) : t('setupSubmit', language)}
            </Button>
          </form>
        </Card>

        <p className="mt-6 text-center text-xs text-muted-foreground">
          {t('setupSingleUser', language)}
        </p>
      </div>
    </div>
  )
}
