import { useEffect, useState } from 'react'
import useSWR from 'swr'

interface UsePollingSWROptions {
  refreshInterval: number
  dedupingInterval: number
  resetKey?: string
  maxRetries?: number
  retryDelayMs?: number
}

export function usePollingSWR<T>(
  key: string | null,
  fetcher: () => Promise<T>,
  options: UsePollingSWROptions
): { data: T | undefined; pollOff: boolean } {
  const {
    refreshInterval,
    dedupingInterval,
    resetKey,
    maxRetries = 2,
    retryDelayMs = 500,
  } = options
  const [pollOff, setPollOff] = useState(false)

  useEffect(() => {
    setPollOff(false)
  }, [resetKey])

  const { data } = useSWR<T>(key, fetcher, {
    refreshInterval: pollOff ? 0 : refreshInterval,
    revalidateOnFocus: false,
    dedupingInterval,
    onErrorRetry: (_err, _key, _config, revalidate, { retryCount }) => {
      if (retryCount >= maxRetries) {
        setPollOff(true)
        return
      }
      setTimeout(() => revalidate({ retryCount }), retryDelayMs)
    },
    onSuccess: () => {
      setPollOff(false)
    },
  })

  return { data, pollOff }
}
