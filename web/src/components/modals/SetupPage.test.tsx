import { describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { SetupPage } from './SetupPage'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  config: { initialized: false } as Record<string, unknown>,
  register: vi.fn(),
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ register: h.register }),
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

vi.mock('../../lib/config', () => ({
  getSystemConfig: () => Promise.resolve(h.config),
  invalidateSystemConfig: vi.fn(),
}))

describe('SetupPage', () => {
  it('hides the setup token field when the server does not require one', async () => {
    h.config = { initialized: false }
    render(<SetupPage />)
    await waitFor(() =>
      expect(screen.queryByLabelText(/setup token/i)).toBeNull()
    )
    expect(screen.getByText('Welcome to NOFX')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '中文' })).toBeInTheDocument()
  })

  it('shows the setup token field when the server requires one', async () => {
    h.config = { initialized: false, setup_token_required: true }
    render(<SetupPage />)
    expect(await screen.findByLabelText(/setup token/i)).toBeInTheDocument()
  })
})
