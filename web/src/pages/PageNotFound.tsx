import { AlertCircle, Home } from 'lucide-react'
import { buttonVariants } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { useLanguage } from '../contexts/LanguageContext'
import { t } from '../i18n/translations'

export function PageNotFound() {
  const { language } = useLanguage()

  return (
    <div className="flex min-h-[calc(100vh-72px)] items-center justify-center bg-background p-4 text-center text-foreground">
      <Card className="w-full max-w-md border-border bg-card p-8 shadow-sm">
        <div className="flex flex-col items-center gap-5">
          <div className="flex h-16 w-16 items-center justify-center rounded-full bg-accent">
            <AlertCircle size={32} className="text-primary" aria-hidden="true" />
          </div>
          <h1 className="font-mono text-4xl font-bold text-foreground">404</h1>
          <p className="font-mono text-xs font-semibold text-primary">
            {t('notFound.signalLost', language)}
          </p>
          <p className="text-sm leading-relaxed text-muted-foreground">
            {t('notFound.description', language)}
          </p>
          <a href="/" className={buttonVariants()}>
            <Home size={16} aria-hidden="true" />
            <span>{t('notFound.returnBase', language)}</span>
          </a>
        </div>
      </Card>
    </div>
  )
}
