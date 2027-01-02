import { Search, X } from 'lucide-react'
import { Input } from '@/components/ui/input'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'

interface FAQSearchBarProps {
  searchTerm: string
  onSearchChange: (value: string) => void
  placeholder?: string
}

export function FAQSearchBar({
  searchTerm,
  onSearchChange,
  placeholder = 'Search FAQ...',
}: FAQSearchBarProps) {
  const { language } = useLanguage()

  return (
    <div className="group relative">
      <Search
        aria-hidden="true"
        className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground group-focus-within:text-primary"
      />
      <Input
        type="text"
        value={searchTerm}
        onChange={(e) => onSearchChange(e.target.value)}
        placeholder={placeholder}
        aria-label={placeholder}
        className="h-11 border-input bg-card pl-10 pr-10 font-sans text-sm text-foreground placeholder:text-muted-foreground/70"
      />
      {searchTerm && (
        <button
          type="button"
          aria-label={t('faqClearInput', language)}
          onClick={() => onSearchChange('')}
          className="absolute right-2 top-1/2 flex h-7 w-7 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <X className="h-4 w-4" aria-hidden="true" />
        </button>
      )}
    </div>
  )
}
