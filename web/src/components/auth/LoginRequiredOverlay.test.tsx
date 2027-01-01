import '@/components/ui/test-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { t } from '../../i18n/translations'
import { LoginRequiredOverlay } from './LoginRequiredOverlay'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  user: null as null | { email: string },
  config: { initialized: true } as { initialized: boolean } | null,
  configHookCalls: 0,
  onClose: vi.fn(),
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ user: h.user }),
}))
vi.mock('../../hooks/useSystemConfig', () => ({
  useSystemConfig: () => {
    h.configHookCalls += 1
    return {
      config: h.config,
      loading: false,
      error: null,
      refresh: vi.fn(),
    }
  },
}))

function renderOverlay(isOpen = true, featureName?: string) {
  return render(
    <MemoryRouter initialEntries={['/']}>
      <LoginRequiredOverlay
        isOpen={isOpen}
        onClose={h.onClose}
        featureName={featureName}
      />
      <Routes>
        <Route path="/login" element={<div>LOGIN_ROUTE</div>} />
      </Routes>
    </MemoryRouter>
  )
}

describe('LoginRequiredOverlay (T13 AC-01 / U4)', () => {
  beforeEach(() => {
    cleanup()
    h.language = 'en'
    h.user = null
    h.config = { initialized: true }
    h.configHookCalls = 0
    h.onClose.mockReset()
  })

  it('mounts no config hook or dialog when closed', () => {
    renderOverlay(false)
    expect(h.configHookCalls).toBe(0)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.querySelector('a[href="/register"]')).toBeNull()
  })

  it('hides /register when initialized and always offers /login', () => {
    renderOverlay(true)
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(document.querySelector('a[href="/login"]')).not.toBeNull()
    expect(document.querySelector('a[href="/register"]')).toBeNull()
  })

  it('shows /register only when uninitialized guest', () => {
    h.config = { initialized: false }
    const { unmount } = renderOverlay(true)
    expect(document.querySelector('a[href="/register"]')).not.toBeNull()
    unmount()

    h.user = { email: 'u@example.com' }
    const { unmount: unmountSecond } = renderOverlay(true)
    expect(document.querySelector('a[href="/register"]')).toBeNull()
    unmountSecond()

    h.user = null
    h.config = null
    renderOverlay(true)
    expect(document.querySelector('a[href="/register"]')).toBeNull()
  })

  it('interpolates featureName once and omits placeholder when default', () => {
    renderOverlay(true, 'Strategy editor')
    const desc = document.getElementById(
      screen.getByRole('dialog').getAttribute('aria-describedby') || ''
    )
    expect(desc?.textContent).toContain('Strategy editor')
    expect(desc?.textContent).not.toContain('{featureName}')
    expect(desc?.textContent?.split('Strategy editor').length).toBe(2)
    cleanup()

    renderOverlay(true)
    expect(document.body.textContent).not.toContain('{featureName}')
  })

  it('calls onClose exactly once on Escape and once on close icon button', () => {
    renderOverlay(true)
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(h.onClose).toHaveBeenCalledTimes(1)
    cleanup()
    h.onClose.mockReset()

    renderOverlay(true)
    const closeBtn = screen.getByRole('button', {
      name: t('cancel', h.language),
    })
    fireEvent.click(closeBtn)
    expect(h.onClose).toHaveBeenCalledTimes(1)
    expect(document.querySelector('a[href="/login"]')).not.toBeNull()
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('login link closes once and navigates to /login', async () => {
    renderOverlay(true)
    const loginLink = document.querySelector('a[href="/login"]')!
    fireEvent.click(loginLink)
    expect(h.onClose).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(screen.getByText('LOGIN_ROUTE')).toBeInTheDocument()
    )
    expect(t('loginRequired.loginButton', 'en')).toBeTruthy()
  })
})
