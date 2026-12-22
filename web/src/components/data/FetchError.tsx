import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'

export function FetchError({ lastSuccessAt }: { lastSuccessAt: Date | null }) {
  const { language } = useLanguage()
  return (
    <span className="flex items-center gap-1.5 text-[11px]">
      <span className="rounded-md bg-nofx-danger/10 px-1.5 py-0.5 font-semibold text-nofx-danger">
        {t('dataPage.fetchFailed', language)}
      </span>
      {lastSuccessAt && (
        <span className="font-mono text-nofx-text-muted">
          ({t('dataPage.lastOk', language)} {lastSuccessAt.toLocaleTimeString()}
          )
        </span>
      )}
    </span>
  )
}
