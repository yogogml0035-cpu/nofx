import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import { BrandLogo } from './BrandLogo'
import { Container } from './Container'

interface HeaderProps {
  simple?: boolean // For login/register pages
}

export function Header({ simple = false }: HeaderProps) {
  const { language, setLanguage } = useLanguage()

  return (
    <header className="sticky top-0 z-50 border-b border-[var(--line)] bg-white">
      <Container className="py-4">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-3">
            <BrandLogo />
            {!simple && (
              <p className="text-xs mono text-[var(--muted)]">
                {t('subtitle', language)}
              </p>
            )}
          </div>
          <div className="nofx-nav-language" aria-label="Language">
            {(['zh', 'en'] as const).map((code) => (
              <button
                key={code}
                onClick={() => setLanguage(code)}
                aria-pressed={language === code}
              >
                {code === 'zh' ? '中文' : 'EN'}
              </button>
            ))}
          </div>
        </div>
      </Container>
    </header>
  )
}
