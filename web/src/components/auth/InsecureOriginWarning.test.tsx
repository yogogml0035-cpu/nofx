import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { InsecureOriginWarning } from './InsecureOriginWarning'

const h = vi.hoisted(() => ({ insecure: false }))

vi.mock('../../lib/insecureOrigin', () => ({
  isInsecureRemoteOrigin: () => h.insecure,
}))

describe('InsecureOriginWarning', () => {
  it('stays hidden on a loopback or HTTPS origin', () => {
    h.insecure = false
    render(<InsecureOriginWarning />)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('warns when the page is served over plain HTTP to a remote host', () => {
    h.insecure = true
    render(<InsecureOriginWarning />)
    expect(screen.getByRole('alert')).toHaveTextContent(
      /connection is not encrypted/i
    )
  })
})
