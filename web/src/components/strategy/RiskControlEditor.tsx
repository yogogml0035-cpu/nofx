import { Shield, AlertTriangle } from 'lucide-react'
import type { RiskControlConfig } from '../../types'
import { riskControl, ts } from '../../i18n/strategy-translations'

interface RiskControlEditorProps {
  config: RiskControlConfig
  onChange: (config: RiskControlConfig) => void
  disabled?: boolean
  language: string
}

const inputClass =
  'w-20 rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text disabled:cursor-not-allowed disabled:opacity-50'
const sectionClass =
  'rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-deeper p-4'
const enforcedClass =
  'rounded-lg border border-nofx-success/30 bg-nofx-success/5 p-4'

export function RiskControlEditor({
  config,
  onChange,
  disabled,
  language,
}: RiskControlEditorProps) {
  const updateField = <K extends keyof RiskControlConfig>(
    key: K,
    value: RiskControlConfig[K]
  ) => {
    if (!disabled) {
      onChange({ ...config, [key]: value })
    }
  }

  return (
    <div className="space-y-6">
      {/* Position Limits */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <Shield className="h-5 w-5 text-nofx-gold" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(riskControl.positionLimits, language)}
          </h3>
        </div>

        <div className="mb-4 grid grid-cols-1 gap-4">
          <div className={enforcedClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(riskControl.maxPositions, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(riskControl.maxPositionsDesc, language)}
            </p>
            <div className="flex items-center gap-3">
              <span className="font-mono text-lg text-nofx-success">
                {config.max_positions ?? 3}
              </span>
              <span className="text-xs text-nofx-text-muted">
                System enforced
              </span>
            </div>
          </div>
        </div>

        {/* Trading Leverage (Exchange) */}
        <div className="mb-2">
          <p className="mb-2 text-xs font-medium text-nofx-gold">
            {ts(riskControl.tradingLeverage, language)}
          </p>
        </div>
        <div className="mb-4 grid grid-cols-2 gap-4">
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(riskControl.btcEthLeverage, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(riskControl.btcEthLeverageDesc, language)}
            </p>
            <div className="flex items-center gap-2">
              <input
                type="range"
                value={config.btc_eth_max_leverage ?? 5}
                onChange={(e) =>
                  updateField('btc_eth_max_leverage', parseInt(e.target.value))
                }
                disabled={disabled}
                min={1}
                max={20}
                className="flex-1 accent-nofx-gold disabled:cursor-not-allowed disabled:opacity-50"
              />
              <span className="w-12 text-center font-mono text-nofx-gold">
                {config.btc_eth_max_leverage ?? 5}x
              </span>
            </div>
          </div>

          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(riskControl.altcoinLeverage, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(riskControl.altcoinLeverageDesc, language)}
            </p>
            <div className="flex items-center gap-2">
              <input
                type="range"
                value={config.altcoin_max_leverage ?? 5}
                onChange={(e) =>
                  updateField('altcoin_max_leverage', parseInt(e.target.value))
                }
                disabled={disabled}
                min={1}
                max={20}
                className="flex-1 accent-nofx-gold disabled:cursor-not-allowed disabled:opacity-50"
              />
              <span className="w-12 text-center font-mono text-nofx-gold">
                {config.altcoin_max_leverage ?? 5}x
              </span>
            </div>
          </div>
        </div>

        {/* Position Percent (open notional = principal × percent, D23) */}
        <div className="mb-2">
          <p className="text-xs font-medium text-nofx-success">
            {ts(riskControl.positionPercent, language)}
          </p>
          <p className="mt-1 text-xs text-nofx-text-muted">
            {ts(riskControl.positionPercentDesc, language)}
          </p>
        </div>
        <div className="grid grid-cols-2 gap-4">
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(riskControl.positionPercentInput, language)}
            </label>
            <div className="flex items-center">
              <input
                type="number"
                // 旧配置可能存着 0/缺失：运行时会按默认 10% 处理，界面显示同一个值
                value={
                  config.position_percent && config.position_percent > 0
                    ? config.position_percent
                    : 10
                }
                onChange={(e) =>
                  updateField(
                    'position_percent',
                    parseFloat(e.target.value) || 10
                  )
                }
                disabled={disabled}
                min={1}
                max={20}
                step={0.1}
                className={inputClass}
              />
              <span className="ml-2 text-nofx-text-muted">%</span>
            </div>
          </div>
        </div>
      </div>

      {/* Risk Parameters */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <AlertTriangle className="h-5 w-5 text-nofx-danger" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(riskControl.riskParameters, language)}
          </h3>
        </div>

        <div className="grid grid-cols-2 gap-4">
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(riskControl.minRiskReward, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(riskControl.minRiskRewardDesc, language)}
            </p>
            <div className="flex items-center">
              <span className="text-nofx-text-muted">1:</span>
              <input
                type="number"
                value={config.min_risk_reward_ratio ?? 3}
                onChange={(e) =>
                  updateField(
                    'min_risk_reward_ratio',
                    parseFloat(e.target.value) || 3
                  )
                }
                disabled={disabled}
                min={1}
                max={10}
                step={0.5}
                className={`${inputClass} ml-2`}
              />
            </div>
          </div>

          <div className={enforcedClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(riskControl.maxMarginUsage, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(riskControl.maxMarginUsageDesc, language)}
            </p>
            <div className="flex items-center gap-2">
              <span className="w-12 text-center font-mono text-nofx-success">
                {Math.round((config.max_margin_usage ?? 0.9) * 100)}%
              </span>
              <span className="text-xs text-nofx-text-muted">
                System enforced
              </span>
            </div>
          </div>
        </div>
      </div>

      {/* Entry Requirements */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <Shield className="h-5 w-5 text-nofx-success" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(riskControl.entryRequirements, language)}
          </h3>
        </div>

        <div className="grid grid-cols-2 gap-4">
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(riskControl.minConfidence, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(riskControl.minConfidenceDesc, language)}
            </p>
            <div className="flex items-center gap-2">
              <input
                type="range"
                value={config.min_confidence ?? 75}
                onChange={(e) =>
                  updateField('min_confidence', parseInt(e.target.value))
                }
                disabled={disabled}
                min={50}
                max={100}
                className="flex-1 accent-nofx-success disabled:cursor-not-allowed disabled:opacity-50"
              />
              <span className="w-12 text-center font-mono text-nofx-success">
                {config.min_confidence ?? 75}
              </span>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
