import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { describe, expect, it, vi } from 'vitest'
import { OFFICIAL_LINKS } from '../../constants/branding'
import type { Language } from '../../i18n/translations'
import HeaderBar from './HeaderBar'

const enEntries = ['Workspace', 'Config', 'Strategy', 'Data', 'Help']
const zhEntries = ['工作台', '配置', '策略', '数据', '帮助']

function LocationProbe() {
  const location = useLocation()
  return <div data-testid="location-probe">{location.pathname}</div>
}

function renderHeader(options?: {
  isLoggedIn?: boolean
  language?: Language
  onLoginRequired?: (featureName: string) => void
  initialPath?: string
}) {
  const {
    isLoggedIn = false,
    language = 'en',
    onLoginRequired,
    initialPath = '/data',
  } = options ?? {}

  render(
    <MemoryRouter initialEntries={[initialPath]}>
      <HeaderBar
        isLoggedIn={isLoggedIn}
        language={language}
        user={isLoggedIn ? { email: 'trader@example.com' } : null}
        onLoginRequired={onLoginRequired}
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

  it('shows the exact 5 navigation tabs in order in English and removes Agent (Beta) and Realtime', () => {
    const nav = renderHeader({ language: 'en' })
    const navButtons = Array.from(
      nav.querySelectorAll<HTMLButtonElement>('.nofx-nav-link')
    ).map((button) => button.textContent?.trim())

    expect(navButtons).toEqual(enEntries)
    expect(within(nav).queryByText(/Agent \(Beta\)/i)).toBeNull()
    expect(within(nav).queryByText(/Realtime/i)).toBeNull()
  })

  it('shows the exact 5 navigation tabs in order in Chinese and removes 实时', () => {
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
      <MemoryRouter initialEntries={['/data']}>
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
      <MemoryRouter initialEntries={['/data']}>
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

  it('keeps the GitHub and Telegram community links and removes the trader header slot', () => {
    const nav = renderHeader()
    for (const link of within(nav).getAllByRole('link', { name: 'GitHub' })) {
      expect(link).toHaveAttribute('href', OFFICIAL_LINKS.github)
    }
    for (const link of within(nav).getAllByRole('link', { name: 'Telegram' })) {
      expect(link).toHaveAttribute('href', OFFICIAL_LINKS.telegram)
    }
    expect(document.getElementById('dash-header-slot')).toBeNull()
  })
})
