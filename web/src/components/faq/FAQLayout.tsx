import { useCallback, useEffect, useMemo, useState } from 'react'
import { HelpCircle } from 'lucide-react'
import { Link, useLocation } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { FAQSearchBar } from './FAQSearchBar'
import { FAQSidebar } from './FAQSidebar'
import { FAQContent } from './FAQContent'
import {
  APACHE_2_URL,
  LIGHTWEIGHT_CHARTS_NOTICE,
  LIGHTWEIGHT_CHARTS_VERSION,
  TRADINGVIEW_URL,
} from './aboutNotices'
import { faqCategories } from '../../data/faqData'
import type { FAQCategory } from '../../data/faqData'
import { OFFICIAL_LINKS } from '../../constants/branding'
import { t, type Language } from '../../i18n/translations'

interface FAQLayoutProps {
  language: Language
}

export function FAQLayout({ language }: FAQLayoutProps) {
  const [searchTerm, setSearchTerm] = useState('')
  const [activeItemId, setActiveItemId] = useState<string | null>(null)
  const location = useLocation()

  const filteredCategories = useMemo(() => {
    if (!searchTerm.trim()) return faqCategories

    const term = searchTerm.toLowerCase()
    const filtered: FAQCategory[] = []
    faqCategories.forEach((category) => {
      const matchingItems = category.items.filter((item) =>
        `${t(item.questionKey, language)} ${t(item.answerKey, language)}`
          .toLowerCase()
          .includes(term)
      )
      if (matchingItems.length > 0) {
        filtered.push({ ...category, items: matchingItems })
      }
    })
    return filtered
  }, [searchTerm, language])

  const totalItems = useMemo(
    () =>
      faqCategories.reduce((sum, category) => sum + category.items.length, 0),
    []
  )

  const scrollToAbout = useCallback(() => {
    const el = document.getElementById('about')
    if (!el) return
    el.scrollIntoView({ block: 'start' })
    el.focus({ preventScroll: true })
  }, [])

  useEffect(() => {
    if (location.hash !== '#about') return
    scrollToAbout()
  }, [location.hash, scrollToAbout])

  const handleItemClick = (_categoryId: string, itemId: string) => {
    const element = document.getElementById(itemId)
    if (!element) return
    element.scrollIntoView({ block: 'start' })
  }

  return (
    <div className="min-h-screen w-full bg-background py-8 pt-24 text-foreground">
      <div className="mx-auto w-full max-w-6xl px-4 md:px-8">
        <div className="mb-8 border-b border-border pb-6">
          <div className="flex flex-col gap-4 md:flex-row md:items-center md:justify-between">
            <div className="flex items-center gap-4">
              <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-border bg-card text-primary md:h-14 md:w-14">
                <HelpCircle className="h-6 w-6 md:h-7 md:w-7" aria-hidden="true" />
              </div>
              <div>
                <h1 className="font-sans text-2xl font-bold text-foreground md:text-3xl">
                  {t('faqHelpTitle', language)}
                </h1>
                <p className="mt-1 font-sans text-xs text-muted-foreground">
                  {t('faqHelpSubtitle', language, { total: totalItems })}
                </p>
              </div>
            </div>
            <div className="flex w-full flex-wrap items-center gap-2 md:w-auto">
              <div className="min-w-[180px] flex-1 md:w-64 md:flex-none">
                <FAQSearchBar
                  searchTerm={searchTerm}
                  onSearchChange={setSearchTerm}
                  placeholder={t('faqSearchPlaceholder', language)}
                />
              </div>
              <Button variant="outline" size="sm" asChild className="h-11">
                <Link to="/faq#about" onClick={scrollToAbout}>
                  {t('settings.aboutAndNotices', language)}
                </Link>
              </Button>
            </div>
          </div>
        </div>

        <div className="flex gap-8">
          <aside className="hidden w-64 shrink-0 lg:block">
            <FAQSidebar
              categories={filteredCategories}
              activeItemId={activeItemId}
              language={language}
              onItemClick={handleItemClick}
            />
            <Link
              to="/faq#about"
              onClick={scrollToAbout}
              className="mt-4 inline-block px-2 text-sm font-medium text-primary hover:underline"
            >
              {t('settings.aboutAndNotices', language)}
            </Link>
          </aside>

          <main className="min-w-0 flex-1">
            {filteredCategories.length > 0 ? (
              <FAQContent
                categories={filteredCategories}
                language={language}
                onActiveItemChange={setActiveItemId}
              />
            ) : (
              <div className="rounded-xl border border-border bg-card py-16 text-center">
                <p className="font-sans text-sm text-muted-foreground">
                  {t('faqNoMatches', language, { search: searchTerm })}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => setSearchTerm('')}
                  className="mt-4"
                >
                  {t('faqClearSearch', language)}
                </Button>
              </div>
            )}
          </main>
        </div>

        <section
          id="about"
          aria-labelledby="about-heading"
          tabIndex={-1}
          data-testid="faq-about"
          className="mt-10 scroll-mt-24 rounded-xl border border-border bg-card p-6 text-card-foreground outline-none md:p-8"
        >
          <h2 id="about-heading" className="text-lg font-semibold text-foreground">
            {t('settings.aboutAndNotices', language)}
          </h2>

          <div className="mt-6 space-y-2">
            <h3 className="text-sm font-semibold text-foreground">
              {t('faqAboutChartLabel', language)}
            </h3>
            <p className="text-sm font-medium text-foreground">
              TradingView Lightweight Charts™ v{LIGHTWEIGHT_CHARTS_VERSION}
            </p>
            <pre
              data-testid="lwc-notice"
              className="mt-2 overflow-x-auto whitespace-pre-wrap break-words rounded-md bg-muted p-3 font-mono text-xs leading-5 text-foreground"
            >
              {LIGHTWEIGHT_CHARTS_NOTICE}
            </pre>
            <p className="pt-2 text-sm leading-6 text-foreground">
              {t('faqAboutCreatorText', language)}
              <a
                href={TRADINGVIEW_URL}
                target="_blank"
                rel="noopener noreferrer"
                className="ml-2 break-all text-primary underline underline-offset-4"
              >
                {TRADINGVIEW_URL}
              </a>
            </p>
            <p className="text-sm leading-6 text-foreground">
              {t('faqAboutApacheText', language)}{' '}
              <a
                href={APACHE_2_URL}
                target="_blank"
                rel="noopener noreferrer"
                className="break-all text-primary underline underline-offset-4"
              >
                Apache License 2.0
              </a>
            </p>
            <p className="text-sm leading-6 text-muted-foreground">
              {t('faqAboutTslibText', language)}
            </p>
          </div>

          <div className="mt-6 space-y-2 border-t border-border pt-6">
            <h3 className="text-sm font-semibold text-foreground">
              {t('faqAboutCommunityTitle', language)}
            </h3>
            <p className="flex flex-wrap gap-4 text-sm">
              <a
                href={OFFICIAL_LINKS.github}
                target="_blank"
                rel="noopener noreferrer"
                className="text-primary underline underline-offset-4"
              >
                GitHub
              </a>
              <a
                href={OFFICIAL_LINKS.telegram}
                target="_blank"
                rel="noopener noreferrer"
                className="text-primary underline underline-offset-4"
              >
                Telegram
              </a>
            </p>
            <p className="text-sm leading-6 text-muted-foreground">
              {t('faqAboutCommunityNote', language)}
            </p>
          </div>

          <div className="mt-6 space-y-2 border-t border-border pt-6">
            <h3 className="text-sm font-semibold text-foreground">
              {t('faqAboutLicenseTitle', language)}
            </h3>
            <p className="text-sm leading-6 text-foreground">
              {t('faqAboutLicenseText', language)}
            </p>
          </div>

          <div className="mt-6 space-y-2 border-t border-border pt-6">
            <h3 className="text-sm font-semibold text-foreground">
              {t('faqAboutRiskTitle', language)}
            </h3>
            <p className="text-sm leading-6 text-foreground">
              {t('faqAboutRiskText', language)}
            </p>
          </div>
        </section>

        <div className="mt-10 rounded-xl border border-border bg-card p-6 text-center md:p-8">
          <h3 className="font-sans text-sm font-bold text-foreground">
            {t('faqStillHaveQuestions', language)}
          </h3>
          <p className="mt-2 text-sm text-muted-foreground">
            {t('faqCommunityPrompt', language)}
          </p>
          <div className="mt-5 flex flex-wrap items-center justify-center gap-3">
            <Button variant="outline" asChild>
              <a
                href="https://github.com/NoFxAiOS/nofx"
                target="_blank"
                rel="noopener noreferrer"
              >
                GitHub
              </a>
            </Button>
            <Button asChild>
              <a
                href="https://t.me/nofx_dev_community"
                target="_blank"
                rel="noopener noreferrer"
              >
                {t('faqTelegramCommunity', language)}
              </a>
            </Button>
          </div>
        </div>
      </div>
    </div>
  )
}
