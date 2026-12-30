import { describe, expect, it } from 'vitest'
import { translations, t, type Language } from './translations'

function leafKeys(value: unknown, prefix = ''): string[] {
  if (value === null || typeof value !== 'object') {
    return [prefix]
  }
  return Object.entries(value).flatMap(([key, child]) =>
    leafKeys(child, prefix ? `${prefix}.${key}` : key)
  )
}

describe('translation completeness', () => {
  const enKeys = leafKeys(translations.en)
  const zhKeys = leafKeys(translations.zh)

  it('has every English key in Chinese', () => {
    for (const key of enKeys) {
      expect(zhKeys).toContain(key)
    }
  })

  it('has every Chinese key in English', () => {
    for (const key of zhKeys) {
      expect(enKeys).toContain(key)
    }
  })

  it('does not ship the removed Indonesian dictionary', () => {
    expect('id' in translations).toBe(false)
  })
})

describe('model capability i18n', () => {
  const languages: Language[] = ['zh', 'en']
  const keys = [
    'modelCapability.forceTitle',
    'modelCapability.forceMessage',
    'modelCapability.forceOk',
    'modelCapability.forceCancel',
    'modelCapability.forceSuccess',
    'modelCapability.startBlocked',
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

describe('model protocol i18n', () => {
  const keys = [
    'settings.modelApiProtocol',
    'settings.modelProtocolResponses',
    'settings.modelProtocolChatCompletions',
    'settings.modelProtocolBadgeResponses',
    'settings.modelProtocolBadgeChatCompletions',
    'settings.modelProtocolBadgeMessages',
    'settings.modelMissingCredentials',
  ]

  it.each<Language>(['en', 'zh'])(
    'has every model protocol key in %s',
    (language) => {
      for (const key of keys) {
        const text = t(key, language)
        expect(text).not.toBe(key)
        expect(text.length).toBeGreaterThan(0)
      }
    }
  )

  it('names the credential gap the way the ticket does', () => {
    expect(t('settings.modelMissingCredentials', 'zh')).toBe('缺少凭证')
    expect(t('settings.modelMissingCredentials', 'en')).not.toBe('缺少凭证')
  })
})
