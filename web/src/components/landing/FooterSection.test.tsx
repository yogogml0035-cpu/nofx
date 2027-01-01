import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { t } from '../../i18n/translations'
import { OFFICIAL_LINKS } from '../../constants/branding'
import FooterSection from './FooterSection'

describe('FooterSection public links and risk notice (T13 AC-03)', () => {
  it('keeps GitHub, Telegram, and readable risk warning in en and zh', () => {
    const { container, unmount } = render(<FooterSection language="en" />)
    expect(screen.getByText(t('footerWarning', 'en'))).toBeInTheDocument()
    const warning = screen.getByText(t('footerWarning', 'en'))
    expect(warning.className).toContain('text-foreground')
    expect(container.querySelector('footer')?.className).toContain(
      'bg-background'
    )
    expect(container.querySelector('footer')?.style.background).toBe('')
    expect(
      screen.getAllByRole('link', { name: 'GitHub' })[0]
    ).toHaveAttribute('href', OFFICIAL_LINKS.github)
    expect(
      screen.getAllByRole('link', { name: 'Telegram' })[0]
    ).toHaveAttribute('href', OFFICIAL_LINKS.telegram)
    unmount()

    render(<FooterSection language="zh" />)
    expect(screen.getByText(t('footerWarning', 'zh'))).toBeInTheDocument()
  })

  it('uses localized documentation label and has no register or legacy route links', () => {
    const { container, unmount } = render(<FooterSection language="zh" />)
    expect(screen.getByText(t('documentation', 'zh'))).toBeInTheDocument()
    const hrefs = Array.from(container.querySelectorAll('a')).map((a) =>
      a.getAttribute('href') || ''
    )
    expect(hrefs.length).toBeGreaterThan(0)
    for (const bad of ['/register', '/competition', '/dashboard']) {
      expect(hrefs.some((h) => h.includes(bad))).toBe(false)
    }
    unmount()

    render(<FooterSection language="en" />)
    expect(screen.getByText(t('documentation', 'en'))).toBeInTheDocument()
  })
})
