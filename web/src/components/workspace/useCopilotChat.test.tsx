import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { AgentApiError } from '../../lib/api/agent'
import { useAgentChatStore } from '../../stores/agentChatStore'
import type { AIModel, AskNofxiPayload } from '../../types'
import { useCopilotChat } from './useCopilotChat'

const h = vi.hoisted(() => ({
  user: { id: 'u-1', email: 'trader@example.com' } as
    | { id: string; email: string }
    | { id: undefined; email: undefined },
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({
    user: h.user,
    token: 'jwt-token',
    isLoading: false,
    logout: vi.fn(),
  }),
}))

vi.mock('../../lib/api', () => ({
  api: {
    streamAgentChat: vi.fn(),
    confirmAgentProposal: vi.fn(),
    cancelAgentProposal: vi.fn(),
    clearAgentSession: vi.fn(),
  },
}))

import { api } from '../../lib/api'

function model(id: string, name: string, usable?: boolean): AIModel {
  return { id, name, provider: 'openai', enabled: true, usable }
}

const alpha = model('alpha', 'Alpha', true)
const zeta = model('zeta', 'Zeta', true)

const focus = { view_mode: 'trader' as const, trader_id: 'tr-alpha' }

function renderChat(
  overrides: Partial<Parameters<typeof useCopilotChat>[0]> = {}
) {
  return renderHook(
    (props: Partial<Parameters<typeof useCopilotChat>[0]>) =>
      useCopilotChat({
        focusContext: focus,
        pendingAsk: null,
        onConsumePendingAsk: vi.fn(),
        onRefreshScopes: vi.fn(),
        language: 'en',
        models: [alpha, zeta],
        modelsState: 'loaded',
        ...props,
      }),
    { initialProps: overrides }
  )
}

beforeEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  h.user = { id: 'u-1', email: 'trader@example.com' }
  useAgentChatStore.setState({
    activeUserId: undefined,
    messages: [],
    draftText: '',
    loading: false,
    hydrated: false,
  })
  vi.mocked(api.streamAgentChat).mockReset()
  vi.mocked(api.streamAgentChat).mockImplementation(async ({ onEvent }) => {
    onEvent({ type: 'delta', text: 'ok' })
    onEvent({ type: 'done', text: 'ok' })
  })
  vi.mocked(api.clearAgentSession).mockReset()
  vi.mocked(api.clearAgentSession).mockResolvedValue(undefined)
})

describe('useCopilotChat model selection', () => {
  it('lists only usable === true models in name-then-id order and treats a missing usable flag as unusable', () => {
    const { result } = renderChat({
      models: [
        zeta,
        alpha,
        model('same-b', 'Same', true),
        model('no-flag', 'No Flag'),
        model('off', 'Off', false),
        model('same-a', 'Same', true),
      ],
    })

    expect(result.current.usableModels.map((m) => m.id)).toEqual([
      'alpha',
      'same-a',
      'same-b',
      'zeta',
    ])
    expect(result.current.selectedModelId).toBe('alpha')
    expect(result.current.locked).toBe(false)
    expect(result.current.showModelGuide).toBe(false)
  })

  it('restores the remembered model per user, persists a new choice, and writes nothing for an unknown user', () => {
    localStorage.setItem('nofxi:selectedModel:u-1', 'zeta')
    const { result } = renderChat()

    expect(result.current.selectedModelId).toBe('zeta')

    act(() => result.current.selectModel('alpha'))
    expect(result.current.selectedModelId).toBe('alpha')
    expect(localStorage.getItem('nofxi:selectedModel:u-1')).toBe('alpha')

    localStorage.clear()
    h.user = { id: undefined, email: undefined }
    const { result: guest } = renderChat()

    act(() => guest.current.selectModel('zeta'))
    expect(guest.current.selectedModelId).toBe('zeta')
    expect(
      Object.keys(localStorage).filter((key) =>
        key.startsWith('nofxi:selectedModel:')
      )
    ).toEqual([])
  })

  it('falls back to the first usable model in stable order when the remembered model is gone, regardless of array order', () => {
    localStorage.setItem('nofxi:selectedModel:u-1', 'retired')
    const { result, rerender } = renderChat({ models: [zeta, alpha] })

    expect(result.current.selectedModelId).toBe('alpha')

    rerender({ models: [alpha, zeta] })
    expect(result.current.selectedModelId).toBe('alpha')

    rerender({ models: [model('no-flag', 'AAA'), zeta] })
    expect(result.current.selectedModelId).toBe('zeta')
  })

  it('resets the selection when the user changes', () => {
    localStorage.setItem('nofxi:selectedModel:u-1', 'zeta')
    const { result, rerender } = renderChat()
    expect(result.current.selectedModelId).toBe('zeta')

    h.user = { id: 'u-2', email: 'other@example.com' }
    rerender({})

    expect(result.current.selectedModelId).toBe('alpha')
    expect(localStorage.getItem('nofxi:selectedModel:u-1')).toBe('zeta')
    expect(localStorage.getItem('nofxi:selectedModel:u-2')).toBeNull()
  })

  it('locks only when the list is loaded with zero usable models', () => {
    const { result, rerender } = renderChat({
      models: [],
      modelsState: 'loading',
    })
    expect(result.current.locked).toBe(false)
    expect(result.current.showModelGuide).toBe(false)

    rerender({ models: [], modelsState: 'error' })
    expect(result.current.locked).toBe(false)
    expect(result.current.showModelGuide).toBe(true)

    rerender({ models: [], modelsState: 'loaded' })
    expect(result.current.locked).toBe(true)
    expect(result.current.showModelGuide).toBe(true)
  })
})

describe('useCopilotChat send gate', () => {
  it('refuses a non-/clear message without a usable model, surfaces the guide, and still lets /clear through', async () => {
    const { result } = renderChat({ models: [], modelsState: 'loaded' })

    await act(async () => {
      await result.current.sendMessage('hello')
    })

    expect(api.streamAgentChat).not.toHaveBeenCalled()
    expect(useAgentChatStore.getState().messages).toEqual([])
    expect(result.current.showModelGuide).toBe(true)

    await act(async () => {
      await result.current.sendMessage('/clear')
    })

    expect(api.streamAgentChat).toHaveBeenCalledTimes(1)
    expect(api.streamAgentChat).toHaveBeenCalledWith(
      expect.objectContaining({ message: '/clear', modelId: undefined })
    )
  })

  it('reads the selected model at call time so a stale sendMessage reference cannot send the previous model', async () => {
    const { result, rerender } = renderChat()

    act(() => result.current.selectModel('zeta'))
    rerender({})
    const sendBeforeSwitch = result.current.sendMessage

    act(() => result.current.selectModel('alpha'))
    rerender({})

    await act(async () => {
      await sendBeforeSwitch('after the switch')
    })

    expect(api.streamAgentChat).toHaveBeenCalledWith(
      expect.objectContaining({ modelId: 'alpha' })
    )
  })

  it('keeps the thread and focus context when the model is switched between turns', async () => {
    const { result, rerender } = renderChat()

    await act(async () => {
      await result.current.sendMessage('first')
    })
    expect(api.streamAgentChat).toHaveBeenLastCalledWith(
      expect.objectContaining({
        modelId: 'alpha',
        workspaceContext: focus,
      })
    )

    act(() => result.current.selectModel('zeta'))
    rerender({})
    await act(async () => {
      await result.current.sendMessage('second')
    })

    expect(api.streamAgentChat).toHaveBeenLastCalledWith(
      expect.objectContaining({
        modelId: 'zeta',
        workspaceContext: focus,
      })
    )
    expect(
      useAgentChatStore
        .getState()
        .messages.filter((m) => m.role === 'user')
        .map((m) => m.text)
    ).toEqual(['first', 'second'])
  })

  it('only prefills and focuses an autoSend pendingAsk while no model is usable', async () => {
    const onFocusInput = vi.fn()
    const ask: AskNofxiPayload = { prompt: 'Why no entries?', autoSend: true }
    const { result, rerender } = renderChat({
      models: [],
      modelsState: 'loaded',
      pendingAsk: ask,
      onFocusInput,
    })

    await waitFor(() =>
      expect(result.current.draftText).toBe('Why no entries?')
    )
    expect(api.streamAgentChat).not.toHaveBeenCalled()
    await waitFor(() => expect(onFocusInput).toHaveBeenCalled())

    rerender({
      models: [alpha],
      pendingAsk: { ...ask },
    })

    await waitFor(() => expect(api.streamAgentChat).toHaveBeenCalledTimes(1))
    expect(api.streamAgentChat).toHaveBeenCalledWith(
      expect.objectContaining({ message: 'Why no entries?', modelId: 'alpha' })
    )
  })

  it('surfaces the guide and asks for a model refresh on a backend model-gate rejection, without sticking in loading', async () => {
    vi.mocked(api.streamAgentChat).mockRejectedValueOnce(
      new AgentApiError(
        'no usable AI model is configured',
        422,
        'MODEL_NOT_CONFIGURED'
      )
    )
    const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
    const { result } = renderChat({ models: [alpha], modelsState: 'loading' })

    await act(async () => {
      await result.current.sendMessage('hello')
    })

    expect(result.current.loading).toBe(false)
    expect(result.current.showModelGuide).toBe(true)
    expect(
      dispatchSpy.mock.calls.some(
        ([event]) =>
          event instanceof CustomEvent && event.type === 'agent-config-refresh'
      )
    ).toBe(true)
    expect(useAgentChatStore.getState().messages.at(-1)).toMatchObject({
      role: 'bot',
      text: expect.stringContaining('no usable AI model is configured'),
    })
  })

  it('clears the guide once the rejected model is dropped and the selection falls back', async () => {
    vi.mocked(api.streamAgentChat).mockRejectedValueOnce(
      new AgentApiError('model alpha is unavailable', 400, 'MODEL_UNAVAILABLE')
    )
    const { result, rerender } = renderChat()

    await act(async () => {
      await result.current.sendMessage('hello')
    })
    expect(result.current.showModelGuide).toBe(true)

    rerender({ models: [zeta] })

    expect(result.current.selectedModelId).toBe('zeta')
    expect(result.current.showModelGuide).toBe(false)
  })

  it('clears the guide once the user selects another model', async () => {
    vi.mocked(api.streamAgentChat).mockRejectedValueOnce(
      new AgentApiError('model alpha is unavailable', 400, 'MODEL_UNAVAILABLE')
    )
    const { result } = renderChat()

    await act(async () => {
      await result.current.sendMessage('hello')
    })
    expect(result.current.showModelGuide).toBe(true)

    act(() => result.current.selectModel('zeta'))

    expect(result.current.showModelGuide).toBe(false)
  })
})

describe('useCopilotChat clear', () => {
  it('keeps clearing locally with zero models, surfaces a failed backend clear, and retries it', async () => {
    localStorage.setItem(
      'nofxi-agent-chat:u-1',
      JSON.stringify([{ id: 'm1', role: 'user', text: 'old', time: '' }])
    )
    vi.mocked(api.clearAgentSession).mockRejectedValueOnce(
      new Error('server down')
    )
    const { result } = renderChat({ models: [], modelsState: 'loaded' })

    expect(useAgentChatStore.getState().messages).toHaveLength(1)

    act(() => result.current.handleClearChat())

    expect(useAgentChatStore.getState().messages).toEqual([])
    expect(localStorage.getItem('nofxi-agent-chat:u-1')).toBeNull()
    await waitFor(() => expect(result.current.clearError).toBe('server down'))
    expect(api.clearAgentSession).toHaveBeenCalledTimes(1)

    await act(async () => {
      await result.current.retryClear()
    })

    expect(api.clearAgentSession).toHaveBeenCalledTimes(2)
    expect(result.current.clearError).toBeUndefined()
  })

  it('drops a failed-clear error when the account changes', async () => {
    vi.mocked(api.clearAgentSession).mockRejectedValueOnce(
      new Error('server down')
    )
    const { result, rerender } = renderChat()

    act(() => result.current.handleClearChat())
    await waitFor(() => expect(result.current.clearError).toBe('server down'))

    h.user = { id: 'u-2', email: 'other@example.com' }
    rerender({})

    expect(result.current.clearError).toBeUndefined()
  })
})
