import { AlertCircle, Home } from 'lucide-react'
import { useLanguage } from '../contexts/LanguageContext'
import { t } from '../i18n/translations'

export function PageNotFound() {
  const { language } = useLanguage()

  return (
    <div className="flex min-h-[calc(100vh-72px)] items-center justify-center bg-[var(--canvas)] p-4 text-center">
      <div className="relative w-full max-w-md overflow-hidden rounded-2xl border border-[var(--line)] bg-white p-8 shadow-[var(--shadow-md)]">
        <div className="pointer-events-none absolute inset-0 bg-[linear-gradient(to_right,#80808008_1px,transparent_1px),linear-gradient(to_bottom,#80808008_1px,transparent_1px)] bg-[size:16px_16px]" />

        <div className="relative z-10 flex flex-col items-center gap-6">
          <div className="relative">
            <div className="absolute inset-0 animate-pulse rounded-full bg-[var(--binance-red)]/10 blur-xl" />
            <AlertCircle
              size={64}
              className="relative z-10 text-[var(--binance-red)]"
            />
          </div>

          <div className="space-y-2">
            <h1 className="font-mono text-4xl font-bold tracking-tighter text-[var(--ink)]">
              404
            </h1>
            <div className="inline-block border-b border-[var(--binance-red)]/30 pb-2 font-mono text-xs uppercase tracking-[0.3em] text-[var(--binance-red)]">
              {t('notFound.signalLost', language)}
            </div>
          </div>

          <p className="font-mono text-sm leading-relaxed text-[var(--text-secondary)]">
            {t('notFound.description', language)}
          </p>

          <a
            href="/"
            className="group mt-4 flex items-center gap-2 rounded-sm bg-[var(--brand)] px-6 py-3 text-sm font-bold uppercase tracking-widest text-white shadow-md transition-all hover:bg-[var(--brand-hover)]"
          >
            <Home size={16} />
            <span>{t('notFound.returnBase', language)}</span>
            <span className="-ml-2 opacity-0 transition-opacity group-hover:ml-0 group-hover:opacity-100">
              -&gt;
            </span>
          </a>
        </div>
      </div>
    </div>
  )
}
