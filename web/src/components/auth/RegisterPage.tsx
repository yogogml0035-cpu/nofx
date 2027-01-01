import React, { useState } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import { useNavigate } from 'react-router-dom'
import PasswordChecklist from 'react-password-checklist'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuth } from '../../contexts/AuthContext'
import { useLanguage } from '../../contexts/LanguageContext'
import { useSystemConfig } from '../../hooks/useSystemConfig'
import { t } from '../../i18n/translations'
import { BrandLogo } from '../common/BrandLogo'
import { InsecureOriginWarning } from './InsecureOriginWarning'
import { RegistrationDisabled } from './RegistrationDisabled'
import { WhitelistFullPage } from '../common/WhitelistFullPage'

export function RegisterPage() {
  const { language } = useLanguage()
  const { register } = useAuth()
  const navigate = useNavigate()
  const {
    config,
    loading: configLoading,
    error: configError,
    refresh,
  } = useSystemConfig()
  const [view, setView] = useState<'register' | 'whitelist-full'>('register')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [betaCode, setBetaCode] = useState('')
  const [setupToken, setSetupToken] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [passwordValid, setPasswordValid] = useState(false)
  const [showPassword, setShowPassword] = useState(false)
  const [showConfirmPassword, setShowConfirmPassword] = useState(false)

  const betaMode = config?.beta_mode === true
  const setupTokenRequired = config?.setup_token_required === true

  const isWhitelistError = (msg: string) =>
    msg.toLowerCase().includes('whitelist')

  const toSafeErrorMessage = (raw: string) => {
    const lower = raw.toLowerCase()
    if (
      lower.includes('permission denied') ||
      lower.includes('already initialized')
    ) {
      return t('registrationClosed', language)
    }
    return raw
  }

  const handleRegister = async (e: React.FormEvent) => {
    e.preventDefault()
    if (loading) return
    setError('')

    if (config?.initialized !== false) {
      setError(t('registrationClosed', language))
      return
    }
    if (!passwordValid || password !== confirmPassword) {
      setError(t('passwordNotMeetRequirements', language))
      return
    }
    if (betaMode && !betaCode.trim()) {
      setError(t('betaCodeRequired', language))
      return
    }
    if (setupTokenRequired && !setupToken.trim()) {
      setError(t('setupTokenRequiredError', language))
      return
    }

    setLoading(true)
    try {
      const result = await register(
        email,
        password,
        betaCode.trim() || undefined,
        setupToken.trim() || undefined
      )
      if (!result.success) {
        refresh()
        const msg = toSafeErrorMessage(
          result.message || t('registrationFailed', language)
        )
        if (isWhitelistError(msg)) {
          setView('whitelist-full')
          return
        }
        setError(msg)
        toast.error(msg)
      }
    } catch (e) {
      refresh()
      const raw =
        e instanceof Error ? e.message : t('registrationServerError', language)
      const msg = toSafeErrorMessage(raw)
      if (isWhitelistError(msg)) {
        setView('whitelist-full')
        return
      }
      setError(msg)
      toast.error(msg)
    } finally {
      setLoading(false)
    }
  }

  if (configLoading || !config || config.initialized !== false) {
    return (
      <RegistrationDisabled
        onRetry={configError && !configLoading ? refresh : undefined}
      />
    )
  }

  if (view === 'whitelist-full') {
    return <WhitelistFullPage onBack={() => setView('register')} />
  }

  return (
    <div className="min-h-screen w-full bg-background text-foreground py-12 font-sans">
      <div className="mx-auto w-full max-w-lg px-4 sm:px-6">
        <div className="mb-6 flex items-center justify-between">
          <Button
            type="button"
            variant="ghost"
            onClick={() => navigate('/')}
          >
            {t('authBackToHome', language)}
          </Button>
        </div>

        <div className="mb-8 text-center">
          <div className="flex justify-center mb-6">
            <BrandLogo />
          </div>
          <h1 className="text-3xl font-bold text-foreground mb-2">
            {t('registerHeading', language)}
          </h1>
          <p className="text-muted-foreground text-sm">
            {t('registerSubtitle', language)}
          </p>
        </div>

        <Card className="border-border bg-card p-6 shadow-sm md:p-8">
          <InsecureOriginWarning language={language} />
          <form onSubmit={handleRegister} className="space-y-5">
            <div className="space-y-1.5">
              <Label htmlFor="register-email">{t('email', language)}</Label>
              <Input
                id="register-email"
                type="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder="you@example.com"
                required
                autoComplete="email"
              />
            </div>

            <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="register-password">
                  {t('password', language)}
                </Label>
                <div className="relative">
                  <Input
                    id="register-password"
                    type={showPassword ? 'text' : 'password'}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="••••••••"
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

              <div className="space-y-1.5">
                <Label htmlFor="register-confirm-password">
                  {t('confirmPassword', language)}
                </Label>
                <div className="relative">
                  <Input
                    id="register-confirm-password"
                    type={showConfirmPassword ? 'text' : 'password'}
                    value={confirmPassword}
                    onChange={(e) => setConfirmPassword(e.target.value)}
                    placeholder="••••••••"
                    required
                    autoComplete="new-password"
                    className="pr-10"
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    onClick={() =>
                      setShowConfirmPassword(!showConfirmPassword)
                    }
                    className="absolute right-1 top-1/2 h-8 w-8 -translate-y-1/2"
                    aria-label={
                      showConfirmPassword
                        ? t('authHidePassword', language)
                        : t('authShowPassword', language)
                    }
                  >
                    {showConfirmPassword ? (
                      <EyeOff className="h-4 w-4" aria-hidden="true" />
                    ) : (
                      <Eye className="h-4 w-4" aria-hidden="true" />
                    )}
                  </Button>
                </div>
              </div>
            </div>

            <div className="rounded-md border border-border bg-muted p-3">
              <p className="mb-2 text-xs font-medium text-muted-foreground">
                {t('passwordRequirements', language)}
              </p>
              <div className="text-xs text-foreground">
                <PasswordChecklist
                  rules={[
                    'minLength',
                    'capital',
                    'lowercase',
                    'number',
                    'specialChar',
                    'match',
                  ]}
                  minLength={8}
                  value={password}
                  valueAgain={confirmPassword}
                  messages={{
                    minLength: t('passwordRuleMinLength', language),
                    capital: t('passwordRuleUppercase', language),
                    lowercase: t('passwordRuleLowercase', language),
                    number: t('passwordRuleNumber', language),
                    specialChar: t('passwordRuleSpecial', language),
                    match: t('passwordRuleMatch', language),
                  }}
                  className="grid grid-cols-1 gap-x-4 gap-y-1 sm:grid-cols-2"
                  onChange={(isValid) => setPasswordValid(isValid)}
                  iconSize={10}
                />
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

            {betaMode && (
              <div className="space-y-1.5">
                <Label htmlFor="beta-code">
                  {t('priorityAccessCode', language)}
                </Label>
                <Input
                  id="beta-code"
                  type="text"
                  value={betaCode}
                  onChange={(e) =>
                    setBetaCode(
                      e.target.value.replace(/[^a-z0-9]/gi, '').toLowerCase()
                    )
                  }
                  placeholder="XXXXXX"
                  maxLength={6}
                  required
                  className="tracking-widest"
                />
                <p className="text-xs text-muted-foreground">
                  {t('betaCodeHelp', language)}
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
              disabled={
                loading ||
                (betaMode && !betaCode.trim()) ||
                (setupTokenRequired && !setupToken.trim()) ||
                !passwordValid
              }
              className="w-full"
            >
              {loading ? t('creatingAccount', language) : t('createAccount', language)}
            </Button>
          </form>
        </Card>

        <p className="mt-8 text-center text-sm text-muted-foreground">
          {t('hasAccount', language)}{' '}
          <Button
            type="button"
            variant="link"
            className="px-1"
            onClick={() => navigate('/login')}
          >
            {t('signIn', language)}
          </Button>
        </p>
      </div>
    </div>
  )
}
