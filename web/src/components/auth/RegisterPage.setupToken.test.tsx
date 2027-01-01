import { describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { RegisterPage } from './RegisterPage'

const h = vi.hoisted(() => ({
  language: 'en' as 'en' | 'zh',
  config: { initialized: false } as Record<string, unknown>,
  register: vi.fn(),
  refresh: vi.fn(),
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ register: h.register }),
}))

vi.mock('../../contexts/LanguageContext', () => ({
  useLanguage: () => ({ language: h.language }),
}))

vi.mock('../../hooks/useSystemConfig', () => ({
  useSystemConfig: () => ({
    config: h.config,
    loading: false,
    error: null,
    refresh: h.refresh,
  }),
}))

vi.mock('sonner', () => ({
  toast: { error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}))

describe('RegisterPage setup token', () => {
  it('hides the setup token field when the server does not require one', async () => {
    h.config = { initialized: false }
    render(
      <MemoryRouter>
        <RegisterPage />
      </MemoryRouter>
    )
    await waitFor(() =>
      expect(screen.queryByLabelText(/setup token/i)).toBeNull()
    )
    expect(screen.getByText('Create your account')).toBeInTheDocument()
  })

  it('shows the setup token field when the server requires one', async () => {
    h.config = { initialized: false, setup_token_required: true }
    render(
      <MemoryRouter>
        <RegisterPage />
      </MemoryRouter>
    )
    expect(await screen.findByLabelText(/setup token/i)).toBeInTheDocument()
  })
})
