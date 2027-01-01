import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { getSystemConfig, invalidateSystemConfig } from './config'
import { useSystemConfig } from '../hooks/useSystemConfig'

function jsonRes(body: unknown, ok = true, status = 200): Response {
  return { ok, status, json: async () => body } as Response
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('lib/config system config fetching and retry', () => {
  beforeEach(() => {
    invalidateSystemConfig()
  })

  afterEach(() => {
    cleanup()
    invalidateSystemConfig()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('clears rejected promise so retry without invalidate fetches again', async () => {
    const fetchMock = vi
      .fn()
      .mockRejectedValueOnce(new Error('RAW_NETWORK_10.0.0.1'))
      .mockResolvedValueOnce(jsonRes({ initialized: true }))
    vi.stubGlobal('fetch', fetchMock)

    await expect(getSystemConfig()).rejects.toThrow()
    const second = await getSystemConfig()
    expect(second.initialized).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('rejects HTTP 500 JSON without caching missing initialized flag', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonRes({ error: 'db down' }, false, 500))
      .mockResolvedValueOnce(jsonRes({ initialized: false }))
    vi.stubGlobal('fetch', fetchMock)

    await expect(getSystemConfig()).rejects.toThrow()
    const second = await getSystemConfig()
    expect(second.initialized).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it.each([
    { initialized: 'false' },
    { initialized: undefined },
    {},
    null,
  ])('rejects non-boolean initialized shape %#', async (body) => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonRes(body))
      .mockResolvedValueOnce(jsonRes({ initialized: true }))
    vi.stubGlobal('fetch', fetchMock)

    await expect(getSystemConfig()).rejects.toThrow()
    const second = await getSystemConfig()
    expect(second.initialized).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('shares one in-flight fetch across concurrent callers', async () => {
    const d = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValue(d.promise)
    vi.stubGlobal('fetch', fetchMock)

    const p1 = getSystemConfig()
    const p2 = getSystemConfig()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    d.resolve(jsonRes({ initialized: true }))
    const [r1, r2] = await Promise.all([p1, p2])
    expect(r1.initialized).toBe(true)
    expect(r2.initialized).toBe(true)
  })

  it('ignores stale resolution after invalidate and newer fetch', async () => {
    const d1 = deferred<Response>()
    const d2 = deferred<Response>()
    const fetchMock = vi
      .fn()
      .mockReturnValueOnce(d1.promise)
      .mockReturnValueOnce(d2.promise)
    vi.stubGlobal('fetch', fetchMock)

    const p1 = getSystemConfig()
    invalidateSystemConfig()
    const p2 = getSystemConfig()

    d2.resolve(jsonRes({ initialized: true }))
    expect((await p2).initialized).toBe(true)
    d1.resolve(jsonRes({ initialized: false }))
    expect((await p1).initialized).toBe(false)

    const cached = await getSystemConfig()
    expect(cached.initialized).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('stale rejection does not clear newer in-flight promise', async () => {
    const d1 = deferred<Response>()
    const d2 = deferred<Response>()
    const fetchMock = vi
      .fn()
      .mockReturnValueOnce(d1.promise)
      .mockReturnValueOnce(d2.promise)
    vi.stubGlobal('fetch', fetchMock)

    const p1 = getSystemConfig()
    invalidateSystemConfig()
    const p2 = getSystemConfig()

    d1.reject(new Error('stale failure'))
    await expect(p1).rejects.toThrow('stale failure')
    const p3 = getSystemConfig()
    expect(fetchMock).toHaveBeenCalledTimes(2)

    d2.resolve(jsonRes({ initialized: true }))
    expect((await p2).initialized).toBe(true)
    expect((await p3).initialized).toBe(true)
  })

  it('rejects HTTP 500 body with boolean initialized true and retries cleanly', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonRes({ initialized: true }, false, 500))
      .mockResolvedValueOnce(jsonRes({ initialized: true }))
    vi.stubGlobal('fetch', fetchMock)

    await expect(getSystemConfig()).rejects.toThrow(
      'System config request failed'
    )
    const second = await getSystemConfig()
    expect(second.initialized).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('rejects HTTP 500 body with boolean initialized false without caching', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonRes({ initialized: false }, false, 500))
      .mockResolvedValueOnce(jsonRes({ initialized: false }))
    vi.stubGlobal('fetch', fetchMock)

    await expect(getSystemConfig()).rejects.toThrow(
      'System config request failed'
    )
    const second = await getSystemConfig()
    expect(second.initialized).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })
})

describe('useSystemConfig hook', () => {
  beforeEach(() => {
    invalidateSystemConfig()
  })

  afterEach(() => {
    cleanup()
    invalidateSystemConfig()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('shares initial and retry fetches, stores static error code, and clears error on success', async () => {
    const fetchMock = vi
      .fn()
      .mockRejectedValueOnce(new Error('RAW_NETWORK_10.0.0.1'))
      .mockResolvedValueOnce(jsonRes({ initialized: true }))
    vi.stubGlobal('fetch', fetchMock)

    const { result } = renderHook(() => ({
      a: useSystemConfig(),
      b: useSystemConfig(),
    }))

    await waitFor(() => expect(result.current.a.loading).toBe(false))
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(result.current.a.error).toBe('FETCH_FAILED')
    expect(result.current.a.error).not.toContain('10.0.0.1')
    expect(result.current.b.error).toBe('FETCH_FAILED')
    expect(result.current.a.config).toBeNull()
    expect(result.current.b.config).toBeNull()

    act(() => {
      result.current.a.refresh()
    })
    await waitFor(() =>
      expect(result.current.a.config?.initialized).toBe(true)
    )
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(result.current.a.error).toBeNull()
    expect(result.current.b.error).toBeNull()
    expect(result.current.a.loading).toBe(false)
    expect(result.current.b.config?.initialized).toBe(true)
  })
})
