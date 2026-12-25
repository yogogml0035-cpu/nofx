import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it, vi } from 'vitest'
import FlowLanding from './FlowLanding'

const h = vi.hoisted(() => ({ user: null as null | { email: string } }))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ user: h.user }),
}))

function renderLanding(
  language: 'en' | 'zh' = 'en',
  onLoginRequired?: (featureName: string) => void
) {
  render(
    <MemoryRouter>
      <FlowLanding language={language} onLoginRequired={onLoginRequired} />
    </MemoryRouter>
  )
}

describe('FlowLanding', () => {
  it('opens the login guide instead of navigating when a guest clicks a protected entry', () => {
    const onLoginRequired = vi.fn()
    renderLanding('en', onLoginRequired)

    fireEvent.click(screen.getByRole('link', { name: 'Open the terminal' }))
    fireEvent.click(
      screen.getByRole('link', { name: /Open the strategy editor/ })
    )

    expect(onLoginRequired).toHaveBeenCalledWith('Open the terminal')
    expect(onLoginRequired).toHaveBeenCalledWith('Open the strategy editor')
  })

  it('links the terminal, NOFXi card, sign in and register entries to local routes', () => {
    renderLanding()
    const terminalLinks = screen.getAllByRole('link', {
      name: 'Open the terminal',
    })
    expect(terminalLinks).toHaveLength(1)
    expect(terminalLinks[0]).toHaveAttribute('href', '/workspace')
    expect(
      screen.getByRole('link', { name: /Open Workspace & NOFXi/ })
    ).toHaveAttribute('href', '/workspace')
    expect(screen.getByRole('link', { name: 'Sign in' })).toHaveAttribute(
      'href',
      '/login'
    )
    expect(
      screen.getByRole('link', { name: 'Create account' })
    ).toHaveAttribute('href', '/register')
  })

  it('presents the local product without upstream-only features', () => {
    renderLanding()
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      /Intelligence/
    )
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      /that trades\./
    )
    for (const term of ['NOFXi', 'Gate', 'Telegram']) {
      expect(screen.getAllByText(new RegExp(term, 'i')).length).toBeGreaterThan(
        0
      )
    }
    expect(screen.getByText('Your markets. Connected.')).toBeInTheDocument()
    expect(screen.getByText(/Less friction\./)).toBeInTheDocument()
    expect(screen.getByText(/Your workspace\./)).toBeInTheDocument()
    expect(document.body.textContent).not.toMatch(
      /Frontier|Autopilot|Claw402|Hyperliquid|Vergex|TradingView/i
    )
  })

  it('renders the complete Chinese landing copy', () => {
    renderLanding('zh')
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      /能对话的/
    )
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      /AI 交易终端/
    )
    expect(screen.getByText('你的市场，已连接。')).toBeInTheDocument()
    expect(screen.getByText(/少一点摩擦。/)).toBeInTheDocument()
    expect(screen.getByText(/你的工作区。/)).toBeInTheDocument()
    const terminalLinks = screen.getAllByRole('link', { name: '进入终端' })
    expect(terminalLinks).toHaveLength(1)
    expect(terminalLinks[0]).toHaveAttribute('href', '/workspace')
    expect(
      screen.getByRole('link', { name: /打开工作台与 NOFXi/ })
    ).toHaveAttribute('href', '/workspace')
    expect(screen.getByRole('link', { name: '登录' })).toHaveAttribute(
      'href',
      '/login'
    )
    expect(screen.getByRole('link', { name: '注册' })).toHaveAttribute(
      'href',
      '/register'
    )
    expect(document.body.textContent).not.toMatch(
      /Frontier|Autopilot|Claw402|Hyperliquid|Vergex|TradingView/i
    )
  })
})
