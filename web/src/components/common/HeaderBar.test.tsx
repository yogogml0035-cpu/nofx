import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it } from 'vitest'
import { OFFICIAL_LINKS } from '../../constants/branding'
import HeaderBar from './HeaderBar'

const entries = [
  'Data',
  'Config',
  'Agent (Beta)',
  'Dashboard',
  'Strategy',
  'Realtime',
  'Help',
]

function renderHeader() {
  render(
    <MemoryRouter initialEntries={['/']}>
      <HeaderBar isLoggedIn={false} language="en" />
    </MemoryRouter>
  )
  return screen.getByRole('navigation', { name: 'Main navigation' })
}

describe('HeaderBar', () => {
  it('shows the seven local entries in upstream order', () => {
    const nav = renderHeader()
    const labels = within(nav)
      .getAllByRole('button')
      .map((button) => button.textContent?.trim())
    expect(labels.filter((label) => entries.includes(label || ''))).toEqual(
      entries
    )
  })

  it('does not offer Frontier, Hyperliquid or a wallet connection', () => {
    const nav = renderHeader()
    expect(within(nav).queryByText(/frontier/i)).toBeNull()
    expect(within(nav).queryByText(/hyperliquid/i)).toBeNull()
    expect(within(nav).queryByText(/wallet/i)).toBeNull()
  })

  it('keeps the GitHub and Telegram community links', () => {
    const nav = renderHeader()
    for (const link of within(nav).getAllByRole('link', { name: 'GitHub' })) {
      expect(link).toHaveAttribute('href', OFFICIAL_LINKS.github)
    }
    for (const link of within(nav).getAllByRole('link', { name: 'Telegram' })) {
      expect(link).toHaveAttribute('href', OFFICIAL_LINKS.telegram)
    }
  })
})
