import '@/components/ui/test-dom'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { WorkspaceRecoveryPanel } from './WorkspaceRecoveryPanel'
import type { WorkspaceRecoveryResponse } from '../../types'

const conflictRecovery: WorkspaceRecoveryResponse = {
  status: 'restricted',
  restricted_count: 2,
  failed_count: 0,
  conflict_count: 1,
  pending_count: 0,
  items: [
    {
      trader_id: 'tr-a',
      trader_name: 'Alpha',
      account_key: 'acct-a',
      phase: 'reconciling_fills',
      runtime_status: 'restricted',
      reason: 'multiple_desired_running',
      impact: 'acct-a:open',
      restricted_actions: ['open_long', 'open_short'],
    },
  ],
  conflicts: [
    {
      account_key: 'acct-a',
      exchange_name: 'Gate（sub）',
      conflict_kind: 'multiple_desired_running',
      reason: 'two traders marked running',
      impact: 'acct-a:new_risk',
      autonomous_writes_paused: true,
      candidates: [
        {
          trader_id: 'tr-a',
          trader_name: 'Alpha',
          desired_state: 'running',
          runtime_status: 'restricted',
          run_strategy_version: 2,
        },
        {
          trader_id: 'tr-b',
          trader_name: 'Bravo',
          desired_state: 'running',
          runtime_status: 'restricted',
          run_strategy_version: 1,
        },
      ],
    },
  ],
}

describe('WorkspaceRecoveryPanel', () => {
  it('supports stop-all candidates with zero writes before explicit confirmation and blocks double submit', async () => {
    let resolveCall: (() => void) | undefined
    const onResolve = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveCall = resolve
        })
    )

    render(
      <WorkspaceRecoveryPanel
        recovery={conflictRecovery}
        language="zh"
        onResolveConflict={onResolve}
      />
    )

    const panel = screen.getByTestId('workspace-recovery-panel')
    expect(panel).toHaveTextContent('自主写入已暂停')
    expect(panel).toHaveTextContent('受限动作：open_long, open_short')
    expect(onResolve).not.toHaveBeenCalled()

    const confirmBtn = within(panel).getByTestId('recovery-confirm-btn')
    expect(confirmBtn).toBeDisabled()

    fireEvent.click(within(panel).getByLabelText('停止全部候选'))
    expect(onResolve).not.toHaveBeenCalled()
    expect(confirmBtn).toBeEnabled()

    fireEvent.click(confirmBtn)
    fireEvent.click(confirmBtn)
    ;(confirmBtn as HTMLButtonElement).click()
    ;(confirmBtn as HTMLButtonElement).click()
    await waitFor(() => expect(onResolve).toHaveBeenCalledTimes(1))
    expect(onResolve).toHaveBeenCalledWith(
      expect.objectContaining({
        account_key: 'acct-a',
        keep_trader_id: null,
        stop_trader_ids: ['tr-a', 'tr-b'],
        request_id: expect.stringMatching(/^req-/),
      })
    )

    resolveCall?.()
    await waitFor(() => expect(confirmBtn).toBeEnabled())
  })

  it('renders nothing when recovery has no conflicts and no restricted/recovering/failed items', () => {
    const { container } = render(
      <WorkspaceRecoveryPanel
        recovery={{
          status: 'ready',
          restricted_count: 0,
          failed_count: 0,
          conflict_count: 0,
          pending_count: 0,
          items: [
            {
              trader_id: 'tr-a',
              phase: 'ready',
              runtime_status: 'running',
              reason: '',
            },
          ],
          conflicts: [],
        }}
        language="en"
      />
    )
    expect(container.firstChild).toBeNull()
  })

  it('keeps React keys and radio groups isolated when two conflicts share the same account_key', () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      const sameAccountRecovery: WorkspaceRecoveryResponse = {
        status: 'restricted',
        restricted_count: 2,
        failed_count: 0,
        conflict_count: 2,
        pending_count: 0,
        items: [],
        conflicts: [
          {
            account_key: 'acct-shared',
            exchange_name: 'Gate（sub）',
            conflict_kind: 'multiple_desired_running',
            reason: 'two traders marked running',
            impact: 'acct-shared:new_risk',
            autonomous_writes_paused: true,
            candidates: [
              {
                trader_id: 'tr-a',
                trader_name: 'Alpha',
                desired_state: 'running',
                runtime_status: 'restricted',
              },
              {
                trader_id: 'tr-b',
                trader_name: 'Bravo',
                desired_state: 'running',
                runtime_status: 'restricted',
              },
            ],
          },
          {
            account_key: 'acct-shared',
            exchange_name: 'Gate（sub）',
            conflict_kind: 'legacy_flag_conflict',
            reason: 'legacy running flag conflicts with stop evidence',
            impact: 'acct-shared:new_risk',
            autonomous_writes_paused: true,
            candidates: [
              {
                trader_id: 'tr-a',
                trader_name: 'Alpha',
                desired_state: 'running',
                runtime_status: 'restricted',
              },
            ],
          },
        ],
      }

      render(
        <WorkspaceRecoveryPanel
          recovery={sameAccountRecovery}
          language="zh"
          onResolveConflict={vi.fn()}
        />
      )

      const duplicateKeyLogs = consoleError.mock.calls.filter((args) =>
        args.join(' ').toLowerCase().includes('same key')
      )
      expect(duplicateKeyLogs).toEqual([])

      const groups = screen.getAllByRole('group')
      expect(groups).toHaveLength(2)

      const firstRadio = within(groups[0]).getByLabelText(/保留「Alpha」/)
      const secondRadio = within(groups[1]).getByLabelText('停止全部候选')
      expect(firstRadio.getAttribute('name')).not.toBe(
        secondRadio.getAttribute('name')
      )

      fireEvent.click(firstRadio)
      fireEvent.click(secondRadio)
      expect(firstRadio).toBeChecked()
      expect(secondRadio).toBeChecked()
    } finally {
      consoleError.mockRestore()
    }
  })

  it('constrains and wraps long sha256 impact and restricted-action badges on narrow viewports', () => {
    const longImpact = `${'a'.repeat(64)}:new_risk`
    render(
      <WorkspaceRecoveryPanel
        recovery={{
          status: 'restricted',
          restricted_count: 1,
          failed_count: 0,
          conflict_count: 1,
          pending_count: 0,
          items: [
            {
              trader_id: 'tr-a',
              trader_name: 'Alpha',
              account_key: 'a'.repeat(64),
              phase: 'reconciling_fills',
              runtime_status: 'restricted',
              reason: 'multiple_desired_running',
              impact: longImpact,
              restricted_actions: [
                'open_long',
                'open_short',
                'add_position',
                'autonomous_decision',
              ],
            },
          ],
          conflicts: [
            {
              account_key: 'a'.repeat(64),
              exchange_name: 'Gate',
              conflict_kind: 'multiple_desired_running',
              reason: 'two traders marked running',
              impact: longImpact,
              autonomous_writes_paused: true,
              candidates: [
                {
                  trader_id: 'tr-a',
                  trader_name: 'Alpha',
                  desired_state: 'running',
                  runtime_status: 'restricted',
                },
              ],
            },
          ],
        }}
        language="en"
        onResolveConflict={vi.fn()}
      />
    )

    const impactBadges = screen.getAllByText(`Impact: ${longImpact}`)
    expect(impactBadges).toHaveLength(2)
    for (const badge of impactBadges) {
      expect(badge.className).toContain('max-w-full')
      expect(badge.className).toContain('break-all')
    }

    const actionsBadge = screen.getByText(/Blocked actions:/i)
    expect(actionsBadge.className).toContain('max-w-full')
    expect(actionsBadge.className).toContain('break-words')
  })

  it('renders version_unverified conflicts as non-interactive guidance without submit controls', () => {
    const onResolve = vi.fn()
    render(
      <WorkspaceRecoveryPanel
        recovery={{
          status: 'restricted',
          restricted_count: 1,
          failed_count: 0,
          conflict_count: 1,
          pending_count: 0,
          items: [],
          conflicts: [
            {
              account_key: 'acct-ver',
              exchange_name: 'Gate',
              conflict_kind: 'version_unverified',
              reason: 'strategy version missing',
              impact: 'acct-ver:new_risk',
              autonomous_writes_paused: true,
              candidates: [
                {
                  trader_id: 'tr-a',
                  trader_name: 'Alpha',
                  desired_state: 'running',
                  runtime_status: 'restricted',
                },
              ],
            },
          ],
        }}
        language="en"
        onResolveConflict={onResolve}
      />
    )

    expect(screen.getByTestId('recovery-version-guidance')).toHaveTextContent(
      /cannot be resolved by keeping or stopping candidates/i
    )
    expect(screen.queryByRole('radio')).toBeNull()
    expect(screen.queryByTestId('recovery-confirm-btn')).toBeNull()
    expect(onResolve).not.toHaveBeenCalled()
  })
})
