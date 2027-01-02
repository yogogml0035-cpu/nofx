import { useEffect, useRef, useState } from 'react'
import { httpClient, ApiError } from '../../lib/httpClient'

interface Preference {
  id: string
  text: string
  created_at?: string
}

interface Props {
  token: string | null
  language: string
}

export function UserPreferencesPanel({ token, language }: Props) {
  const [preferences, setPreferences] = useState<Preference[]>([])
  const [draft, setDraft] = useState('')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const composingRef = useRef(false)

  const loadPreferences = async () => {
    if (!token) {
      setPreferences([])
      setLoading(false)
      return
    }

    setLoading(true)
    try {
      const resp = await httpClient.get<{ preferences: Preference[] }>(
        '/api/agent/preferences'
      )
      const prefs = resp.data?.preferences
      setPreferences(Array.isArray(prefs) ? prefs : [])
      setError(null)
    } catch {
      setError(language === 'zh' ? '加载偏好失败' : 'Failed to load')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (!token) {
      setPreferences([])
      setLoading(false)
      return
    }

    let cancelled = false
    void (async () => {
      await loadPreferences()
    })()

    const handleRefresh = () => {
      if (!cancelled) void loadPreferences()
    }
    window.addEventListener('agent-preferences-refresh', handleRefresh)

    return () => {
      cancelled = true
      window.removeEventListener('agent-preferences-refresh', handleRefresh)
    }
  }, [token, language])

  const addPreference = async () => {
    const text = draft.trim()
    if (!text || !token || saving) return

    setSaving(true)
    try {
      const resp = await httpClient.post<{ preferences: Preference[] }>(
        '/api/agent/preferences',
        { text }
      )
      const prefs = resp.data?.preferences
      setPreferences(Array.isArray(prefs) ? prefs : [])
      setDraft('')
      setError(null)
    } catch (err) {
      const message = err instanceof ApiError ? err.message : ''
      setError(
        message || (language === 'zh' ? '保存偏好失败' : 'Failed to save')
      )
    } finally {
      setSaving(false)
    }
  }

  const removePreference = async (id: string) => {
    if (!token || saving) return
    setSaving(true)
    try {
      const resp = await httpClient.delete<{ preferences: Preference[] }>(
        `/api/agent/preferences/${encodeURIComponent(id)}`
      )
      const prefs = resp.data?.preferences
      setPreferences(Array.isArray(prefs) ? prefs : [])
      setError(null)
    } catch {
      setError(language === 'zh' ? '删除偏好失败' : 'Failed to delete')
    } finally {
      setSaving(false)
    }
  }

  const canAdd = Boolean(draft.trim()) && !saving

  return (
    <div
      id="agent-preferences-panel"
      className="flex flex-col bg-transparent text-xs text-foreground"
    >
      <div className="mb-2">
        <div className="text-xs font-semibold text-foreground">
          {language === 'zh' ? '长期偏好' : 'Persistent Preferences'}
        </div>
        <div className="mt-1 text-[11px] leading-relaxed text-muted-foreground">
          {language === 'zh'
            ? '把长期偏好固定下来，比如“默认用中文回答”或“优先关注 BTC 和 ETH”。'
            : 'Pin durable preferences the agent should keep in mind, like answering in Chinese or focusing on BTC and ETH.'}
        </div>
      </div>

      <div className="mb-2 flex gap-1.5">
        <input
          data-agent-preferences-input="true"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onCompositionStart={() => {
            composingRef.current = true
          }}
          onCompositionEnd={() => {
            composingRef.current = false
          }}
          onBlur={() => {
            composingRef.current = false
          }}
          onKeyDown={(e) => {
            const imeActive =
              composingRef.current ||
              e.nativeEvent.isComposing ||
              e.keyCode === 229 ||
              e.nativeEvent.keyCode === 229
            if (e.key === 'Enter' && !imeActive) {
              e.preventDefault()
              void addPreference()
            }
          }}
          placeholder={
            language === 'zh'
              ? '例如：默认用中文回答，优先关注 BTC、ETH'
              : 'Example: Answer in Chinese and focus on BTC, ETH'
          }
          aria-label={language === 'zh' ? '新增长期偏好' : 'New persistent preference'}
          className="min-w-0 flex-1 rounded-lg border border-border bg-card px-2.5 py-2 text-xs text-foreground outline-none focus-visible:ring-1 focus-visible:ring-ring"
        />
        <button
          type="button"
          onClick={() => void addPreference()}
          disabled={!canAdd}
          className={`rounded-lg px-2.5 text-xs transition ${
            canAdd
              ? 'bg-primary text-primary-foreground hover:bg-primary/90'
              : 'border border-border bg-muted text-muted-foreground'
          } ${canAdd ? 'cursor-pointer' : 'cursor-default'}`}
        >
          {language === 'zh' ? '添加' : 'Add'}
        </button>
      </div>

      {error && (
        <div role="alert" className="mb-2 text-[11px] text-foreground">
          {error}
        </div>
      )}

      <div className="flex flex-col gap-1.5">
        {loading ? (
          <div className="text-[11px] text-muted-foreground">
            {language === 'zh' ? '加载中...' : 'Loading...'}
          </div>
        ) : preferences.length === 0 ? (
          <div className="text-[11px] leading-relaxed text-muted-foreground">
            {language === 'zh'
              ? '还没有长期偏好。你可以把关注标的、风险倾向、回答习惯放在这里。'
              : 'No persistent preferences yet. Add watchlists, risk preferences, or response habits here.'}
          </div>
        ) : (
          preferences.map((pref) => (
            <div
              key={pref.id}
              className="flex items-start gap-2 rounded-lg border border-border bg-muted px-2 py-2"
            >
              <div className="min-w-0 flex-1 break-words text-xs leading-relaxed text-foreground">
                {pref.text}
              </div>
              <button
                type="button"
                onClick={() => void removePreference(pref.id)}
                disabled={saving}
                className="shrink-0 rounded bg-transparent p-0 text-[11px] text-muted-foreground transition hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-default"
              >
                {language === 'zh' ? '删除' : 'Delete'}
              </button>
            </div>
          ))
        )}
      </div>
    </div>
  )
}
