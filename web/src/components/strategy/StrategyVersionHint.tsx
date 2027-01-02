import type { StrategyAffectedTrader } from '../../types'
import { t } from '../../i18n/translations'

interface StrategyVersionHintProps {
  // The latest saved version the hint is about.
  version: number
  affected?: StrategyAffectedTrader[]
  language: 'zh' | 'en'
}

// The one place that renders what a save means for the bound traders. The
// strategy editor and the trader config page both use it, so they show the
// same content for the same server state.
export function StrategyVersionHint({
  version,
  affected,
  language,
}: StrategyVersionHintProps) {
  const lines = (affected ?? []).flatMap((trader) => {
    const linesForTrader: string[] = []
    if (trader.pending) {
      linesForTrader.push(
        t('strategy.version.savedPending', language, {
          trader: trader.name,
          running: trader.running_version,
          latest: version,
        })
      )
    }
    if (!trader.can_start) {
      linesForTrader.push(
        t('strategy.version.startBlocked', language, {
          trader: trader.name,
          latest: version,
          reasons: trader.reasons.join('; '),
        })
      )
    }
    return linesForTrader
  })
  if (lines.length === 0) return null
  return (
    <div
      className="strategy-version-hint space-y-1 text-xs leading-5 text-muted-foreground"
      role="status"
    >
      {lines.map((line) => (
        <p key={line}>{line}</p>
      ))}
    </div>
  )
}
