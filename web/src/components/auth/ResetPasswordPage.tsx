import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import { Header } from '../common/Header'
import { ArrowLeft, KeyRound, Copy, Check } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'

const RESET_PASSWORD_COMMAND = 'nofx reset-password --email you@example.com'

export function ResetPasswordPage() {
  const { language } = useLanguage()
  const navigate = useNavigate()
  const [copied, setCopied] = useState(false)

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(RESET_PASSWORD_COMMAND)
      setCopied(true)
      toast.success(t('copy', language))
      setTimeout(() => setCopied(false), 2000)
    } catch {
      toast.error(t('copy', language))
    }
  }

  return (
    <div className="min-h-screen bg-background text-foreground">
      <Header simple />

      <div className="flex min-h-[calc(100vh-80px)] items-center justify-center px-4 py-10">
        <div className="w-full max-w-md">
          <Button
            type="button"
            variant="ghost"
            onClick={() => navigate('/login')}
            className="mb-6 px-2 text-muted-foreground"
          >
            <ArrowLeft className="h-4 w-4" aria-hidden="true" />
            {t('backToLogin', language)}
          </Button>

          <div className="mb-8 text-center">
            <div className="mx-auto mb-4 flex h-16 w-16 items-center justify-center rounded-full bg-accent">
              <KeyRound className="h-8 w-8 text-primary" aria-hidden="true" />
            </div>
            <h1 className="text-2xl font-bold text-foreground">
              {t('resetPasswordTitle', language)}
            </h1>
          </div>

          <Card className="border-border bg-card p-6">
            <p className="mb-4 text-sm leading-relaxed text-card-foreground">
              {t('resetPasswordCliIntro', language)}
            </p>

            <div className="flex items-center justify-between gap-3 rounded-md border border-border bg-secondary px-3 py-3 font-mono text-xs">
              <code className="break-all text-primary">
                {RESET_PASSWORD_COMMAND}
              </code>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={handleCopy}
                className="h-8 w-8 shrink-0 text-muted-foreground"
                aria-label={t('copy', language)}
              >
                {copied ? (
                  <Check className="h-4 w-4" aria-hidden="true" />
                ) : (
                  <Copy className="h-4 w-4" aria-hidden="true" />
                )}
              </Button>
            </div>

            <p className="mt-4 text-xs leading-relaxed text-muted-foreground">
              {t('resetPasswordCliSecurityNote', language)}
            </p>
          </Card>
        </div>
      </div>
    </div>
  )
}
