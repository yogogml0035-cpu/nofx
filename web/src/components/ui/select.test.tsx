import './test-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState } from 'react'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Combobox,
  type SelectOption,
} from './select'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
  DialogTrigger,
} from './dialog'

afterEach(cleanup)

const PAIR_OPTIONS: SelectOption[] = [
  { value: 'btc', label: 'Bitcoin (BTC)', description: 'BTC perpetual' },
  { value: 'eth', label: 'Ethereum (ETH)', disabled: true },
  { value: 'sol', label: 'Solana (SOL)' },
  { value: 'arb', label: 'Arbitrum (ARB)' },
]

function PlainPairSelect({
  onValueChange = vi.fn(),
  disabled,
}: {
  onValueChange?: (value: string) => void
  disabled?: boolean
}) {
  const [value, setValue] = useState('btc')
  return (
    <Select
      value={value}
      onValueChange={(next) => {
        setValue(next)
        onValueChange(next)
      }}
      disabled={disabled}
    >
      <SelectTrigger
        aria-label="Trading pair"
        data-testid="pair-trigger"
        className="w-56"
      >
        <SelectValue placeholder="Choose a pair" />
      </SelectTrigger>
      <SelectContent>
        {PAIR_OPTIONS.map((opt) => (
          <SelectItem key={opt.value} value={opt.value} disabled={opt.disabled}>
            {opt.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

describe('Select (shadcn compound)', () => {
  it('renders an ARIA combobox button trigger, opens a listbox, shows selected label, and selects on click', async () => {
    const onValueChange = vi.fn()
    render(<PlainPairSelect onValueChange={onValueChange} />)

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    expect(trigger.tagName).toBe('BUTTON')
    expect(trigger).toHaveAttribute('data-testid', 'pair-trigger')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).toHaveTextContent('Bitcoin (BTC)')
    expect(screen.queryByRole('listbox')).toBeNull()

    fireEvent.click(trigger)
    const listbox = await screen.findByRole('listbox')
    await waitFor(() =>
      expect(trigger).toHaveAttribute('aria-expanded', 'true')
    )
    const options = within(listbox).getAllByRole('option')
    expect(options).toHaveLength(4)
    expect(options[0]).toHaveAttribute('aria-selected', 'true')
    expect(options[1]).toHaveAttribute('aria-selected', 'false')
    expect(options[2]).toHaveAttribute('aria-selected', 'false')
    expect(options[1]).toHaveAttribute('data-disabled')

    fireEvent.click(options[2])
    expect(onValueChange).toHaveBeenCalledWith('sol')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(trigger).toHaveTextContent('Solana (SOL)')
  })

  it('shows placeholder when value is empty and blocks opening when disabled', () => {
    const { rerender } = render(
      <Select value="" onValueChange={vi.fn()}>
        <SelectTrigger aria-label="Trading pair">
          <SelectValue placeholder="Choose a pair" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="btc">Bitcoin (BTC)</SelectItem>
        </SelectContent>
      </Select>
    )

    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    expect(trigger).toHaveTextContent('Choose a pair')

    rerender(
      <Select value="" onValueChange={vi.fn()} disabled>
        <SelectTrigger aria-label="Trading pair">
          <SelectValue placeholder="Choose a pair" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="btc">Bitcoin (BTC)</SelectItem>
        </SelectContent>
      </Select>
    )
    expect(trigger).toBeDisabled()
    expect(trigger).toHaveAttribute('data-disabled')
    fireEvent.click(trigger)
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('supports ArrowDown/ArrowUp skipping disabled items and Enter selection with focus return', async () => {
    const onValueChange = vi.fn()
    render(<PlainPairSelect onValueChange={onValueChange} />)
    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })
    trigger.focus()

    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    const listbox = await screen.findByRole('listbox')
    await waitFor(() =>
      expect(listbox.contains(document.activeElement)).toBe(true)
    )

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' })
    await waitFor(() =>
      expect(screen.getByRole('option', { name: 'Solana (SOL)' })).toHaveFocus()
    )

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' })
    await waitFor(() =>
      expect(
        screen.getByRole('option', { name: 'Arbitrum (ARB)' })
      ).toHaveFocus()
    )

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowUp' })
    await waitFor(() =>
      expect(screen.getByRole('option', { name: 'Solana (SOL)' })).toHaveFocus()
    )

    fireEvent.keyDown(document.activeElement!, { key: 'Enter' })
    expect(onValueChange).toHaveBeenCalledWith('sol')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('closes on Escape, restores focus to trigger, and does not change value', async () => {
    const onValueChange = vi.fn()
    render(<PlainPairSelect onValueChange={onValueChange} />)
    const trigger = screen.getByRole('combobox', { name: 'Trading pair' })

    fireEvent.click(trigger)
    await screen.findByRole('listbox')
    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })

    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(onValueChange).not.toHaveBeenCalled()
    expect(trigger).toHaveTextContent('Bitcoin (BTC)')
  })
})

describe('Combobox (searchable shadcn pattern)', () => {
  function ControlledCombobox({
    onValueChange = vi.fn(),
    disabled,
    initialValue = 'btc',
  }: {
    onValueChange?: (value: string) => void
    disabled?: boolean
    initialValue?: string
  }) {
    const [value, setValue] = useState(initialValue)
    return (
      <Combobox
        value={value}
        onValueChange={(next) => {
          setValue(next)
          onValueChange(next)
        }}
        options={PAIR_OPTIONS}
        disabled={disabled}
        placeholder="Choose asset"
        searchPlaceholder="Search assets"
        emptyText="No matching assets"
        aria-label="Asset"
        data-testid="asset-combobox"
      />
    )
  }

  it('opens a combobox with an accessible search input and selects an option by click with focus returned to trigger', async () => {
    const onValueChange = vi.fn()
    render(<ControlledCombobox onValueChange={onValueChange} />)

    const trigger = screen.getByTestId('asset-combobox')
    expect(trigger.tagName).toBe('BUTTON')
    expect(trigger).toHaveAttribute('data-testid', 'asset-combobox')
    expect(trigger).toHaveTextContent('Bitcoin (BTC)')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).not.toHaveAttribute('role', 'combobox')
    expect(trigger).not.toHaveAttribute('aria-activedescendant')
    expect(trigger).toHaveAttribute('aria-haspopup', 'listbox')

    fireEvent.click(trigger)
    const listbox = await screen.findByRole('listbox')
    const input = screen.getByLabelText('Search assets')
    await waitFor(() => expect(input).toHaveFocus())

    expect(input).toHaveAttribute('role', 'combobox')
    expect(input.tagName).toBe('INPUT')
    expect(input).toHaveAttribute('aria-expanded', 'true')
    expect(input).toHaveAttribute('aria-controls', listbox.id)
    expect(input).toHaveAttribute('aria-autocomplete', 'list')
    expect(document.getElementById(input.getAttribute('aria-controls')!)).toBe(
      listbox
    )
    expect(listbox.id).toBeTruthy()
    expect(screen.getAllByRole('combobox')).toHaveLength(1)
    expect(screen.getByRole('combobox')).toBe(input)
    expect(document.activeElement).toBe(input)
    expect(screen.getByRole('button', { name: 'Asset' })).toBe(trigger)

    const disabledOption = screen.getByRole('option', {
      name: /Ethereum \(ETH\)/,
    })
    expect(disabledOption.id).toBeTruthy()
    expect(disabledOption).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(disabledOption)
    expect(onValueChange).not.toHaveBeenCalled()
    expect(screen.getByRole('listbox')).toBe(listbox)

    fireEvent.click(screen.getByRole('option', { name: /Solana \(SOL\)/ }))
    expect(onValueChange).toHaveBeenCalledWith('sol')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(trigger).toHaveTextContent('Solana (SOL)')
  })

  it('filters options by typed query case-insensitively and shows empty state for non-matching query', async () => {
    const onValueChange = vi.fn()
    render(<ControlledCombobox onValueChange={onValueChange} />)
    fireEvent.click(screen.getByTestId('asset-combobox'))

    const input = screen.getByLabelText('Search assets')
    await screen.findAllByRole('option')
    expect(screen.getAllByRole('option')).toHaveLength(4)
    expect(input).toHaveAttribute('role', 'combobox')

    fireEvent.change(input, { target: { value: 'sol' } })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(1))
    expect(screen.getByRole('option')).toHaveTextContent('Solana (SOL)')
    expect(screen.getByRole('option')).toHaveAttribute('aria-selected', 'false')
    expect(screen.queryByText('No matching assets')).toBeNull()

    fireEvent.change(input, { target: { value: 'ZZZ-NONE' } })
    await waitFor(() => expect(screen.queryAllByRole('option')).toHaveLength(0))
    expect(screen.getByText('No matching assets')).toBeInTheDocument()
    expect(input.getAttribute('aria-activedescendant')).toBeNull()

    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onValueChange).not.toHaveBeenCalled()
    expect(screen.getByRole('listbox')).toBeInTheDocument()
  })

  it('moves highlight with ArrowDown/ArrowUp skipping disabled options and tracks input aria-activedescendant to the exact active option id', async () => {
    const onValueChange = vi.fn()
    render(<ControlledCombobox onValueChange={onValueChange} />)
    const trigger = screen.getByTestId('asset-combobox')
    fireEvent.click(trigger)

    const input = screen.getByLabelText('Search assets')
    await screen.findAllByRole('option')
    await waitFor(() => expect(input).toHaveFocus())

    expect(input.getAttribute('aria-activedescendant')).toBeNull()
    const btcOption = screen.getByRole('option', { name: /Bitcoin \(BTC\)/ })
    const solOption = screen.getByRole('option', { name: /Solana \(SOL\)/ })

    fireEvent.keyDown(input, { key: 'ArrowDown' })
    const firstActiveId = input.getAttribute('aria-activedescendant')
    expect(firstActiveId).toBe(btcOption.id)
    expect(btcOption.id).not.toBe('')
    expect(document.getElementById(btcOption.id)).toBe(btcOption)
    expect(btcOption).toHaveAttribute('role', 'option')

    fireEvent.keyDown(input, { key: 'ArrowDown' })
    const secondActiveId = input.getAttribute('aria-activedescendant')
    expect(secondActiveId).toBe(solOption.id)
    expect(secondActiveId).not.toBe(firstActiveId)
    expect(document.getElementById(solOption.id)).toBe(solOption)

    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(input.getAttribute('aria-activedescendant')).toBe(btcOption.id)
    expect(input.getAttribute('aria-activedescendant')).not.toBe(solOption.id)
    expect(trigger).not.toHaveAttribute('role', 'combobox')
    expect(trigger).not.toHaveAttribute('aria-activedescendant')
    expect(input).toHaveAttribute('role', 'combobox')

    fireEvent.change(input, { target: { value: 'arbitrum' } })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(1))
    expect(input.getAttribute('aria-activedescendant')).toBeNull()
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(onValueChange).toHaveBeenCalledWith('arb')
    expect(onValueChange).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(trigger).toHaveTextContent('Arbitrum (ARB)')
  })

  it('closes on Escape without closing a parent Dialog and returns focus to Combobox trigger', async () => {
    render(
      <Dialog>
        <DialogTrigger>Open settings</DialogTrigger>
        <DialogContent>
          <DialogTitle>Strategy settings</DialogTitle>
          <DialogDescription>Pick an asset</DialogDescription>
          <ControlledCombobox initialValue="" />
        </DialogContent>
      </Dialog>
    )

    const dialogTrigger = screen.getByRole('button', { name: 'Open settings' })
    fireEvent.click(dialogTrigger)
    await screen.findByRole('dialog', { name: 'Strategy settings' })

    const comboTrigger = screen.getByTestId('asset-combobox')
    expect(comboTrigger).toHaveTextContent('Choose asset')
    fireEvent.click(comboTrigger)

    const input = screen.getByLabelText('Search assets')
    await screen.findAllByRole('option')
    expect(input).toHaveAttribute('role', 'combobox')
    await waitFor(() => expect(document.activeElement).toBe(input))
    fireEvent.change(input, { target: { value: 'sol' } })

    fireEvent.keyDown(input, { key: 'Escape', code: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(
      screen.getByRole('dialog', { name: 'Strategy settings' })
    ).toBeInTheDocument()
    await waitFor(() => expect(comboTrigger).toHaveFocus())
    expect(document.activeElement).not.toBe(document.body)

    fireEvent.keyDown(comboTrigger, { key: 'ArrowDown' })
    await screen.findByRole('listbox')
    const searchAgain = screen.getByLabelText('Search assets')
    await waitFor(() => expect(searchAgain).toHaveFocus())
    expect(searchAgain).toHaveAttribute('role', 'combobox')
    fireEvent.keyDown(searchAgain, { key: 'ArrowDown' })
    expect(searchAgain.getAttribute('aria-activedescendant')).toBe(
      screen.getByRole('option', { name: /Bitcoin \(BTC\)/ }).id
    )
    fireEvent.keyDown(searchAgain, { key: 'Enter' })
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(
      screen.getByRole('dialog', { name: 'Strategy settings' })
    ).toBeInTheDocument()
    await waitFor(() => expect(comboTrigger).toHaveFocus())

    fireEvent.keyDown(document.activeElement!, {
      key: 'Escape',
      code: 'Escape',
    })
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await waitFor(() => expect(dialogTrigger).toHaveFocus())
  })

  it('also keeps parent Dialog open when plain Select closes on Escape and returns focus to Select trigger', async () => {
    render(
      <Dialog>
        <DialogTrigger>Open pair dialog</DialogTrigger>
        <DialogContent>
          <DialogTitle>Pair dialog</DialogTitle>
          <DialogDescription>Choose trading pair</DialogDescription>
          <PlainPairSelect />
        </DialogContent>
      </Dialog>
    )

    const dialogTrigger = screen.getByRole('button', {
      name: 'Open pair dialog',
    })
    fireEvent.click(dialogTrigger)
    await screen.findByRole('dialog', { name: 'Pair dialog' })

    const selectTrigger = screen.getByRole('combobox', { name: 'Trading pair' })
    fireEvent.click(selectTrigger)
    await screen.findByRole('listbox')

    fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(
      screen.getByRole('dialog', { name: 'Pair dialog' })
    ).toBeInTheDocument()
    await waitFor(() => expect(selectTrigger).toHaveFocus())
  })

  it('blocks opening when disabled', () => {
    render(<ControlledCombobox disabled />)
    const trigger = screen.getByTestId('asset-combobox')
    expect(trigger).toBeDisabled()
    fireEvent.click(trigger)
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('ignores IME composition Enter without selecting or closing and selects on normal Enter', async () => {
    const onValueChange = vi.fn()
    render(<ControlledCombobox onValueChange={onValueChange} />)
    const trigger = screen.getByTestId('asset-combobox')
    fireEvent.click(trigger)
    const input = screen.getByLabelText('Search assets')
    await screen.findAllByRole('option')
    fireEvent.change(input, { target: { value: 'sol' } })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(1))

    fireEvent.keyDown(input, { key: 'Enter', isComposing: true, keyCode: 229 })
    expect(onValueChange).not.toHaveBeenCalled()
    expect(screen.getByRole('listbox')).toBeInTheDocument()
    expect(trigger).toHaveTextContent('Bitcoin (BTC)')

    fireEvent.keyDown(input, { key: 'Enter', isComposing: false, keyCode: 229 })
    expect(onValueChange).not.toHaveBeenCalled()
    expect(screen.getByRole('listbox')).toBeInTheDocument()

    fireEvent.keyDown(input, { key: 'Enter', isComposing: false, keyCode: 13 })
    expect(onValueChange).toHaveBeenCalledTimes(1)
    expect(onValueChange).toHaveBeenCalledWith('sol')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(trigger).toHaveTextContent('Solana (SOL)')
  })
})
