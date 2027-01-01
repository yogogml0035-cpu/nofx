export interface SystemConfig {
  initialized: boolean
  beta_mode?: boolean
  setup_token_required?: boolean
}

let configPromise: Promise<SystemConfig> | null = null
let cachedConfig: SystemConfig | null = null
let requestSeq = 0

export function getSystemConfig(): Promise<SystemConfig> {
  if (cachedConfig) {
    return Promise.resolve(cachedConfig)
  }
  if (configPromise) {
    return configPromise
  }
  const seq = ++requestSeq
  const request = fetch('/api/config')
    .then((res) => {
      if (!res.ok) throw new Error('System config request failed')
      return res.json() as Promise<unknown>
    })
    .then((data) => {
      if (
        !data ||
        typeof data !== 'object' ||
        typeof (data as SystemConfig).initialized !== 'boolean'
      ) {
        throw new Error('Invalid system config response')
      }
      const config = data as SystemConfig
      if (seq === requestSeq) {
        cachedConfig = config
      }
      return config
    })
    .catch((err) => {
      if (seq === requestSeq) {
        configPromise = null
      }
      throw err
    })
  configPromise = request
  return request
}

/** Call after first-time setup completes so next check reflects initialized=true */
export function invalidateSystemConfig() {
  requestSeq += 1
  cachedConfig = null
  configPromise = null
  window.dispatchEvent(new Event('system-config-invalidated'))
}
