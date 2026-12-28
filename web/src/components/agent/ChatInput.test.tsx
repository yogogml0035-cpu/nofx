import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { ChatInput, type ChatInputProps } from './ChatInput'
import type { AIModel } from '../../types'

const alpha: AIModel = {
  id: 'alpha',
  name: 'Alpha',
  provider: 'openai',
  enabled: true,
  usable: true,
}
const zeta: AIModel = {
  id: 'zeta',
  name: 'Zeta',
  provider: 'deepseek',
  enabled: true,
  usable: true,
  customModelName: 'zeta-chat',
}
const noKey: AIModel = {
  id: 'no-key',
  name: 'No Key',
  provider: 'qwen',
  enabled: true,
  usable: false,
}

type HarnessProps = Omit<ChatInputProps, 'value' | 'onChange'> & {
  onSend: (text: string) => void
}

function Harness({ onSend, onStop, modelPicker, ...rest }: HarnessProps) {
  const [value, setValue] = useState('')
  return (
    <ChatInput
      language="en"
      loading={false}
      value={value}
      onChange={setValue}
      onSend={onSend}
      onStop={onStop ?? vi.fn()}
      canSend
      modelPicker={{
        models: [alpha, zeta, noKey],
        selectedModelId: 'alpha',
        onSelect: vi.fn(),
        state: 'loaded',
        ...modelPicker,
      }}
      {...rest}
    />
  )
}

function renderInput(props: Partial<HarnessProps> = {}) {
  const onSend = vi.fn()
  render(<Harness onSend={onSend} {...props} />)
  return { onSend }
}

describe('ChatInput composer', () => {
  it('renders header, textarea, model picker and send inside one container; Enter sends and Shift+Enter breaks the line', () => {
    const { onSend } = renderInput({
      header: <div>focus-bar-slot</div>,
      notice: <div>notice-slot</div>,
    })

    const composer = screen.getByTestId('copilot-composer')
    const input = within(composer).getByRole('textbox')
    expect(within(composer).getByText('focus-bar-slot')).toBeInTheDocument()
    expect(within(composer).getByText('notice-slot')).toBeInTheDocument()
    expect(
      within(composer).getByRole('button', { name: 'Send' })
    ).toBeInTheDocument()
    expect(
      within(composer).getByRole('button', { name: 'Alpha' })
    ).toHaveAttribute('aria-haspopup', 'listbox')

    fireEvent.change(input, { target: { value: 'line one' } })
    expect(screen.getByRole('button', { name: 'Send' })).toBeEnabled()
    fireEvent.keyDown(input, { key: 'Enter', shiftKey: true })
    expect(onSend).not.toHaveBeenCalled()
    expect(input).toHaveValue('line one')

    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSend).toHaveBeenCalledWith('line one')
    expect(input).toHaveValue('')
  })

  it('disables the textarea and the send button while locked', () => {
    const { onSend } = renderInput({ locked: true, canSend: false })

    const input = screen.getByRole('textbox')
    expect(input).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled()

    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSend).not.toHaveBeenCalled()
  })

  it('keeps the draft in the textarea when Enter is pressed without a usable model', () => {
    const { onSend } = renderInput({ canSend: false })

    const input = screen.getByRole('textbox')
    expect(input).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled()

    fireEvent.change(input, { target: { value: 'keep me' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(onSend).not.toHaveBeenCalled()
    expect(input).toHaveValue('keep me')
  })

  it('turns the send button into Stop while streaming in the exact same slot and disables the model picker', () => {
    const onStop = vi.fn()
    const { rerender } = render(
      <Harness onSend={vi.fn()} loading={false} onStop={onStop} />
    )

    const composer = screen.getByTestId('copilot-composer')
    const toolbar = within(composer).getByRole('button', {
      name: 'Send',
    }).parentElement!
    const sendBtn = within(toolbar).getByRole('button', { name: 'Send' })
    const sendIndex = Array.from(toolbar.children).indexOf(sendBtn)
    expect(composer).toHaveClass('bg-white')
    expect(within(composer).getByRole('textbox')).toHaveClass('border-0')
    expect(sendBtn).toHaveClass('rounded-full')
    expect(toolbar.children).toHaveLength(2)

    rerender(<Harness onSend={vi.fn()} loading={true} onStop={onStop} />)

    const stopBtn = within(toolbar).getByRole('button', {
      name: 'Stop current response',
    })
    expect(Array.from(toolbar.children).indexOf(stopBtn)).toBe(sendIndex)
    expect(toolbar.children).toHaveLength(2)
    expect(stopBtn).toHaveClass('rounded-full')
    expect(within(toolbar).queryByRole('button', { name: 'Send' })).toBeNull()

    fireEvent.click(stopBtn)
    expect(onStop).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('button', { name: 'Alpha' })).toBeDisabled()
  })

  it('never sends during IME composition (compositionStart, isComposing, or keyCode 229) and supports zh labels', () => {
    const { onSend } = renderInput({ language: 'zh' })
    const input = screen.getByRole('textbox')
    expect(input).toHaveAttribute('placeholder', '跟 NOFXi 聊点什么...  ⌘K')
    expect(screen.getByRole('button', { name: '发送' })).toBeInTheDocument()

    fireEvent.change(input, { target: { value: '分析持仓' } })

    // Case 1: compositionStart / compositionEnd lifecycle
    fireEvent.compositionStart(input)
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSend).not.toHaveBeenCalled()
    expect(input).toHaveValue('分析持仓')
    fireEvent.compositionEnd(input)

    // Case 2: nativeEvent.isComposing without prior compositionStart
    const composingEvent = new KeyboardEvent('keydown', {
      key: 'Enter',
      bubbles: true,
      cancelable: true,
      isComposing: true,
    })
    act(() => {
      input.dispatchEvent(composingEvent)
    })
    expect(onSend).not.toHaveBeenCalled()

    // Case 3: WebKit/Chromium keyCode 229 candidate confirmation after compositionEnd
    fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 })
    expect(onSend).not.toHaveBeenCalled()

    // Plain Enter after composition completes sends once
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSend).toHaveBeenCalledTimes(1)
    expect(onSend).toHaveBeenCalledWith('分析持仓')
  })
})

describe('ChatInput model picker', () => {
  it('opens the listbox upward from the trigger and switches the selection', () => {
    const onSelect = vi.fn()
    renderInput({
      modelPicker: { models: [alpha, zeta], onSelect },
    })

    const trigger = screen.getByRole('button', { name: 'Alpha' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).toHaveAttribute('title', 'Alpha')
    expect(screen.queryByRole('listbox')).toBeNull()

    fireEvent.click(trigger)

    const list = screen.getByRole('listbox')
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(list.className).toContain('max-h-')
    expect(list.className).toContain('overflow-y-auto')
    const options = within(list).getAllByRole('option')
    expect(options.map((option) => option.textContent)).toEqual([
      'Alpha',
      'Zeta · zeta-chat',
    ])
    expect(options[0]).toHaveAttribute('aria-selected', 'true')
    expect(options[0]).toHaveAttribute('title', 'Alpha')
    expect(options[1]).toHaveAttribute('aria-selected', 'false')
    expect(options[1]).toHaveAttribute('title', 'Zeta · zeta-chat')
    expect(options[1].querySelector('span')).toHaveClass('truncate')

    fireEvent.click(options[1])

    expect(onSelect).toHaveBeenCalledWith('zeta')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(document.activeElement).toBe(trigger)
  })

  it('moves with Arrow, Home and End, selects with Enter or Space, and closes on Escape without leaking the keypress', () => {
    const onSelect = vi.fn()
    renderInput({ modelPicker: { models: [alpha, zeta], onSelect } })
    const trigger = screen.getByRole('button', { name: 'Alpha' })

    fireEvent.click(trigger)
    const list = screen.getByRole('listbox')
    const [alphaOption, zetaOption] = within(list).getAllByRole('option')
    expect(document.activeElement).toBe(list)
    expect(list).toHaveAttribute('aria-activedescendant', alphaOption.id)

    fireEvent.keyDown(list, { key: 'ArrowDown' })
    expect(list).toHaveAttribute('aria-activedescendant', zetaOption.id)
    fireEvent.keyDown(list, { key: 'Home' })
    expect(list).toHaveAttribute('aria-activedescendant', alphaOption.id)
    fireEvent.keyDown(list, { key: 'End' })
    expect(list).toHaveAttribute('aria-activedescendant', zetaOption.id)
    fireEvent.keyDown(list, { key: 'ArrowUp' })
    expect(list).toHaveAttribute('aria-activedescendant', alphaOption.id)

    fireEvent.keyDown(list, { key: 'End' })
    fireEvent.keyDown(list, { key: 'Enter' })
    expect(onSelect).toHaveBeenLastCalledWith('zeta')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(document.activeElement).toBe(trigger)

    fireEvent.click(trigger)
    fireEvent.keyDown(screen.getByRole('listbox'), { key: 'ArrowDown' })
    fireEvent.keyDown(screen.getByRole('listbox'), { key: ' ' })
    expect(onSelect).toHaveBeenLastCalledWith('zeta')
    expect(screen.queryByRole('listbox')).toBeNull()

    fireEvent.click(trigger)
    const leaked = vi.fn()
    window.addEventListener('keydown', leaked)
    const escape = new KeyboardEvent('keydown', {
      key: 'Escape',
      bubbles: true,
      cancelable: true,
    })
    act(() => {
      screen.getByRole('listbox').dispatchEvent(escape)
    })

    expect(escape.defaultPrevented).toBe(true)
    expect(leaked).not.toHaveBeenCalled()
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(document.activeElement).toBe(trigger)
    expect(onSelect).toHaveBeenCalledTimes(2)
  })

  it('closes the list when the pointer goes elsewhere', () => {
    renderInput()
    fireEvent.click(screen.getByRole('button', { name: 'Alpha' }))
    expect(screen.getByRole('listbox')).toBeInTheDocument()

    fireEvent.mouseDown(document.body)

    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('names the trigger after the picker state when no usable model is selected', () => {
    const { rerender } = render(
      <Harness
        onSend={vi.fn()}
        canSend={false}
        modelPicker={{
          models: [],
          selectedModelId: undefined,
          onSelect: vi.fn(),
          state: 'loaded',
        }}
      />
    )

    const locked = screen.getByRole('button', {
      name: 'No usable model configured',
    })
    expect(locked).toBeDisabled()
    expect(locked).toHaveAttribute('title', 'No usable model configured')

    rerender(
      <Harness
        onSend={vi.fn()}
        canSend={false}
        modelPicker={{
          models: [],
          selectedModelId: undefined,
          onSelect: vi.fn(),
          state: 'loading',
        }}
      />
    )
    expect(
      screen.getByRole('button', { name: 'Loading models...' })
    ).toBeDisabled()

    rerender(
      <Harness
        onSend={vi.fn()}
        canSend={false}
        modelPicker={{
          models: [],
          selectedModelId: undefined,
          onSelect: vi.fn(),
          state: 'error',
        }}
      />
    )
    expect(
      screen.getByRole('button', { name: "Couldn't load models" })
    ).toBeDisabled()
  })
})
