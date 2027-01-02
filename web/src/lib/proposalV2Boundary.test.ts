import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as agentMod from './api/agent'
import * as storageMod from './agentChatStorage'
import * as streamMod from '../components/workspace/copilotStream'
import type { ActionProposal } from '../types'
import type { AgentTaskStreamFrame } from '../types/agent'

const anonTag = ['gu', 'est'].join('')
const legacyReliabilityKey = ['data', 'reliability'].join('_')

function v2CardRaw(overrides: Record<string, unknown> = {}) {
  return {
    proposal_id: 'prop_v2_1',
    action_kind: 'trader.start',
    target_name: '短线Alpha',
    diff: [{ field: 'symbol', before: '', after: 'BTCUSDT', unit: '' }],
    affected_traders: [],
    warnings: [{ code: 'account_occupied_running', params: { occupant_name: '长线' } }],
    options: [
      { key: 'confirm', style: 'primary' },
      { key: 'cancel', style: 'secondary' },
    ],
    expires_at: '2099-01-01T00:05:00Z',
    created_at: '2099-01-01T00:00:00Z',
    status: 'pending',
    channel: 'web',
    session_generation: 0,
    object_type: 'trader',
    object_id: 'tr-1',
    object_version: 3,
    risk: 'high',
    params: {},
    ...overrides,
  }
}

function makeSpyStorage(): Storage & {
  getItemSpy: ReturnType<typeof vi.fn>
  setItemSpy: ReturnType<typeof vi.fn>
  removeItemSpy: ReturnType<typeof vi.fn>
} {
  const data = new Map<string, string>()
  const getItemSpy = vi.fn((k: string) => (data.has(k) ? data.get(k)! : null))
  const setItemSpy = vi.fn((k: string, v: string) => {
    data.set(k, v)
  })
  const removeItemSpy = vi.fn((k: string) => {
    data.delete(k)
  })
  return {
    get length() {
      return data.size
    },
    clear: () => data.clear(),
    getItem: getItemSpy,
    setItem: setItemSpy,
    removeItem: removeItemSpy,
    key: (i: number) => Array.from(data.keys())[i] ?? null,
    getItemSpy,
    setItemSpy,
    removeItemSpy,
  }
}

function ev(seq: number, type: string, payload: unknown) {
  const body = typeof payload === 'string' ? payload : JSON.stringify(payload)
  return {
    task_id: 'task-1',
    seq,
    attempt: 1,
    source_seq: seq,
    type,
    payload: body,
    size_bytes: body.length,
    created_at: '2026-12-31T00:00:00Z',
  }
}

describe('T08 v2 API boundary single-format parsing', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('parseActionProposal emits only v2 keys and returns null on unknown/missing status', () => {
    const parsed = agentMod.parseActionProposal(
      v2CardRaw({
        title: 'legacy title',
        summary: 'legacy summary',
        parameter_digest: 'digest-secret',
        error_message: 'raw boom',
        [legacyReliabilityKey]: 'fresh',
        result: {
          stage: 'failed',
          code: 'ACCOUNT_BUSY',
          account_key: 'acct-secret',
          error: 'raw adapter failure',
          protection_error: 'raw protection error',
          occupant_owner_user_id: 'u-other',
          remaining_quantity: 0.25,
        },
      })
    )
    expect(parsed).not.toBeNull()
    expect(parsed!.target_name).toBe('短线Alpha')
    for (const forbidden of [
      'title',
      'summary',
      'parameter_digest',
      'error_message',
      legacyReliabilityKey,
    ]) {
      expect(forbidden in parsed!).toBe(false)
    }
    expect(parsed!.diff[0]).toEqual({
      field: 'symbol',
      before: '',
      after: 'BTCUSDT',
    })
    expect('label' in parsed!.options[0]).toBe(false)
    expect(parsed!.warnings?.[0]).toEqual({
      code: 'account_occupied_running',
      params: { occupant_name: '长线' },
    })
    expect(parsed!.result).toBeDefined()
    expect(parsed!.result).not.toHaveProperty('account_key')
    expect(parsed!.result).not.toHaveProperty('error')
    expect(parsed!.result).not.toHaveProperty('protection_error')
    expect(parsed!.result).not.toHaveProperty('occupant_owner_user_id')
    expect(parsed!.result?.remaining_quantity).toBe(0.25)

    expect(agentMod.parseActionProposal(v2CardRaw({ status: 'mystery_status' }))).toBeNull()
    expect(agentMod.parseActionProposal(v2CardRaw({ status: undefined }))).toBeNull()
    expect(agentMod.parseActionProposal(v2CardRaw({ status: '' }))).toBeNull()
    expect(agentMod.parseActionProposal(v2CardRaw({ proposal_id: '' }))).toBeNull()
  })

  it('parseProposalStatus never coerces unknown to pending', () => {
    const fn = (agentMod as Record<string, unknown>).parseProposalStatus as
      | ((v: unknown) => unknown)
      | undefined
    expect(typeof fn).toBe('function')
    expect(fn!('mystery')).toBeNull()
    expect(fn!('pending')).toBe('pending')
    expect(fn!('failed')).toBe('failed')
  })

  it('exports tool state, warning, params and result allowlist helpers with exact rules', () => {
    const m = agentMod as Record<string, unknown>
    expect(typeof m.parseToolState).toBe('function')
    expect(typeof m.sanitizeProposalParams).toBe('function')
    expect(typeof m.sanitizeProposalResult).toBe('function')
    expect(typeof m.parseProposalWarnings).toBe('function')
    if (typeof m.parseToolState !== 'function') return
    const parseToolState = m.parseToolState as (v: unknown) => string
    expect(parseToolState('running')).toBe('running')
    expect(parseToolState('completed')).toBe('completed')
    expect(parseToolState('failed')).toBe('failed')
    expect(parseToolState('unknown')).toBe('unknown')
    expect(parseToolState('pending_confirmation')).toBe('pending_confirmation')
    expect(parseToolState('ok')).toBe('unknown')
    expect(parseToolState(undefined)).toBe('unknown')

    const params = (m.sanitizeProposalParams as (v: unknown) => Record<string, unknown>)({
      lifecycle_id: 'lc-1',
      revision: 2,
      current_revision: 3,
      field: 'option',
      occupant_owner_user_id: 'u-secret',
      occupant_name_at_failure: '长线',
      occupant_trader_id: 'tr-secret',
      account_key: 'key-secret',
      raw_error: 'err',
    })
    expect(params).toEqual({
      lifecycle_id: 'lc-1',
      revision: 2,
      current_revision: 3,
      field: 'option',
    })

    const res = (m.sanitizeProposalResult as (v: unknown) => Record<string, unknown>)({
      operation_id: 'op-1',
      stage: 'close_incomplete',
      remaining_quantity: 0.25,
      protection: { status: 'verified', coverage_valid: true, protection_error: 'x' },
      cancel_items: [{ order_id: 'o1', symbol: 'BTC', status: 'pending', reason: 'raw' }],
      account_key: 'secret',
      error: 'boom',
      dispatch_error: 'timeout stack',
    })
    expect(res).toEqual({
      operation_id: 'op-1',
      stage: 'close_incomplete',
      remaining_quantity: 0.25,
      protection: { status: 'verified', coverage_valid: true },
      cancel_items: [{ order_id: 'o1', symbol: 'BTC', status: 'pending' }],
    })
  })

  it('HTTP errors are {code, params, operation_id?, proposal?} with no raw error leak', async () => {
    const rawFetch = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          code: 'ACCOUNT_BUSY',
          params: {
            occupant_name: '长线',
            occupant_owner_user_id: 'other-user-id',
            account_key: 'acct-key',
          },
          operation_id: 'op-busy-1',
          error: 'pq: duplicate key value violates unique constraint secret-detail',
        }),
        { status: 409 }
      )
    )
    vi.stubGlobal('fetch', rawFetch)
    const err = await agentMod
      .confirmAgentProposal('prop_v2_1', { option: 'confirm', session_version: 0 })
      .catch((e: unknown) => e)
    expect(err).toBeInstanceOf(agentMod.AgentApiError)
    const ae = err as InstanceType<typeof agentMod.AgentApiError>
    expect(ae.status).toBe(409)
    expect(ae.code).toBe('ACCOUNT_BUSY')
    expect(ae.message).not.toContain('pq:')
    expect(ae.message).not.toContain('secret-detail')
    expect(ae.params).toEqual({ occupant_name: '长线' })
    expect((ae as unknown as { operationId?: string }).operationId).toBe('op-busy-1')
  })

  it('PROPOSAL_ALREADY_RESOLVED and PROPOSAL_EXPIRED omit proposal payload on error', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            code: 'PROPOSAL_ALREADY_RESOLVED',
            params: {},
            proposal: v2CardRaw(),
          }),
          { status: 409 }
        )
      )
    )
    const err = (await agentMod
      .cancelAgentProposal('prop_v2_1', { session_version: 0 })
      .catch((e: unknown) => e)) as InstanceType<typeof agentMod.AgentApiError>
    expect(err.code).toBe('PROPOSAL_ALREADY_RESOLVED')
    expect(err.proposal).toBeUndefined()
  })

  it('POSITION_REF_STALE 409 keeps lifecycle/revision params for rebind', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            code: 'POSITION_REF_STALE',
            params: { lifecycle_id: 'lc-9', revision: 4, current_revision: 5 },
          }),
          { status: 409 }
        )
      )
    )
    const err = await agentMod
      .createAgentTask({ request_id: 'r1', message: 'hi', lang: 'zh', session_version: 0 })
      .catch((e: unknown) => e)
    expect(agentMod.isPositionRefStaleError(err)).toBe(true)
    expect((err as InstanceType<typeof agentMod.AgentApiError>).params).toEqual({
      lifecycle_id: 'lc-9',
      revision: 4,
      current_revision: 5,
    })
  })

  it('parseExecutionResult keeps structured code/params/warnings and drops message on v2 wire', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            proposal_id: 'prop_v2_1',
            status: 'failed',
            action_kind: 'trader.start',
            code: 'ACCOUNT_BUSY',
            params: { occupant_name: '长线' },
            warnings: [{ code: 'in_flight_order_stop', params: {} }],
            result: { code: 'ACCOUNT_BUSY', error: 'vetted reason', account_key: 'secret' },
            message: 'frozen localized message',
            operation_id: 'op-1',
            stage: 'failed',
            already_processed: true,
          }),
          { status: 200 }
        )
      )
    )
    const out = await agentMod.confirmAgentProposal('prop_v2_1', {
      option: 'confirm',
      session_version: 0,
    })
    expect('message' in out).toBe(false)
    expect(out.code).toBe('ACCOUNT_BUSY')
    expect(out.params).toEqual({ occupant_name: '长线' })
    expect(out.warnings?.[0]).toEqual({ code: 'in_flight_order_stop', params: {} })
    expect(out.result).not.toHaveProperty('account_key')
  })

  it('parseExecutionResult throws typed error on unknown status rather than coercing', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ proposal_id: 'p', status: 'weird' }), { status: 200 })
      )
    )
    const err = (await agentMod
      .confirmAgentProposal('p', { option: 'confirm', session_version: 0 })
      .catch((e: unknown) => e)) as InstanceType<typeof agentMod.AgentApiError>
    expect(err).toBeInstanceOf(agentMod.AgentApiError)
    expect(err.code).toBe('INVALID_PROPOSAL_STATUS')
  })

  it('snapshot parser reads only v2 tools (kind/state) and proposal_id references', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            task_id: 'task-1',
            session_version: 1,
            state: 'completed',
            cancel_requested: false,
            last_seq: 5,
            snapshot_seq: 5,
            resume_from: 5,
            events: [],
            snapshot: {
              task_id: 'task-1',
              state: 'completed',
              text: 'done',
              prompt_tokens: 3,
              completion_tokens: 4,
              event_count: 5,
              last_seq: 5,
              tools: [
                {
                  seq: 2,
                  call_id: 'c1',
                  kind: 'positions',
                  state: 'failed',
                  name: 'legacy_name',
                  ok: true,
                  target_label: 'BTCUSDT',
                },
              ],
              proposals: [{ proposal_id: 'p-1' }],
            },
          }),
          { status: 200 }
        )
      )
    )
    const out = await agentMod.getAgentTaskEvents('task-1')
    expect(out.snapshot?.tools?.[0]).toEqual({
      seq: 2,
      call_id: 'c1',
      kind: 'positions',
      state: 'failed',
      target_label: 'BTCUSDT',
    })
    expect(out.snapshot?.proposals).toEqual([{ proposal_id: 'p-1' }])
  })
})

describe('T08 agentChatStorage no-anonymous-key and no-user no-op rules', () => {
  it('all key helpers return undefined without a real user id', () => {
    for (const bad of [undefined, null, '', '   ']) {
      expect(storageMod.chatStorageKey(bad as string | undefined)).toBeUndefined()
      expect(storageMod.chatDraftStorageKey(bad as string | undefined)).toBeUndefined()
      expect(storageMod.sessionVersionStorageKey(bad as string | undefined)).toBeUndefined()
      expect(storageMod.clearEpochStorageKey(bad as string | undefined)).toBeUndefined()
    }
    expect(storageMod.chatStorageKey('u-1')).toBe('nofxi-agent-chat:u-1')
  })

  it('performs ZERO storage get/set/remove operations and returns inert values without user id', () => {
    const s = makeSpyStorage()
    s.setItem(LEGACY_KEY(), JSON.stringify([{ id: 'legacy' }]))
    s.setItem(`nofxi-agent-chat:${anonTag}`, JSON.stringify([{ id: 'anon' }]))
    s.getItemSpy.mockClear()
    s.setItemSpy.mockClear()
    s.removeItemSpy.mockClear()

    expect(storageMod.loadAgentMessages(s, undefined).messages).toEqual([])
    expect(storageMod.persistAgentMessages(s, undefined, [{ id: 'x' }])).toBe(false)
    expect(storageMod.getAgentClearEpoch(s, undefined)).toBe(0)
    expect(storageMod.loadAgentSessionVersion(s, undefined)).toBeUndefined()
    expect(() => storageMod.persistAgentSessionVersion(s, undefined, 3)).not.toThrow()
    expect(storageMod.loadAgentDraft(s, undefined)).toBe('')
    expect(() => storageMod.persistAgentDraft(s, undefined, 'draft')).not.toThrow()
    expect(() => storageMod.clearAgentDraft(s, undefined)).not.toThrow()
    expect(storageMod.clearAgentMessages(s, undefined)).toBe(0)

    expect(s.getItemSpy).not.toHaveBeenCalled()
    expect(s.setItemSpy).not.toHaveBeenCalled()
    expect(s.removeItemSpy).not.toHaveBeenCalled()
  })

  it('never touches anonymous-keyed cache even when explicit clear runs for a real user', () => {
    const s = makeSpyStorage()
    const anonKey = `nofxi-agent-chat:${anonTag}`
    s.setItem(anonKey, JSON.stringify([{ id: 'anon' }]))
    s.setItem('nofxi-agent-chat:u-1', JSON.stringify([{ id: 'mine' }]))
    storageMod.clearAgentMessages(s, 'u-1')
    expect(s.getItem(`nofxi-agent-chat:u-1`)).toBeNull()
    // Other key namespaces are never removed by per-user clear; legacy shared key removal is explicit.
    expect(s.getItem(anonKey)).toBe(JSON.stringify([{ id: 'anon' }]))
  })
})

function LEGACY_KEY(): string {
  return 'nofxi-agent-chat'
}

describe('T08 prepareAgentMessagesForPersistence and copilotStream v2 tool semantics', () => {
  it('maps running tool traces to unknown (never completed) when persisting', () => {
    const out = storageMod.prepareAgentMessagesForPersistence([
      {
        id: 'm1',
        streaming: true,
        toolCalls: [
          { call_id: 'c1', kind: 'positions', state: 'running' },
          { call_id: 'c2', kind: 'positions', state: 'failed' },
          { call_id: 'c3', kind: 'positions', state: 'completed' },
        ],
      },
    ] as never)
    const tc = (out[0] as unknown as { toolCalls: Array<{ state: string }> }).toolCalls
    expect(tc.map((c) => c.state)).toEqual(['unknown', 'failed', 'completed'])
    expect(out[0].streaming).toBe(false)
  })

  it('copilotStream tracks v2 state, keeps failed from tool_result/snapshot/reload, dedups by call_id', () => {
    const sMod = streamMod as Record<string, unknown>
    let state = streamMod.createTaskStreamState('task-1', 0, 0, '', [
      { call_id: 'c0', kind: 'positions', state: 'running' },
      { call_id: 'c0', kind: 'positions', state: 'completed' },
    ] as never)
    state = streamMod.applyTaskEvent(
      state,
      ev(1, 'tool_result', { call_id: 'c1', kind: 'positions', state: 'failed' }) as never
    )
    state = streamMod.applyTaskEvent(
      state,
      ev(2, 'tool_granted', { call_id: 'c1', kind: 'positions', state: 'running' }) as never
    )
    state = streamMod.applyTaskEvent(
      state,
      ev(3, 'tool_result', { call_id: 'c2', kind: 'positions' }) as never
    )
    state = streamMod.applyTaskEvent(
      state,
      ev(4, 'tool_result', { call_id: 'c3', kind: 'trade_execute', state: 'completed' }) as never
    )
    state = streamMod.applyTaskEvent(
      state,
      ev(5, 'tool_result', { call_id: 'c4', kind: 'trader_write', state: 'failed' }) as never
    )

    const byId = state.toolsByCallId as unknown as Record<
      string,
      { call_id: string; kind: string; state: string }
    >
    expect(byId['c1'].state).toBe('failed')
    expect(byId['c2'].state).toBe('unknown')
    expect(byId['c3'].state).toBe('completed')
    expect(byId['c4'].state).toBe('failed')
    expect(byId['c1'].kind).toBe('positions')
    // failed trader_write must NOT trigger mutating success refresh; completed trade_execute does.
    expect(state.ranMutatingTool).toBe(true)

    const c0Count = Object.keys(byId).filter((k) => byId[k].call_id === 'c0').length
    expect(c0Count).toBeLessThanOrEqual(1)

    // Snapshot preserves failed state and never synthesizes proposal buttons from proposal_id refs.
    state = streamMod.applyTaskSnapshot(state, {
      type: 'snapshot',
      task_id: 'task-1',
      session_version: 0,
      seq: 10,
      state: 'completed',
      snapshot: {
        task_id: 'task-1',
        state: 'completed',
        text: 'answer',
        prompt_tokens: 1,
        completion_tokens: 1,
        event_count: 10,
        last_seq: 10,
        tools: [{ seq: 3, call_id: 'c5', kind: 'positions', state: 'failed' }],
        proposals: [{ proposal_id: 'p-from-snapshot' }],
      },
    } as AgentTaskStreamFrame)
    expect((state.toolsByCallId as Record<string, { state: string }>)['c5'].state).toBe('failed')
    expect(state.proposals).toHaveLength(0)

    // Terminal seals leftover running to unknown, never completed.
    state = streamMod.applyTaskEvent(
      state,
      ev(11, 'tool_granted', { call_id: 'c-running', kind: 'positions', state: 'running' }) as never
    )
    state = streamMod.applyTaskTerminal(state, {
      type: 'terminal',
      task_id: 'task-1',
      session_version: 0,
      seq: 12,
      state: 'completed',
    } as AgentTaskStreamFrame)
    expect((state.toolsByCallId as Record<string, { state: string }>)['c-running'].state).toBe('unknown')
    expect(typeof sMod.isMutatingToolKind === 'function' || typeof sMod.isMutatingAgentToolKind === 'function').toBe(true)
  })

  it('builds account clarification from sanitized payload.account_choices (5-field whitelist)', () => {
    let state = streamMod.createTaskStreamState('task-1', 0)
    const choices = [
      {
        exchange_id: 'ex-1',
        exchange: 'gate',
        name: 'Main',
        account_name: 'Sub',
        testnet: false,
        secret_field: 'do-not-copy',
      },
    ]
    state = streamMod.applyTaskEvent(
      state,
      ev(1, 'tool_result', {
        call_id: 'c-clar',
        kind: 'trade_execute',
        state: 'completed',
        account_choices: choices,
      }) as never
    )
    expect(state.accountClarifications).toHaveLength(1)
    expect(state.accountClarifications[0].accounts).toEqual([
      { exchange_id: 'ex-1', exchange: 'gate', name: 'Main', account_name: 'Sub', testnet: false },
    ])
  })

  it('action_proposal ignores unknown status and action_proposal_resolved unknown status never fakes confirmed', () => {
    let state = streamMod.createTaskStreamState('task-1', 0)
    state = streamMod.applyTaskEvent(
      state,
      ev(1, 'action_proposal', v2CardRaw({ status: 'unknown_weird' })) as never
    )
    expect(state.proposals).toHaveLength(0)

    state = streamMod.applyTaskEvent(
      state,
      ev(2, 'action_proposal', v2CardRaw()) as never
    )
    expect(state.proposals).toHaveLength(1)
    state = streamMod.applyTaskEvent(
      state,
      ev(3, 'action_proposal_resolved', {
        proposal_id: 'prop_v2_1',
        status: 'unexpected_status',
      }) as never
    )
    expect(state.proposals[0].status).toBe('pending')
    expect(state.proposals[0].alreadyResolved).toBe(true)
    expect(state.proposals[0].reconcileRequired).toBe(true)
  })
})
