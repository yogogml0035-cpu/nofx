import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ModelConfigModal } from './ModelConfigModal'
import { LanguageProvider } from '../../contexts/LanguageContext'
import type { AIModel } from '../../types'

const supportedModels: AIModel[] = [
  {
    id: 'deepseek',
    name: 'DeepSeek',
    provider: 'deepseek',
    enabled: false,
    contextWindow: 1_000_000,
    maxOutputTokens: 65_536,
    reasoningEffort: 'low',
  },
]

function configuredModel(overrides: Partial<AIModel> = {}): AIModel {
  return {
    id: 'deepseek',
    name: 'DeepSeek AI',
    provider: 'deepseek',
    enabled: true,
    has_api_key: true,
    customModelName: 'deepseek-chat',
    reasoningEffort: 'low',
    contextWindow: 1_000_000,
    maxOutputTokens: 65_536,
    ...overrides,
  }
}

function renderModal(
  onSave: ReturnType<typeof vi.fn>,
  models: AIModel[] = [configuredModel()]
) {
  return render(
    <LanguageProvider>
      <ModelConfigModal
        allModels={supportedModels}
        configuredModels={models}
        editingModelId="deepseek"
        onSave={onSave}
        onDelete={() => {}}
        onClose={() => {}}
        language="en"
      />
    </LanguageProvider>
  )
}

function input(testId: string): HTMLInputElement {
  return screen.getByTestId(testId) as HTMLInputElement
}

describe('ModelConfigModal capability fields', () => {
  beforeEach(() => {
    vi.resetAllMocks()
  })

  it('renders the saved context window and max output tokens', async () => {
    renderModal(vi.fn())
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    expect(input('model-max-output-input').value).toBe('65536')
  })

  it('echoes updated server values when reopened', async () => {
    const onSave = vi.fn()
    const view = renderModal(onSave)
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )

    view.rerender(
      <LanguageProvider>
        <ModelConfigModal
          allModels={supportedModels}
          configuredModels={[
            configuredModel({
              contextWindow: 128_000,
              maxOutputTokens: 32_000,
            }),
          ]}
          editingModelId="deepseek"
          onSave={onSave}
          onDelete={() => {}}
          onClose={() => {}}
          language="en"
        />
      </LanguageProvider>
    )
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('128000')
    )
    expect(input('model-max-output-input').value).toBe('32000')
  })

  it('saves the configured capability values', async () => {
    const onSave = vi.fn()
    renderModal(onSave)
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )

    fireEvent.change(input('model-context-window-input'), {
      target: { value: '128000' },
    })
    fireEvent.change(input('model-max-output-input'), {
      target: { value: '65536' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save Configuration' }))

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        'deepseek',
        '',
        undefined,
        'deepseek-chat',
        'low',
        128_000,
        65_536
      )
    )
  })

  it('rejects max output larger than the context window without saving', async () => {
    const onSave = vi.fn()
    renderModal(onSave)
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )

    fireEvent.change(input('model-context-window-input'), {
      target: { value: '128000' },
    })
    fireEvent.change(input('model-max-output-input'), {
      target: { value: '128001' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save Configuration' }))

    await waitFor(() =>
      expect(
        screen.getByTestId('model-capability-error').textContent
      ).toContain('cannot exceed the context window')
    )
    expect(onSave).not.toHaveBeenCalled()
  })

  it('blurs a focused number input on wheel so scrolling cannot change it', async () => {
    renderModal(vi.fn())
    const contextInput = await waitFor(() => {
      const el = input('model-context-window-input')
      expect(el.value).toBe('1000000')
      return el
    })
    contextInput.focus()
    expect(document.activeElement).toBe(contextInput)
    fireEvent.wheel(contextInput)
    expect(document.activeElement).not.toBe(contextInput)
  })

  it('rejects non-positive capability values', async () => {
    const onSave = vi.fn()
    renderModal(onSave)
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )

    fireEvent.change(input('model-context-window-input'), {
      target: { value: '0' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save Configuration' }))

    await waitFor(() =>
      expect(
        screen.getByTestId('model-capability-error').textContent
      ).toContain('positive integers')
    )
    expect(onSave).not.toHaveBeenCalled()
  })
})

describe('ModelConfigModal new model flow', () => {
  it('seeds capability fields from the provider template and saves the chosen reasoning effort', async () => {
    const onSave = vi.fn()
    render(
      <LanguageProvider>
        <ModelConfigModal
          allModels={supportedModels}
          configuredModels={[]}
          editingModelId={null}
          onSave={onSave}
          onDelete={() => {}}
          onClose={() => {}}
          language="en"
        />
      </LanguageProvider>
    )

    fireEvent.click(screen.getByRole('button', { name: /deepseek/i }))
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    expect(input('model-max-output-input').value).toBe('65536')

    fireEvent.change(screen.getByPlaceholderText('Enter API Key'), {
      target: { value: 'sk-test' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'High' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save Configuration' }))

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        'deepseek',
        'sk-test',
        undefined,
        undefined,
        'high',
        1_000_000,
        65_536
      )
    )
  })

  it('tells the user a stored key can be left blank', async () => {
    renderModal(vi.fn())
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    expect(
      screen.queryByPlaceholderText('Enter API Key')
    ).not.toBeInTheDocument()
    expect(
      screen.getByPlaceholderText('Saved. Re-enter to replace.')
    ).toBeInTheDocument()
  })
})
