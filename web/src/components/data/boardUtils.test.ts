import { describe, expect, it } from 'vitest'
import {
  formatCompactNumber,
  formatFundingRate,
} from './boardUtils'

// 费率换算：Gate 原始小数 ×100 保留 4 位小数
describe('funding rate formatting', () => {
  it('converts raw decimal to percent with 4 decimals', () => {
    expect(formatFundingRate(0.000389)).toBe('0.0389%')
  })

  it('handles zero rate', () => {
    expect(formatFundingRate(0)).toBe('0.0000%')
  })

  it('handles negative rate', () => {
    expect(formatFundingRate(-0.00012)).toBe('-0.0120%')
  })

  it('returns dash for undefined/NaN', () => {
    expect(formatFundingRate(undefined)).toBe('—')
    expect(formatFundingRate(Number.NaN)).toBe('—')
  })
})

// 紧凑数字
describe('compact number formatting', () => {
  it('formats billions/millions/thousands', () => {
    expect(formatCompactNumber(3_600_000_000)).toBe('$3.6B')
    expect(formatCompactNumber(266_800_000)).toBe('$266.8M')
    expect(formatCompactNumber(84_800)).toBe('$84.8K')
    expect(formatCompactNumber(500)).toBe('$500')
  })

  it('returns dash for undefined', () => {
    expect(formatCompactNumber(undefined)).toBe('—')
  })
})
