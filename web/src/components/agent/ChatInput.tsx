import {
  forwardRef,
  useCallback,
  useEffect,
  useId,
  useImperativeHandle,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import { ArrowUp, Check, ChevronDown, Loader2, Square } from 'lucide-react'
import { t, type Language } from '../../i18n/translations'
import type { AIModel } from '../../types'
import type { ModelsState } from '../workspace/useCopilotChat'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'

export interface ChatInputHandle {
  focus: () => void
  clear: () => void
  getValue: () => string
}

export interface ChatInputModelPickerProps {
  models: AIModel[]
  selectedModelId?: string
  onSelect: (modelId: string) => void
  state: ModelsState
}

export interface ChatInputProps {
  language: Language
  loading: boolean
  value: string
  onChange: (value: string) => void
  onSend: (text: string) => void
  onStop: () => void
  // No usable model: the textarea is disabled.
  locked?: boolean
  // False until a usable model is selected; the draft stays editable.
  canSend?: boolean
  header?: ReactNode
  notice?: ReactNode
  modelPicker: ChatInputModelPickerProps
}

function modelCollisionKey(model: AIModel): string {
  return `${model.name}\0${model.customModelName?.trim() ?? ''}`
}

const SHORT_ID_MAX = 12

function shortModelId(id: string, peerIds: string[]): string {
  if (id.length <= SHORT_ID_MAX) return id
  // Keep the first index where this id diverges from every duplicate peer visible.
  let diffAt = 0
  for (const other of peerIds) {
    if (other === id) continue
    let i = 0
    while (i < id.length && i < other.length && id[i] === other[i]) i++
    if (i > diffAt) diffAt = i
  }
  if (diffAt < SHORT_ID_MAX) {
    return `${id.slice(0, Math.max(8, diffAt + 1))}…`
  }
  const end = Math.min(id.length, diffAt + 4)
  const start = Math.max(0, end - SHORT_ID_MAX)
  return `${start > 0 ? '…' : ''}${id.slice(start, end)}${end < id.length ? '…' : ''}`
}

function modelDetailText(model: AIModel, isDuplicate: boolean): string {
  const base = model.customModelName?.trim() || model.provider
  return isDuplicate ? `${base} · ${model.id}` : base
}

function modelTitle(model: AIModel, isDuplicate: boolean): string {
  return `${model.name} · ${modelDetailText(model, isDuplicate)}`
}

function pickerStateLabel(state: ModelsState, language: Language): string {
  switch (state) {
    case 'loading':
      return t('workspace.copilotModelsLoading', language)
    case 'error':
      return t('workspace.copilotModelsLoadFailed', language)
    default:
      return t('workspace.copilotNoUsableModel', language)
  }
}

function ModelSwitcher({
  models,
  selectedModelId,
  onSelect,
  state,
  disabled,
  language,
}: ChatInputModelPickerProps & { disabled?: boolean; language: Language }) {
  const [open, setOpen] = useState(false)
  const [activeIndex, setActiveIndex] = useState(0)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const listRef = useRef<HTMLUListElement>(null)
  const listId = useId()
  const peerIdsByKey = new Map<string, string[]>()
  for (const model of models) {
    const key = modelCollisionKey(model)
    const ids = peerIdsByKey.get(key)
    if (ids) ids.push(model.id)
    else peerIdsByKey.set(key, [model.id])
  }
  const getPeers = (model: AIModel) =>
    peerIdsByKey.get(modelCollisionKey(model)) ?? []
  const isDuplicateModel = (model: AIModel) => getPeers(model).length > 1
  const selected = models.find((model) => model.id === selectedModelId)
  const selectedPeers = selected ? getPeers(selected) : []
  const selectedDup = selectedPeers.length > 1
  const label = selected
    ? modelTitle(selected, selectedDup)
    : pickerStateLabel(state, language)
  const selectedCustomName = selected?.customModelName?.trim()

  useEffect(() => {
    if (!open) return
    setActiveIndex(
      Math.max(
        0,
        models.findIndex((m) => m.id === selectedModelId)
      )
    )
    listRef.current?.focus()
  }, [open])

  useEffect(() => {
    if (!open) return
    document
      .getElementById(`${listId}-${activeIndex}`)
      ?.scrollIntoView?.({ block: 'nearest' })
  }, [activeIndex, listId, open])

  const close = (restoreFocus: boolean) => {
    setOpen(false)
    if (restoreFocus) triggerRef.current?.focus()
  }

  const choose = (model: AIModel) => {
    onSelect(model.id)
    close(true)
  }

  const handleListKeyDown = (event: KeyboardEvent<HTMLUListElement>) => {
    const last = models.length - 1
    switch (event.key) {
      case 'ArrowDown':
        event.preventDefault()
        setActiveIndex((index) => (index >= last ? 0 : index + 1))
        break
      case 'ArrowUp':
        event.preventDefault()
        setActiveIndex((index) => (index <= 0 ? last : index - 1))
        break
      case 'Home':
        event.preventDefault()
        setActiveIndex(0)
        break
      case 'End':
        event.preventDefault()
        setActiveIndex(last)
        break
      case 'Enter':
      case ' ':
        event.preventDefault()
        if (models[activeIndex]) choose(models[activeIndex])
        break
      case 'Escape':
        // The sidebar also listens for Escape; keep it open.
        event.preventDefault()
        event.stopPropagation()
        close(true)
        break
      case 'Tab':
        close(false)
        break
      default:
        break
    }
  }

  return (
    <div className="min-w-0 flex-1">
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <button
            ref={triggerRef}
            type="button"
            aria-haspopup="listbox"
            aria-expanded={open}
            aria-controls={open ? listId : undefined}
            title={label}
            disabled={disabled || !selected}
            className="flex h-7 w-full min-w-0 max-w-full items-center gap-1 overflow-hidden rounded-md px-1.5 text-xs font-medium text-foreground transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:text-muted-foreground disabled:hover:bg-transparent"
          >
            {!selected && state === 'loading' ? (
              <Loader2
                className="h-3.5 w-3.5 shrink-0 animate-spin text-primary"
                aria-hidden="true"
              />
            ) : (
              <ChevronDown
                className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
            )}
            {selected ? (
              <>
                <span className="min-w-0 truncate">{selected.name}</span>
                {selectedCustomName && (
                  <>
                    <span
                      aria-hidden="true"
                      className="shrink-0 text-muted-foreground"
                    >
                      ·
                    </span>
                    <span
                      className={`truncate text-muted-foreground ${
                        selectedDup
                          ? 'min-w-0 max-w-[40%] shrink'
                          : 'max-w-[52%] shrink-0'
                      }`}
                    >
                      {selectedCustomName}
                    </span>
                  </>
                )}
                {selectedDup && (
                  <span className="max-w-[40%] shrink-0 truncate text-[11px] font-normal text-muted-foreground">
                    ({shortModelId(selected.id, selectedPeers)})
                  </span>
                )}
              </>
            ) : (
              <span className="min-w-0 truncate">{label}</span>
            )}
          </button>
        </PopoverTrigger>

        <PopoverContent
          side="top"
          align="start"
          sideOffset={6}
          collisionPadding={8}
          aria-label={t('workspace.copilotModelList', language)}
          className="z-[60] w-72 max-w-[calc(100vw-16px)] rounded-xl border-border bg-popover p-1 text-popover-foreground shadow-md"
          onOpenAutoFocus={(e) => {
            e.preventDefault()
            listRef.current?.focus()
          }}
          onCloseAutoFocus={(e) => {
            e.preventDefault()
            triggerRef.current?.focus()
          }}
          onFocusOutside={(e) => e.preventDefault()}
        >
          <ul
            ref={listRef}
            id={listId}
            role="listbox"
            tabIndex={-1}
            aria-label={t('workspace.copilotModelList', language)}
            aria-activedescendant={`${listId}-${activeIndex}`}
            onKeyDown={handleListKeyDown}
            className="max-h-[min(15rem,45vh)] overflow-y-auto rounded-lg outline-none"
          >
            {models.map((model, index) => {
              const dup = isDuplicateModel(model)
              const detail = modelDetailText(model, dup)
              return (
                <li
                  key={model.id}
                  id={`${listId}-${index}`}
                  role="option"
                  aria-selected={model.id === selectedModelId}
                  title={modelTitle(model, dup)}
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={() => choose(model)}
                  className={`flex cursor-pointer items-start gap-2 rounded-md px-3 py-2 text-xs text-foreground ${
                    index === activeIndex ? 'bg-accent' : ''
                  }`}
                >
                  <div className="min-w-0 flex-1">
                    <span className="block whitespace-normal break-words font-medium leading-snug">
                      {model.name}
                    </span>
                    <span className="block whitespace-normal break-all text-[11px] leading-snug text-muted-foreground">
                      {detail}
                    </span>
                  </div>
                  {model.id === selectedModelId && (
                    <Check
                      className="mt-0.5 h-3.5 w-3.5 shrink-0 text-primary"
                      aria-hidden="true"
                    />
                  )}
                </li>
              )
            })}
          </ul>
        </PopoverContent>
      </Popover>
    </div>
  )
}

export const ChatInput = forwardRef<ChatInputHandle, ChatInputProps>(
  function ChatInput(
    {
      language,
      loading,
      value,
      onChange,
      onSend,
      onStop,
      locked = false,
      canSend = true,
      header,
      notice,
      modelPicker,
    },
    ref
  ) {
    const composingRef = useRef(false)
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
      if (!msg || loading || !canSend) return
      onChange('')
      if (inputRef.current) inputRef.current.style.height = 'auto'
      onSend(msg)
      inputRef.current?.focus()
    }

    useEffect(() => {
      resizeInput()
    }, [resizeInput, value])

    const sendDisabled = !loading && (!value.trim() || !canSend)
    const actionLabel = loading
      ? t('agent.composer.stop', language)
      : t('agent.composer.send', language)

    return (
      <div className="shrink-0 px-3 pb-3 pt-1">
        <div
          data-testid="copilot-composer"
          className="agent-chat-input relative rounded-xl border border-border bg-white shadow-[var(--shadow-sm)] transition"
        >
          {header}
          {notice}
          <textarea
            ref={inputRef}
            value={value}
            disabled={locked}
            onChange={handleInputChange}
            onCompositionStart={() => {
              composingRef.current = true
            }}
            onCompositionEnd={() => {
              composingRef.current = false
            }}
            onBlur={() => {
              composingRef.current = false
            }}
            onKeyDown={(e) => {
              const imeActive =
                composingRef.current ||
                e.nativeEvent.isComposing ||
                e.keyCode === 229 ||
                e.nativeEvent.keyCode === 229
              if (e.key === 'Enter' && !e.shiftKey && !imeActive) {
                e.preventDefault()
                handleSend()
              }
            }}
            placeholder={t('agent.composer.placeholder', language)}
            rows={1}
            className="block max-h-[150px] min-h-[44px] w-full resize-none border-0 bg-transparent px-3 pb-1 pt-2.5 text-[13px] leading-normal text-foreground outline-none disabled:cursor-not-allowed disabled:text-muted-foreground"
          />
          <div className="flex items-center justify-between gap-2 pb-1.5 pl-1.5 pr-1.5">
            <ModelSwitcher
              models={modelPicker.models}
              selectedModelId={modelPicker.selectedModelId}
              onSelect={modelPicker.onSelect}
              state={modelPicker.state}
              disabled={loading}
              language={language}
            />
            <button
              type="button"
              onClick={loading ? onStop : handleSend}
              disabled={sendDisabled}
              aria-label={actionLabel}
              title={actionLabel}
              className={`grid h-8 w-8 shrink-0 place-items-center rounded-full transition ${
                loading
                  ? 'bg-secondary text-foreground hover:bg-secondary/80'
                  : sendDisabled
                    ? 'bg-muted text-muted-foreground'
                    : 'bg-primary text-primary-foreground hover:bg-primary/90'
              } ${sendDisabled ? 'cursor-not-allowed' : 'cursor-pointer'}`}
            >
              {loading ? (
                <Square
                  size={12}
                  strokeWidth={2.6}
                  fill="currentColor"
                  aria-hidden="true"
                />
              ) : (
                <ArrowUp
                  size={15}
                  strokeWidth={2.5}
                  aria-hidden="true"
                />
              )}
            </button>
          </div>
        </div>
      </div>
    )
  }
)
