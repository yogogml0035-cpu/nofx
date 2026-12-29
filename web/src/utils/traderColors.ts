// Trader颜色配置 - 统一的颜色分配逻辑
// 用于 ComparisonChart 和 Leaderboard，确保颜色一致性

export const TRADER_COLORS = [
  '#60a5fa', // blue-400
  '#c084fc', // purple-400
  '#34d399', // emerald-400
  '#fb923c', // orange-400
  '#f472b6', // pink-400
  '#fbbf24', // amber-400
  '#38bdf8', // sky-400
  '#a78bfa', // violet-400
  '#4ade80', // green-400
  '#fb7185', // rose-400
]

function hashTraderId(traderId: string): number {
  let hash = 2166136261
  for (let i = 0; i < traderId.length; i += 1) {
    hash ^= traderId.charCodeAt(i)
    hash = Math.imul(hash, 16777619)
  }
  return hash >>> 0
}

/**
 * Derive a stable chart color strictly from trader_id so start/stop reordering
 * never changes a trader's line, dot, or tooltip color.
 */
export function getTraderColor(
  _traders: Array<{ trader_id: string }>,
  traderId: string
): string {
  if (!traderId) return TRADER_COLORS[0]
  return TRADER_COLORS[hashTraderId(traderId) % TRADER_COLORS.length]
}
