import { render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { t } from '../../i18n/translations'
import { CryptoService, diagnoseWebCryptoEnvironment } from '../../lib/crypto'
import { WebCryptoEnvironmentCheck } from './WebCryptoEnvironmentCheck'

vi.mock('../../lib/crypto', () => ({
  CryptoService: {
    fetchCryptoConfig: vi.fn(),
  },
  diagnoseWebCryptoEnvironment: vi.fn(),
}))

describe('WebCryptoEnvironmentCheck', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.mocked(CryptoService.fetchCryptoConfig).mockResolvedValue({
      transport_encryption: true,
    })
  })

  it('announces insecure origin warnings via role=alert with origin summary visible without hover (en and zh)', async () => {
    vi.mocked(diagnoseWebCryptoEnvironment).mockReturnValue({
      isBrowser: true,
      isSecureContext: false,
      hasSubtleCrypto: true,
      origin: 'http://192.168.1.20:3000',
      protocol: 'http:',
    })
    const onStatusChange = vi.fn()
    render(
      <WebCryptoEnvironmentCheck
        language="en"
        onStatusChange={onStatusChange}
      />
    )

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(t('environmentCheck.insecureTitle', 'en'))
    expect(alert).toHaveTextContent(t('environmentCheck.tipHTTPS', 'en'))
    expect(alert).toHaveTextContent('http://192.168.1.20:3000')
    await waitFor(() =>
      expect(onStatusChange).toHaveBeenLastCalledWith('insecure')
    )
  })

  it('renders insecure warning in Chinese with role=alert', async () => {
    vi.mocked(diagnoseWebCryptoEnvironment).mockReturnValue({
      isBrowser: true,
      isSecureContext: false,
      hasSubtleCrypto: true,
      origin: 'http://10.0.0.8:8080',
      protocol: 'http:',
    })
    render(<WebCryptoEnvironmentCheck language="zh" variant="compact" />)

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(t('environmentCheck.insecureTitle', 'zh'))
    expect(alert).toHaveTextContent('http://10.0.0.8:8080')
  })

  it('exposes checking via aria-busy status and secure state via role=status', async () => {
    let resolveConfig:
      | ((v: { transport_encryption: boolean }) => void)
      | undefined
    vi.mocked(CryptoService.fetchCryptoConfig).mockReturnValue(
      new Promise((resolve) => {
        resolveConfig = resolve
      })
    )
    vi.mocked(diagnoseWebCryptoEnvironment).mockReturnValue({
      isBrowser: true,
      isSecureContext: true,
      hasSubtleCrypto: true,
      origin: 'https://nofx.example.com',
      protocol: 'https:',
    })
    const { container } = render(<WebCryptoEnvironmentCheck language="en" />)

    await waitFor(() =>
      expect(container.querySelector('[aria-busy="true"]')).not.toBeNull()
    )
    expect(screen.getByRole('status')).toHaveTextContent(
      t('environmentCheck.checking', 'en')
    )

    resolveConfig?.({ transport_encryption: true })
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        t('environmentCheck.secureTitle', 'en')
      )
    )
    expect(screen.getByRole('status')).toHaveTextContent(
      'https://nofx.example.com'
    )
  })
})
