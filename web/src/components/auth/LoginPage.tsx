import { BrandLogo } from '../common/BrandLogo'
import React, { useState, useEffect } from 'react'
import { Eye, EyeOff, Loader2 } from 'lucide-react'
import { useNavigate } from 'react-router-dom'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuth } from '../../contexts/AuthContext'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import { LanguageSwitcher } from '../common/LanguageSwitcher'
import { InsecureOriginWarning } from './InsecureOriginWarning'

export function LoginPage() {
  const { language } = useLanguage()
  const { login } = useAuth()
  const navigate = useNavigate()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [expiredToastId, setExpiredToastId] = useState<string | number | null>(
    null
  )

  useEffect(() => {
    localStorage.removeItem('auth_token')
    localStorage.removeItem('auth_user')
    localStorage.removeItem('user_id')
  }, [])

  useEffect(() => {
    if (sessionStorage.getItem('from401') === 'true') {
      const id = toast.warning(t('sessionExpired', language), {
        duration: Infinity,
      })
      setExpiredToastId(id)
      sessionStorage.removeItem('from401')
    }
  }, [language])

  const handleResetAccount = () => {
    toast(t('resetAccountCliIntro', language), {
      description: 'nofx reset-account',
      duration: 10000,
    })
  }

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    if (loading) return
    setError('')
    setLoading(true)
    try {
      const result = await login(email, password)
      if (result.success) {
        if (expiredToastId) toast.dismiss(expiredToastId)
      } else {
        const msg = result.message || t('loginFailed', language)
        setError(msg)
        toast.error(msg)
      }
    } catch {
      const msg = t('loginFailed', language)
      setError(msg)
      toast.error(msg)
    } finally {
      setLoading(false)
    }
  }

  return (
    <div className="flex min-h-screen w-full flex-col bg-background text-foreground">
      <LanguageSwitcher />

      <main className="flex-1 grid lg:grid-cols-2">
        <section className="hidden lg:flex flex-col justify-between p-12 xl:p-16">
          <div className="flex items-center gap-3">
            <BrandLogo />
          </div>

          <div className="max-w-lg space-y-6">
            <div className="inline-flex items-center gap-2 rounded-full border border-border bg-secondary px-3 py-1">
              <span className="h-1.5 w-1.5 rounded-full bg-primary" />
              <span className="text-xs font-medium text-foreground">
                {t('authWorkspaceBadge', language)}
              </span>
            </div>
            <h2 className="text-4xl font-bold leading-tight text-foreground xl:text-5xl">
              {t('authHeadlineTop', language)}
              <br />
              <span className="text-primary">
                {t('authHeadlineBottom', language)}
              </span>
            </h2>
            <p className="max-w-md text-base leading-relaxed text-muted-foreground">
              {t('authIntro', language)}
            </p>
          </div>

          <div className="grid max-w-md grid-cols-3 gap-8">
            <Stat value="9" label={t('authStatExchanges', language)} />
            <Stat value="7" label={t('authStatModels', language)} />
            <Stat value="24/7" label={t('authStatAlwaysOn', language)} />
          </div>
        </section>

        <section className="flex items-center justify-center p-6 sm:p-12">
          <Card className="w-full max-w-sm border-border bg-card p-6 shadow-sm sm:p-8">
            <div className="mb-8 flex justify-center lg:hidden">
              <BrandLogo />
            </div>

            <div className="mb-6">
              <h1 className="text-2xl font-bold text-foreground">
                {t('signIn', language)}
              </h1>
              <p className="mt-1 text-sm text-muted-foreground">
                {t('authContinueEmail', language)}
              </p>
            </div>

            <InsecureOriginWarning language={language} />
            <form onSubmit={handleLogin} className="space-y-4">
              <div className="space-y-1.5">
                <Label htmlFor="login-email">{t('email', language)}</Label>
                <Input
                  id="login-email"
                  type="email"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  placeholder="you@example.com"
                  required
                  autoFocus
                  autoComplete="email"
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between">
                  <Label htmlFor="login-password">
                    {t('password', language)}
                  </Label>
                  <Button
                    type="button"
                    variant="link"
                    className="h-auto px-0 text-xs"
                    onClick={() => navigate('/reset-password')}
                  >
                    {t('forgotPassword', language)}
                  </Button>
                </div>
                <div className="relative">
                  <Input
                    id="login-password"
                    type={showPassword ? 'text' : 'password'}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="••••••••"
                    required
                    autoComplete="current-password"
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
                {loading && (
                  <Loader2 className="animate-spin" aria-hidden="true" />
                )}
                {loading ? t('loggingIn', language) : t('signIn', language)}
              </Button>
            </form>

            <div className="mt-6 flex flex-wrap items-center justify-between gap-2 border-t border-border pt-4 text-xs">
              <span className="text-muted-foreground">
                {t('authLocalWorkspace', language)}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-auto px-1 text-xs"
                onClick={handleResetAccount}
              >
                {t('forgotAccount', language)}
              </Button>
            </div>
          </Card>
        </section>
      </main>
    </div>
  )
}

function Stat({ value, label }: { value: string; label: string }) {
  return (
    <div>
      <div className="font-sans text-2xl font-bold text-foreground xl:text-3xl">
        {value}
      </div>
      <div className="mt-1 text-xs text-muted-foreground">{label}</div>
    </div>
  )
}
