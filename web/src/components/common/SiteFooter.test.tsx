import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { t } from '../../i18n/translations'
import { OFFICIAL_LINKS } from '../../constants/branding'
import { SiteFooter } from './SiteFooter'

describe('SiteFooter semantic tokens (T13 AC-03)', () => {
  it('renders risk notice and community links without legacy footer classes', () => {
    const { container } = render(<SiteFooter language="en" />)
    expect(container.querySelector('footer')?.className).toContain('bg-card')
    expect(screen.getByText(t('footerWarning', 'en'))).toBeInTheDocument()
    expect(screen.getByText(t('footerTitle', 'en'))).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /GitHub/ })).toHaveAttribute(
      'href',
      OFFICIAL_LINKS.github
    )
    expect(screen.getByRole('link', { name: /Telegram/ })).toHaveAttribute(
      'href',
      OFFICIAL_LINKS.telegram
    )
  })
})
