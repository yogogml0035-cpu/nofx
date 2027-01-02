import '@/components/ui/test-dom'
import { afterEach } from 'vitest'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { ModelConfigModal } from './ModelConfigModal'
import { LanguageProvider } from '../../contexts/LanguageContext'
import type { AIModel, APIProtocol } from '../../types'

const supportedModels: AIModel[] = [
  {
    id: 'deepseek',
    name: 'DeepSeek',
    provider: 'deepseek',
    enabled: false,
    contextWindow: 1_000_000,
    maxOutputTokens: 65_536,
    reasoningEffort: 'low',
    default_api_protocol: 'openai_chat_completions',
  },
  {
    id: 'claude',
    name: 'Claude',
    provider: 'claude',
    enabled: false,
    contextWindow: 200_000,
    maxOutputTokens: 32_000,
    reasoningEffort: 'low',
    default_api_protocol: 'anthropic_messages',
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
    api_protocol: 'openai_chat_completions',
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
        65_536,
        'openai_chat_completions'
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
        65_536,
        undefined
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

describe('ModelConfigModal api protocol', () => {
  const protocolGroup = () =>
    screen.findByRole('group', { name: 'API Protocol' })

  it('echoes the stored protocol with exactly the two cross-protocol options', async () => {
    renderModal(vi.fn(), [
      configuredModel({ api_protocol: 'openai_responses' }),
    ])

    const options = within(await protocolGroup()).getAllByRole('button')
    expect(options.map((option) => option.textContent)).toEqual([
      'Responses API',
      'Chat Completions',
    ])
    expect(
      screen.getByRole('button', { name: 'Responses API' })
    ).toHaveAttribute('aria-pressed', 'true')
    expect(
      screen.getByRole('button', { name: 'Chat Completions' })
    ).toHaveAttribute('aria-pressed', 'false')
  })

  it('sends the current selector value when the protocol is switched and saved', async () => {
    const onSave = vi.fn()
    renderModal(onSave)
    fireEvent.click(
      await screen.findByRole('button', { name: 'Responses API' })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Save Configuration' }))

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        'deepseek',
        '',
        undefined,
        'deepseek-chat',
        'low',
        1_000_000,
        65_536,
        'openai_responses'
      )
    )
  })

  it('echoes the updated server protocol when reopened', async () => {
    const onSave = vi.fn()
    const view = renderModal(onSave)
    await protocolGroup()

    view.rerender(
      <LanguageProvider>
        <ModelConfigModal
          allModels={supportedModels}
          configuredModels={[
            configuredModel({ api_protocol: 'openai_responses' }),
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
      expect(
        screen.getByRole('button', { name: 'Responses API' })
      ).toHaveAttribute('aria-pressed', 'true')
    )
  })

  it('hides the protocol selector for Claude', async () => {
    const onSave = vi.fn()
    render(
      <LanguageProvider>
        <ModelConfigModal
          allModels={supportedModels}
          configuredModels={[
            configuredModel({
              id: 'claude',
              name: 'Claude AI',
              provider: 'claude',
              api_protocol: 'anthropic_messages',
            }),
          ]}
          editingModelId="claude"
          onSave={onSave}
          onDelete={() => {}}
          onClose={() => {}}
          language="en"
        />
      </LanguageProvider>
    )

    await screen.findByDisplayValue('deepseek-chat')
    expect(
      screen.queryByRole('group', { name: 'API Protocol' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Responses API')).not.toBeInTheDocument()
    expect(screen.queryByText('Chat Completions')).not.toBeInTheDocument()
  })

  it.each<[string, APIProtocol | undefined]>([
    ['keeps the provider default', undefined],
    ['sends the picked protocol', 'openai_responses'],
  ])('opens a new model on the provider default and %s', async (_, sent) => {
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
    expect(
      within(await protocolGroup()).getByRole('button', {
        name: 'Chat Completions',
      })
    ).toHaveAttribute('aria-pressed', 'true')

    fireEvent.change(screen.getByPlaceholderText('Enter API Key'), {
      target: { value: 'sk-test' },
    })
    if (sent) {
      fireEvent.click(screen.getByRole('button', { name: 'Responses API' }))
    }
    fireEvent.click(screen.getByRole('button', { name: 'Save Configuration' }))

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        'deepseek',
        'sk-test',
        undefined,
        undefined,
        'low',
        1_000_000,
        65_536,
        sent
      )
    )
  })
})

import { ApiError } from '../../lib/httpClient'
import { t } from '../../i18n/translations'

type ServerErrorProp = {
  error: unknown
  kind?: 'save' | 'force'
} | null

function renderWithServerError(
  serverError: ServerErrorProp,
  language: 'en' | 'zh' = 'en',
  onSave = vi.fn()
) {
  const element = (err: ServerErrorProp, lang: 'en' | 'zh') => (
    <LanguageProvider>
      <ModelConfigModal
        allModels={supportedModels}
        configuredModels={[configuredModel()]}
        editingModelId="deepseek"
        onSave={onSave}
        onDelete={() => {}}
        onClose={() => {}}
        language={lang}
        serverError={err}
      />
    </LanguageProvider>
  )
  const view = render(element(serverError, language))
  return {
    ...view,
    onSave,
    switchLanguage: (lang: 'en' | 'zh', next: ServerErrorProp = serverError) =>
      view.rerender(element(next, lang)),
  }
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('ModelConfigModal serverError details behavior', () => {
  it('renders nothing when serverError is absent or success', async () => {
    renderModal(vi.fn())
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    expect(screen.queryByTestId('model-save-error')).toBeNull()
    expect(screen.queryByTestId('model-error-details-trigger')).toBeNull()
  })

  it('shows localized reason and expands only safe details without network calls', async () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    renderWithServerError({
      error: new ApiError('RAW_SQL http://10.9.9.9', undefined, undefined, 400, {
        code: 'REASONING_EFFORT_UNSUPPORTED',
        operation_id: 'op-safe-123',
      }),
      kind: 'save',
    })
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    const dialog = screen.getByRole('dialog')
    const alert = within(dialog).getByTestId('model-save-error')
    expect(alert).toHaveTextContent(
      t('modelError.reasoningEffortUnsupported', 'en')
    )
    const trigger = screen.getByTestId('model-error-details-trigger')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).toHaveTextContent('Details')
    expect(
      screen.queryByTestId('model-error-details-content')
    ).not.toBeVisible()
    fireEvent.click(trigger)
    const content = await screen.findByTestId('model-error-details-content')
    expect(content).toHaveTextContent('Error code')
    expect(content).toHaveTextContent('REASONING_EFFORT_UNSUPPORTED')
    expect(content).toHaveTextContent('Operation ID')
    expect(content).toHaveTextContent('op-safe-123')
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(document.body.textContent).not.toContain('RAW_SQL')
    expect(document.body.textContent).not.toContain('10.9.9.9')
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('omits details trigger when no safe identifier and hides raw error text', async () => {
    renderWithServerError({
      error: new Error('RAW_SQL_DETAIL at http://10.9.9.9 internal'),
    })
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    expect(screen.getByTestId('model-save-error')).toHaveTextContent(
      'Failed to save model config'
    )
    expect(screen.queryByTestId('model-error-details-trigger')).toBeNull()
    expect(document.body.textContent).not.toContain('RAW_SQL_DETAIL')
    expect(document.body.textContent).not.toContain('10.9.9.9')
  })

  it('does not mislabel max_tokens/context_length 400 as unsupported effort', async () => {
    renderWithServerError({
      error: new ApiError(
        'max_tokens exceeded context_length limit',
        undefined,
        undefined,
        400,
        { error: 'max_tokens exceeded' }
      ),
    })
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    const alert = screen.getByTestId('model-save-error')
    expect(alert).toHaveTextContent('Failed to save model config')
    expect(alert.textContent).not.toContain('does not support the selected')
    expect(screen.queryByTestId('model-error-details-trigger')).toBeNull()
  })

  it('shows localized force failure reason without internal runtime fields', async () => {
    renderWithServerError(
      {
        error: new ApiError('raw desired_state', undefined, undefined, 500, {
          code: 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS',
          stopped_traders: 1,
          warning: 'raw runtime_status restricted',
        }),
        kind: 'force',
      },
      'zh'
    )
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    expect(screen.getByTestId('model-save-error')).toHaveTextContent(
      t('modelCapability.writeFailedAfterStop', 'zh', { count: 1 })
    )
    expect(document.body.textContent).not.toContain('desired_state')
    expect(document.body.textContent).not.toContain('runtime_status')
  })

  it('re-localizes reason and labels on language switch while keeping expansion and safe code', async () => {
    const onSave = vi.fn()
    const view = renderWithServerError(
      {
        error: new ApiError('RAW_SQL', undefined, undefined, 400, {
          code: 'MODEL_REQUEST_REJECTED',
        }),
        kind: 'save',
      },
      'en',
      onSave
    )
    await screen.findByTestId('model-save-error')
    fireEvent.click(screen.getByTestId('model-error-details-trigger'))
    await screen.findByTestId('model-error-details-content')
    view.switchLanguage('zh')
    await waitFor(() =>
      expect(screen.getByTestId('model-save-error')).toHaveTextContent(
        t('modelError.modelRequestRejected', 'zh')
      )
    )
    const trigger = screen.getByTestId('model-error-details-trigger')
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(trigger).toHaveTextContent('详情')
    expect(screen.getByTestId('model-error-details-content')).toHaveTextContent(
      'MODEL_REQUEST_REJECTED'
    )
    expect(screen.getByTestId('model-error-details-content')).toHaveTextContent(
      '错误码'
    )
    expect(onSave).not.toHaveBeenCalled()
  })

  it('passes empty apiKey string to onSave on edit when stored key left blank', async () => {
    const onSave = vi.fn()
    renderModal(onSave)
    const inputEl = await waitFor(() => {
      const el = document.querySelector(
        'input[type="password"]'
      ) as HTMLInputElement
      expect(el).not.toBeNull()
      expect(input('model-context-window-input').value).toBe('1000000')
      return el
    })
    expect(inputEl.value).toBe('')
    fireEvent.click(screen.getByRole('button', { name: 'Save Configuration' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(onSave.mock.calls[0][1]).toBe('')
  })
})

describe('ModelConfigModal save in-flight guard', () => {
  it('calls onSave once, sets disabled/aria-busy while pending, and resets on resolve and reject', async () => {
    let resolveFirst!: () => void
    const first = new Promise<void>((resolve) => {
      resolveFirst = resolve
    })
    const onSave = vi.fn(() => first)
    renderModal(onSave)
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    const submit = document.querySelector(
      'button[type="submit"]'
    ) as HTMLButtonElement
    fireEvent.click(submit)
    fireEvent.submit(submit.closest('form')!)
    expect(onSave).toHaveBeenCalledTimes(1)
    expect(submit).toBeDisabled()
    expect(submit).toHaveAttribute('aria-busy', 'true')
    await act(async () => {
      resolveFirst()
      await first
    })
    await waitFor(() => expect(submit).not.toBeDisabled())
    expect(submit).not.toHaveAttribute('aria-busy')
  })

  it('resets saving state after onSave rejects without getting stuck', async () => {
    let rejectSecond!: (err: Error) => void
    const second = new Promise<void>((_, reject) => {
      rejectSecond = reject
    })
    const onSave = vi.fn(() => second)
    renderModal(onSave)
    await waitFor(() =>
      expect(input('model-context-window-input').value).toBe('1000000')
    )
    const submit = document.querySelector(
      'button[type="submit"]'
    ) as HTMLButtonElement
    fireEvent.click(submit)
    expect(onSave).toHaveBeenCalledTimes(1)
    expect(submit).toBeDisabled()
    expect(submit).toHaveAttribute('aria-busy', 'true')
    expect(submit.textContent).toContain('Saving')
    await act(async () => {
      rejectSecond(new Error('expected save failure'))
      await second.catch(() => {})
    })
    await waitFor(() => expect(submit).not.toBeDisabled())
    expect(submit).not.toHaveAttribute('aria-busy')
  })
})
