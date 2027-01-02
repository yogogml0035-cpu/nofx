import { Globe } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/cn'
import { useLanguage } from '../../contexts/LanguageContext'
import type { Language } from '../../i18n/translations'

const languages: { code: Language; label: string; htmlLang: string }[] = [
  { code: 'zh', label: '中文', htmlLang: 'zh-CN' },
  { code: 'en', label: 'EN', htmlLang: 'en' },
]

export function LanguageSwitcher() {
  const { language, setLanguage } = useLanguage()

  return (
    <div
      role="group"
      aria-label={language === 'zh' ? '切换语言' : 'Language'}
      className="absolute top-4 right-4 z-50 flex items-center gap-1 rounded-md border border-border bg-card/90 p-1 shadow-sm backdrop-blur-sm"
    >
      <Globe
        size={14}
        className="ml-1 mr-0.5 text-muted-foreground"
        aria-hidden="true"
      />
      {languages.map(({ code, label, htmlLang }) => {
        const active = language === code
        return (
          <Button
            key={code}
            type="button"
            variant={active ? 'secondary' : 'ghost'}
            size="sm"
            aria-pressed={active}
            lang={htmlLang}
            onClick={() => setLanguage(code)}
            className={cn(
              'h-7 px-2.5 text-xs font-semibold',
              active && 'underline underline-offset-4'
            )}
          >
            {label}
          </Button>
        )
      })}
    </div>
  )
}
