import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { useSystemConfig } from './useSystemConfig'
import { invalidateSystemConfig } from '../lib/config'

function jsonRes(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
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

describe('useSystemConfig background refresh and fail-closed contract', () => {
  beforeEach(() => {
    invalidateSystemConfig()
  })

  afterEach(() => {
    cleanup()
    invalidateSystemConfig()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('keeps last known config during background refetch until new value resolves', async () => {
    const next = deferred<Response>()
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonRes({ initialized: false }))
      .mockReturnValueOnce(next.promise)
    vi.stubGlobal('fetch', fetchMock)
    const { result } = renderHook(() => useSystemConfig())
    await waitFor(() => expect(result.current.config?.initialized).toBe(false))
    expect(result.current.loading).toBe(false)
    act(() => { result.current.refresh() })
    await waitFor(() => expect(result.current.loading).toBe(true))
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(result.current.config?.initialized).toBe(false)
    expect(result.current.error).toBeNull()
    next.resolve(jsonRes({ initialized: true }))
    await waitFor(() => expect(result.current.config?.initialized).toBe(true))
    expect(result.current.loading).toBe(false)
    expect(result.current.error).toBeNull()
  })

  it('clears stale config to null and static error when background refetch rejects', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonRes({ initialized: false }))
      .mockRejectedValueOnce(new Error('backend 10.0.0.1 unreachable'))
    vi.stubGlobal('fetch', fetchMock)
    const { result } = renderHook(() => useSystemConfig())
    await waitFor(() => expect(result.current.config?.initialized).toBe(false))
    act(() => { result.current.refresh() })
    await waitFor(() => expect(result.current.error).toBe('FETCH_FAILED'))
    expect(result.current.config).toBeNull()
    expect(result.current.error).not.toContain('10.0.0.1')
    expect(result.current.loading).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('fails closed on HTTP 500 boolean initialized body and recovers on refresh', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonRes({ initialized: false }, 500))
      .mockResolvedValueOnce(jsonRes({ initialized: false }))
    vi.stubGlobal('fetch', fetchMock)
    const { result } = renderHook(() => useSystemConfig())
    await waitFor(() => expect(result.current.error).toBe('FETCH_FAILED'))
    expect(result.current.config).toBeNull()
    act(() => { result.current.refresh() })
    await waitFor(() => expect(result.current.config?.initialized).toBe(false))
    expect(result.current.error).toBeNull()
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })
})
