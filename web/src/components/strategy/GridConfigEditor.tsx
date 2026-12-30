import { Grid, DollarSign, TrendingUp, Shield, Compass } from 'lucide-react'
import type { GridStrategyConfig } from '../../types'
import { gridConfig, ts } from '../../i18n/strategy-translations'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

interface GridConfigEditorProps {
  config: GridStrategyConfig
  onChange: (config: GridStrategyConfig) => void
  disabled?: boolean
  language: string
}

// Default grid configuration
export const defaultGridConfig: GridStrategyConfig = {
  symbol: 'BTCUSDT',
  grid_count: 10,
  total_investment: 1000,
  leverage: 5,
  upper_price: 0,
  lower_price: 0,
  use_atr_bounds: true,
  atr_multiplier: 2.0,
  distribution: 'gaussian',
  max_drawdown_pct: 15,
  stop_loss_pct: 5,
  daily_loss_limit_pct: 10,
  use_maker_only: true,
  enable_direction_adjust: false,
  direction_bias_ratio: 0.7,
}

const inputClass =
  'w-full rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text focus:border-nofx-gold disabled:cursor-not-allowed disabled:opacity-50'
const inputClassSm =
  'w-32 rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text focus:border-nofx-gold disabled:cursor-not-allowed disabled:opacity-50'
const sectionClass =
  'rounded-lg border border-[rgba(25,36,52,0.14)] bg-nofx-bg-deeper p-4'
const toggleClass =
  'relative h-6 w-11 rounded-full bg-gray-200 transition-colors after:absolute after:left-[2px] after:top-[2px] after:h-5 after:w-5 after:rounded-full after:bg-white after:shadow after:transition-transform peer-checked:bg-nofx-gold peer-checked:after:translate-x-5 peer-focus-visible:ring-2 peer-focus-visible:ring-nofx-gold/40 peer-disabled:opacity-50'

export function GridConfigEditor({
  config,
  onChange,
  disabled,
  language,
}: GridConfigEditorProps) {
  const updateField = <K extends keyof GridStrategyConfig>(
    key: K,
    value: GridStrategyConfig[K]
  ) => {
    if (!disabled) {
      onChange({ ...config, [key]: value })
    }
  }

  return (
    <div className="space-y-6">
      {/* Trading Setup */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <DollarSign className="h-5 w-5 text-nofx-gold" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(gridConfig.tradingPair, language)}
          </h3>
        </div>

        <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
          {/* Symbol */}
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.symbol, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.symbolDesc, language)}
            </p>
            <Select
              value={config.symbol}
              onValueChange={(val) => updateField('symbol', val)}
              disabled={disabled}
            >
              <SelectTrigger
                aria-label={ts(gridConfig.symbol, language)}
                className="w-full"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {[
                  ['BTCUSDT', 'BTC/USDT'],
                  ['ETHUSDT', 'ETH/USDT'],
                  ['SOLUSDT', 'SOL/USDT'],
                  ['BNBUSDT', 'BNB/USDT'],
                  ['XRPUSDT', 'XRP/USDT'],
                  ['DOGEUSDT', 'DOGE/USDT'],
                ].map(([value, label]) => (
                  <SelectItem key={value} value={value}>
                    {label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          {/* Investment */}
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.totalInvestment, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.totalInvestmentDesc, language)}
            </p>
            <input
              type="number"
              value={config.total_investment}
              onChange={(e) =>
                updateField(
                  'total_investment',
                  parseFloat(e.target.value) || 1000
                )
              }
              disabled={disabled}
              min={100}
              step={100}
              className={inputClass}
            />
          </div>

          {/* Leverage */}
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.leverage, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.leverageDesc, language)}
            </p>
            <input
              type="number"
              value={config.leverage}
              onChange={(e) =>
                updateField('leverage', parseInt(e.target.value) || 5)
              }
              disabled={disabled}
              min={1}
              max={5}
              className={inputClass}
            />
          </div>
        </div>
      </div>

      {/* Grid Parameters */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <Grid className="h-5 w-5 text-nofx-gold" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(gridConfig.gridParameters, language)}
          </h3>
        </div>

        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {/* Grid Count */}
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.gridCount, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.gridCountDesc, language)}
            </p>
            <input
              type="number"
              value={config.grid_count}
              onChange={(e) =>
                updateField('grid_count', parseInt(e.target.value) || 10)
              }
              disabled={disabled}
              min={5}
              max={50}
              className={inputClass}
            />
          </div>

          {/* Distribution */}
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.distribution, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.distributionDesc, language)}
            </p>
            <Select
              value={config.distribution}
              onValueChange={(val) =>
                updateField(
                  'distribution',
                  val as 'uniform' | 'gaussian' | 'pyramid'
                )
              }
              disabled={disabled}
            >
              <SelectTrigger
                aria-label={ts(gridConfig.distribution, language)}
                className="w-full"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="uniform">
                  {ts(gridConfig.uniform, language)}
                </SelectItem>
                <SelectItem value="gaussian">
                  {ts(gridConfig.gaussian, language)}
                </SelectItem>
                <SelectItem value="pyramid">
                  {ts(gridConfig.pyramid, language)}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>
      </div>

      {/* Price Bounds */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <TrendingUp className="h-5 w-5 text-nofx-gold" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(gridConfig.priceBounds, language)}
          </h3>
        </div>

        {/* ATR Toggle */}
        <div className={`${sectionClass} mb-4`}>
          <div className="flex items-center justify-between">
            <div>
              <label className="block text-sm text-nofx-text">
                {ts(gridConfig.useAtrBounds, language)}
              </label>
              <p className="text-xs text-nofx-text-muted">
                {ts(gridConfig.useAtrBoundsDesc, language)}
              </p>
            </div>
            <label className="relative inline-flex cursor-pointer items-center">
              <input
                type="checkbox"
                checked={config.use_atr_bounds}
                onChange={(e) =>
                  updateField('use_atr_bounds', e.target.checked)
                }
                disabled={disabled}
                aria-label={ts(gridConfig.useAtrBounds, language)}
                className="peer sr-only"
              />
              <div className={toggleClass} />
            </label>
          </div>
        </div>

        {config.use_atr_bounds ? (
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.atrMultiplier, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.atrMultiplierDesc, language)}
            </p>
            <input
              type="number"
              value={config.atr_multiplier}
              onChange={(e) =>
                updateField('atr_multiplier', parseFloat(e.target.value) || 2.0)
              }
              disabled={disabled}
              min={1}
              max={5}
              step={0.5}
              className={inputClassSm}
            />
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div className={sectionClass}>
              <label className="mb-1 block text-sm text-nofx-text">
                {ts(gridConfig.upperPrice, language)}
              </label>
              <p className="mb-2 text-xs text-nofx-text-muted">
                {ts(gridConfig.upperPriceDesc, language)}
              </p>
              <input
                type="number"
                value={config.upper_price}
                onChange={(e) =>
                  updateField('upper_price', parseFloat(e.target.value) || 0)
                }
                disabled={disabled}
                min={0}
                step={0.01}
                className={inputClass}
              />
            </div>
            <div className={sectionClass}>
              <label className="mb-1 block text-sm text-nofx-text">
                {ts(gridConfig.lowerPrice, language)}
              </label>
              <p className="mb-2 text-xs text-nofx-text-muted">
                {ts(gridConfig.lowerPriceDesc, language)}
              </p>
              <input
                type="number"
                value={config.lower_price}
                onChange={(e) =>
                  updateField('lower_price', parseFloat(e.target.value) || 0)
                }
                disabled={disabled}
                min={0}
                step={0.01}
                className={inputClass}
              />
            </div>
          </div>
        )}
      </div>

      {/* Risk Control */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <Shield className="h-5 w-5 text-nofx-gold" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(gridConfig.riskControl, language)}
          </h3>
        </div>

        <div className="mb-4 grid grid-cols-1 gap-4 md:grid-cols-3">
          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.maxDrawdown, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.maxDrawdownDesc, language)}
            </p>
            <input
              type="number"
              value={config.max_drawdown_pct}
              onChange={(e) =>
                updateField(
                  'max_drawdown_pct',
                  parseFloat(e.target.value) || 15
                )
              }
              disabled={disabled}
              min={5}
              max={50}
              className={inputClass}
            />
          </div>

          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.stopLoss, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.stopLossDesc, language)}
            </p>
            <input
              type="number"
              value={config.stop_loss_pct}
              onChange={(e) =>
                updateField('stop_loss_pct', parseFloat(e.target.value) || 5)
              }
              disabled={disabled}
              min={1}
              max={20}
              className={inputClass}
            />
          </div>

          <div className={sectionClass}>
            <label className="mb-1 block text-sm text-nofx-text">
              {ts(gridConfig.dailyLossLimit, language)}
            </label>
            <p className="mb-2 text-xs text-nofx-text-muted">
              {ts(gridConfig.dailyLossLimitDesc, language)}
            </p>
            <input
              type="number"
              value={config.daily_loss_limit_pct}
              onChange={(e) =>
                updateField(
                  'daily_loss_limit_pct',
                  parseFloat(e.target.value) || 10
                )
              }
              disabled={disabled}
              min={1}
              max={30}
              className={inputClass}
            />
          </div>
        </div>

        {/* Maker Only Toggle */}
        <div className={sectionClass}>
          <div className="flex items-center justify-between">
            <div>
              <label className="block text-sm text-nofx-text">
                {ts(gridConfig.useMakerOnly, language)}
              </label>
              <p className="text-xs text-nofx-text-muted">
                {ts(gridConfig.useMakerOnlyDesc, language)}
              </p>
            </div>
            <label className="relative inline-flex cursor-pointer items-center">
              <input
                type="checkbox"
                checked={config.use_maker_only}
                onChange={(e) =>
                  updateField('use_maker_only', e.target.checked)
                }
                disabled={disabled}
                aria-label={ts(gridConfig.useMakerOnly, language)}
                className="peer sr-only"
              />
              <div className={toggleClass} />
            </label>
          </div>
        </div>
      </div>

      {/* Direction Auto-Adjust */}
      <div>
        <div className="mb-4 flex items-center gap-2">
          <Compass className="h-5 w-5 text-nofx-gold" />
          <h3 className="text-sm font-semibold text-nofx-text">
            {ts(gridConfig.directionAdjust, language)}
          </h3>
        </div>

        {/* Enable Toggle */}
        <div className={`${sectionClass} mb-4`}>
          <div className="flex items-center justify-between">
            <div>
              <label className="block text-sm text-nofx-text">
                {ts(gridConfig.enableDirectionAdjust, language)}
              </label>
              <p className="text-xs text-nofx-text-muted">
                {ts(gridConfig.enableDirectionAdjustDesc, language)}
              </p>
            </div>
            <label className="relative inline-flex cursor-pointer items-center">
              <input
                type="checkbox"
                checked={config.enable_direction_adjust ?? false}
                onChange={(e) =>
                  updateField('enable_direction_adjust', e.target.checked)
                }
                disabled={disabled}
                aria-label={ts(gridConfig.enableDirectionAdjust, language)}
                className="peer sr-only"
              />
              <div className={toggleClass} />
            </label>
          </div>
        </div>

        {config.enable_direction_adjust && (
          <>
            {/* Direction Modes Explanation */}
            <div className="mb-4 rounded-lg border border-nofx-gold/20 bg-nofx-gold/5 p-4">
              <p className="mb-2 text-xs font-medium text-nofx-gold">
                📊 {ts(gridConfig.directionModes, language)}
              </p>
              <div className="grid grid-cols-1 gap-2 text-xs text-nofx-text-muted md:grid-cols-2">
                <div>• {ts(gridConfig.modeNeutral, language)}</div>
                <div>
                  •{' '}
                  <span className="text-nofx-success">
                    {ts(gridConfig.modeLongBias, language)}
                  </span>
                </div>
                <div>
                  •{' '}
                  <span className="text-nofx-success">
                    {ts(gridConfig.modeLong, language)}
                  </span>
                </div>
                <div>
                  •{' '}
                  <span className="text-nofx-danger">
                    {ts(gridConfig.modeShortBias, language)}
                  </span>
                </div>
                <div>
                  •{' '}
                  <span className="text-nofx-danger">
                    {ts(gridConfig.modeShort, language)}
                  </span>
                </div>
              </div>
              <p className="mt-3 border-t border-[rgba(25,36,52,0.14)] pt-2 text-xs text-nofx-text-muted">
                💡 {ts(gridConfig.directionExplain, language)}
              </p>
            </div>

            {/* Bias Strength */}
            <div className={sectionClass}>
              <label className="mb-1 block text-sm text-nofx-text">
                {ts(gridConfig.directionBiasRatio, language)} (X)
              </label>
              <p className="mb-1 text-xs text-nofx-text-muted">
                {ts(gridConfig.directionBiasRatioDesc, language)}
              </p>
              <p className="mb-3 text-xs text-nofx-gold">
                {ts(gridConfig.directionBiasExplain, language)}
              </p>
              <div className="flex items-center gap-3">
                <input
                  type="range"
                  value={(config.direction_bias_ratio ?? 0.7) * 100}
                  onChange={(e) =>
                    updateField(
                      'direction_bias_ratio',
                      parseInt(e.target.value) / 100
                    )
                  }
                  disabled={disabled}
                  min={55}
                  max={90}
                  step={5}
                  className="h-2 flex-1 cursor-pointer appearance-none rounded-lg bg-nofx-bg-deeper accent-nofx-gold"
                />
                <span className="w-20 text-right font-mono text-sm text-nofx-gold">
                  X = {Math.round((config.direction_bias_ratio ?? 0.7) * 100)}%
                </span>
              </div>
              <div className="mt-2 grid grid-cols-2 gap-2 text-xs">
                <div className="rounded border border-nofx-success/20 bg-nofx-success/5 p-2">
                  <span className="text-nofx-success">Long Bias: </span>
                  <span className="text-nofx-text">
                    {Math.round((config.direction_bias_ratio ?? 0.7) * 100)}%{' '}
                    {ts(gridConfig.buy, language)} +{' '}
                    {Math.round(
                      (1 - (config.direction_bias_ratio ?? 0.7)) * 100
                    )}
                    % {ts(gridConfig.sell, language)}
                  </span>
                </div>
                <div className="rounded border border-nofx-danger/20 bg-nofx-danger/5 p-2">
                  <span className="text-nofx-danger">Short Bias: </span>
                  <span className="text-nofx-text">
                    {Math.round(
                      (1 - (config.direction_bias_ratio ?? 0.7)) * 100
                    )}
                    % {ts(gridConfig.buy, language)} +{' '}
                    {Math.round((config.direction_bias_ratio ?? 0.7) * 100)}%{' '}
                    {ts(gridConfig.sell, language)}
                  </span>
                </div>
              </div>
            </div>
          </>
        )}
      </div>
    </div>
  )
}
