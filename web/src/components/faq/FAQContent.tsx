import { useEffect, useRef } from 'react'
import type { FAQCategory } from '../../data/faqData'
import { t, type Language } from '../../i18n/translations'

interface FAQContentProps {
  categories: FAQCategory[]
  language: Language
  onActiveItemChange: (itemId: string) => void
}

export function FAQContent({
  categories,
  language,
  onActiveItemChange,
}: FAQContentProps) {
  const sectionRefs = useRef<Map<string, HTMLElement>>(new Map())

  useEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => {
        entries.forEach((entry) => {
          if (entry.isIntersecting) {
            const itemId = entry.target.getAttribute('data-item-id')
            if (itemId) onActiveItemChange(itemId)
          }
        })
      },
      { rootMargin: '-100px 0px -80% 0px', threshold: 0 }
    )

    sectionRefs.current.forEach((ref) => observer.observe(ref))
    return () => {
      sectionRefs.current.forEach((ref) => observer.unobserve(ref))
    }
  }, [onActiveItemChange, categories])

  const setRef = (itemId: string, element: HTMLElement | null) => {
    if (element) sectionRefs.current.set(itemId, element)
    else sectionRefs.current.delete(itemId)
  }

  return (
    <div className="space-y-8">
      {categories.map((category) => (
        <div
          key={category.id}
          id={category.id}
          className="overflow-hidden rounded-xl border border-nofx-gold/20 bg-nofx-bg-lighter"
        >
          {/* category header — terminal small-caps strip */}
          <div className="flex items-center gap-2.5 border-b border-nofx-gold/20 bg-nofx-bg px-5 py-3 md:px-6">
            <category.icon className="h-4 w-4 text-nofx-gold" />
            <h2 className="font-sans text-xs font-bold uppercase tracking-[0.18em] text-nofx-text">
              {t(category.titleKey, language)}
            </h2>
            <span className="ml-auto font-sans text-[10px] tracking-normal text-nofx-text-muted">
              {category.items.length}{' '}
              {category.items.length === 1
                ? t('faqEntry', language)
                : t('faqEntries', language)}
            </span>
          </div>

          <div className="divide-y divide-[rgba(25,36,52,0.10)]">
            {category.items.map((item) => (
              <section
                key={item.id}
                id={item.id}
                data-item-id={item.id}
                ref={(el) => setRef(item.id, el)}
                className="scroll-mt-24 px-5 py-5 md:px-6"
              >
                <h3 className="mb-3 text-[15px] font-semibold leading-6 text-nofx-text">
                  {t(item.questionKey, language)}
                </h3>
                <p className="text-sm leading-6 text-nofx-text-muted">
                  {t(item.answerKey, language)}
                </p>
              </section>
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}
