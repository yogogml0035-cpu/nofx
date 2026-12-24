import {
  useRef,
  useState,
  useLayoutEffect,
  useEffect,
  useCallback,
  useId,
} from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown } from 'lucide-react'
import { cn } from '../../lib/cn'

export interface SelectOption {
  value: string | number
  label: string
  disabled?: boolean
  description?: string
}

export interface NofxSelectProps {
  value: string | number
  onChange: (value: string) => void
  options: SelectOption[]
  disabled?: boolean
  className?: string
  style?: React.CSSProperties
  id?: string
  placeholder?: string
  'aria-label'?: string
  'aria-labelledby'?: string
  'data-testid'?: string
  size?: 'sm' | 'md'
}

type PopupPosition =
  | {
      placement: 'bottom'
      left: number
      top: number
      minWidth: number
      maxHeight: number
    }
  | {
      placement: 'top'
      left: number
      bottom: number
      minWidth: number
      maxHeight: number
    }

const MAX_LIST_HEIGHT = 240
const MIN_LIST_HEIGHT = 48
const POPUP_GAP = 4
const VIEWPORT_MARGIN = 8
const ESTIMATED_OPTION_HEIGHT = 36
const LIST_PADDING = 8

function computePopupPosition(
  rect: DOMRect,
  viewportWidth: number,
  viewportHeight: number,
  optionCount: number
): PopupPosition {
  const spaceBelow = viewportHeight - rect.bottom - VIEWPORT_MARGIN - POPUP_GAP
  const spaceAbove = rect.top - VIEWPORT_MARGIN - POPUP_GAP
  const desiredHeight = Math.min(
    MAX_LIST_HEIGHT,
    Math.max(
      ESTIMATED_OPTION_HEIGHT + LIST_PADDING,
      optionCount * ESTIMATED_OPTION_HEIGHT + LIST_PADDING
    )
  )
  const flipUp = spaceBelow < desiredHeight && spaceAbove > spaceBelow
  const left =
    viewportWidth > 0
      ? Math.max(
          VIEWPORT_MARGIN,
          Math.min(
            rect.left,
            Math.max(
              VIEWPORT_MARGIN,
              viewportWidth - rect.width - VIEWPORT_MARGIN
            )
          )
        )
      : rect.left

  if (flipUp) {
    return {
      placement: 'top',
      left,
      bottom: viewportHeight - rect.top + POPUP_GAP,
      minWidth: rect.width,
      maxHeight: Math.min(
        MAX_LIST_HEIGHT,
        Math.max(MIN_LIST_HEIGHT, spaceAbove)
      ),
    }
  }

  return {
    placement: 'bottom',
    left,
    top: rect.bottom + POPUP_GAP,
    minWidth: rect.width,
    maxHeight: Math.min(MAX_LIST_HEIGHT, Math.max(MIN_LIST_HEIGHT, spaceBelow)),
  }
}

function findFirstEnabledIndex(options: SelectOption[]): number {
  return options.findIndex((opt) => !opt.disabled)
}

function findLastEnabledIndex(options: SelectOption[]): number {
  for (let i = options.length - 1; i >= 0; i -= 1) {
    if (!options[i].disabled) return i
  }
  return -1
}

function findNextEnabledIndex(
  options: SelectOption[],
  fromIndex: number,
  step: 1 | -1
): number {
  if (options.length === 0) return -1
  if (fromIndex < 0 || fromIndex >= options.length) {
    return step === 1
      ? findFirstEnabledIndex(options)
      : findLastEnabledIndex(options)
  }
  for (let i = fromIndex + step; i >= 0 && i < options.length; i += step) {
    if (!options[i].disabled) return i
  }
  if (!options[fromIndex].disabled) return fromIndex
  return step === 1
    ? findFirstEnabledIndex(options)
    : findLastEnabledIndex(options)
}

function resolveInitialActiveIndex(
  options: SelectOption[],
  value: string | number,
  fallback: 'first' | 'last' = 'first'
): number {
  const selectedIndex = options.findIndex(
    (opt) => String(opt.value) === String(value) && !opt.disabled
  )
  if (selectedIndex >= 0) return selectedIndex
  return fallback === 'last'
    ? findLastEnabledIndex(options)
    : findFirstEnabledIndex(options)
}

export function NofxSelect({
  value,
  onChange,
  options,
  disabled,
  className,
  style,
  id,
  placeholder,
  'aria-label': ariaLabel,
  'aria-labelledby': ariaLabelledBy,
  'data-testid': dataTestId,
  size = 'md',
}: NofxSelectProps) {
  const [open, setOpen] = useState(false)
  const [activeIndex, setActiveIndex] = useState(-1)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const dropdownRef = useRef<HTMLDivElement>(null)
  const listboxId = useId()
  const getOptionId = (index: number) => `${listboxId}-option-${index}`
  const [pos, setPos] = useState<PopupPosition>({
    placement: 'bottom',
    left: 0,
    top: 0,
    minWidth: 0,
    maxHeight: MAX_LIST_HEIGHT,
  })

  const selected = options.find((o) => String(o.value) === String(value))
  const displayText = selected ? selected.label : (placeholder ?? String(value))
  const showingPlaceholder = !selected && placeholder !== undefined

  const updatePos = useCallback(() => {
    if (!triggerRef.current) return
    const rect = triggerRef.current.getBoundingClientRect()
    setPos(
      computePopupPosition(
        rect,
        window.innerWidth,
        window.innerHeight,
        options.length
      )
    )
  }, [options.length])

  useLayoutEffect(() => {
    if (!open) return
    updatePos()
    const handleClose = (e: MouseEvent) => {
      const target = e.target
      if (target instanceof Node) {
        if (triggerRef.current?.contains(target)) return
        if (dropdownRef.current?.contains(target)) return
      }
      setOpen(false)
    }
    const handleScroll = (e: Event) => {
      if (e.target instanceof Node && dropdownRef.current?.contains(e.target)) {
        return
      }
      setOpen(false)
    }
    document.addEventListener('mousedown', handleClose)
    window.addEventListener('scroll', handleScroll, true)
    window.addEventListener('resize', updatePos)
    return () => {
      document.removeEventListener('mousedown', handleClose)
      window.removeEventListener('scroll', handleScroll, true)
      window.removeEventListener('resize', updatePos)
    }
  }, [open, updatePos])

  useEffect(() => {
    if (disabled && open) {
      setOpen(false)
    }
  }, [disabled, open])

  useEffect(() => {
    if (!open || activeIndex < 0) return
    const optionEl = document.getElementById(getOptionId(activeIndex))
    optionEl?.scrollIntoView?.({ block: 'nearest' })
  }, [open, activeIndex, listboxId])

  const openMenu = (initialIndex?: number) => {
    if (disabled) return
    setActiveIndex(
      initialIndex ?? resolveInitialActiveIndex(options, value, 'first')
    )
    setOpen(true)
  }

  const closeMenu = (restoreFocus: boolean) => {
    setOpen(false)
    if (restoreFocus) {
      triggerRef.current?.focus()
    }
  }

  const selectOption = (opt: SelectOption) => {
    if (opt.disabled) return
    onChange(String(opt.value))
    closeMenu(true)
  }

  const handleKeyDown = (e: React.KeyboardEvent<HTMLButtonElement>) => {
    if (disabled) return
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        if (!open) {
          openMenu(resolveInitialActiveIndex(options, value, 'first'))
        } else {
          setActiveIndex((prev) => findNextEnabledIndex(options, prev, 1))
        }
        break
      case 'ArrowUp':
        e.preventDefault()
        if (!open) {
          openMenu(resolveInitialActiveIndex(options, value, 'last'))
        } else {
          setActiveIndex((prev) => findNextEnabledIndex(options, prev, -1))
        }
        break
      case 'Home':
        e.preventDefault()
        if (!open) {
          openMenu(findFirstEnabledIndex(options))
        } else {
          setActiveIndex(findFirstEnabledIndex(options))
        }
        break
      case 'End':
        e.preventDefault()
        if (!open) {
          openMenu(findLastEnabledIndex(options))
        } else {
          setActiveIndex(findLastEnabledIndex(options))
        }
        break
      case 'Enter':
      case ' ':
        e.preventDefault()
        if (!open) {
          openMenu(resolveInitialActiveIndex(options, value, 'first'))
        } else if (activeIndex >= 0 && activeIndex < options.length) {
          selectOption(options[activeIndex])
        } else {
          closeMenu(true)
        }
        break
      case 'Escape':
        if (open) {
          e.preventDefault()
          e.stopPropagation()
          closeMenu(true)
        }
        break
      case 'Tab':
        if (open) {
          closeMenu(false)
        }
        break
    }
  }

  const activeOption =
    activeIndex >= 0 && activeIndex < options.length
      ? options[activeIndex]
      : undefined
  const activeDescendantId =
    open && activeOption && !activeOption.disabled
      ? getOptionId(activeIndex)
      : undefined

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        id={id}
        role="combobox"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={listboxId}
        aria-activedescendant={activeDescendantId}
        aria-label={ariaLabel}
        aria-labelledby={ariaLabelledBy}
        data-testid={dataTestId}
        disabled={disabled}
        style={style}
        className={cn(
          'inline-flex max-w-full items-center justify-between gap-1.5 border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter font-normal text-nofx-text shadow-[0_1px_2px_rgba(25,36,52,0.03)] transition-colors duration-150 cursor-pointer hover:border-[rgba(41,91,232,0.38)] hover:filter-none focus-visible:outline-hidden focus-visible:border-nofx-gold focus-visible:ring-2 focus-visible:ring-nofx-gold/25 disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:border-[rgba(25,36,52,0.14)]',
          size === 'sm'
            ? 'rounded-md px-2.5 py-1 text-xs'
            : 'rounded-lg px-3 py-2 text-sm',
          className,
          open && 'border-nofx-gold ring-2 ring-nofx-gold/15'
        )}
        onClick={(e) => {
          e.stopPropagation()
          if (disabled) return
          if (open) {
            setOpen(false)
          } else {
            openMenu()
          }
        }}
        onKeyDown={handleKeyDown}
      >
        <span
          className={cn(
            'min-w-0 flex-1 truncate text-left',
            showingPlaceholder && 'text-nofx-text-muted'
          )}
        >
          {displayText}
        </span>
        <ChevronDown
          aria-hidden="true"
          className={cn(
            'shrink-0 text-nofx-text-muted transition-transform duration-150',
            size === 'sm' ? 'h-3.5 w-3.5' : 'h-4 w-4',
            open && 'rotate-180 text-nofx-gold'
          )}
        />
      </button>
      {open &&
        createPortal(
          <div
            ref={dropdownRef}
            id={listboxId}
            role="listbox"
            aria-label={ariaLabel}
            aria-labelledby={ariaLabelledBy}
            data-placement={pos.placement}
            className="fixed z-[9999] overflow-y-auto rounded-xl border border-[rgba(25,36,52,0.12)] bg-nofx-bg-lighter p-1 shadow-[0_12px_32px_rgba(25,36,52,0.12),0_2px_6px_rgba(25,36,52,0.06)]"
            style={{
              left: pos.left,
              minWidth: pos.minWidth,
              maxHeight: pos.maxHeight,
              ...(pos.placement === 'top'
                ? { bottom: pos.bottom }
                : { top: pos.top }),
            }}
          >
            {options.map((opt, index) => {
              const isSelected = String(opt.value) === String(value)
              const isActive = index === activeIndex && !opt.disabled
              return (
                <div
                  key={String(opt.value)}
                  id={getOptionId(index)}
                  role="option"
                  aria-selected={isSelected}
                  aria-disabled={opt.disabled || undefined}
                  className={cn(
                    'flex select-none items-center justify-between gap-2 whitespace-nowrap rounded-lg px-2.5 py-1.5 transition-colors',
                    size === 'sm' ? 'text-xs' : 'text-sm',
                    opt.disabled
                      ? 'cursor-not-allowed text-nofx-text-muted opacity-45'
                      : isSelected
                        ? cn(
                            'cursor-pointer font-medium text-nofx-gold',
                            isActive ? 'bg-nofx-gold/15' : 'bg-nofx-gold/10'
                          )
                        : cn(
                            'cursor-pointer text-nofx-text',
                            isActive ? 'bg-[#f0f4fb]' : 'hover:bg-[#f0f4fb]'
                          )
                  )}
                  onMouseEnter={() => {
                    if (!opt.disabled) setActiveIndex(index)
                  }}
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={(e) => {
                    e.stopPropagation()
                    if (opt.disabled) return
                    selectOption(opt)
                  }}
                >
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">{opt.label}</span>
                    {opt.description && (
                      <span className="block truncate text-xs font-normal text-nofx-text-muted">
                        {opt.description}
                      </span>
                    )}
                  </span>
                  {isSelected && (
                    <Check
                      aria-hidden="true"
                      className="h-3.5 w-3.5 shrink-0 text-nofx-gold"
                    />
                  )}
                </div>
              )
            })}
          </div>,
          document.body
        )}
    </>
  )
}
