import {
  useRef,
  useState,
  useCallback,
  useEffect,
  useImperativeHandle,
  forwardRef,
} from 'react'
import { ArrowUp, Square } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'

export interface ChatInputHandle {
  focus: () => void
  clear: () => void
  getValue: () => string
}

interface ChatInputProps {
  language: Language
  loading: boolean
  value: string
  onChange: (value: string) => void
  onSend: (text: string) => void
  onStop: () => void
}

export const ChatInput = forwardRef<ChatInputHandle, ChatInputProps>(
  function ChatInput(
    { language, loading, value, onChange, onSend, onStop },
    ref
  ) {
    const [composing, setComposing] = useState(false)
    const inputRef = useRef<HTMLTextAreaElement>(null)

    useImperativeHandle(
      ref,
      () => ({
        focus: () => inputRef.current?.focus(),
        clear: () => {
          onChange('')
          if (inputRef.current) inputRef.current.style.height = 'auto'
        },
        getValue: () => value,
      }),
      [onChange, value]
    )

    const resizeInput = useCallback(() => {
      const el = inputRef.current
      if (!el) return
      el.style.height = 'auto'
      el.style.height = Math.min(el.scrollHeight, 150) + 'px'
    }, [])

    const handleInputChange = useCallback(
      (e: React.ChangeEvent<HTMLTextAreaElement>) => {
        onChange(e.target.value)
      },
      [onChange]
    )

    const handleSend = () => {
      const msg = value.trim()
      if (!msg || loading) return
      onChange('')
      if (inputRef.current) inputRef.current.style.height = 'auto'
      onSend(msg)
      inputRef.current?.focus()
    }

    useEffect(() => {
      resizeInput()
    }, [resizeInput, value])

    // Keyboard shortcut: Cmd+K to focus
    useEffect(() => {
      const handleKeyDown = (e: KeyboardEvent) => {
        if ((e.metaKey || e.ctrlKey) && e.key === 'k') {
          e.preventDefault()
          inputRef.current?.focus()
        }
      }
      window.addEventListener('keydown', handleKeyDown)
      return () => window.removeEventListener('keydown', handleKeyDown)
    }, [])

    const sendDisabled = !loading && !value.trim()

    return (
      <div className="border-t border-[var(--line)] bg-white px-4 pb-5 pt-3">
        <div className="agent-chat-input mx-auto flex max-w-[720px] items-end gap-2 rounded-xl border border-[#dce4f1] bg-[#f8faff] py-1 pl-4 pr-1 transition">
          <textarea
            ref={inputRef}
            value={value}
            onChange={handleInputChange}
            onCompositionStart={() => setComposing(true)}
            onCompositionEnd={() => setComposing(false)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey && !composing) {
                e.preventDefault()
                handleSend()
              }
            }}
            placeholder={
              language === 'zh'
                ? '跟 NOFXi 聊点什么...  ⌘K'
                : 'Ask NOFXi anything...  ⌘K'
            }
            rows={1}
            className="max-h-[150px] flex-1 resize-none border-none bg-transparent py-2.5 text-[13.5px] leading-normal text-nofx-text outline-none"
          />
          <button
            onClick={loading ? onStop : handleSend}
            disabled={sendDisabled}
            title={
              loading
                ? language === 'zh'
                  ? '停止当前回复'
                  : 'Stop current response'
                : language === 'zh'
                  ? '发送'
                  : 'Send'
            }
            className={`grid h-9 w-9 shrink-0 place-items-center rounded-xl transition ${
              loading
                ? 'bg-[rgba(214,67,58,0.12)] text-[#d6433a] hover:bg-[rgba(214,67,58,0.18)]'
                : sendDisabled
                  ? 'bg-nofx-bg-deeper text-[#a3adbd]'
                  : 'bg-nofx-gold text-white hover:bg-[#204bc4]'
            } ${sendDisabled ? 'cursor-not-allowed' : 'cursor-pointer'}`}
          >
            {loading ? (
              <Square size={13} strokeWidth={2.6} fill="currentColor" />
            ) : (
              <ArrowUp size={16} strokeWidth={2.5} />
            )}
          </button>
        </div>
        <div className="mx-auto mt-1.5 max-w-[720px] text-center text-[10px] text-nofx-text-muted">
          {t('agentChat.disclaimer', language)}
        </div>
      </div>
    )
  }
)
