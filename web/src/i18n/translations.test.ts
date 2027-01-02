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

  it('removes the 11 verified zero-reference legacy leaf keys in both languages', () => {
    const removedPaths = [
      'marketContext.title',
      'marketContext.desc',
      'marketContext.overviewLabel',
      'marketContext.overviewDesc',
      'marketContext.fearGreedLabel',
      'marketContext.fearGreedDesc',
      'marketContext.newsSentimentLabel',
      'marketContext.newsSentimentDesc',
      'loginButton',
      'registerButton',
      'agentChat.disclaimer',
    ]
    for (const language of ['en', 'zh'] as const) {
      const dict = translations[language] as unknown as Record<string, unknown>
      for (const path of removedPaths) {
        const value = path.split('.').reduce<unknown>((acc, key) => (
          acc && typeof acc === 'object' ? (acc as Record<string, unknown>)[key] : undefined
        ), dict)
        expect(value, `${language}.${path}`).toBeUndefined()
      }
      const nested = dict.loginRequired as Record<string, string>
      expect(nested.loginButton).toBe(language === 'en' ? 'Sign in' : '登录')
      expect(nested.registerButton).toBe(language === 'en' ? 'Create account' : '注册')
    }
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
