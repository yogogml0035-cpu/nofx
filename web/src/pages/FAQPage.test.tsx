import '@/components/ui/test-dom'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom'
import { t } from '../i18n/translations'
import { OFFICIAL_LINKS } from '../constants/branding'
import {
  LIGHTWEIGHT_CHARTS_NOTICE,
  LIGHTWEIGHT_CHARTS_VERSION,
} from '../components/faq/aboutNotices'
import { FAQPage } from './FAQPage'

const h = vi.hoisted(() => ({ language: 'en' as 'en' | 'zh' }))

vi.mock('../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

class IntersectionObserverMock {
  observe() {}
  unobserve() {}
  disconnect() {}
}

vi.stubGlobal('IntersectionObserver', IntersectionObserverMock)

const EXPECTED_NOTICE_HEX = '54726164696e6756696577204c6967687477656967687420436861727473e284a20a436f707972696768742028d1812920323032352054726164696e67566965772c20496e632e2068747470733a2f2f7777772e74726164696e67766965772e636f6d2f0a'

function renderFaq(entry = '/faq') {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <FAQPage />
    </MemoryRouter>
  )
}

describe('FAQPage', () => {
  it('uses the Flow help header and category entry counts', () => {
    h.language = 'en'
    renderFaq()
    expect(
      screen.getByRole('heading', { level: 1, name: 'Help & guides' })
    ).toBeInTheDocument()
    expect(screen.getAllByText('6 entries').length).toBeGreaterThan(0)
  })

  it('reports an empty search in the Flow layout', () => {
    h.language = 'en'
    renderFaq()
    fireEvent.change(screen.getByPlaceholderText('Search FAQ...'), {
      target: { value: 'zzzz-no-match' },
    })
    expect(
      screen.getByText(/No matching questions for “zzzz-no-match”/)
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Clear search' })
    ).toBeInTheDocument()
  })

  it('renders the Chinese help header', () => {
    h.language = 'zh'
    renderFaq()
    expect(
      screen.getByRole('heading', { level: 1, name: '帮助与指南' })
    ).toBeInTheDocument()
  })
})

describe('FAQPage About & Notices (T13 AC-03)', () => {
  it('renders 2 features entries and no legacy competition FAQ item', () => {
    h.language = 'en'
    renderFaq()
    expect(screen.getAllByText('2 entries').length).toBeGreaterThan(0)
    expect(screen.getAllByText('6 entries').length).toBeGreaterThan(0)
    expect(document.getElementById('competition-mode')).toBeNull()
    expect(screen.queryByText('What is Competition Mode?')).toBeNull()
    expect(LIGHTWEIGHT_CHARTS_VERSION).toBe('5.1.0')
  })

  it('hash #about scrolls and focuses section with byte-exact NOTICE and links', async () => {
    h.language = 'en'
    const spy = vi.spyOn(Element.prototype, 'scrollIntoView')
    renderFaq('/faq#about')

    await waitFor(() =>
      expect(document.getElementById('about')).toHaveFocus()
    )
    expect(spy).toHaveBeenCalledWith({ block: 'start' })
    const about = document.getElementById('about')!
    expect(about.className).toContain('scroll-mt-24')
    expect(document.getElementById('about-heading')?.textContent).toBe(
      t('settings.aboutAndNotices', 'en')
    )
    spy.mockRestore()

    const pre = screen.getByTestId('lwc-notice')
    expect(pre.textContent).toBe(LIGHTWEIGHT_CHARTS_NOTICE)
    const hex = Array.from(
      new TextEncoder().encode(pre.textContent || '')
    )
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('')
    expect(hex).toBe(EXPECTED_NOTICE_HEX)
    expect(pre.textContent!.indexOf('\u2122')).toBe(30)
    expect(pre.textContent!.charCodeAt(30)).toBe(0x2122)
    expect(pre.textContent!.indexOf('(')).toBeGreaterThan(0)
    expect(
      pre.textContent!.charCodeAt(pre.textContent!.indexOf('(') + 1)
    ).toBe(0x0441)
    expect(pre.textContent!.endsWith('\n')).toBe(true)
  })

  it('shows TradingView, Apache, community links, license and risk copy', () => {
    h.language = 'zh'
    renderFaq('/faq#about')
    const about = document.getElementById('about')!
    expect(document.getElementById('about-heading')?.textContent).toBe(
      '关于与声明'
    )
    const tv = about.querySelector<HTMLAnchorElement>(
      'a[href="https://www.tradingview.com/"]'
    )
    expect(tv).not.toBeNull()
    expect(tv?.textContent).toContain('https://www.tradingview.com/')
    expect(tv?.getAttribute('rel')).toContain('noopener')
    expect(
      about.querySelector('a[href="https://www.apache.org/licenses/LICENSE-2.0"]')
    ).not.toBeNull()
    expect(
      about.querySelector(`a[href="${OFFICIAL_LINKS.github}"]`)
    ).not.toBeNull()
    expect(
      about.querySelector(`a[href="${OFFICIAL_LINKS.telegram}"]`)
    ).not.toBeNull()
    expect(screen.getByText(t('faqAboutRiskText', 'zh'))).toBeInTheDocument()
    expect(screen.getByText(t('faqAboutLicenseText', 'zh'))).toBeInTheDocument()
    expect(screen.getByText(t('faqAboutTslibText', 'zh'))).toBeInTheDocument()
    expect(screen.getByText(/v5\.1\.0/)).toBeInTheDocument()
  })

  it('renders byte-identical NOTICE in en and zh', () => {
    h.language = 'en'
    const { rerender } = renderFaq('/faq#about')
    const enText = screen.getByTestId('lwc-notice').textContent
    h.language = 'zh'
    rerender(
      <MemoryRouter initialEntries={['/faq#about']}>
        <FAQPage />
      </MemoryRouter>
    )
    expect(screen.getByTestId('lwc-notice').textContent).toBe(enText)
    expect(screen.getByTestId('lwc-notice').textContent).toBe(
      LIGHTWEIGHT_CHARTS_NOTICE
    )
  })

  it('keeps #about visible when FAQ search has no matches', () => {
    h.language = 'en'
    renderFaq()
    fireEvent.change(screen.getByPlaceholderText('Search FAQ...'), {
      target: { value: 'zzzz-no-match' },
    })
    expect(document.getElementById('about')).not.toBeNull()
    expect(screen.getByTestId('lwc-notice')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Clear search' })
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: t('faqClearInput', 'en') })
    ).toBeInTheDocument()
    expect(document.querySelector('aside nav')?.className).toContain('max-h-')
  })

  it('navigating from a settings route link to /faq#about focuses #about', async () => {
    h.language = 'zh'
    render(
      <MemoryRouter initialEntries={['/settings']}>
        <Routes>
          <Route
            path="/settings"
            element={<Link to="/faq#about">设置关于入口</Link>}
          />
          <Route path="/faq" element={<FAQPage />} />
        </Routes>
      </MemoryRouter>
    )
    fireEvent.click(screen.getByText('设置关于入口'))
    await waitFor(() =>
      expect(document.getElementById('about')).toHaveFocus()
    )
    expect(document.getElementById('about-heading')?.textContent).toBe(
      '关于与声明'
    )
  })

  it('exposes visible About links with matching localized label', async () => {
    h.language = 'zh'
    renderFaq('/faq')
    const links = screen.getAllByRole('link', { name: '关于与声明' })
    expect(links.length).toBeGreaterThan(0)
    expect(links[0]).toHaveAttribute('href', '/faq#about')
    fireEvent.click(links[0])
    await waitFor(() =>
      expect(document.getElementById('about')).toHaveFocus()
    )
  })
})
