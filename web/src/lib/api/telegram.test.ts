import { beforeEach, describe, expect, it, vi } from 'vitest'
import { telegramApi } from './telegram'
import { httpClient } from '../httpClient'

vi.mock('../httpClient', () => ({
  httpClient: {
    get: vi.fn(),
    post: vi.fn(),
    delete: vi.fn(),
  },
}))

describe('telegramApi bind token client', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('createTelegramBindToken posts to bind-token endpoint and returns typed payload', async () => {
    const payload = {
      token: 'ab'.repeat(32),
      command: '/start ' + 'ab'.repeat(32),
      expires_at: '2026-12-30T12:02:00Z',
      expires_in_seconds: 120,
    }
    vi.mocked(httpClient.post).mockResolvedValueOnce({
      success: true,
      data: payload,
    } as never)

    const res = await telegramApi.createTelegramBindToken()
    expect(httpClient.post).toHaveBeenCalledWith(
      expect.stringMatching(/\/api\/telegram\/bind-token$/),
      {}
    )
    expect(res).toEqual(payload)
  })

  it('createTelegramBindToken throws on failed response', async () => {
    vi.mocked(httpClient.post).mockResolvedValueOnce({
      success: false,
    } as never)
    await expect(telegramApi.createTelegramBindToken()).rejects.toThrow()
  })

  it('unbindTelegram keeps DELETE /telegram/binding contract', async () => {
    vi.mocked(httpClient.delete).mockResolvedValueOnce({ success: true } as never)
    await telegramApi.unbindTelegram()
    expect(httpClient.delete).toHaveBeenCalledWith(
      expect.stringMatching(/\/api\/telegram\/binding$/)
    )
  })
})
