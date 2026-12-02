import { describe, expect, it } from 'vitest'
import { t, type Language } from './translations'

describe('model capability i18n', () => {
  const languages: Language[] = ['zh', 'en', 'id']
  const keys = [
    'modelCapability.forceTitle',
    'modelCapability.forceMessage',
    'modelCapability.forceOk',
    'modelCapability.forceCancel',
    'modelCapability.forceSuccess',
    'modelCapability.startBlocked',
    'modelCapability.stoppedReason',
  ]

  for (const language of languages) {
    it(`has every modelCapability key in ${language}`, () => {
      for (const key of keys) {
        const text = t(key, language)
        expect(text).not.toBe(key)
        expect(text.length).toBeGreaterThan(0)
      }
      const message = t('modelCapability.forceMessage', language, {
        count: 2,
        traders: 'trader-a, trader-b',
      })
      expect(message).toContain('2')
      expect(message).toContain('trader-a, trader-b')
      expect(message).not.toContain('{count}')
      expect(message).not.toContain('{traders}')
      const success = t('modelCapability.forceSuccess', language, { count: 2 })
      expect(success).toContain('2')
      expect(success).not.toContain('{count}')
      const blocked = t('modelCapability.startBlocked', language, {
        reason: 'token_gate_blocked: test',
      })
      expect(blocked).toContain('token_gate_blocked: test')
      expect(blocked).not.toContain('{reason}')
    })
  }
})