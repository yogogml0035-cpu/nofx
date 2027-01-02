// @vitest-environment node
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import postcss from 'postcss'
import tailwindPostcss from '@tailwindcss/postcss'
import { beforeAll, describe, expect, it } from 'vitest'

if (!('window' in globalThis)) {
  ;(globalThis as Record<string, unknown>).window = globalThis
}

function channelLuminance(channel: number): number {
  const srgb = channel / 255
  return srgb <= 0.04045 ? srgb / 12.92 : Math.pow((srgb + 0.055) / 1.055, 2.4)
}

function relativeLuminance(hex: string): number {
  const normalized = hex.replace('#', '')
  const r = parseInt(normalized.slice(0, 2), 16)
  const g = parseInt(normalized.slice(2, 4), 16)
  const b = parseInt(normalized.slice(4, 6), 16)
  return (
    0.2126 * channelLuminance(r) +
    0.7152 * channelLuminance(g) +
    0.0722 * channelLuminance(b)
  )
}

function contrastRatio(fg: string, bg: string): number {
  const l1 = relativeLuminance(fg)
  const l2 = relativeLuminance(bg)
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05)
}

const cssPath = fileURLToPath(new URL('../../index.css', import.meta.url))

let compiledCss = ''
let customProps: Record<string, string> = {}

beforeAll(async () => {
  const source =
    readFileSync(cssPath, 'utf8') +
    '\n@source inline("bg-primary bg-card bg-popover bg-background bg-destructive bg-success bg-muted bg-secondary bg-accent text-foreground text-primary-foreground text-destructive-foreground text-success-foreground text-muted-foreground text-accent-foreground border-border border-input ring-ring animate-in fade-in-0 zoom-in-95");\n'
  const result = await postcss([tailwindPostcss()]).process(source, {
    from: cssPath,
  })
  compiledCss = result.css
  const props: Record<string, string> = {}
  postcss.parse(compiledCss).walkDecls((decl) => {
    if (decl.prop.startsWith('--color-')) {
      props[decl.prop] = decl.value.trim().toLowerCase()
    }
  })
  customProps = props
}, 30000)

describe('Flow light semantic tokens', () => {
  it('maps every required semantic color variable to the exact Flow palette', () => {
    const expected: Record<string, string> = {
      '--color-primary': '#295be8',
      '--color-background': '#f6f8fc',
      '--color-card': '#ffffff',
      '--color-popover': '#ffffff',
      '--color-foreground': '#192434',
      '--color-muted-foreground': '#637087',
      '--color-border': '#e3e8f1',
      '--color-success': '#2e8b57',
      '--color-destructive': '#d6433a',
    }
    for (const [name, hex] of Object.entries(expected)) {
      expect(customProps[name], name).toBe(hex)
    }
  })

  it('generates Tailwind v4 utilities bound to semantic tokens and tw-animate-css', () => {
    for (const selector of [
      '.bg-primary',
      '.bg-card',
      '.bg-popover',
      '.bg-background',
      '.text-muted-foreground',
      '.border-border',
      '.bg-destructive',
      '.bg-success',
      '.animate-in',
      '.fade-in-0',
      '.zoom-in-95',
    ]) {
      expect(compiledCss).toContain(selector)
    }
  })

  it('removes legacy nofx custom-props color aliases after migration', () => {
    const legacyKeys = Object.keys(customProps).filter(
      (k) => k.startsWith('--color-') && k.includes('-nofx-')
    )
    expect(legacyKeys).toEqual([])
    const source = readFileSync(cssPath, 'utf8')
    expect(source).not.toMatch(/--color-nofx-/)
    expect(source).not.toMatch(/#fcd535/i)
    expect(source).not.toMatch(/rgba\(\s*252\s*,\s*213\s*,\s*53/i)
    expect(source).not.toMatch(/\.btn-primary-glow/)
    expect(source).not.toMatch(/\.glass\s*\{/)
    for (const name of [
      '--glow-primary',
      '--glow-accent',
      '--glow-text',
      '--glass-bg',
      '--panel-border-hover',
      '--text-disabled',
      '--shadow-glow',
    ]) {
      expect(source, name).not.toContain(name)
    }
    for (const cls of [
      'animate-marquee',
      'animate-fade-in',
      'animate-slide-in',
      'animate-scale-in',
      'binance-card-no-hover',
      'mask-linear-fade',
      'divider',
    ]) {
      expect(source, cls).not.toContain('.' + cls)
    }
  })

  it('meets WCAG AA 4.5:1 contrast for muted text on canvas and card surfaces', () => {
    const muted = customProps['--color-muted-foreground']
    expect(muted).toBeTruthy()
    expect(contrastRatio(muted, '#f6f8fc')).toBeGreaterThanOrEqual(4.5)
    expect(contrastRatio(muted, '#ffffff')).toBeGreaterThanOrEqual(4.5)
    expect(
      contrastRatio(muted, customProps['--color-muted'] ?? '#f6f8fc')
    ).toBeGreaterThanOrEqual(4.5)
  })

  it('meets WCAG AA 4.5:1 contrast on primary, destructive, and success foreground pairs', () => {
    for (const role of ['primary', 'destructive', 'success'] as const) {
      const bg = customProps[`--color-${role}`]
      const fg = customProps[`--color-${role}-foreground`]
      expect(fg, `--color-${role}-foreground`).toBeTruthy()
      expect(contrastRatio(fg, bg), `${role} pair`).toBeGreaterThanOrEqual(4.5)
    }
  })
})
