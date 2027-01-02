import '@/components/ui/test-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { t } from '../../i18n/translations'
import LoginModal from './LoginModal'

function LocationProbe() {
  const location = useLocation()
  return <div data-testid="login-modal-loc">{location.pathname}</div>
}

function renderModal(onClose: () => void, language: 'en' | 'zh' = 'en') {
  return render(
    <MemoryRouter initialEntries={['/']}>
      <LoginModal onClose={onClose} language={language} />
      <LocationProbe />
    </MemoryRouter>
  )
}

describe('LoginModal shadcn dialog (T13 U4)', () => {
  beforeEach(() => {
    cleanup()
  })

  it('renders accessible dialog copy without /register link', () => {
    const { container } = renderModal(vi.fn())
    expect(screen.getByRole('dialog')).toHaveTextContent(
      t('accessNofxPlatform', 'en')
    )
    expect(screen.getByText(t('loginRegisterPrompt', 'en'))).toBeInTheDocument()
    expect(container.querySelector('a[href="/register"]')).toBeNull()
  })

  it('calls onClose exactly once on Escape and once on close icon click', () => {
    const onClose = vi.fn()
    renderModal(onClose)
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
    cleanup()

    const onClose2 = vi.fn()
    renderModal(onClose2, 'zh')
    fireEvent.click(
      screen.getByRole('button', { name: t('cancel', 'zh') })
    )
    expect(onClose2).toHaveBeenCalledTimes(1)
  })

  it('sign-in button closes once and navigates to /login', async () => {
    const onClose = vi.fn()
    renderModal(onClose)
    fireEvent.click(screen.getByRole('button', { name: t('signIn', 'en') }))
    expect(onClose).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(screen.getByTestId('login-modal-loc')).toHaveTextContent('/login')
    )
  })
})
