import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  describeForceWriteFailure,
  describeModelConfigError,
  describeModelErrorCode,
} from './modelConfigErrors'
import { ApiError } from './httpClient'
import type { Language } from '../i18n/translations'

describe('describeForceWriteFailure', () => {
  it('renders only the known-code business reason and never concatenates raw error or legacy warning text', () => {
    const rawMessage =
      'Update model big failed: sqlite SECRET_SQL at http://10.1.2.3:9000 internal'
    const legacyRawWarning =
      '模型写入失败（desired_state=stopped、runtime_status=restricted） RAW_UPSTREAM_BODY'
    const failure = describeForceWriteFailure(
      new ApiError(rawMessage, undefined, undefined, 500, {
        code: 'MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS',
        stopped_traders: 1,
        error: rawMessage,
        warning: legacyRawWarning,
      }),
      'zh'
    )
    expect(failure.title).toBe(
      '模型配置未保存成功；1 个受影响的运行中交易员已被停止，需要手动启动。'
    )
    expect('description' in failure).toBe(false)
    const serialized = JSON.stringify(failure)
    for (const forbidden of [
      'SECRET_SQL',
      'http://',
      'RAW_UPSTREAM_BODY',
      'desired_state',
      'runtime_status',
    ]) {
      expect(serialized).not.toContain(forbidden)
    }
  })

  it('reads structured warning code/params when top-level code is absent', () => {
    const failure = describeForceWriteFailure(
      {
        warning: {
          code: 'MODEL_FORCED_STOP_WRITE_FAILED',
          params: { stopped_traders: 2 },
        },
        error: 'raw internal failure text',
      },
      'en'
    )
    expect(failure.title).toBe(
      'Model config was not saved; 2 affected trader(s) were already stopped and must be started manually.'
    )
    expect('description' in failure).toBe(false)
  })

  it('maps known stop-failed and conflict codes to safe business reasons', () => {
    expect(
      describeForceWriteFailure(
        new ApiError(
          'raw stop err http://10.0.0.1',
          undefined,
          undefined,
          500,
          {
            code: 'MODEL_STOP_FAILED',
          }
        ),
        'zh'
      ).title
    ).toBe('部分受影响交易员未能停止，模型配置未保存。')
    expect(
      describeForceWriteFailure(
        new ApiError('raw conflict err', undefined, undefined, 409, {
          code: 'MODEL_CAPABILITY_CONFLICT',
        }),
        'en'
      ).title
    ).toBe('Model config changed in another operation. Reload and try again.')
  })

  it('falls back safely for unknown codes with zero raw message or param interpolation', () => {
    const error = new ApiError(
      'RAW_UNKNOWN_ERROR http://10.2.2.2',
      undefined,
      undefined,
      500,
      {
        code: 'SOME_INTERNAL_SQLITE_CODE',
        params: { message: 'RAW_PARAM_INJECTION', stopped_traders: '2' },
        stopped_traders: 'not-a-number',
      }
    )
    expect(describeForceWriteFailure(error, 'en')).toEqual({
      title: 'Failed to force-apply model config',
    })
    expect(describeForceWriteFailure(error, 'zh')).toEqual({
      title: '强制应用模型配置失败',
    })
    expect(
      describeForceWriteFailure(new Error('network down secret'), 'en')
    ).toEqual({
      title: 'Failed to force-apply model config',
    })
    expect(describeForceWriteFailure(undefined, 'zh')).toEqual({
      title: '强制应用模型配置失败',
    })
  })
})

describe('describeModelConfigError', () => {
  it('maps model wire rejection and reasoning-effort codes without echoing codes or internal fields', () => {
    const rejected = new ApiError(
      'API returned error (status 400): raw body',
      undefined,
      undefined,
      400,
      {
        code: 'MODEL_REQUEST_REJECTED',
        message: 'max_tokens or reasoning_effort raw',
      }
    )
    expect(describeModelConfigError(rejected, 'zh')).toBe(
      '模型服务拒绝了本次请求，未自动修改参数或重试。'
    )
    expect(describeModelConfigError(rejected, 'en')).toBe(
      'The model service rejected this request. No parameters were changed automatically and no retry was attempted.'
    )

    const unsupported = {
      code: 'REASONING_EFFORT_UNSUPPORTED',
      error: 'raw reasoning.effort failure',
    }
    expect(describeModelConfigError(unsupported, 'zh')).toBe(
      '当前模型不支持所选思考强度。本次请求未自动降档或重试。'
    )
    expect(describeModelConfigError(unsupported, 'en')).toBe(
      'The model does not support the selected thinking effort. The request was not downgraded or retried.'
    )
  })

  it('uses safe localized fallback for unknown codes and non-ApiError exceptions', () => {
    expect(
      describeModelConfigError(
        new Error('ECONNREFUSED 10.1.1.1 internal detail'),
        'zh'
      )
    ).toBe('模型配置保存失败')
    expect(
      describeModelConfigError(
        { code: 'UNLISTED_CODE', error: 'RAW_BODY_SHOULD_NEVER_APPEAR' },
        'en'
      )
    ).toBe('Failed to save model config')
  })
})

describe('describeModelErrorCode live language switch', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('re-renders the same business code purely client-side in zh and en with zero network replay', () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    const codes = [
      'REASONING_EFFORT_UNSUPPORTED',
      'MODEL_REQUEST_REJECTED',
      'MODEL_AUTH_FAILED',
      'MODEL_RATE_LIMITED',
      'MODEL_UPSTREAM_TIMEOUT',
      'MODEL_UPSTREAM_UNAVAILABLE',
      'MODEL_FORCED_STOP_APPLIED',
      'MODEL_FORCED_STOP_WRITE_FAILED',
    ]
    const languages: Language[] = ['zh', 'en']
    for (const code of codes) {
      const zh = describeModelErrorCode(code, 'zh', { stopped_traders: 2 })
      const en = describeModelErrorCode(code, 'en', { stopped_traders: 2 })
      expect(zh).toBeTruthy()
      expect(en).toBeTruthy()
      expect(zh).not.toBe(en)
      for (const lang of languages) {
        const text =
          describeModelErrorCode(code, lang, { stopped_traders: 2 }) || ''
        for (const forbidden of [
          code,
          'desired_state',
          'runtime_status',
          'model_capability_reduced',
          'http://',
          'max_tokens',
          'reasoning_effort',
        ]) {
          expect(text).not.toContain(forbidden)
        }
      }
      expect(zh).toMatch(/[一-龥]/)
      expect(en).toMatch(/[A-Za-z]/)
    }
    expect(describeModelErrorCode('UNKNOWN_RAW_CODE', 'zh')).toBeNull()
    expect(describeModelErrorCode('UNKNOWN_RAW_CODE', 'en')).toBeNull()
    expect(fetchSpy).not.toHaveBeenCalled()
  })
})

import * as modelConfigErrorsNs from './modelConfigErrors'

const extractDetails = (error: unknown) =>
  (
    modelConfigErrorsNs as unknown as {
      extractSafeModelErrorDetails?: (
        e: unknown
      ) => { code?: string; operationId?: string }
    }
  ).extractSafeModelErrorDetails?.(error)

describe('extractSafeModelErrorDetails', () => {
  it('extracts safe code and operationId and never raw message', () => {
    const err = new ApiError(
      'sqlite RAW_SQL at http://10.9.9.9:9000/x',
      undefined,
      undefined,
      400,
      { code: 'REASONING_EFFORT_UNSUPPORTED', operation_id: 'op-123_abc' }
    )
    expect(extractDetails(err)).toEqual({
      code: 'REASONING_EFFORT_UNSUPPORTED',
      operationId: 'op-123_abc',
    })
  })

  it('prefers details.code over warning.code and falls back to warning.code then error_key', () => {
    expect(
      extractDetails({
        code: 'MODEL_REQUEST_REJECTED',
        warning: { code: 'MODEL_RATE_LIMITED' },
        error_key: 'MODEL_AUTH_FAILED',
      })
    ).toEqual({ code: 'MODEL_REQUEST_REJECTED' })
    expect(
      extractDetails({
        code: 'bad code url http://x',
        warning: { code: 'MODEL_RATE_LIMITED' },
        error_key: 'MODEL_AUTH_FAILED',
      })
    ).toEqual({ code: 'MODEL_RATE_LIMITED' })
    expect(extractDetails({ error_key: 'MODEL_AUTH_FAILED' })).toEqual({
      code: 'MODEL_AUTH_FAILED',
    })
  })

  it('rejects SQL, URLs, newlines and overlong codes', () => {
    for (const code of [
      'raw sql error http://x',
      'CODE\nBAD',
      'lowercase_code',
      'A',
      'A'.repeat(65),
    ]) {
      expect(extractDetails({ code })).toEqual({})
    }
  })

  it('rejects malicious operation_id strings and returns {} when nothing safe exists', () => {
    for (const operation_id of [
      'op\nhttp://internal',
      'x'.repeat(300),
      'op id with spaces',
      'a/b?c',
    ]) {
      expect(extractDetails({ operation_id })).toEqual({})
    }
    expect(
      extractDetails({
        error: 'SELECT * FROM secrets',
        message: 'RAW http://10.0.0.1',
        warning: 'raw warning string',
      })
    ).toEqual({})
  })
})
