import { useState } from 'react'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { ChatInput, type ChatInputProps } from './ChatInput'
import type { AIModel } from '../../types'

beforeAll(() => {
  if (!window.ResizeObserver) {
    class ResizeObserverStub {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    window.ResizeObserver =
      ResizeObserverStub as unknown as typeof window.ResizeObserver
    globalThis.ResizeObserver = window.ResizeObserver
  }
})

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

type HarnessProps = Omit<
  Partial<ChatInputProps>,
  'value' | 'onChange' | 'modelPicker'
> & {
  onSend: (text: string) => void
  modelPicker?: Partial<ChatInputProps['modelPicker']>
}

function Harness({
  onSend,
  onStop,
  modelPicker,
  language,
  loading,
  locked,
  canSend,
  header,
  notice,
}: HarnessProps) {
  const [value, setValue] = useState('')
  return (
    <ChatInput
      language={language ?? 'en'}
      loading={loading ?? false}
      value={value}
      onChange={setValue}
      onSend={onSend}
      onStop={onStop ?? vi.fn()}
      locked={locked}
      canSend={canSend ?? true}
      header={header}
      notice={notice}
      modelPicker={{
        models: [alpha, zeta, noKey],
        selectedModelId: 'alpha',
        onSelect: vi.fn(),
        state: 'loaded',
        ...modelPicker,
      }}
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
  it('opens the listbox in a portalled upward Popover outside composer overflow with full non-truncated names and switches selection', async () => {
    const onSelect = vi.fn()
    renderInput({
      modelPicker: { models: [alpha, zeta], onSelect },
    })

    const composer = screen.getByTestId('copilot-composer')
    const trigger = screen.getByRole('button', { name: 'Alpha' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).toHaveAttribute('title', 'Alpha · openai')
    expect(screen.queryByRole('listbox')).toBeNull()

    fireEvent.click(trigger)

    const list = await screen.findByRole('listbox')
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(list.className).toContain('max-h-')
    expect(list.className).toContain('overflow-y-auto')
    expect(composer.contains(list)).toBe(false)
    expect(document.body.contains(list)).toBe(true)
    const popperWrapper = list.closest('[data-side]')
    expect(popperWrapper).not.toBeNull()
    expect(popperWrapper?.getAttribute('data-side')).toBe('top')
    const popoverDialog = list.closest('[role="dialog"]') as HTMLElement | null
    expect(popoverDialog).not.toBeNull()
    expect(popoverDialog?.className).toContain('z-[60]')
    expect(popoverDialog?.className).toContain('max-w-[calc(100vw-16px)]')
    expect(popoverDialog).toHaveClass('border-border')

    const options = within(list).getAllByRole('option')
    expect(options[0]).toHaveTextContent('Alpha')
    expect(options[0]).toHaveTextContent('openai')
    expect(options[0]).toHaveAttribute('aria-selected', 'true')
    expect(options[0]).toHaveAttribute('title', 'Alpha · openai')
    expect(options[1]).toHaveTextContent('Zeta')
    expect(options[1]).toHaveTextContent('zeta-chat')
    expect(options[1]).toHaveAttribute('aria-selected', 'false')
    expect(options[1]).toHaveAttribute('title', 'Zeta · zeta-chat')
    for (const span of options[1].querySelectorAll('span')) {
      expect(span).not.toHaveClass('truncate')
    }

    fireEvent.click(options[1])

    expect(onSelect).toHaveBeenCalledWith('zeta')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() =>
      expect(trigger).toHaveAttribute('aria-expanded', 'false')
    )
    await waitFor(() => expect(document.activeElement).toBe(trigger))
  })

  it('keeps long-prefix and duplicate-named models distinguishable in the collapsed trigger and shows full names when expanded', () => {
    const longPrefix =
      'DeepSeek Production Cluster East US Primary Configuration For Trading Desk'
    const modelA: AIModel = {
      id: 'ds-chat-1',
      name: longPrefix,
      provider: 'deepseek',
      enabled: true,
      usable: true,
      customModelName: 'deepseek-chat',
    }
    const modelB: AIModel = {
      id: 'ds-reasoner-2',
      name: longPrefix,
      provider: 'deepseek',
      enabled: true,
      usable: true,
      customModelName: 'deepseek-reasoner',
    }
    const dupA: AIModel = {
      id: 'cfg-alpha-1',
      name: 'Relay Config',
      provider: 'openai',
      enabled: true,
      usable: true,
    }
    const dupB: AIModel = {
      id: 'cfg-beta-2',
      name: 'Relay Config',
      provider: 'openai',
      enabled: true,
      usable: true,
    }

    const { rerender } = render(
      <Harness
        onSend={vi.fn()}
        modelPicker={{
          models: [modelA, modelB, dupA, dupB],
          selectedModelId: modelA.id,
          onSelect: vi.fn(),
          state: 'loaded',
        }}
      />
    )

    const triggerA = screen.getByRole('button', {
      name: new RegExp(modelA.customModelName!),
    })
    const suffixA = within(triggerA).getByText('deepseek-chat')
    expect(suffixA.className).toContain('shrink-0')
    expect(triggerA).toHaveAttribute(
      'title',
      `${longPrefix} · deepseek-chat`
    )

    fireEvent.click(triggerA)
    const options = within(screen.getByRole('listbox')).getAllByRole('option')
    expect(options[0]).toHaveTextContent(longPrefix)
    expect(options[0]).toHaveTextContent('deepseek-chat')
    expect(options[1]).toHaveTextContent(longPrefix)
    expect(options[1]).toHaveTextContent('deepseek-reasoner')
    expect(options[2]).toHaveTextContent('Relay Config')
    expect(options[2]).toHaveTextContent('cfg-alpha-1')
    expect(options[3]).toHaveTextContent('Relay Config')
    expect(options[3]).toHaveTextContent('cfg-beta-2')

    rerender(
      <Harness
        onSend={vi.fn()}
        modelPicker={{
          models: [modelA, modelB, dupA, dupB],
          selectedModelId: dupA.id,
          onSelect: vi.fn(),
          state: 'loaded',
        }}
      />
    )
    expect(screen.getByRole('button', { name: /cfg-alpha-1/ })).toBeInTheDocument()
  })

  it('bounds duplicate long UUID-prefixed and shared-prefix ids in the collapsed trigger while keeping full ids in the title and listbox', () => {
    const uuidA: AIModel = {
      id: '18ecf10d-6387-4100-81c7-d920ec130cb3_deepseek',
      name: 'Shared Relay',
      provider: 'openai',
      enabled: true,
      usable: true,
      customModelName: 'gpt-4.1-mini-2026',
    }
    const uuidB: AIModel = {
      id: '99ab3210-1234-4567-89ab-cdef01234567_deepseek',
      name: 'Shared Relay',
      provider: 'openai',
      enabled: true,
      usable: true,
      customModelName: 'gpt-4.1-mini-2026',
    }
    const sharedA: AIModel = {
      id: 'tenant-acme-prod-cluster-east-1-key-a',
      name: 'Cluster Relay',
      provider: 'openai',
      enabled: true,
      usable: true,
      customModelName: 'gpt-4o',
    }
    const sharedB: AIModel = {
      id: 'tenant-acme-prod-cluster-east-1-key-b',
      name: 'Cluster Relay',
      provider: 'openai',
      enabled: true,
      usable: true,
      customModelName: 'gpt-4o',
    }

    const models = [uuidA, uuidB, sharedA, sharedB]
    const renderSelected = (selectedModelId: string, rerender?: (ui: JSX.Element) => void) => {
      const ui = (
        <Harness
          onSend={vi.fn()}
          modelPicker={{
            models,
            selectedModelId,
            onSelect: vi.fn(),
            state: 'loaded',
          }}
        />
      )
      return rerender ? rerender(ui) : render(ui)
    }

    const { rerender } = renderSelected(uuidA.id)!
    const getTrigger = () => screen.getByRole('button', { name: /Shared Relay|Cluster Relay/ })

    const triggerUuidA = getTrigger()
    const uuidAText = triggerUuidA.textContent ?? ''
    expect(triggerUuidA).toHaveClass('min-w-0', 'max-w-full', 'overflow-hidden')
    expect(triggerUuidA).toHaveAttribute(
      'title',
      `Shared Relay · gpt-4.1-mini-2026 · ${uuidA.id}`
    )
    expect(uuidAText).toContain('Shared Relay')
    expect(uuidAText).toContain('18ecf10d')
    expect(uuidAText).not.toContain(uuidA.id)

    fireEvent.click(triggerUuidA)
    const options = within(screen.getByRole('listbox')).getAllByRole('option')
    expect(options[0]).toHaveTextContent(uuidA.id)
    expect(options[1]).toHaveTextContent(uuidB.id)
    fireEvent.keyDown(screen.getByRole('listbox'), { key: 'Escape' })

    renderSelected(uuidB.id, rerender)
    const uuidBText = getTrigger().textContent ?? ''
    expect(uuidBText).toContain('99ab3210')
    expect(uuidBText).not.toContain(uuidB.id)
    expect(uuidBText).not.toBe(uuidAText)

    renderSelected(sharedA.id, rerender)
    const sharedAText = getTrigger().textContent ?? ''
    expect(sharedAText).not.toContain(sharedA.id)
    expect(sharedAText).toContain('key-a')

    renderSelected(sharedB.id, rerender)
    const sharedBText = getTrigger().textContent ?? ''
    expect(sharedBText).not.toContain(sharedB.id)
    expect(sharedBText).toContain('key-b')
    expect(sharedBText).not.toBe(sharedAText)
  })

  it('moves with Arrow, Home and End, selects with Enter or Space, and closes on Escape without leaking the keypress', async () => {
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
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(document.activeElement).toBe(trigger)

    fireEvent.click(trigger)
    const secondList = await screen.findByRole('listbox')
    fireEvent.keyDown(secondList, { key: 'ArrowDown' })
    fireEvent.keyDown(secondList, { key: ' ' })
    expect(onSelect).toHaveBeenLastCalledWith('zeta')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())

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
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(trigger))
    expect(onSelect).toHaveBeenCalledTimes(2)
  })

  it('closes the list when the pointer goes elsewhere', async () => {
    renderInput()
    fireEvent.click(screen.getByRole('button', { name: 'Alpha' }))
    expect(await screen.findByRole('listbox')).toBeInTheDocument()

    fireEvent.pointerDown(document.body)

    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
  })

  it('omits bottom generic disclaimer, uses semantic primary send button and aria-hidden icons', () => {
    renderInput()
    expect(
      screen.queryByText(/NOFXi may make mistakes/i)
    ).toBeNull()

    const sendBtn = screen.getByRole('button', { name: 'Send' })
    expect(sendBtn.className).toContain('bg-muted')
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'hello' },
    })
    expect(sendBtn.className).toContain('bg-primary')
    expect(sendBtn.className).toContain('text-primary-foreground')
    expect(sendBtn.querySelector('svg')?.getAttribute('aria-hidden')).toBe(
      'true'
    )

    const trigger = screen.getByRole('button', { name: 'Alpha' })
    expect(trigger.querySelector('svg')?.getAttribute('aria-hidden')).toBe(
      'true'
    )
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
