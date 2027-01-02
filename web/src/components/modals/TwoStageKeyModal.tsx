import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { t, type Language } from '../../i18n/translations'
import { toast } from 'sonner'
import { WebCryptoEnvironmentCheck } from '../common/WebCryptoEnvironmentCheck'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

const DEFAULT_LENGTH = 64

function generateObfuscation(): string {
  const bytes = new Uint8Array(32)
  crypto.getRandomValues(bytes)
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join(
    ''
  )
}

function validatePrivateKeyFormat(
  value: string,
  expectedLength: number
): boolean {
  const normalized = value.startsWith('0x') ? value.slice(2) : value
  if (normalized.length !== expectedLength) {
    return false
  }
  return /^[0-9a-fA-F]+$/.test(normalized)
}

export interface TwoStageKeyModalResult {
  value: string
  obfuscationLog: string[]
}

interface TwoStageKeyModalProps {
  isOpen: boolean
  language: Language
  onCancel: () => void
  onComplete: (result: TwoStageKeyModalResult) => void
  expectedLength?: number
  contextLabel?: string
}

export function TwoStageKeyModal({
  isOpen,
  language,
  onCancel,
  onComplete,
  expectedLength = DEFAULT_LENGTH,
  contextLabel,
}: TwoStageKeyModalProps) {
  const [stage, setStage] = useState<1 | 2>(1)
  const [part1, setPart1] = useState('')
  const [part2, setPart2] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [clipboardStatus, setClipboardStatus] = useState<
    'idle' | 'copied' | 'failed'
  >('idle')
  const [obfuscationLog, setObfuscationLog] = useState<string[]>([])
  const [processing, setProcessing] = useState(false)
  const [manualObfuscationValue, setManualObfuscationValue] = useState<
    string | null
  >(null)

  const stage1Ref = useRef<HTMLInputElement>(null)
  const stage2Ref = useRef<HTMLInputElement>(null)
  const expectedPart1Length = expectedLength - 6
  const expectedPart2Length = 6

  useEffect(() => {
    if (isOpen && stage === 1 && stage1Ref.current) {
      stage1Ref.current.focus()
    } else if (isOpen && stage === 2 && stage2Ref.current) {
      stage2Ref.current.focus()
    }
  }, [isOpen, stage])

  useEffect(() => {
    if (!isOpen) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !processing) {
        event.preventDefault()
        event.stopPropagation()
        onCancel()
      }
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [isOpen, processing, onCancel])

  const handleStage1Next = async () => {
    const normalized1 = part1.startsWith('0x') ? part1.slice(2) : part1
    if (normalized1.length < expectedPart1Length) {
      setError(t('errors.privatekeyIncomplete', language, { expected: expectedPart1Length }))
      return
    }
    setError(null)
    setProcessing(true)
    try {
      const obfuscation = generateObfuscation()
      setManualObfuscationValue(obfuscation)
      if (navigator.clipboard) {
        try {
          await navigator.clipboard.writeText(obfuscation)
          setClipboardStatus('copied')
          setObfuscationLog([...obfuscationLog, `Stage 1: ${new Date().toISOString()} - Auto copied obfuscation`])
          toast.success(t('twoStageToastCopied', language))
        } catch {
          setClipboardStatus('failed')
          setObfuscationLog([...obfuscationLog, `Stage 1: ${new Date().toISOString()} - Auto copy failed, manual required`])
          toast.error(t('twoStageToastCopyFailed', language))
        }
      } else {
        setClipboardStatus('failed')
        setObfuscationLog([...obfuscationLog, `Stage 1: ${new Date().toISOString()} - Clipboard API not available`])
        toast(t('twoStageToastClipboardUnavailable', language))
      }
      setTimeout(() => {
        setStage(2)
        setProcessing(false)
      }, 2000)
    } catch {
      setError(t('errors.privatekeyObfuscationFailed', language))
      setProcessing(false)
    }
  }

  const handleStage2Complete = () => {
    const normalized2 = part2.startsWith('0x') ? part2.slice(2) : part2
    if (normalized2.length < expectedPart2Length) {
      setError(t('errors.privatekeyIncomplete', language, { expected: expectedPart2Length }))
      return
    }
    const normalized1 = part1.startsWith('0x') ? part1.slice(2) : part1
    const fullKey = normalized1 + normalized2
    if (!validatePrivateKeyFormat(fullKey, expectedLength)) {
      setError(t('errors.privatekeyInvalidFormat', language))
      return
    }
    const finalLog = [...obfuscationLog, `Stage 2: ${new Date().toISOString()} - Completed`]
    onComplete({ value: fullKey, obfuscationLog: finalLog })
  }

  const handleReset = () => {
    setStage(1); setPart1(''); setPart2(''); setError(null)
    setClipboardStatus('idle'); setObfuscationLog([]); setProcessing(false)
    setManualObfuscationValue(null)
  }

  if (!isOpen) return null

  return createPortal(
    <div className="pointer-events-auto fixed inset-0 z-[60] flex items-center justify-center bg-foreground/45 p-4">
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="two-stage-key-title"
        className="max-h-[90vh] w-full max-w-lg overflow-y-auto rounded-lg border border-border bg-card p-4 text-card-foreground shadow-lg sm:p-6"
      >
        <div className="mb-4 text-center">
          <h2 id="two-stage-key-title" className="text-lg font-semibold text-foreground">
            🔐 {t('twoStageKey.title', language)}
            {contextLabel && <span className="ml-2 text-sm font-normal text-muted-foreground">({contextLabel})</span>}
          </h2>
          <p className="mt-1 text-xs text-muted-foreground">
            {stage === 1
              ? t('twoStageKey.stage1Description', language, { length: expectedPart1Length })
              : t('twoStageKey.stage2Description', language, { length: expectedPart2Length })}
          </p>
        </div>
        <div className="mb-4"><WebCryptoEnvironmentCheck language={language} variant="compact" /></div>

        {stage === 1 && (
          <div className="space-y-4">
            <div>
              <Label htmlFor="two-stage-part1" className="mb-2 block text-sm font-medium text-foreground">
                {t('twoStageKey.stage1InputLabel', language)} ({expectedPart1Length} {t('twoStageKey.characters', language)})
              </Label>
              <Input
                id="two-stage-part1"
                ref={stage1Ref}
                type="password"
                value={part1}
                onChange={(e) => setPart1(e.target.value)}
                placeholder="0x1234..."
                className="font-mono"
                maxLength={expectedPart1Length + 2}
                disabled={processing}
              />
            </div>
            {error && <div role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-2 text-xs text-foreground">{error}</div>}
            <div className="flex gap-3">
              <Button
                type="button"
                onClick={handleStage1Next}
                disabled={(part1.startsWith('0x') ? part1.slice(2) : part1).length < expectedPart1Length || processing}
                className="flex-1"
              >
                {processing ? t('twoStageKey.processing', language) : t('twoStageKey.nextButton', language)}
              </Button>
              <Button type="button" variant="outline" onClick={onCancel} disabled={processing}>
                {t('twoStageKey.cancelButton', language)}
              </Button>
            </div>
          </div>
        )}

        {stage === 2 && clipboardStatus !== 'idle' && (
          <div className="mb-4 rounded-md border border-border bg-muted p-3 text-xs text-foreground">
            {clipboardStatus === 'copied' && (
              <div>
                <div className="font-medium">{t('twoStageKey.obfuscationCopied', language)}</div>
                <div className="mt-1">{t('twoStageKey.obfuscationInstruction', language)}</div>
              </div>
            )}
            {clipboardStatus === 'failed' && manualObfuscationValue && (
              <div>
                <div className="font-medium">{t('twoStageKey.obfuscationManual', language)}</div>
                <div className="my-2 break-all rounded border border-border bg-card p-2 font-mono text-foreground">
                  {manualObfuscationValue}
                </div>
                <div>{t('twoStageKey.obfuscationInstruction', language)}</div>
              </div>
            )}
          </div>
        )}

        {stage === 2 && (
          <div className="space-y-4">
            <div>
              <Label htmlFor="two-stage-part2" className="mb-2 block text-sm font-medium text-foreground">
                {t('twoStageKey.stage2InputLabel', language)} ({expectedPart2Length} {t('twoStageKey.characters', language)})
              </Label>
              <Input
                id="two-stage-part2"
                ref={stage2Ref}
                type="password"
                value={part2}
                onChange={(e) => setPart2(e.target.value)}
                placeholder="...5678"
                className="font-mono"
                maxLength={expectedPart2Length + 2}
              />
            </div>
            {error && <div role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-2 text-xs text-foreground">{error}</div>}
            <div className="flex gap-3">
              <Button type="button" onClick={handleStage2Complete} disabled={(part2.startsWith('0x') ? part2.slice(2) : part2).length < expectedPart2Length} className="flex-1">
                🔒 {t('twoStageKey.encryptButton', language)}
              </Button>
              <Button type="button" variant="outline" onClick={handleReset}>
                {t('twoStageKey.backButton', language)}
              </Button>
            </div>
          </div>
        )}
      </div>
    </div>,
    document.body
  )
}
