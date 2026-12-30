// Gate 行情看板通用工具：费率换算、紧凑数字格式化。
// 排序与截断在服务端详情接口完成，客户端只按给定顺序渲染。

// Gate 原始小数 → 百分比字符串（0.000389 → "0.0389%"），保留 4 位小数
export function formatFundingRate(raw?: number): string {
  if (raw === undefined || raw === null || Number.isNaN(raw)) return '—'
  return `${(raw * 100).toFixed(4)}%`
}

// 紧凑数字格式化（复用 CoinSourceEditor 风格）
export function formatCompactNumber(value?: number): string {
  if (value === undefined || value === null || Number.isNaN(value)) return '—'
  if (value >= 1_000_000_000) return `$${(value / 1_000_000_000).toFixed(1)}B`
  if (value >= 1_000_000) return `$${(value / 1_000_000).toFixed(1)}M`
  if (value >= 1_000) return `$${(value / 1_000).toFixed(1)}K`
  return `$${value.toFixed(0)}`
}

// ISO 字符串 → 本地时区时间字符串
export function formatIsoTime(iso?: string | null): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleString()
}
