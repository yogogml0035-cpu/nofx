import { beforeEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({
  onRequest: null as
    | null
    | ((config: Record<string, unknown>) => Record<string, unknown>),
  lastConfig: null as null | { headers: Record<string, string> },
}))

vi.mock('axios', () => {
  const instance = {
    interceptors: {
      request: {
        use: (
          fulfilled: (
            config: Record<string, unknown>
          ) => Record<string, unknown>
        ) => {
          h.onRequest = fulfilled
        },
      },
      response: { use: vi.fn() },
    },
    request: async (config: Record<string, unknown>) => {
      const withHeaders = {
        ...config,
        headers: {
          ...((config as { headers?: Record<string, string> }).headers ?? {}),
        },
      }
      const resolved = h.onRequest ? h.onRequest(withHeaders) : withHeaders
      h.lastConfig = resolved as { headers: Record<string, string> }
      return { data: {} }
    },
  }
  return {
    default: { create: () => instance, isAxiosError: vi.fn(() => false) },
    create: vi.fn(() => instance),
    isAxiosError: vi.fn(() => false),
  }
})

import { httpClient } from './httpClient'

describe('Accept-Language fallback', () => {
  beforeEach(() => {
    localStorage.clear()
    h.lastConfig = null
  })

  it('sends English to the server when the stored language is the removed Indonesian value', async () => {
    localStorage.setItem('language', 'id')

    await httpClient.get('/api/status')

    expect(h.lastConfig?.headers['Accept-Language']).toBe('en')
  })

  it('keeps Chinese for the server when Chinese is selected', async () => {
    localStorage.setItem('language', 'zh')

    await httpClient.get('/api/status')

    expect(h.lastConfig?.headers['Accept-Language']).toBe('zh')
  })
})
