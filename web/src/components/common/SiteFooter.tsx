import { OFFICIAL_LINKS } from '../../constants/branding'
import { t, type Language } from '../../i18n/translations'
import { BrandLogo } from './BrandLogo'

interface SiteFooterProps {
  language: Language
}

export function SiteFooter({ language }: SiteFooterProps) {
  return (
    <footer className="border-t border-border bg-card py-6 text-muted-foreground">
      <div className="mx-auto flex max-w-6xl flex-col items-center justify-between gap-4 px-4 md:flex-row md:px-8">
        <BrandLogo />
        <div className="space-y-1 text-center md:text-left">
          <p className="text-xs font-medium text-foreground">
            {t('footerTitle', language)}
          </p>
          <p className="text-xs text-muted-foreground">
            {t('footerWarning', language)}
          </p>
        </div>
        <div className="flex items-center gap-4 text-xs font-medium">
          <a
            href={OFFICIAL_LINKS.github}
            target="_blank"
            rel="noopener noreferrer"
            className="text-primary hover:underline"
          >
            GitHub ↗
          </a>
          <a
            href={OFFICIAL_LINKS.telegram}
            target="_blank"
            rel="noopener noreferrer"
            className="text-primary hover:underline"
          >
            Telegram Community ↗
          </a>
        </div>
      </div>
    </footer>
  )
}
