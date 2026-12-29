import { describe, expect, it } from 'vitest'
import { describeForceWriteFailure } from './modelConfigErrors'
import { ApiError } from './httpClient'
import type { Language } from '../i18n/translations'

describe('describeForceWriteFailure', () => {
  it('shows the localized backend warning for a force write failure', () => {
    const warning =
      '模型写入失败；1 个受影响的运行中机器人已被停止（desired_state=stopped，runtime_status=restricted），需要手动启动。'
    const failure = describeForceWriteFailure(
      new ApiError(
        'failed to update model config after stopping traders',
        undefined,
        undefined,
        500,
        {
          code: 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS',
          stopped_traders: 1,
          warning,
        }
      ),
      'zh'
    )
    expect(failure.title).toBe(warning)
    expect(failure.description).toContain('failed to update model config')
  })

  it('falls back to a localized stopped-traders message when the warning is missing', () => {
    const languages: Language[] = ['zh', 'en']
    for (const language of languages) {
      const failure = describeForceWriteFailure(
        new ApiError('write failed', undefined, undefined, 500, {
          code: 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS',
          stopped_traders: 2,
        }),
        language
      )
      expect(failure.title).toContain('2')
      expect(failure.title).not.toBe('write failed')
    }
    expect(
      describeForceWriteFailure(
        new ApiError('write failed', undefined, undefined, 500, {
          code: 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS',
          stopped_traders: 2,
        }),
        'zh'
      ).title
    ).toContain('已被停止')
  })

  it('keeps a generic error message when there is no write-failure detail', () => {
    const failure = describeForceWriteFailure(new Error('network down'), 'en')
    expect(failure.title).toBe('network down')
    expect(failure.description).toBeUndefined()
  })

  it('falls back to the localized force-apply title for unknown errors', () => {
    expect(describeForceWriteFailure(undefined, 'en').title).toBe(
      'Failed to force-apply model config'
    )
    expect(describeForceWriteFailure(undefined, 'zh').title).toContain(
      '强制应用'
    )
  })
})
