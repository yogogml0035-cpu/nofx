import React, { useState, useEffect } from 'react'
import type { Exchange } from '../../types'
import { t, type Language } from '../../i18n/translations'
import { api } from '../../lib/api'
import { getExchangeIcon } from '../common/ExchangeIcons'
import { TwoStageKeyModal, type TwoStageKeyModalResult } from '../modals/TwoStageKeyModal'
import { WebCryptoEnvironmentCheck, type WebCryptoCheckStatus } from '../common/WebCryptoEnvironmentCheck'
import { BookOpen, Trash2, ExternalLink, UserPlus, ChevronLeft, Check, Copy, ArrowRight } from 'lucide-react'
import { toast } from 'sonner'
import { getShortName } from './utils'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

const SUPPORTED_EXCHANGE_TEMPLATES = [
  { exchange_type: 'binance', name: 'Binance Futures', type: 'cex' as const },
  { exchange_type: 'okx', name: 'OKX Futures', type: 'cex' as const },
  { exchange_type: 'bitget', name: 'Bitget Futures', type: 'cex' as const },
  { exchange_type: 'gate', name: 'Gate.io Futures', type: 'cex' as const },
  { exchange_type: 'bybit', name: 'Bybit Futures', type: 'cex' as const },
  { exchange_type: 'kucoin', name: 'KuCoin Futures', type: 'cex' as const },
  { exchange_type: 'aster', name: 'Aster DEX', type: 'dex' as const },
  { exchange_type: 'lighter', name: 'Lighter', type: 'dex' as const },
  { exchange_type: 'indodax', name: 'Indodax', type: 'cex' as const },
]

interface ExchangeConfigModalProps {
  allExchanges: Exchange[]
  editingExchangeId: string | null
  onSave: (
    exchangeId: string | null,
    exchangeType: string,
    accountName: string,
    apiKey: string,
    secretKey?: string,
    passphrase?: string,
    testnet?: boolean,
    asterUser?: string,
    asterSigner?: string,
    asterPrivateKey?: string,
    lighterWalletAddr?: string,
    lighterPrivateKey?: string,
    lighterApiKeyPrivateKey?: string,
    lighterApiKeyIndex?: number
  ) => Promise<void>
  onDelete: (exchangeId: string) => void
  onClose: () => void
  language: Language
}

function StepIndicator({ currentStep, labels }: { currentStep: number; labels: string[] }) {
  return (
    <div className="mb-4 flex items-center justify-center gap-2">
      {labels.map((label, index) => (
        <React.Fragment key={index}>
          <div className="flex items-center gap-2">
            <div className={`flex h-7 w-7 items-center justify-center rounded-full text-xs font-semibold ${index <= currentStep ? 'bg-primary text-primary-foreground' : 'bg-muted text-muted-foreground'}`}>
              {index < currentStep ? <Check className="h-4 w-4" /> : index + 1}
            </div>
            <span className={`text-xs ${index === currentStep ? 'font-semibold text-foreground' : 'text-muted-foreground'}`}>{label}</span>
          </div>
          {index < labels.length - 1 && <div className={`mx-1 h-0.5 w-6 ${index < currentStep ? 'bg-primary' : 'bg-border'}`} />}
        </React.Fragment>
      ))}
    </div>
  )
}

function ExchangeCard({ template, selected, onClick, disabled }: {
  template: (typeof SUPPORTED_EXCHANGE_TEMPLATES)[0]
  selected: boolean
  onClick: () => void
  disabled?: boolean
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      aria-pressed={selected}
      className={`flex flex-col items-center gap-2 rounded-lg border-2 bg-card p-3 text-card-foreground transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${selected ? 'border-primary bg-accent/40' : 'border-border hover:bg-accent/30'}`}
    >
      <span className="relative">
        {getExchangeIcon(template.exchange_type, { width: 40, height: 40 })}
        {selected && <span className="absolute -right-1 -top-1 flex h-4 w-4 items-center justify-center rounded-full bg-primary text-primary-foreground"><Check className="h-3 w-3" /></span>}
      </span>
      <span className="break-words text-center text-xs font-semibold text-foreground sm:text-sm">{getShortName(template.name)}</span>
      <span className="rounded bg-muted px-2 py-0.5 text-[10px] text-muted-foreground">{template.type.toUpperCase()}</span>
    </button>
  )
}

export function ExchangeConfigModal({ allExchanges, editingExchangeId, onSave, onDelete, onClose, language }: ExchangeConfigModalProps) {
  const [currentStep, setCurrentStep] = useState(editingExchangeId ? 1 : 0)
  const [selectedExchangeType, setSelectedExchangeType] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [secretKey, setSecretKey] = useState('')
  const [passphrase, setPassphrase] = useState('')
  const [testnet, setTestnet] = useState(false)
  const [showGuide, setShowGuide] = useState(false)
  const [serverIP, setServerIP] = useState<{ public_ip: string; message: string } | null>(null)
  const [loadingIP, setLoadingIP] = useState(false)
  const [copiedIP, setCopiedIP] = useState(false)
  const [webCryptoStatus, setWebCryptoStatus] = useState<WebCryptoCheckStatus>('idle')
  const [showBinanceGuide, setShowBinanceGuide] = useState(false)
  const [asterUser, setAsterUser] = useState('')
  const [asterSigner, setAsterSigner] = useState('')
  const [asterPrivateKey, setAsterPrivateKey] = useState('')
  const [lighterWalletAddr, setLighterWalletAddr] = useState('')
  const [lighterApiKeyPrivateKey, setLighterApiKeyPrivateKey] = useState('')
  const [lighterApiKeyIndex, setLighterApiKeyIndex] = useState(0)
  const [secureInputTarget, setSecureInputTarget] = useState<null | 'aster' | 'lighter'>(null)
  const [isSaving, setIsSaving] = useState(false)
  const [validationError, setValidationError] = useState('')
  const [accountName, setAccountName] = useState('')

  const selectedExchange = editingExchangeId ? allExchanges?.find((e) => e.id === editingExchangeId) : null
  const selectedTemplate = editingExchangeId
    ? SUPPORTED_EXCHANGE_TEMPLATES.find((item) => item.exchange_type === selectedExchange?.exchange_type)
    : SUPPORTED_EXCHANGE_TEMPLATES.find((item) => item.exchange_type === selectedExchangeType)
  const currentExchangeType = editingExchangeId ? selectedExchange?.exchange_type : selectedExchangeType
  const exchangeRegistrationLinks: Record<string, { url: string; hasReferral?: boolean }> = {
    binance: { url: 'https://www.binance.com/join' }, okx: { url: 'https://www.okx.com/join' },
    bybit: { url: 'https://www.bybit.com/register' }, bitget: { url: 'https://www.bitget.com/register' },
    gate: { url: 'https://www.gatenode.xyz/share/VQBGUAxY', hasReferral: true },
    kucoin: { url: 'https://www.kucoin.com/register' }, aster: { url: 'https://www.asterdex.com' },
    lighter: { url: 'https://app.lighter.xyz' }, indodax: { url: 'https://indodax.com/register' },
  }

  useEffect(() => {
    if (editingExchangeId && selectedExchange) {
      setAccountName(selectedExchange.account_name || '')
      setApiKey(selectedExchange.apiKey || '')
      setSecretKey(selectedExchange.secretKey || '')
      setPassphrase('')
      setTestnet(selectedExchange.testnet || false)
      setAsterUser(selectedExchange.asterUser || '')
      setAsterSigner(selectedExchange.asterSigner || '')
      setAsterPrivateKey('')
      setLighterWalletAddr(selectedExchange.lighterWalletAddr || '')
      setLighterApiKeyPrivateKey('')
      setLighterApiKeyIndex(selectedExchange.lighterApiKeyIndex || 0)
    }
  }, [editingExchangeId, selectedExchange])

  useEffect(() => {
    if (currentExchangeType === 'binance' && !serverIP) {
      setLoadingIP(true)
      api.getServerIP().then((data) => setServerIP(data))
        .catch((err) => console.error('Failed to load server IP:', err))
        .finally(() => setLoadingIP(false))
    }
  }, [currentExchangeType, serverIP])

  const handleCopyIP = async (ip: string) => {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(ip)
      } else {
        const textArea = document.createElement('textarea')
        textArea.value = ip
        textArea.style.position = 'fixed'
        textArea.style.left = '-999999px'
        document.body.appendChild(textArea)
        textArea.select()
        document.execCommand('copy')
        document.body.removeChild(textArea)
      }
      setCopiedIP(true)
      setTimeout(() => setCopiedIP(false), 2000)
      toast.success(t('ipCopied', language))
    } catch {
      toast.error(t('copyIPFailed', language))
    }
  }

  const secureInputContextLabel = secureInputTarget === 'aster' ? t('asterExchangeName', language) : undefined

  const handleSecureInputComplete = ({ value }: TwoStageKeyModalResult) => {
    const trimmed = value.trim()
    if (secureInputTarget === 'aster') setAsterPrivateKey(trimmed)
    if (secureInputTarget === 'lighter') {
      setLighterApiKeyPrivateKey(trimmed)
      toast.success(t('lighterApiKeyImported', language))
    }
    setSecureInputTarget(null)
  }

  const handleSelectExchange = (exchangeType: string) => {
    setSelectedExchangeType(exchangeType)
    setValidationError('')
    setCurrentStep(1)
  }

  const handleBack = () => {
    setValidationError('')
    if (editingExchangeId) onClose()
    else {
      setCurrentStep(0)
      setSelectedExchangeType('')
    }
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (isSaving) return
    setValidationError('')
    if (!editingExchangeId && !selectedExchangeType) return
    const trimmedAccountName = accountName.trim()
    if (!trimmedAccountName) {
      const msg = t('exchangeConfig.pleaseEnterAccountName', language)
      setValidationError(msg)
      toast.error(msg)
      return
    }
    const isEdit = Boolean(editingExchangeId)
    const secretOk = (typed: string, stored?: boolean) => typed.trim() !== '' || (isEdit && stored === true)
    const secretPrompt = `${t('apiKey', language)}: ${t('enterAPIKey', language)}`
    const exchangeId = editingExchangeId || null
    const exchangeType = currentExchangeType || ''
    const isPassType = currentExchangeType === 'okx' || currentExchangeType === 'bitget' || currentExchangeType === 'kucoin'

    if (isPassType) {
      if (!secretOk(apiKey, selectedExchange?.has_api_key) || !secretOk(secretKey, selectedExchange?.has_secret_key) || !secretOk(passphrase, selectedExchange?.has_passphrase)) {
        setValidationError(secretPrompt)
        return
      }
    } else if (currentExchangeType !== 'aster' && currentExchangeType !== 'lighter') {
      if (!secretOk(apiKey, selectedExchange?.has_api_key) || !secretOk(secretKey, selectedExchange?.has_secret_key)) {
        setValidationError(secretPrompt)
        return
      }
    } else if (currentExchangeType === 'aster') {
      if (!asterUser.trim() || !asterSigner.trim()) {
        setValidationError(t('enterAsterUser', language))
        return
      }
      if (!secretOk(asterPrivateKey, selectedExchange?.has_aster_private_key)) {
        setValidationError(t('asterPrivateKeyLabel', language))
        return
      }
    } else if (!lighterWalletAddr.trim() || !secretOk(lighterApiKeyPrivateKey, selectedExchange?.has_lighter_api_key_private_key)) {
      setValidationError(t('lighterWalletAddress', language))
      return
    }

    setIsSaving(true)
    try {
      if (isPassType) {
        await onSave(exchangeId, exchangeType, trimmedAccountName, apiKey.trim(), secretKey.trim(), passphrase.trim(), testnet)
      } else if (currentExchangeType === 'aster') {
        await onSave(exchangeId, exchangeType, trimmedAccountName, '', '', '', testnet, asterUser.trim(), asterSigner.trim(), asterPrivateKey.trim())
      } else if (currentExchangeType === 'lighter') {
        await onSave(exchangeId, exchangeType, trimmedAccountName, '', '', '', testnet, undefined, undefined, undefined, lighterWalletAddr.trim(), '', lighterApiKeyPrivateKey.trim(), lighterApiKeyIndex)
      } else {
        await onSave(exchangeId, exchangeType, trimmedAccountName, apiKey.trim(), secretKey.trim(), '', testnet)
      }
    } finally {
      setIsSaving(false)
    }
  }

  const stepLabels = [t('exchangeConfig.selectExchange', language), t('exchangeConfig.configure', language)]
  const cexExchanges = SUPPORTED_EXCHANGE_TEMPLATES.filter((item) => item.type === 'cex')
  const dexExchanges = SUPPORTED_EXCHANGE_TEMPLATES.filter((item) => item.type === 'dex')
  const isCex = currentExchangeType === 'binance' || currentExchangeType === 'bybit' || currentExchangeType === 'okx' || currentExchangeType === 'bitget' || currentExchangeType === 'gate' || currentExchangeType === 'kucoin' || currentExchangeType === 'indodax'
  const cardDisabled = webCryptoStatus !== 'secure' && webCryptoStatus !== 'disabled'

  const renderField = (
    id: string,
    label: string,
    value: string,
    onChange: (next: string) => void,
    placeholder: string,
    opts?: { secret?: boolean; required?: boolean; hint?: string; extra?: React.ReactNode }
  ) => (
    <div className="space-y-1.5" key={id}>
      {opts?.extra ? (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Label htmlFor={id} className="text-sm font-medium text-foreground">{label}</Label>
          {opts.extra}
        </div>
      ) : (
        <Label htmlFor={id} className="text-sm font-medium text-foreground">{label}</Label>
      )}
      <Input
        id={id}
        type={opts?.secret ? 'password' : 'text'}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        required={opts?.required}
        className={opts?.secret ? 'font-mono' : undefined}
      />
      {opts?.hint && <p className="text-xs text-muted-foreground">{opts.hint}</p>}
    </div>
  )

  const backLabel = t('modelConfig.back', language)
  const closeLabel = t('modelConfigModal.close', language)
  const deleteLabel = t('exchangeDeleteLabel', language)
  const keepHint = editingExchangeId ? t('settings.exchangeKeyKeepHint', language) : undefined
  const dialogOpen = secureInputTarget === null && !showGuide

  return (
    <>
      <Dialog open={dialogOpen} onOpenChange={(open) => { if (!open && secureInputTarget === null && !showGuide) onClose() }}>
        <DialogContent
          ref={(node) => { const b = node ? Array.from(node.children).find((el) => el.tagName === "BUTTON" && el.classList.contains("absolute")) : undefined; if (b) (b as HTMLElement).style.display = "none" }}
          className="max-h-[85vh] w-[calc(100vw-2rem)] max-w-2xl gap-0 overflow-y-auto p-0 data-[state=closed]:hidden">
          <DialogHeader className="flex-row items-center justify-between space-y-0 border-b border-border px-4 py-3 text-left sm:px-6">
            <div className="flex min-w-0 items-center gap-2">
              {currentStep > 0 && !editingExchangeId && (
                <Button type="button" variant="ghost" size="icon" onClick={handleBack} aria-label={backLabel} title={backLabel}>
                  <ChevronLeft className="h-4 w-4" />
                </Button>
              )}
              <DialogTitle className="truncate text-base sm:text-lg">
                {editingExchangeId ? t('editExchange', language) : t('addExchange', language)}
              </DialogTitle>
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {currentExchangeType === 'binance' && currentStep === 1 && (
                <Button type="button" variant="outline" size="sm" onClick={() => setShowGuide(true)} title={t('viewGuide', language)}>
                  <BookOpen className="h-3.5 w-3.5" />{t('viewGuide', language)}
                </Button>
              )}
              {editingExchangeId && (
                <Button type="button" variant="ghost" size="icon" onClick={() => onDelete(editingExchangeId)} aria-label={deleteLabel} title={deleteLabel}>
                  <Trash2 className="h-4 w-4" />
                </Button>
              )}
              <Button type="button" variant="ghost" size="icon" onClick={onClose} aria-label={closeLabel} title={closeLabel}>
                <span aria-hidden="true">✕</span>
              </Button>
            </div>
          </DialogHeader>
          <DialogDescription className="sr-only">{stepLabels[currentStep]}</DialogDescription>
          {!editingExchangeId && (
            <div className="px-4 pt-4 sm:px-6"><StepIndicator currentStep={currentStep} labels={stepLabels} /></div>
          )}
          <div className="px-4 pb-4 sm:px-6 sm:pb-6">
            {currentStep === 0 && !editingExchangeId && (
              <div className="space-y-5">
                <WebCryptoEnvironmentCheck language={language} variant="card" onStatusChange={setWebCryptoStatus} />
                <div className="text-sm font-medium text-foreground">{t('exchangeConfig.chooseExchange', language)}</div>
                <div className="space-y-3">
                  <div className="text-xs font-semibold text-primary">{t('exchangeConfig.centralizedExchanges', language)}</div>
                  <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                    {cexExchanges.map((template) => <ExchangeCard key={template.exchange_type} template={template} selected={selectedExchangeType === template.exchange_type} onClick={() => handleSelectExchange(template.exchange_type)} disabled={cardDisabled} />)}
                  </div>
                </div>
                <div className="space-y-3">
                  <div className="text-xs font-semibold text-primary">{t('exchangeConfig.decentralizedExchanges', language)}</div>
                  <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                    {dexExchanges.map((template) => <ExchangeCard key={template.exchange_type} template={template} selected={selectedExchangeType === template.exchange_type} onClick={() => handleSelectExchange(template.exchange_type)} disabled={cardDisabled} />)}
                  </div>
                </div>
              </div>
            )}

            {(currentStep === 1 || editingExchangeId) && selectedTemplate && (
              <form onSubmit={handleSubmit} noValidate className="space-y-4">
                <div className="flex flex-wrap items-center gap-3 rounded-lg border border-border bg-muted p-3">
                  {getExchangeIcon(selectedTemplate.exchange_type, { width: 40, height: 40 })}
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-base font-semibold text-foreground">{getShortName(selectedTemplate.name)}</div>
                    <div className="text-xs text-muted-foreground">{selectedTemplate.type.toUpperCase()} • {selectedTemplate.exchange_type}</div>
                  </div>
                  <a href={exchangeRegistrationLinks[currentExchangeType || '']?.url || '#'} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-accent">
                    <UserPlus className="h-3.5 w-3.5" />{t('exchangeConfig.register', language)}
                    {exchangeRegistrationLinks[currentExchangeType || '']?.hasReferral && <span className="rounded bg-muted px-1 text-[10px]">{t('exchangeConfig.bonus', language)}</span>}
                  </a>
                </div>

                {renderField('exchange-account-name', `${t('exchangeConfig.accountName', language)} *`, accountName, setAccountName, t('exchangeConfig.accountNamePlaceholder', language), { required: true })}

                {isCex && (
                  <>
                    {editingExchangeId && selectedExchange && (
                      <div className="rounded-md border border-border bg-muted p-3 text-xs text-foreground">
                        {t('exchangeCredentialStatus', language)}: API Key {selectedExchange.has_api_key ? t('exchangeCredentialConfigured', language) : t('exchangeCredentialNotConfigured', language)}
                        {' · '}Secret {selectedExchange.has_secret_key ? t('exchangeCredentialConfigured', language) : t('exchangeCredentialNotConfigured', language)}
                        {(currentExchangeType === 'okx' || currentExchangeType === 'bitget' || currentExchangeType === 'kucoin')
                          ? ` · Passphrase ${selectedExchange.has_passphrase ? t('exchangeCredentialConfigured', language) : t('exchangeCredentialNotConfigured', language)}` : ''}
                      </div>
                    )}
                    {renderField('exchange-api-key', t('apiKey', language), apiKey, setApiKey,
                      editingExchangeId && selectedExchange?.has_api_key ? t('exchangeSavedReenter', language) : t('enterAPIKey', language),
                      { secret: true, required: !editingExchangeId, hint: keepHint })}
                    {renderField('exchange-secret-key', t('secretKey', language), secretKey, setSecretKey,
                      editingExchangeId && selectedExchange?.has_secret_key ? t('exchangeSavedReenter', language) : t('enterSecretKey', language),
                      { secret: true, required: !editingExchangeId, hint: keepHint })}
                    {(currentExchangeType === 'okx' || currentExchangeType === 'bitget' || currentExchangeType === 'kucoin') &&
                      renderField('exchange-passphrase', t('passphrase', language), passphrase, setPassphrase,
                        editingExchangeId && selectedExchange?.has_passphrase ? t('exchangeSavedReenter', language) : t('enterPassphrase', language),
                        { secret: true, required: !editingExchangeId, hint: keepHint })}
                    {currentExchangeType === 'binance' && (
                      <div className="rounded-lg border border-border bg-muted p-3 text-xs">
                        <button type="button" aria-expanded={showBinanceGuide} onClick={() => setShowBinanceGuide(!showBinanceGuide)} className="flex w-full items-center justify-between text-left text-xs font-medium text-foreground">
                          <span>{t('exchangeConfig.useBinanceFuturesApi', language)}</span>
                          <span aria-hidden="true">{showBinanceGuide ? '▲' : '▼'}</span>
                        </button>
                        {showBinanceGuide && (
                          <a href={`https://www.binance.com/${language === 'zh' ? 'zh-CN' : 'en'}/support/faq/how-to-create-api-keys-on-binance-360002502072`} target="_blank" rel="noopener noreferrer" className="mt-2 inline-flex items-center gap-1 text-primary hover:underline">
                            {t('exchangeConfig.viewTutorial', language)} <ExternalLink className="h-3 w-3" />
                          </a>
                        )}
                      </div>
                    )}
                    {currentExchangeType === 'binance' && (
                      <div className="rounded-lg border border-border bg-muted p-3 text-xs">
                        <div className="mb-1 font-semibold text-foreground">{t('whitelistIP', language)}</div>
                        <p className="mb-2 text-muted-foreground">{t('whitelistIPDesc', language)}</p>
                        {loadingIP ? <div className="text-muted-foreground">{t('loadingServerIP', language)}</div> : serverIP?.public_ip ? (
                          <div className="flex flex-wrap items-center gap-2 rounded border border-border bg-card p-2">
                            <code className="min-w-0 flex-1 break-all font-mono text-foreground">{serverIP.public_ip}</code>
                            <Button type="button" variant="outline" size="sm" onClick={() => handleCopyIP(serverIP.public_ip)} title={copiedIP ? t('ipCopied', language) : t('copyIP', language)}>
                              <Copy className="h-3 w-3" />{copiedIP ? t('ipCopied', language) : t('copyIP', language)}
                            </Button>
                          </div>
                        ) : null}
                      </div>
                    )}
                  </>
                )}

                {currentExchangeType === 'aster' && (
                  <>
                    <div className="rounded-lg border border-border bg-muted p-3">
                      <div className="text-xs font-semibold text-foreground">🔐 {t('asterApiProTitle', language)}</div>
                      <p className="mt-1 text-xs text-muted-foreground">{t('asterApiProDesc', language)}</p>
                    </div>
                    {renderField('aster-user', t('asterUserLabel', language), asterUser, setAsterUser, t('enterAsterUser', language), { required: true, hint: t('asterUserDesc', language) })}
                    {renderField('aster-signer', t('asterSignerLabel', language), asterSigner, setAsterSigner, t('enterAsterSigner', language), { required: true, hint: t('asterSignerDesc', language) })}
                    {renderField('aster-private-key', t('asterPrivateKeyLabel', language), asterPrivateKey, setAsterPrivateKey, t('enterAsterPrivateKey', language), {
                      secret: true,
                      required: !editingExchangeId,
                      hint: [t('asterPrivateKeyDesc', language), keepHint].filter(Boolean).join(' · '),
                      extra: (
                        <Button type="button" variant="outline" size="sm" onClick={() => setSecureInputTarget('aster')}>
                          {t('secureInputButton', language)}
                        </Button>
                      ),
                    })}
                    {editingExchangeId && selectedExchange?.has_aster_private_key && (
                      <p className="text-xs text-muted-foreground">{t('asterPrivateKeyLabel', language)}: {t('exchangeCredentialConfigured', language)}</p>
                    )}
                  </>
                )}

                {currentExchangeType === 'lighter' && (
                  <>
                    <div className="rounded-lg border border-border bg-muted p-3">
                      <div className="text-xs font-semibold text-foreground">🔐 {t('exchangeConfig.lighterApiKeySetup', language)}</div>
                      <p className="mt-1 text-xs text-muted-foreground">{t('exchangeConfig.lighterApiKeyDesc', language)}</p>
                    </div>
                    {renderField('lighter-wallet', `${t('lighterWalletAddress', language)} *`, lighterWalletAddr, setLighterWalletAddr, t('enterLighterWalletAddress', language), { required: true })}
                    {renderField('lighter-private-key', t('lighterApiKeyPrivateKey', language), lighterApiKeyPrivateKey, setLighterApiKeyPrivateKey, t('enterLighterApiKeyPrivateKey', language), {
                      secret: true,
                      required: !editingExchangeId,
                      hint: keepHint,
                      extra: (
                        <Button type="button" variant="outline" size="sm" onClick={() => setSecureInputTarget('lighter')}>
                          {t('secureInputButton', language)}
                        </Button>
                      ),
                    })}
                    <div className="space-y-1.5">
                      <Label htmlFor="lighter-key-index" className="text-sm font-medium text-foreground">{t('exchangeConfig.apiKeyIndex', language)}</Label>
                      <Input id="lighter-key-index" type="number" min={0} max={255} value={lighterApiKeyIndex} onChange={(e) => setLighterApiKeyIndex(parseInt(e.target.value) || 0)} />
                      <p className="text-xs text-muted-foreground">{t('exchangeConfig.apiKeyIndexTooltip', language)}</p>
                    </div>
                  </>
                )}

                <div className="flex items-center gap-2 rounded-md border border-border bg-muted px-3 py-2">
                  <input id="exchange-testnet" type="checkbox" checked={testnet} onChange={(e) => setTestnet(e.target.checked)} className="h-4 w-4 accent-primary" />
                  <Label htmlFor="exchange-testnet" className="text-sm font-medium text-foreground">{t('useTestnet', language)}</Label>
                </div>

                {validationError && (
                  <div role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-3 text-xs text-foreground">{validationError}</div>
                )}

                <div className="flex gap-3 pt-2">
                  <Button type="button" variant="outline" onClick={handleBack} className="flex-1">
                    {editingExchangeId ? t('cancel', language) : t('exchangeConfig.back', language)}
                  </Button>
                  <Button type="submit" disabled={isSaving || !accountName.trim()} className="h-auto flex-1 whitespace-normal">
                    {isSaving ? t('saving', language) : t('saveConfig', language)} <ArrowRight className="h-4 w-4" />
                  </Button>
                </div>
              </form>
            )}
          </div>
        </DialogContent>
      </Dialog>

      {showGuide && (
        <div className="pointer-events-auto fixed inset-0 z-[60] flex items-center justify-center bg-foreground/45 p-4">
          <div role="dialog" aria-modal="true" aria-label={t('binanceSetupGuide', language)} className="max-h-[85vh] w-full max-w-4xl overflow-y-auto rounded-lg border border-border bg-card p-4 text-card-foreground sm:p-6">
            <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-base font-semibold text-foreground">{t('binanceSetupGuide', language)}</h3>
              <Button type="button" variant="outline" size="sm" onClick={() => setShowGuide(false)}>{t('closeGuide', language)}</Button>
            </div>
            <img src="/images/guide.png" alt={t('binanceSetupGuide', language)} className="h-auto w-full rounded-md" />
          </div>
        </div>
      )}

      <TwoStageKeyModal
        key={secureInputTarget ?? 'closed'}
        isOpen={secureInputTarget !== null}
        language={language}
        contextLabel={secureInputContextLabel}
        expectedLength={64}
        onCancel={() => setSecureInputTarget(null)}
        onComplete={handleSecureInputComplete}
      />
    </>
  )
}
