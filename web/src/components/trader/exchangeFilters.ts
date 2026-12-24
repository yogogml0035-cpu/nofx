import type { Exchange } from '../../types'

export function filterEnabledExchanges(exchanges?: Exchange[]): Exchange[] {
  return (exchanges ?? []).filter((exchange) => {
    if (!exchange.enabled) return false
    if (exchange.id === 'aster') {
      return Boolean(exchange.asterUser?.trim() && exchange.asterSigner?.trim())
    }
    return true
  })
}
