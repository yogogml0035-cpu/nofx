import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { NofxSelect, type SelectOption } from './select'

const BASE_OPTIONS: SelectOption[] = [
  { value: 'btc', label: 'BTC/USDT' },
  { value: 'eth', label: 'ETH/USDT' },
  { value: 'sol', label: 'SOL/USDT' },
]

describe('NofxSelect', () => {
  it('renders an accessible combobox trigger, opens a portal listbox on click, marks the selected option, and selects on click', () => {
    const onChange = vi.fn()
    render(
      <NofxSelect
        id="symbol-select"
        value="btc"
        onChange={onChange}
        options={BASE_OPTIONS}
        aria-label="Trading pair"
        data-testid="pair-select"
      />
    )

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    expect(trigger.tagName).toBe('BUTTON')
    expect(trigger).toHaveAttribute('type', 'button')
    expect(trigger).toHaveAttribute('id', 'symbol-select')
    expect(trigger).toHaveAttribute('data-testid', 'pair-select')
    expect(trigger).toHaveAttribute('aria-haspopup', 'listbox')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).toHaveTextContent('BTC/USDT')
    expect(screen.queryByRole('listbox')).toBeNull()

    const listboxId = trigger.getAttribute('aria-controls')
    expect(listboxId).toBeTruthy()

    fireEvent.click(trigger)

    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    const listbox = screen.getByRole('listbox')
    expect(listbox).toHaveAttribute('id', listboxId)

    const options = screen.getAllByRole('option')
    expect(options).toHaveLength(3)
    expect(options[0]).toHaveAttribute('aria-selected', 'true')
    expect(options[1]).toHaveAttribute('aria-selected', 'false')
    expect(options[0].querySelector('svg')).not.toBeNull()
    expect(options[1].querySelector('svg')).toBeNull()

    fireEvent.click(options[1])

    expect(onChange).toHaveBeenCalledWith('eth')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
  })

  it('shows placeholder when no option matches value', () => {
    render(
      <NofxSelect
        value=""
        onChange={vi.fn()}
        options={BASE_OPTIONS}
        placeholder="Choose a pair"
        aria-label="Trading pair"
      />
    )

    expect(
      screen.getByRole('combobox', { name: 'Trading pair' })
    ).toHaveTextContent('Choose a pair')
  })

  it('blocks opening when disabled and closes if disabled while open', () => {
    const onChange = vi.fn()
    const { rerender } = render(
      <NofxSelect
        value="btc"
        onChange={onChange}
        options={BASE_OPTIONS}
        disabled
        aria-label="Trading pair"
      />
    )

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    expect(trigger).toBeDisabled()
    fireEvent.click(trigger)
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    expect(screen.queryByRole('listbox')).toBeNull()

    rerender(
      <NofxSelect
        value="btc"
        onChange={onChange}
        options={BASE_OPTIONS}
        disabled={false}
        aria-label="Trading pair"
      />
    )
    fireEvent.click(trigger)
    expect(screen.getByRole('listbox')).toBeInTheDocument()

    rerender(
      <NofxSelect
        value="btc"
        onChange={onChange}
        options={BASE_OPTIONS}
        disabled
        aria-label="Trading pair"
      />
    )
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('marks disabled options with aria-disabled, prevents clicking them, and renders option descriptions', () => {
    const onChange = vi.fn()
    const options: SelectOption[] = [
      { value: 'btc', label: 'BTC/USDT', description: 'Bitcoin perpetual' },
      { value: 'eth', label: 'ETH/USDT', disabled: true },
      { value: 'sol', label: 'SOL/USDT' },
    ]
    render(
      <NofxSelect
        value="btc"
        onChange={onChange}
        options={options}
        aria-label="Trading pair"
      />
    )

    fireEvent.click(screen.getByRole('combobox', { name: 'Trading pair' }))
    const renderedOptions = screen.getAllByRole('option')
    expect(renderedOptions[0]).toHaveTextContent('Bitcoin perpetual')
    expect(renderedOptions[1]).toHaveAttribute('aria-disabled', 'true')

    fireEvent.click(renderedOptions[1])
    expect(onChange).not.toHaveBeenCalled()
    expect(screen.getByRole('listbox')).toBeInTheDocument()
  })

  it('navigates options with ArrowDown/ArrowUp skipping disabled items and selects with Enter while restoring focus', () => {
    const onChange = vi.fn()
    const options: SelectOption[] = [
      { value: 'btc', label: 'BTC/USDT' },
      { value: 'eth', label: 'ETH/USDT', disabled: true },
      { value: 'sol', label: 'SOL/USDT' },
      { value: 'arb', label: 'ARB/USDT' },
    ]
    render(
      <NofxSelect
        value="btc"
        onChange={onChange}
        options={options}
        aria-label="Trading pair"
      />
    )

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    trigger.focus()

    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    const renderedOptions = screen.getAllByRole('option')
    expect(trigger).toHaveAttribute(
      'aria-activedescendant',
      renderedOptions[0].id
    )

    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    expect(trigger).toHaveAttribute(
      'aria-activedescendant',
      renderedOptions[2].id
    )

    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    expect(trigger).toHaveAttribute(
      'aria-activedescendant',
      renderedOptions[3].id
    )

    fireEvent.keyDown(trigger, { key: 'ArrowUp' })
    expect(trigger).toHaveAttribute(
      'aria-activedescendant',
      renderedOptions[2].id
    )

    fireEvent.keyDown(trigger, { key: 'Enter' })
    expect(onChange).toHaveBeenCalledWith('sol')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(trigger).not.toHaveAttribute('aria-activedescendant')
    expect(document.activeElement).toBe(trigger)
  })

  it('supports Space to open and select, plus Home and End jumping over disabled edge options', () => {
    const onChange = vi.fn()
    const options: SelectOption[] = [
      { value: 'first-disabled', label: 'Disabled First', disabled: true },
      { value: 'btc', label: 'BTC/USDT' },
      { value: 'eth', label: 'ETH/USDT' },
      { value: 'last-disabled', label: 'Disabled Last', disabled: true },
    ]
    render(
      <NofxSelect
        value="btc"
        onChange={onChange}
        options={options}
        aria-label="Trading pair"
      />
    )

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    trigger.focus()

    fireEvent.keyDown(trigger, { key: ' ' })
    const renderedOptions = screen.getAllByRole('option')
    expect(trigger).toHaveAttribute(
      'aria-activedescendant',
      renderedOptions[1].id
    )

    fireEvent.keyDown(trigger, { key: 'End' })
    expect(trigger).toHaveAttribute(
      'aria-activedescendant',
      renderedOptions[2].id
    )

    fireEvent.keyDown(trigger, { key: 'Home' })
    expect(trigger).toHaveAttribute(
      'aria-activedescendant',
      renderedOptions[1].id
    )

    fireEvent.keyDown(trigger, { key: 'End' })
    fireEvent.keyDown(trigger, { key: ' ' })
    expect(onChange).toHaveBeenCalledWith('eth')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(document.activeElement).toBe(trigger)
  })

  it('closes on Escape (restoring focus and stopping propagation) and closes on Tab', () => {
    const onChange = vi.fn()
    const parentKeyDown = vi.fn()
    render(
      <div onKeyDown={parentKeyDown}>
        <NofxSelect
          value="btc"
          onChange={onChange}
          options={BASE_OPTIONS}
          aria-label="Trading pair"
        />
      </div>
    )

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    fireEvent.keyDown(trigger, { key: 'ArrowUp' })
    expect(screen.getByRole('listbox')).toBeInTheDocument()

    parentKeyDown.mockClear()
    fireEvent.keyDown(trigger, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(onChange).not.toHaveBeenCalled()
    expect(parentKeyDown).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(trigger)

    fireEvent.click(trigger)
    expect(screen.getByRole('listbox')).toBeInTheDocument()
    fireEvent.keyDown(trigger, { key: 'Tab' })
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(onChange).not.toHaveBeenCalled()
  })

  it('closes on outside mousedown and external scroll, but stays open when scrolling inside the listbox', () => {
    render(
      <div>
        <div data-testid="outside">outside</div>
        <NofxSelect
          value="btc"
          onChange={vi.fn()}
          options={BASE_OPTIONS}
          aria-label="Trading pair"
        />
      </div>
    )

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    fireEvent.click(trigger)
    const listbox = screen.getByRole('listbox')

    fireEvent.scroll(listbox)
    expect(screen.getByRole('listbox')).toBeInTheDocument()

    fireEvent.mouseDown(screen.getByTestId('outside'))
    expect(screen.queryByRole('listbox')).toBeNull()

    fireEvent.click(trigger)
    expect(screen.getByRole('listbox')).toBeInTheDocument()
    fireEvent.scroll(window)
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('flips upward near the viewport bottom, clamps maxHeight, and repositions on resize', () => {
    const originalInnerHeight = window.innerHeight
    const originalInnerWidth = window.innerWidth
    try {
      Object.defineProperty(window, 'innerHeight', {
        value: 200,
        configurable: true,
        writable: true,
      })
      Object.defineProperty(window, 'innerWidth', {
        value: 800,
        configurable: true,
        writable: true,
      })

      render(
        <NofxSelect
          value="btc"
          onChange={vi.fn()}
          options={BASE_OPTIONS}
          aria-label="Trading pair"
        />
      )

      const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
      vi.spyOn(trigger, 'getBoundingClientRect').mockReturnValue({
        top: 150,
        bottom: 186,
        left: 20,
        right: 180,
        width: 160,
        height: 36,
        x: 20,
        y: 150,
        toJSON: () => ({}),
      })

      fireEvent.click(trigger)
      const listbox = screen.getByRole('listbox')
      expect(listbox).toHaveAttribute('data-placement', 'top')
      expect(listbox.style.bottom).toBe('54px')
      expect(listbox.style.top).toBe('')
      expect(Number.parseInt(listbox.style.maxHeight, 10)).toBeLessThanOrEqual(
        138
      )

      Object.defineProperty(window, 'innerHeight', {
        value: 900,
        configurable: true,
        writable: true,
      })
      fireEvent(window, new Event('resize'))

      expect(listbox).toHaveAttribute('data-placement', 'bottom')
      expect(listbox.style.top).toBe('190px')
      expect(listbox.style.bottom).toBe('')
    } finally {
      Object.defineProperty(window, 'innerHeight', {
        value: originalInnerHeight,
        configurable: true,
        writable: true,
      })
      Object.defineProperty(window, 'innerWidth', {
        value: originalInnerWidth,
        configurable: true,
        writable: true,
      })
    }
  })
})
