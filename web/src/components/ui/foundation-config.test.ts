// @vitest-environment node
import { existsSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import { describe, expect, it } from 'vitest'
import viteConfig from '../../../vite.config'
import vitestConfig from '../../../vitest.config'
import postcssConfig from '../../../postcss.config.js'
import pkg from '../../../package.json'

if (!('window' in globalThis)) {
  ;(globalThis as Record<string, unknown>).window = globalThis
}

const expectedSrc = fileURLToPath(new URL('../../../src', import.meta.url))

function aliasEntries(config: unknown) {
  const alias = (config as { resolve?: { alias?: unknown } }).resolve?.alias
  if (Array.isArray(alias)) {
    return alias.map(
      (entry: { find: string | RegExp; replacement: string }) => ({
        find: String(entry.find),
        replacement: entry.replacement,
      })
    )
  }
  if (alias && typeof alias === 'object') {
    return Object.entries(alias).map(([find, replacement]) => ({
      find,
      replacement: String(replacement),
    }))
  }
  return []
}

describe('shadcn foundation config', () => {
  it('binds components.json aliases to the existing cn helper and component paths', () => {
    const componentsPath = fileURLToPath(
      new URL('../../../components.json', import.meta.url)
    )
    expect(existsSync(componentsPath)).toBe(true)
    const componentsJson = JSON.parse(readFileSync(componentsPath, 'utf8'))

    expect(componentsJson.tsx).toBe(true)
    expect(componentsJson.rsc).toBe(false)
    expect(componentsJson.tailwind.css).toBe('src/index.css')
    expect(componentsJson.aliases).toMatchObject({
      components: '@/components',
      utils: '@/lib/cn',
      ui: '@/components/ui',
      lib: '@/lib',
      hooks: '@/hooks',
    })
  })

  it('never creates a duplicate lib/utils.ts or a second cn helper package', () => {
    const utilsPath = fileURLToPath(
      new URL('../../lib/utils.ts', import.meta.url)
    )
    expect(existsSync(utilsPath)).toBe(false)
    expect(pkg.dependencies).not.toHaveProperty('cn')
    expect(pkg.dependencies).not.toHaveProperty('radix-ui')
  })

  it('resolves @ to src in tsconfig, vite config, and vitest mergeConfig', () => {
    const tsconfigPath = fileURLToPath(
      new URL('../../../tsconfig.json', import.meta.url)
    )
    const { config: tsconfig, error } = ts.readConfigFile(
      tsconfigPath,
      ts.sys.readFile
    )
    expect(error).toBeUndefined()
    const tsPaths = (tsconfig.compilerOptions.paths ?? {}) as Record<
      string,
      string[]
    >
    expect(tsPaths['@/*']?.map((p) => p.replace(/^\.\//, ''))).toEqual([
      'src/*',
    ])

    for (const cfg of [viteConfig, vitestConfig]) {
      const entries = aliasEntries(cfg)
      expect(entries).toContainEqual({ find: '@', replacement: expectedSrc })
    }
  })

  it('keeps the single @tailwindcss/postcss pipeline without @tailwindcss/vite', () => {
    expect(Object.keys(postcssConfig.plugins)).toEqual(['@tailwindcss/postcss'])
    expect(pkg.devDependencies).toHaveProperty('@tailwindcss/postcss')
    expect(pkg.devDependencies).not.toHaveProperty('@tailwindcss/vite')
    expect(pkg.dependencies).not.toHaveProperty('@tailwindcss/vite')
    expect(pkg.dependencies).toHaveProperty('tw-animate-css')
  })
})
