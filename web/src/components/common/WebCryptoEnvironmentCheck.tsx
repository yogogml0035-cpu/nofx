import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Loader2, ShieldAlert, ShieldCheck, ShieldMinus } from 'lucide-react'
import { CryptoService, diagnoseWebCryptoEnvironment } from '../../lib/crypto'
import { t, type Language } from '../../i18n/translations'

export type WebCryptoCheckStatus =
  | 'idle'
  | 'checking'
  | 'secure'
  | 'insecure'
  | 'unsupported'
  | 'disabled' // Transport encryption disabled

interface WebCryptoEnvironmentCheckProps {
  language: Language
  variant?: 'card' | 'compact'
  onStatusChange?: (status: WebCryptoCheckStatus) => void
}

export function WebCryptoEnvironmentCheck({
  language,
  variant = 'card',
  onStatusChange,
}: WebCryptoEnvironmentCheckProps) {
  const [status, setStatus] = useState<WebCryptoCheckStatus>('idle')
  const [summary, setSummary] = useState<string | null>(null)

  useEffect(() => {
    onStatusChange?.(status)
  }, [onStatusChange, status])

  const runCheck = useCallback(async () => {
    setStatus('checking')
    setSummary(null)

    try {
      // First check if transport encryption is enabled on the server
      const config = await CryptoService.fetchCryptoConfig()

      if (!config.transport_encryption) {
        setStatus('disabled')
        return
      }

      const result = diagnoseWebCryptoEnvironment()
      setSummary(
        t('environmentCheck.summary', language, {
          origin: result.origin || 'N/A',
          protocol: result.protocol || 'unknown',
        })
      )

      if (!result.isBrowser || !result.hasSubtleCrypto) {
        setStatus('unsupported')
        return
      }

      if (!result.isSecureContext) {
        setStatus('insecure')
        return
      }

      setStatus('secure')
    } catch {
      // If we can't fetch config, assume encryption is disabled
      setStatus('disabled')
    }
  }, [language])

  useEffect(() => {
    runCheck()
  }, [runCheck])

  const isCompact = variant === 'compact'
  const containerClass = isCompact
    ? 'space-y-2 rounded-md border border-border bg-card p-3 text-card-foreground'
    : 'space-y-3 rounded-md border border-border bg-card p-4 text-card-foreground'

  const isWarning = status === 'insecure' || status === 'unsupported'
  const statusRendererMap: Record<WebCryptoCheckStatus, () => ReactNode> = {
    secure: () => (
      <div className="flex items-start gap-2 text-xs text-foreground">
        <ShieldCheck
          className="h-4 w-4 shrink-0 text-success"
          aria-hidden="true"
        />
        <div>
          <div className="font-semibold">
            {t('environmentCheck.secureTitle', language)}
          </div>
          <div className="text-muted-foreground">
            {t('environmentCheck.secureDesc', language)}
          </div>
        </div>
      </div>
    ),
    insecure: () => (
      <div className="text-xs text-foreground">
        <div className="mb-1 flex items-start gap-2">
          <ShieldAlert
            className="h-4 w-4 shrink-0 text-destructive"
            aria-hidden="true"
          />
          <div className="font-semibold">
            {t('environmentCheck.insecureTitle', language)}
          </div>
        </div>
        <div className="text-muted-foreground">
          {t('environmentCheck.insecureDesc', language)}
        </div>
        <div className="mt-2 font-semibold">
          {t('environmentCheck.tipsTitle', language)}
        </div>
        <ul className="mt-1 list-disc space-y-1 pl-5">
          <li>{t('environmentCheck.tipHTTPS', language)}</li>
          <li>{t('environmentCheck.tipLocalhost', language)}</li>
          <li>{t('environmentCheck.tipIframe', language)}</li>
        </ul>
      </div>
    ),
    unsupported: () => (
      <div className="text-xs text-foreground">
        <div className="mb-1 flex items-start gap-2">
          <ShieldAlert
            className="h-4 w-4 shrink-0 text-destructive"
            aria-hidden="true"
          />
          <div className="font-semibold">
            {t('environmentCheck.unsupportedTitle', language)}
          </div>
        </div>
        <div className="text-muted-foreground">
          {t('environmentCheck.unsupportedDesc', language)}
        </div>
      </div>
    ),
    disabled: () => (
      <div className="flex items-start gap-2 text-xs text-foreground">
        <ShieldMinus
          className="h-4 w-4 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
        <div>
          <div className="font-semibold">
            {t('environmentCheck.disabledTitle', language)}
          </div>
          <div className="text-muted-foreground">
            {t('environmentCheck.disabledDesc', language)}
          </div>
        </div>
      </div>
    ),
    checking: () => (
      <div className="flex items-center gap-2 text-xs text-foreground">
        <Loader2 className="h-4 w-4 shrink-0 animate-spin" aria-hidden="true" />
        <span>{t('environmentCheck.checking', language)}</span>
      </div>
    ),
    idle: () => null,
  }

  const renderStatus = () => statusRendererMap[status]()

  return (
    <div className={containerClass}>
      {status !== 'idle' && (
        <div
          role={isWarning ? 'alert' : 'status'}
          aria-busy={status === 'checking'}
          className="space-y-2"
        >
          <div className="text-xs text-muted-foreground">
            {summary ?? t('environmentCheck.description', language)}
          </div>
          <div className="min-h-6">{renderStatus()}</div>
        </div>
      )}
    </div>
  )
}
