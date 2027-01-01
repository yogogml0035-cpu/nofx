import * as React from 'react'
import * as SelectPrimitive from '@radix-ui/react-select'
import { Check, ChevronDown, ChevronUp } from 'lucide-react'

import { cn } from '@/lib/cn'
import { Input } from '@/components/ui/input'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'

const Select = SelectPrimitive.Root
const SelectGroup = SelectPrimitive.Group
const SelectValue = SelectPrimitive.Value

const SelectTrigger = React.forwardRef<
  React.ElementRef<typeof SelectPrimitive.Trigger>,
  React.ComponentPropsWithoutRef<typeof SelectPrimitive.Trigger> & {
    size?: 'sm' | 'default'
  }
>(({ className, size = 'default', children, ...props }, ref) => (
  <SelectPrimitive.Trigger
    ref={ref}
    className={cn(
      'flex w-full items-center justify-between gap-2 whitespace-nowrap rounded-md border border-input bg-card px-3 text-sm text-foreground shadow-sm focus:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 data-[placeholder]:text-muted-foreground [&>span]:min-w-0 [&>span]:truncate [&_svg]:pointer-events-none [&_svg]:shrink-0',
      size === 'sm' ? 'h-8 px-2.5 text-xs' : 'h-9 py-2',
      className
    )}
    {...props}
  >
    {children}
    <SelectPrimitive.Icon asChild>
      <ChevronDown className="h-4 w-4 opacity-50" aria-hidden="true" />
    </SelectPrimitive.Icon>
  </SelectPrimitive.Trigger>
))
SelectTrigger.displayName = SelectPrimitive.Trigger.displayName

const SelectScrollUpButton = React.forwardRef<
  React.ElementRef<typeof SelectPrimitive.ScrollUpButton>,
  React.ComponentPropsWithoutRef<typeof SelectPrimitive.ScrollUpButton>
>(({ className, ...props }, ref) => (
  <SelectPrimitive.ScrollUpButton
    ref={ref}
    className={cn(
      'flex cursor-default items-center justify-center py-1 text-muted-foreground',
      className
    )}
    {...props}
  >
    <ChevronUp className="h-4 w-4" aria-hidden="true" />
  </SelectPrimitive.ScrollUpButton>
))
SelectScrollUpButton.displayName = SelectPrimitive.ScrollUpButton.displayName

const SelectScrollDownButton = React.forwardRef<
  React.ElementRef<typeof SelectPrimitive.ScrollDownButton>,
  React.ComponentPropsWithoutRef<typeof SelectPrimitive.ScrollDownButton>
>(({ className, ...props }, ref) => (
  <SelectPrimitive.ScrollDownButton
    ref={ref}
    className={cn(
      'flex cursor-default items-center justify-center py-1 text-muted-foreground',
      className
    )}
    {...props}
  >
    <ChevronDown className="h-4 w-4" aria-hidden="true" />
  </SelectPrimitive.ScrollDownButton>
))
SelectScrollDownButton.displayName =
  SelectPrimitive.ScrollDownButton.displayName

const SelectContent = React.forwardRef<
  React.ElementRef<typeof SelectPrimitive.Content>,
  React.ComponentPropsWithoutRef<typeof SelectPrimitive.Content>
>(({ className, children, position = 'popper', ...props }, ref) => (
  <SelectPrimitive.Portal>
    <SelectPrimitive.Content
      ref={ref}
      position={position}
      className={cn(
        'relative z-50 max-h-96 min-w-[8rem] overflow-hidden rounded-md border bg-popover text-popover-foreground shadow-md data-[state=open]:animate-in data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0 data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95 data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2',
        position === 'popper' &&
          'data-[side=bottom]:translate-y-1 data-[side=left]:-translate-x-1 data-[side=right]:translate-x-1 data-[side=top]:-translate-y-1',
        className
      )}
      {...props}
    >
      <SelectScrollUpButton />
      <SelectPrimitive.Viewport
        className={cn(
          'p-1',
          position === 'popper' &&
            'h-[var(--radix-select-trigger-height)] w-full min-w-[var(--radix-select-trigger-width)]'
        )}
      >
        {children}
      </SelectPrimitive.Viewport>
      <SelectScrollDownButton />
    </SelectPrimitive.Content>
  </SelectPrimitive.Portal>
))
SelectContent.displayName = SelectPrimitive.Content.displayName

const SelectLabel = React.forwardRef<
  React.ElementRef<typeof SelectPrimitive.Label>,
  React.ComponentPropsWithoutRef<typeof SelectPrimitive.Label>
>(({ className, ...props }, ref) => (
  <SelectPrimitive.Label
    ref={ref}
    className={cn('px-2 py-1.5 text-sm font-semibold', className)}
    {...props}
  />
))
SelectLabel.displayName = SelectPrimitive.Label.displayName

const SelectItem = React.forwardRef<
  React.ElementRef<typeof SelectPrimitive.Item>,
  React.ComponentPropsWithoutRef<typeof SelectPrimitive.Item>
>(({ className, children, ...props }, ref) => (
  <SelectPrimitive.Item
    ref={ref}
    className={cn(
      'relative flex w-full cursor-default select-none items-center rounded-sm py-1.5 pl-2 pr-8 text-sm outline-none focus:bg-accent focus:text-accent-foreground data-[disabled]:pointer-events-none data-[disabled]:opacity-50',
      className
    )}
    {...props}
  >
    <span className="absolute right-2 flex h-3.5 w-3.5 items-center justify-center">
      <SelectPrimitive.ItemIndicator>
        <Check className="h-4 w-4" aria-hidden="true" />
      </SelectPrimitive.ItemIndicator>
    </span>
    <SelectPrimitive.ItemText>{children}</SelectPrimitive.ItemText>
  </SelectPrimitive.Item>
))
SelectItem.displayName = SelectPrimitive.Item.displayName

const SelectSeparator = React.forwardRef<
  React.ElementRef<typeof SelectPrimitive.Separator>,
  React.ComponentPropsWithoutRef<typeof SelectPrimitive.Separator>
>(({ className, ...props }, ref) => (
  <SelectPrimitive.Separator
    ref={ref}
    className={cn('-mx-1 my-1 h-px bg-border', className)}
    {...props}
  />
))
SelectSeparator.displayName = SelectPrimitive.Separator.displayName

export interface SelectOption {
  value: string
  label: string
  disabled?: boolean
  description?: string
}

export interface ComboboxProps {
  options: SelectOption[]
  value?: string
  onValueChange: (value: string) => void
  placeholder?: string
  searchPlaceholder?: string
  emptyText?: string
  disabled?: boolean
  size?: 'sm' | 'default'
  className?: string
  'aria-label'?: string
  'data-testid'?: string
}

function filterOptions(options: SelectOption[], query: string): SelectOption[] {
  const q = query.trim().toLowerCase()
  if (!q) return options
  return options.filter(
    (opt) =>
      opt.label.toLowerCase().includes(q) ||
      opt.value.toLowerCase().includes(q) ||
      opt.description?.toLowerCase().includes(q)
  )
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
  for (let i = fromIndex + step; i >= 0 && i < options.length; i += step) {
    if (!options[i].disabled) return i
  }
  return fromIndex >= 0 && !options[fromIndex].disabled
    ? fromIndex
    : findFirstEnabledIndex(options)
}

export function Combobox({
  options,
  value,
  onValueChange,
  placeholder,
  searchPlaceholder = 'Search…',
  emptyText = 'No matching options',
  disabled,
  size = 'default',
  className,
  'aria-label': ariaLabel,
  'data-testid': dataTestId,
}: ComboboxProps) {
  const [open, setOpen] = React.useState(false)
  const [query, setQuery] = React.useState('')
  const [activeIndex, setActiveIndex] = React.useState(-1)
  const searchInputRef = React.useRef<HTMLInputElement>(null)
  const listboxId = React.useId()

  const filteredOptions = React.useMemo(
    () => filterOptions(options, query),
    [options, query]
  )
  const selected = options.find((opt) => opt.value === value)
  const activeOption =
    activeIndex >= 0 && activeIndex < filteredOptions.length
      ? filteredOptions[activeIndex]
      : undefined
  const activeDescendantId =
    open && activeOption && !activeOption.disabled
      ? `${listboxId}-option-${activeIndex}`
      : undefined

  const handleOpenChange = React.useCallback(
    (nextOpen: boolean) => {
      if (disabled && nextOpen) return
      setOpen(nextOpen)
      setQuery('')
      if (nextOpen) setActiveIndex(-1)
    },
    [disabled]
  )

  React.useEffect(() => {
    if (disabled && open) {
      setOpen(false)
      setQuery('')
    }
  }, [disabled, open])

  React.useEffect(() => {
    if (!open || activeIndex < 0) return
    document
      .getElementById(`${listboxId}-option-${activeIndex}`)
      ?.scrollIntoView?.({ block: 'nearest' })
  }, [open, activeIndex, listboxId])

  const selectOption = (opt: SelectOption | undefined) => {
    if (!opt || opt.disabled) return
    onValueChange(opt.value)
    handleOpenChange(false)
  }

  const handleInputKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (
      event.nativeEvent.isComposing ||
      event.nativeEvent.keyCode === 229 ||
      event.keyCode === 229
    ) {
      return
    }
    switch (event.key) {
      case 'ArrowDown':
        event.preventDefault()
        setActiveIndex((prev) => findNextEnabledIndex(filteredOptions, prev, 1))
        break
      case 'ArrowUp':
        event.preventDefault()
        setActiveIndex((prev) =>
          findNextEnabledIndex(filteredOptions, prev, -1)
        )
        break
      case 'Home':
        event.preventDefault()
        setActiveIndex(findFirstEnabledIndex(filteredOptions))
        break
      case 'End':
        event.preventDefault()
        setActiveIndex(findLastEnabledIndex(filteredOptions))
        break
      case 'Enter':
        event.preventDefault()
        selectOption(
          activeOption && !activeOption.disabled
            ? activeOption
            : filteredOptions[findFirstEnabledIndex(filteredOptions)]
        )
        break
      case 'Escape':
        event.preventDefault()
        event.stopPropagation()
        handleOpenChange(false)
        break
      case 'Tab':
        handleOpenChange(false)
        break
    }
  }

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-haspopup="listbox"
          aria-expanded={open}
          aria-controls={open ? listboxId : undefined}
          aria-label={ariaLabel}
          data-testid={dataTestId}
          disabled={disabled}
          onKeyDown={(event) => {
            if (disabled) return
            if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
              event.preventDefault()
              if (!open) handleOpenChange(true)
            } else if (event.key === 'Escape' && open) {
              event.preventDefault()
              event.stopPropagation()
              handleOpenChange(false)
            }
          }}
          className={cn(
            'flex w-full items-center justify-between gap-2 whitespace-nowrap rounded-md border border-input bg-card px-3 text-sm text-foreground shadow-sm focus:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0',
            size === 'sm' ? 'h-8 px-2.5 text-xs' : 'h-9 py-2',
            !selected && 'text-muted-foreground',
            className
          )}
        >
          <span className="min-w-0 flex-1 truncate text-left">
            {selected ? selected.label : (placeholder ?? value ?? '')}
          </span>
          <ChevronDown className="h-4 w-4 opacity-50" aria-hidden="true" />
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        sideOffset={4}
        aria-label={ariaLabel}
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          searchInputRef.current?.focus()
        }}
        onEscapeKeyDown={(event) => {
          event.stopPropagation()
        }}
        className="w-[var(--radix-popover-trigger-width)] min-w-[12rem] max-w-[calc(100vw-2rem)] p-1"
      >
        <div className="p-1">
          <Input
            ref={searchInputRef}
            type="text"
            value={query}
            onChange={(event) => {
              const nextQuery = event.target.value
              setQuery(nextQuery)
              setActiveIndex(-1)
            }}
            onKeyDown={handleInputKeyDown}
            role="combobox"
            aria-expanded={open}
            aria-autocomplete="list"
            aria-activedescendant={activeDescendantId}
            aria-label={searchPlaceholder || ariaLabel}
            aria-controls={listboxId}
            placeholder={searchPlaceholder}
            className="h-8 text-sm"
            autoComplete="off"
          />
        </div>
        <div
          id={listboxId}
          role="listbox"
          aria-label={ariaLabel}
          className="mt-1 max-h-60 overflow-y-auto p-0.5"
        >
          {filteredOptions.length === 0 ? (
            <div
              role="status"
              className="px-2 py-3 text-center text-xs text-muted-foreground"
            >
              {emptyText}
            </div>
          ) : (
            filteredOptions.map((opt, index) => {
              const isSelected = opt.value === value
              const isActive = index === activeIndex && !opt.disabled
              return (
                <div
                  key={opt.value}
                  id={`${listboxId}-option-${index}`}
                  role="option"
                  aria-selected={isSelected}
                  aria-disabled={opt.disabled || undefined}
                  data-highlighted={isActive ? '' : undefined}
                  className={cn(
                    'flex cursor-pointer select-none items-center justify-between gap-2 rounded-sm px-2 py-1.5 text-sm outline-none focus:bg-accent focus:text-accent-foreground',
                    size === 'sm' && 'py-1 text-xs',
                    opt.disabled
                      ? 'cursor-not-allowed text-muted-foreground opacity-50'
                      : isActive
                        ? 'bg-accent text-accent-foreground'
                        : 'text-popover-foreground hover:bg-accent hover:text-accent-foreground'
                  )}
                  onMouseEnter={() => {
                    if (!opt.disabled) setActiveIndex(index)
                  }}
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={(event) => {
                    event.stopPropagation()
                    selectOption(opt)
                  }}
                >
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">{opt.label}</span>
                    {opt.description && (
                      <span className="block truncate text-xs text-muted-foreground">
                        {opt.description}
                      </span>
                    )}
                  </span>
                  {isSelected && (
                    <Check
                      className="h-3.5 w-3.5 shrink-0 text-primary"
                      aria-hidden="true"
                    />
                  )}
                </div>
              )
            })
          )}
        </div>
      </PopoverContent>
    </Popover>
  )
}

export {
  Select,
  SelectGroup,
  SelectValue,
  SelectTrigger,
  SelectContent,
  SelectLabel,
  SelectItem,
  SelectSeparator,
  SelectScrollUpButton,
  SelectScrollDownButton,
}
