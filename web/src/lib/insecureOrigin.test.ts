import { describe, expect, it } from 'vitest'
import { isInsecureRemoteOrigin } from './insecureOrigin'

describe('isInsecureRemoteOrigin', () => {
  it('treats loopback HTTP as safe', () => {
    expect(
      isInsecureRemoteOrigin({ protocol: 'http:', hostname: '127.0.0.1' })
    ).toBe(false)
    expect(
      isInsecureRemoteOrigin({ protocol: 'http:', hostname: 'localhost' })
    ).toBe(false)
  })

  it('flags plain HTTP on a non-loopback host', () => {
    expect(
      isInsecureRemoteOrigin({ protocol: 'http:', hostname: '192.168.1.20' })
    ).toBe(true)
  })

  it('treats HTTPS as safe', () => {
    expect(
      isInsecureRemoteOrigin({ protocol: 'https:', hostname: 'example.com' })
    ).toBe(false)
  })
})
