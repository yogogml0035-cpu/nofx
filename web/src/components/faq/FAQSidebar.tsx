import type { FAQCategory } from '../../data/faqData'
import { t, type Language } from '../../i18n/translations'

interface FAQSidebarProps {
  categories: FAQCategory[]
  activeItemId: string | null
  language: Language
  onItemClick: (categoryId: string, itemId: string) => void
}

export function FAQSidebar({
  categories,
  activeItemId,
  language,
  onItemClick,
}: FAQSidebarProps) {
  return (
    <nav className="sticky top-24 max-h-[calc(100vh-120px)] overflow-y-auto pr-2">
      <div className="space-y-5">
        {categories.map((category) => (
          <div key={category.id}>
            <div className="mb-2 flex items-center gap-2 px-2">
              <category.icon className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
              <h3 className="font-sans text-xs font-semibold text-foreground">
                {t(category.titleKey, language)}
              </h3>
            </div>
            <ul className="space-y-0.5 border-l border-border">
              {category.items.map((item) => {
                const isActive = activeItemId === item.id
                return (
                  <li key={item.id}>
                    <button
                      type="button"
                      aria-current={isActive ? 'true' : undefined}
                      onClick={() => onItemClick(category.id, item.id)}
                      className={`-ml-px w-full border-l-2 py-1.5 pl-3 pr-2 text-left text-[13px] leading-5 transition-colors ${
                        isActive
                          ? 'border-primary bg-accent font-medium text-foreground'
                          : 'border-transparent text-muted-foreground hover:border-primary/40 hover:text-foreground'
                      }`}
                    >
                      {t(item.questionKey, language)}
                    </button>
                  </li>
                )
              })}
            </ul>
          </div>
        ))}
      </div>
    </nav>
  )
}
