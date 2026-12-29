import { describe, expect, it } from 'vitest'
import { getTraderColor, TRADER_COLORS } from './traderColors'

describe('getTraderColor', () => {
  it('binds color strictly to trader_id across array reordering and reversal', () => {
    const initial = [
      { trader_id: 'alpha-11111111' },
      { trader_id: 'bravo-22222222' },
      { trader_id: 'charlie-33333333' },
      { trader_id: 'delta-44444444' },
    ]
    const reversed = [...initial].reverse()
    const shuffled = [initial[2], initial[0], initial[3], initial[1]]

    for (const trader of initial) {
      const expected = getTraderColor(initial, trader.trader_id)
      expect(TRADER_COLORS).toContain(expected)
      expect(getTraderColor(reversed, trader.trader_id)).toBe(expected)
      expect(getTraderColor(shuffled, trader.trader_id)).toBe(expected)
      expect(getTraderColor([trader], trader.trader_id)).toBe(expected)
    }
  })

  it('produces identical colors across repeated calls with identical trader_id even if array is empty', () => {
    const withList = getTraderColor(
      [{ trader_id: 'seed-alpha' }, { trader_id: 'seed-bravo' }],
      'seed-bravo'
    )
    const withoutMatch = getTraderColor([], 'seed-bravo')
    expect(withoutMatch).toBe(withList)
  })
})
