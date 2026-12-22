import { t, type Language } from '../../i18n/translations'
import { isInsecureRemoteOrigin } from '../../lib/insecureOrigin'

/**
 * Shown on the sign-in and registration forms when the page was loaded over
 * plain HTTP from a non-loopback address, where everything typed into the form
 * is readable on the network path.
 */
export function InsecureOriginWarning({
  language = 'en',
}: {
  language?: Language
} = {}) {
  if (!isInsecureRemoteOrigin()) {
    return null
  }
  return (
    <div
      role="alert"
      className="mb-5 text-xs bg-nofx-danger/10 border border-nofx-danger/30 text-nofx-danger px-3 py-2 rounded-lg font-sans leading-relaxed"
    >
      <strong>{t('insecureOriginTitle', language)}</strong>{' '}
      {t('insecureOriginBody', language)}
    </div>
  )
}
