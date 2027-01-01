import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { describe, expect, it, vi } from 'vitest'
import type { Language } from '../../i18n/translations'
import HeaderBar from './HeaderBar'

const enEntries = ['Workspace', 'Config', 'Strategy', 'Help']
const zhEntries = ['工作台', '配置', '策略', '帮助']

function LocationProbe() {
  const location = useLocation()
  return (
    <>
      <div data-testid="location-probe">{location.pathname}</div>
      <div data-testid="location-full">
        {location.pathname}
        {location.search}
      </div>
    </>
  )
}

function renderHeader(options?: {
  isLoggedIn?: boolean
  language?: Language
  onLoginRequired?: (featureName: string) => void
  onLanguageChange?: (lang: Language) => void
  onLogout?: () => void
  initialPath?: string
}) {
  const {
    isLoggedIn = false,
    language = 'en',
    onLoginRequired,
    onLanguageChange,
    onLogout,
    initialPath = '/strategy',
  } = options ?? {}

  render(
    <MemoryRouter initialEntries={[initialPath]}>
      <HeaderBar
        isLoggedIn={isLoggedIn}
        language={language}
        user={isLoggedIn ? { email: 'trader@example.com' } : null}
        onLoginRequired={onLoginRequired}
        onLanguageChange={onLanguageChange}
        onLogout={onLogout}
      />
      <LocationProbe />
    </MemoryRouter>
  )
  return screen.getByRole('navigation', { name: 'Main navigation' })
}

describe('HeaderBar', () => {
  it('closes the mobile menu when a guest picks a protected entry', () => {
    const onLoginRequired = vi.fn()
    const nav = renderHeader({ onLoginRequired })
    const toggle = within(nav).getByRole('button', {
      name: 'Open navigation',
    })
    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')

    fireEvent.click(within(nav).getByRole('button', { name: 'Workspace' }))

    expect(onLoginRequired).toHaveBeenCalledWith('Workspace')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
  })

  it('shows the exact 4 navigation tabs in order in English and removes Agent (Beta) and Realtime', () => {
    const nav = renderHeader({ language: 'en' })
    const navButtons = Array.from(
      nav.querySelectorAll<HTMLButtonElement>('.nofx-nav-link')
    ).map((button) => button.textContent?.trim())

    expect(navButtons).toEqual(enEntries)
    expect(within(nav).queryByText(/Agent \(Beta\)/i)).toBeNull()
    expect(within(nav).queryByText(/Realtime/i)).toBeNull()
  })

  it('shows the exact 4 navigation tabs in order in Chinese and removes 实时', () => {
    const nav = renderHeader({ language: 'zh' })
    const navButtons = Array.from(
      nav.querySelectorAll<HTMLButtonElement>('.nofx-nav-link')
    ).map((button) => button.textContent?.trim())

    expect(navButtons).toEqual(zhEntries)
    expect(within(nav).queryByText(/Agent \(Beta\)/i)).toBeNull()
    expect(within(nav).queryByText('实时')).toBeNull()
  })

  it('navigates brand logo to /workspace when authenticated and / when logged out', () => {
    const { unmount } = render(
      <MemoryRouter initialEntries={['/strategy']}>
        <HeaderBar
          isLoggedIn={true}
          language="en"
          user={{ email: 'trader@example.com' }}
        />
        <LocationProbe />
      </MemoryRouter>
    )
    fireEvent.click(screen.getByRole('button', { name: 'NOFX home' }))
    expect(screen.getByTestId('location-probe')).toHaveTextContent('/workspace')
    unmount()

    render(
      <MemoryRouter initialEntries={['/strategy']}>
        <HeaderBar isLoggedIn={false} language="en" user={null} />
        <LocationProbe />
      </MemoryRouter>
    )
    fireEvent.click(screen.getByRole('button', { name: 'NOFX home' }))
    expect(screen.getByTestId('location-probe')).toHaveTextContent('/')
  })

  it('does not offer Frontier, Hyperliquid or a wallet connection', () => {
    const nav = renderHeader()
    expect(within(nav).queryByText(/frontier/i)).toBeNull()
    expect(within(nav).queryByText(/hyperliquid/i)).toBeNull()
    expect(within(nav).queryByText(/wallet/i)).toBeNull()
  })

  it('removes GitHub and Telegram links from desktop, mobile menu and account menu', () => {
    const onLanguageChange = vi.fn()
    const onLogout = vi.fn()
    const nav = renderHeader({
      isLoggedIn: true,
      onLanguageChange,
      onLogout,
      initialPath: '/workspace',
    })

    expect(
      within(nav).queryByRole('link', { name: /GitHub/i })
    ).toBeNull()
    expect(
      within(nav).queryByRole('link', { name: /Telegram/i })
    ).toBeNull()
    expect(nav.querySelector('.nofx-nav-mobile-community')).toBeNull()

    const mobileToggle = within(nav).getByRole('button', {
      name: 'Open navigation',
    })
    fireEvent.click(mobileToggle)
    expect(mobileToggle).toHaveAttribute('aria-expanded', 'true')
    expect(
      within(nav).queryByRole('link', { name: /GitHub|Telegram/i })
    ).toBeNull()
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(mobileToggle).toHaveAttribute('aria-expanded', 'false')

    const accountBtn = within(nav).getByRole('button', {
      name: 'Account menu for trader@example.com',
    })
    fireEvent.click(accountBtn)
    expect(accountBtn).toHaveAttribute('aria-expanded', 'true')
    const menu = document.getElementById('nofx-user-menu')!
    expect(menu).not.toBeNull()
    expect(
      within(menu).queryByRole('link', { name: /GitHub|Telegram/i })
    ).toBeNull()
    expect(within(menu).queryByText('GitHub')).toBeNull()
    expect(within(menu).queryByText('Telegram')).toBeNull()
    expect(
      within(menu).getByRole('button', { name: /Account Settings/i })
    ).toBeInTheDocument()
    expect(
      within(menu).getByRole('button', { name: /Sign Out|退出登录/i })
    ).toBeInTheDocument()

    fireEvent.keyDown(document, { key: 'Escape' })
    expect(accountBtn).toHaveAttribute('aria-expanded', 'false')

    fireEvent.click(accountBtn)
    expect(accountBtn).toHaveAttribute('aria-expanded', 'true')
    fireEvent.mouseDown(document.body)
    expect(accountBtn).toHaveAttribute('aria-expanded', 'false')

    const zhBtn = within(nav).getByRole('button', { name: '中文' })
    const enBtn = within(nav).getByRole('button', { name: 'EN' })
    expect(zhBtn).toHaveAttribute('aria-pressed', 'false')
    expect(enBtn).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(zhBtn)
    expect(onLanguageChange).toHaveBeenCalledWith('zh')

    expect(
      within(nav).getByRole('button', { name: 'NOFX home' })
    ).toBeInTheDocument()
    expect(
      within(nav).getByRole('button', { name: 'Workspace' })
    ).toHaveAttribute('aria-current', 'page')
    expect(document.getElementById('dash-header-slot')).toBeNull()

    cleanup()
    const guestNav = renderHeader({ isLoggedIn: false })
    expect(
      within(guestNav).queryByRole('link', { name: /GitHub|Telegram/i })
    ).toBeNull()
  })
})

describe('HeaderBar logo destination (T13)', () => {
  it('sends signed-in logo to workspace overview and guest logo to root', () => {
    for (const start of ['/strategy', '/workspace?trader=abcd-1111-first']) {
      const { unmount } = render(
        <MemoryRouter initialEntries={[start]}>
          <HeaderBar
            isLoggedIn={true}
            language="en"
            user={{ email: 'trader@example.com' }}
          />
          <LocationProbe />
        </MemoryRouter>
      )
      fireEvent.click(screen.getByRole('button', { name: 'NOFX home' }))
      expect(screen.getByTestId('location-full').textContent).toBe(
        '/workspace?view=overview'
      )
      unmount()
    }

    render(
      <MemoryRouter initialEntries={['/strategy']}>
        <HeaderBar isLoggedIn={false} language="en" user={null} />
        <LocationProbe />
      </MemoryRouter>
    )
    fireEvent.click(screen.getByRole('button', { name: 'NOFX home' }))
    expect(screen.getByTestId('location-full').textContent).toBe('/')
  })
})
