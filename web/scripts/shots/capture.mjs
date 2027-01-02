#!/usr/bin/env node
/* global URL, console, localStorage, process, window */
// Capture full-page NOFX screenshots at 1440x900 (--viewport WxH overrides).
// Mock mode intercepts **/api/** and serves JSON fixtures; no backend is needed.
// Each capture records console.error and pageerror entries in manifest.json
// and manifest.md; any entry is a warning and fails the run.
//
// npm --prefix web run shots -- \
//   --base-url http://127.0.0.1:3102 \
//   --out ../scratch/upstream-uiux-sync/shots/<ticket>/en \
//   --lang en \
//   --email trader@example.test --password '<password>' \
//   --mock scripts/shots/fixtures \
//   --pages landing,login,traders,dashboard
// --zoom z (default 1) uses effective CSS viewport (width/z x height/z) and deviceScaleFactor z.
// --config-state initialized|uninitialized (default initialized) selects config mock expectations.

import { chromium } from 'playwright'
import { parseArgs } from 'node:util'
import { mkdir, readdir, readFile, stat, writeFile } from 'node:fs/promises'
import path from 'node:path'

const DEFAULT_VIEWPORT = { width: 1440, height: 900 }

function parseViewport(value) {
  if (!value) return DEFAULT_VIEWPORT
  const match = /^(\d+)x(\d+)$/.exec(value)
  if (!match) throw new Error(`--viewport must look like 1440x900, got ${value}`)
  return { width: Number(match[1]), height: Number(match[2]) }
}

const PAGES = [
  {
    key: 'setup',
    path: '/setup',
    auth: 'guest',
    expected: '/setup',
    mockExpected: '/login',
    mockUninitializedExpected: '/setup',
    uninitializedRequireSelectors: [
      '[data-testid="setup-form"]',
      'input[type="email"]',
    ],
    uninitializedForbidSelectors: [
      '[data-testid="registration-closed"]',
    ],
  },
  {
    key: 'landing',
    path: '/',
    auth: 'guest',
    expected: '/',
    forbidSelectors: ['a[href="/register"]'],
  },
  { key: 'login', path: '/login', auth: 'guest', expected: '/login' },
  {
    key: 'register',
    path: '/register',
    auth: 'guest',
    expected: '/register',
    requireSelectors: ['[data-testid="registration-closed"]'],
    forbidSelectors: ['input[type="password"]'],
    mockUninitializedExpected: '/register',
    uninitializedRequireSelectors: [
      'input[type="email"]',
      'input[type="password"]',
    ],
    uninitializedForbidSelectors: [
      '[data-testid="registration-closed"]',
    ],
  },
  {
    key: 'reset-password',
    path: '/reset-password',
    auth: 'guest',
    expected: '/reset-password',
  },
  { key: 'faq', path: '/faq', auth: 'guest', expected: '/faq' },
  {
    key: 'traders-guest',
    path: '/traders',
    auth: 'guest',
    expected: '/traders',
  },
  {
    key: 'dashboard-guest',
    path: '/dashboard',
    auth: 'guest',
    expected: '/dashboard',
    expectedHeading: '404',
  },
  {
    key: 'strategy-guest',
    path: '/strategy',
    auth: 'guest',
    expected: '/strategy',
  },
  {
    key: 'competition-guest',
    path: '/competition',
    auth: 'guest',
    expected: '/competition',
    expectedHeading: '404',
  },
  {
    key: 'settings-guest',
    path: '/settings',
    auth: 'guest',
    expected: '/login',
  },
  {
    key: 'not-found',
    path: '/t01-page-not-found',
    auth: 'guest',
    expected: '/t01-page-not-found',
    expectedHeading: '404',
  },
  { key: 'traders', path: '/traders', auth: 'user', expected: '/traders' },
  {
    key: 'dashboard',
    path: '/dashboard',
    auth: 'user',
    expected: '/dashboard',
    expectedHeading: '404',
  },
  { key: 'strategy', path: '/strategy', auth: 'user', expected: '/strategy' },
  {
    key: 'strategy-coins',
    path: '/strategy',
    auth: 'user',
    expected: '/strategy',
    action: 'strategy-coins',
  },
  {
    key: 'competition',
    path: '/competition',
    auth: 'user',
    expected: '/competition',
    expectedHeading: '404',
  },
  { key: 'settings', path: '/settings', auth: 'user', expected: '/settings' },
  {
    key: 'settings-models',
    path: '/settings',
    auth: 'user',
    expected: '/settings',
    action: 'settings-models',
  },
  {
    key: 'settings-exchanges',
    path: '/settings',
    auth: 'user',
    expected: '/settings',
    action: 'settings-exchanges',
  },
  {
    key: 'settings-telegram',
    path: '/settings',
    auth: 'user',
    expected: '/settings',
    action: 'settings-telegram',
  },
  {
    key: 'telegram-modal',
    path: '/settings',
    auth: 'user',
    expected: '/settings',
    action: 'telegram-modal',
  },
  {
    key: 'trader-config',
    path: '/traders',
    auth: 'user',
    expected: '/traders',
    action: 'create-trader',
  },
  {
    key: 'model-modal',
    path: '/settings',
    auth: 'user',
    expected: '/settings',
    action: 'add-model',
  },
  {
    key: 'exchange-modal',
    path: '/settings',
    auth: 'user',
    expected: '/settings',
    action: 'add-exchange',
  },
  {
    key: 'handover-modal',
    path: '/traders',
    auth: 'user',
    expected: '/traders',
    action: 'open-handover-modal',
  },
  {
    key: 'workspace-positions',
    path: '/workspace',
    auth: 'user',
    expected: '/workspace',
  },
  {
    key: 'workspace-trader',
    path: '/workspace?trader=t01-trader-0001',
    auth: 'user',
    expected: '/workspace',
  },
  {
    key: 'workspace-notouch-modal',
    path: '/workspace?trader=t01-trader-0001',
    auth: 'user',
    expected: '/workspace',
    action: 'open-notouch-modal',
  },
  {
    key: 'agent-guest-404',
    path: '/agent',
    auth: 'guest',
    expected: '/agent',
    expectedHeading: '404',
  },
  {
    key: 'data-guest-404',
    path: '/data',
    auth: 'guest',
    expected: '/data',
    expectedHeading: '404',
  },
  {
    key: 'agent-user-404',
    path: '/agent',
    auth: 'user',
    expected: '/agent',
    expectedHeading: '404',
  },
  {
    key: 'data-user-404',
    path: '/data',
    auth: 'user',
    expected: '/data',
    expectedHeading: '404',
  },
]

const FIXTURE_ROUTES = [
  ['POST', '/api/login', 'auth/login.json'],
  ['POST', '/api/register', 'auth/register.json'],
  ['GET', '/api/config', 'system-config.json'],
  ['GET', '/api/crypto/config', 'crypto-config.json'],
  ['GET', '/api/status', 'status.json'],
  ['GET', '/api/account', 'account.json'],
  ['GET', '/api/positions/history', 'positions-history.json'],
  ['GET', '/api/positions', 'positions.json'],
  ['GET', '/api/decisions/latest', 'decisions-latest.json'],
  ['GET', '/api/decisions', 'decisions.json'],
  ['GET', '/api/my-traders', 'traders.json'],
  ['GET', '/api/traders', 'traders.json'],
  ['GET', '/api/workspace/summary', 'workspace/summary.json'],
  ['GET', /^\/api\/traders\/[^/]+\/start-context$/, 'start-context.json'],
  ['POST', /^\/api\/traders\/[^/]+\/start$/, 'start-confirm.json'],
  [
    'POST',
    /^\/api\/traders\/[^/]+\/positions\/[^/]+\/management$/,
    'position-management.json',
  ],
  ['GET', /^\/api\/traders\/[^/]+\/config$/, 'trader-config.json'],
  ['GET', /^\/api\/traders\/[^/]+\/public-config$/, 'trader-config.json'],
  ['GET', /^\/api\/traders\/[^/]+\/grid-risk$/, 'grid-risk.json'],
  ['GET', '/api/exchanges', 'exchanges.json'],
  ['GET', '/api/exchanges/account-state', 'exchange-account-state.json'],
  ['GET', '/api/supported-exchanges', 'supported-exchanges.json'],
  ['GET', '/api/models', 'models.json'],
  ['GET', '/api/supported-models', 'supported-models.json'],
  ['GET', '/api/strategies', 'strategies.json'],
  ['GET', '/api/strategies/default-config', 'strategy-default-config.json'],
  ['GET', /^\/api\/strategies\/[^/]+$/, 'strategy.json'],
  ['GET', '/api/symbols', 'symbols.json'],
  ['GET', '/api/agent/session', 'agent/session.json'],
  ['GET', '/api/agent/preferences', 'agent/preferences.json'],
  ['POST', '/api/agent/preferences', 'agent/preferences.json'],
  ['DELETE', /^\/api\/agent\/preferences\/[^/]+$/, 'agent/preferences.json'],
  ['GET', '/api/telegram', 'telegram.json'],
  ['GET', '/api/prompt-templates', 'prompt-templates.json'],
  ['POST', '/api/workspace/equity-history-batch', 'equity-history-batch.json'],
  ['GET', '/api/klines', 'klines.json'],
  ['GET', '/api/server-ip', 'server-ip.json'],
  ['POST', '/api/strategies/estimate-tokens', 'strategy-estimate-tokens.json'],
]

function parsePages(value) {
  if (!value) return PAGES.map((page) => page.key)
  const keys = value
    .split(',')
    .map((key) => key.trim())
    .filter(Boolean)
  const known = new Set(PAGES.map((page) => page.key))
  for (const key of keys) {
    if (!known.has(key)) throw new Error(`Unknown --pages key: ${key}`)
  }
  return keys
}

function resolveFixture(method, apiPath) {
  for (const [routeMethod, routePath, fixture] of FIXTURE_ROUTES) {
    if (routeMethod !== method) continue
    if (
      typeof routePath === 'string'
        ? routePath === apiPath
        : routePath.test(apiPath)
    ) {
      return fixture
    }
  }
  return null
}

async function installMock(context, mockDir, network, apiOrigin) {
  await context.route(
    (url) => url.origin === apiOrigin && url.pathname.startsWith('/api/'),
    async (route) => {
      const request = route.request()
      const apiPath = new URL(request.url()).pathname
      const method = request.method()
      const fixture = resolveFixture(method, apiPath)
      if (!fixture) {
        network.push({ method, path: apiPath, status: 404, fixture: null })
        await route.fulfill({
          status: 404,
          contentType: 'application/json',
          body: JSON.stringify({
            error: `No fixture for ${method} ${apiPath}`,
          }),
        })
        return
      }
      try {
        const body = await readFile(path.join(mockDir, fixture), 'utf8')
        network.push({ method, path: apiPath, status: 200, fixture })
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body,
        })
      } catch (error) {
        network.push({
          method,
          path: apiPath,
          status: 500,
          fixture,
          error: String(error),
        })
        await route.fulfill({
          status: 500,
          contentType: 'application/json',
          body: JSON.stringify({ error: `Fixture read failed: ${fixture}` }),
        })
      }
    }
  )
}

async function clickTab(page, name) {
  await page.getByRole('tab', { name }).first().click()
  await page.waitForTimeout(500)
}

async function clickIfEnabled(page, name) {
  const target = page.getByRole('button', { name }).first()
  await target.waitFor({ state: 'visible', timeout: 5000 })
  if (await target.isDisabled()) return `button ${name} is disabled`
  await target.click()
  await page.waitForTimeout(700)
  return null
}

const ACTIONS = {
  async 'strategy-coins'(page) {
    const btn = page
      .getByRole('button', { name: /Coin Source|币种来源/i })
      .first()
    await btn.waitFor({ state: 'visible', timeout: 5000 })
    await btn.click()
    await page.waitForTimeout(700)
    return null
  },
  async 'telegram-modal'(page) {
    await clickTab(page, /Telegram/i)
    const btn = page
      .getByRole('button', { name: /Configure Telegram|配置 Telegram/i })
      .first()
    await btn.waitFor({ state: 'visible', timeout: 5000 })
    await btn.click()
    await page.waitForTimeout(700)
    return null
  },
  async 'settings-models'(page) {
    await clickTab(page, /AI Models|AI 模型/i)
    return null
  },
  async 'settings-exchanges'(page) {
    await clickTab(page, /Exchanges|交易所/i)
    return null
  },
  async 'settings-telegram'(page) {
    if ((await page.getByRole('tab', { name: /Telegram/i }).count()) === 0) {
      return 'Telegram tab not present'
    }
    await clickTab(page, /Telegram/i)
    return null
  },
  async 'create-trader'(page) {
    const autopilot = page.getByRole('button', { name: /Autopilot/i }).first()
    if (await autopilot.count()) {
      await autopilot.click().catch(() => {})
      await page.waitForTimeout(400)
    }
    const create = page
      .getByRole('button', { name: /create|创建/i })
      .first()
    if ((await create.count()) && !(await create.isDisabled())) {
      await create.click()
      await page.waitForTimeout(700)
      return null
    }
    const edit = page.getByRole('button', { name: /^(edit|编辑)$/i }).first()
    if ((await edit.count()) && !(await edit.isDisabled())) {
      await edit.click()
      await page.waitForTimeout(700)
      return null
    }
    return 'no enabled create/edit trader button'
  },
  async 'add-model'(page) {
    await clickTab(page, /AI Models|AI 模型/i)
    return clickIfEnabled(page, /Add Model|添加模型/i)
  },
  async 'add-exchange'(page) {
    await clickTab(page, /Exchanges|交易所/i)
    return clickIfEnabled(page, /Add Exchange|添加交易所/i)
  },
  async 'open-handover-modal'(page) {
    const startBtn = page.getByRole('button', { name: /^(Start|启动)$/i }).first()
    await startBtn.waitFor({ state: 'visible', timeout: 5000 })
    await startBtn.click()
    await page.getByTestId('start-handover-modal').waitFor({
      state: 'visible',
      timeout: 5000,
    })
    return null
  },
  async 'open-notouch-modal'(page) {
    const trigger = page
      .getByRole('button', { name: /^(更多操作|More actions)$/i })
      .first()
    await trigger.waitFor({ state: 'visible', timeout: 5000 })
    await trigger.click()
    const item = page
      .getByRole('menuitem', { name: /^(No-touch|限时禁动)$/i })
      .first()
    await item.waitFor({ state: 'visible', timeout: 5000 })
    await item.click()
    await page.getByTestId('notouch-dialog').waitFor({
      state: 'visible',
      timeout: 5000,
    })
    return null
  },
}

async function getToken(page) {
  return page.evaluate(() => localStorage.getItem('auth_token'))
}

async function loginUser(page, baseUrl, email, password) {
  await page.goto(`${baseUrl}/login`, { waitUntil: 'domcontentloaded' })
  await page.fill('input[type="email"]', email)
  await page.fill('input[type="password"]', password)
  await page.locator('button[type="submit"]').click()
  await page.waitForURL((url) => !url.pathname.startsWith('/login'), {
    timeout: 20000,
  })
  await page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {})
  if (!(await getToken(page)))
    throw new Error('Login did not produce auth_token')
}

async function registerUser(page, baseUrl, email, password, setupToken) {
  await page.goto(`${baseUrl}/register`, { waitUntil: 'domcontentloaded' })
  const disabled = await page
    .getByText(
      /registration closed|registration (is )?disabled|already initialized/i
    )
    .count()
  if (disabled) {
    await loginUser(page, baseUrl, email, password)
    return 'registration disabled; logged in instead'
  }
  await page.fill('input[type="email"]', email)
  const passwords = page.locator('input[type="password"]')
  await passwords.nth(0).fill(password)
  if ((await passwords.count()) > 1) await passwords.nth(1).fill(password)
  const tokenField = page.locator('#setup-token')
  if (setupToken && (await tokenField.count()))
    await tokenField.fill(setupToken)
  await page.locator('button[type="submit"]').click()
  await page.waitForURL(
    (url) =>
      !url.pathname.startsWith('/register') &&
      !url.pathname.startsWith('/setup'),
    { timeout: 20000 }
  )
  await page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {})
  if (!(await getToken(page)))
    throw new Error('Registration did not produce auth_token')
  return null
}

async function listFixtureFiles(dir, prefix = '') {
  const entries = await readdir(dir, { withFileTypes: true })
  const out = []
  for (const entry of entries) {
    const rel = prefix ? `${prefix}/${entry.name}` : entry.name
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) out.push(...(await listFixtureFiles(full, rel)))
    else if (entry.isFile() && entry.name !== 'README.md') out.push(rel)
  }
  return out.sort()
}

async function countVisible(page, selector) {
  const loc = page.locator(selector)
  const n = Math.min(await loc.count(), 50)
  let vis = 0
  for (let i = 0; i < n; i++) {
    if (await loc.nth(i).isVisible()) vis += 1
  }
  return vis
}

async function capture(
  page,
  spec,
  baseUrl,
  outDir,
  lang,
  isMock,
  configState = 'initialized'
) {
  const consoleErrors = []
  const pageErrors = []
  const onConsole = (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
  }
  const onPageError = (error) => pageErrors.push(String(error))
  page.on('console', onConsole)
  page.on('pageerror', onPageError)

  await page.goto(`${baseUrl}${spec.path}`, {
    waitUntil: 'domcontentloaded',
    timeout: 30000,
  })
  await page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {})
  await page.waitForTimeout(800)

  const warnings = []
  if (spec.action) {
    try {
      const note = await ACTIONS[spec.action](page)
      if (note) warnings.push(note)
    } catch (error) {
      warnings.push(
        `action ${spec.action} failed: ${String(error).split('\n')[0]}`
      )
    }
    await page.waitForTimeout(500)
  }

  const finalUrl = page.url()
  const finalPath = new URL(finalUrl).pathname
  const auth = Boolean(await getToken(page))
  const title = await page.title()
  const heading = await page
    .locator('h1:visible')
    .first()
    .innerText({ timeout: 2000 })
    .catch(() => '')
  const dom = await page.evaluate(() => {
    const root = document.getElementById('root')
    const text = (document.body?.innerText || '').trim()
    const scrollWidth = document.documentElement.scrollWidth
    const clientWidth = document.documentElement.clientWidth
    const hasErrorBoundary = /something went wrong|unexpected application error/i.test(
      text
    )
    return {
      rootChildren: root ? root.children.length : 0,
      bodyTextLen: text.length,
      scrollWidth,
      clientWidth,
      hasOverflow: scrollWidth > clientWidth + 1,
      hasErrorBoundary,
    }
  })
  const file = `${spec.key}--${auth ? 'auth' : 'guest'}--${lang}.png`
  const filePath = path.join(outDir, file)
  await page.screenshot({
    path: filePath,
    fullPage: true,
    animations: 'disabled',
  })
  const screenshotBytes = (await stat(filePath)).size

  const expectedFinalPath =
    (isMock && configState === 'uninitialized'
      ? (spec.mockUninitializedExpected ?? spec.expected)
      : isMock && spec.mockExpected
        ? spec.mockExpected
        : spec.expected) ?? null
  if (expectedFinalPath && finalPath !== expectedFinalPath) {
    warnings.push(`expected ${expectedFinalPath}, got ${finalPath}`)
  }
  if (spec.auth === 'user' && !auth)
    warnings.push('expected logged-in state, no auth_token')
  if (spec.auth === 'guest' && auth)
    warnings.push('expected guest state, found auth_token')
  if (/loading/i.test(heading))
    warnings.push('heading looks like a loading state')
  if (finalPath === '/login' && expectedFinalPath !== '/login')
    warnings.push('landed on login page')
  if (screenshotBytes <= 0) warnings.push('screenshot file is empty')
  if (dom.rootChildren === 0 || dom.bodyTextLen === 0)
    warnings.push('empty DOM root or body')
  if (dom.hasErrorBoundary) warnings.push('error boundary text detected')
  if (dom.hasOverflow)
    warnings.push(
      `horizontal overflow (${dom.scrollWidth} > ${dom.clientWidth})`
    )
  page.off('console', onConsole)
  page.off('pageerror', onPageError)
  if (consoleErrors.length) warnings.push(`${consoleErrors.length} console.error`)
  if (pageErrors.length) warnings.push(`${pageErrors.length} pageerror`)

  if (
    spec.expectedHeading &&
    heading.trim() !== spec.expectedHeading
  ) {
    warnings.push(
      `expected heading ${spec.expectedHeading}, got ${heading.trim()}`
    )
  }
  const uninit = configState === 'uninitialized'
  const reqSelectors = uninit
    ? (spec.uninitializedRequireSelectors ?? [])
    : (spec.requireSelectors ?? [])
  const forbidSelectors = uninit
    ? (spec.uninitializedForbidSelectors ?? [])
    : (spec.forbidSelectors ?? [])
  for (const sel of reqSelectors) {
    if ((await countVisible(page, sel)) === 0) {
      warnings.push(`required selector not visible: ${sel}`)
    }
  }
  for (const sel of forbidSelectors) {
    if ((await countVisible(page, sel)) > 0) {
      warnings.push(`forbidden selector visible: ${sel}`)
    }
  }

  return {
    key: spec.key,
    requestedPath: spec.path,
    finalUrl,
    finalPath,
    title,
    heading,
    auth,
    lang,
    file,
    screenshotBytes,
    dom,
    expectedFinalPath,
    expectedHeading: spec.expectedHeading ?? null,
    warnings,
    consoleErrors,
    pageErrors,
  }
}

function writeMarkdown(manifest) {
  const lines = [
    '# Screenshot manifest',
    '',
    `- Base URL: ${manifest.baseUrl}`,
    `- Language: ${manifest.lang}`,
    `- Mock fixtures: ${manifest.mock ?? 'none'}`,
    `- Viewport: ${manifest.viewport.width}x${manifest.viewport.height}, deviceScaleFactor ${manifest.viewport.deviceScaleFactor}`,
    '',
    '| Page | Auth | Final path | Title | Screenshot | Warnings |',
    '| --- | --- | --- | --- | --- | --- |',
  ]
  for (const shot of manifest.captures) {
    lines.push(
      `| ${shot.key} | ${shot.auth ? 'logged in' : 'guest'} | ${shot.finalPath} | ${shot.title.replaceAll('|', '/')} | ${shot.file} | ${shot.warnings.join('; ') || '-'} |`
    )
  }
  lines.push('', '## API requests', '')
  for (const entry of manifest.network) {
    lines.push(
      `- ${entry.method} ${entry.path} -> ${entry.status}${entry.fixture ? ` (${entry.fixture})` : ''}`
    )
  }
  lines.push('', '## Console errors and page errors', '')
  const noisy = manifest.captures.filter(
    (shot) => shot.consoleErrors.length || shot.pageErrors.length
  )
  if (noisy.length === 0) lines.push('- none')
  for (const shot of noisy) {
    for (const text of shot.consoleErrors)
      lines.push(`- ${shot.key}: console.error ${firstLine(text)}`)
    for (const text of shot.pageErrors)
      lines.push(`- ${shot.key}: pageerror ${firstLine(text)}`)
  }
  return `${lines.join('\n')}\n`
}

function firstLine(text) {
  return String(text).split('\n')[0].replaceAll('|', '/')
}

async function main() {
  const { values } = parseArgs({
    options: {
      'base-url': { type: 'string' },
      out: { type: 'string' },
      lang: { type: 'string', default: 'en' },
      register: { type: 'boolean', default: false },
      email: { type: 'string' },
      password: { type: 'string' },
      'setup-token': { type: 'string' },
      mock: { type: 'string' },
      pages: { type: 'string' },
      viewport: { type: 'string' },
      zoom: { type: 'string' },
      'config-state': { type: 'string', default: 'initialized' },
    },
  })

  if (!values['base-url']) throw new Error('--base-url is required')
  if (!values.out) throw new Error('--out is required')
  if (!['en', 'zh'].includes(values.lang))
    throw new Error('--lang must be en or zh')
  if (values.register && (!values.email || !values.password)) {
    throw new Error('--register requires --email and --password')
  }
  const z = values.zoom === undefined ? 1 : Number(values.zoom)
  if (!Number.isFinite(z) || z <= 0 || z > 4) {
    throw new Error('--zoom must be a number in (0, 4]')
  }
  const configState = values['config-state']
  if (configState !== 'initialized' && configState !== 'uninitialized') {
    throw new Error('--config-state must be initialized or uninitialized')
  }

  const baseUrl = values['base-url'].replace(/\/$/, '')
  const outDir = path.resolve(values.out)
  const mockDir = values.mock ? path.resolve(values.mock) : null
  const viewport = parseViewport(values.viewport)
  const effectiveViewport = {
    width: Math.max(1, Math.round(viewport.width / z)),
    height: Math.max(1, Math.round(viewport.height / z)),
  }
  const selected = parsePages(values.pages)
  const specs = PAGES.filter((page) => selected.includes(page.key))
  const guestSpecs = specs.filter((page) => page.auth === 'guest')
  const userSpecs = specs.filter((page) => page.auth === 'user')
  const network = []
  const captures = []
  const externalFulfilled = []
  const apiOrigin = new URL(baseUrl).origin

  await mkdir(outDir, { recursive: true })
  const browser = await chromium.launch({
    args: [
      '--host-resolver-rules=MAP * ~NOTFOUND,EXCLUDE 127.0.0.1,EXCLUDE localhost',
    ],
  })
  const contextOptions = {
    viewport: effectiveViewport,
    deviceScaleFactor: z,
    locale: values.lang === 'zh' ? 'zh-CN' : 'en-US',
    extraHTTPHeaders: {
      'Accept-Language': values.lang === 'zh' ? 'zh-CN' : 'en-US',
    },
  }
  const newContext = async () => {
    const context = await browser.newContext(contextOptions)
    await context.addInitScript(
      (lang) => window.localStorage.setItem('language', lang),
      values.lang
    )
    if (mockDir) {
      await context.route('**/*', async (route) => {
        const url = new URL(route.request().url())
        const isLoopback =
          ['127.0.0.1', 'localhost'].includes(url.hostname) ||
          url.origin === apiOrigin
        if (isLoopback) {
          await route.fallback()
          return
        }
        const isCss =
          route.request().resourceType() === 'stylesheet' ||
          url.pathname.endsWith('.css')
        externalFulfilled.push({
          origin: url.origin,
          resourceType: route.request().resourceType(),
        })
        await route.fulfill({
          status: 200,
          contentType: isCss ? 'text/css' : 'application/javascript',
          body: '',
        })
      })
      await installMock(context, mockDir, network, apiOrigin)
    }
    else {
      context.on('response', (response) => {
        const url = new URL(response.url())
        if (url.origin !== apiOrigin) return
        const apiPath = url.pathname
        if (apiPath.startsWith('/api/')) {
          network.push({
            method: response.request().method(),
            path: apiPath,
            status: response.status(),
            fixture: null,
          })
        }
      })
    }
    return context
  }

  let authNote = null
  if (values.register) {
    const setupSpec = guestSpecs.find((page) => page.key === 'setup')
    if (setupSpec) {
      const setupContext = await newContext()
      const setupPage = await setupContext.newPage()
      captures.push(
        await capture(
          setupPage,
          setupSpec,
          baseUrl,
          outDir,
          values.lang,
          Boolean(mockDir),
          configState
        )
      )
      await setupContext.close()
    }
    const userContext = await newContext()
    const userPage = await userContext.newPage()
    authNote = await registerUser(
      userPage,
      baseUrl,
      values.email,
      values.password,
      values['setup-token'] ?? process.env.NOFX_SETUP_TOKEN
    )
    const guestContext = await newContext()
    const guestPage = await guestContext.newPage()
    for (const spec of guestSpecs.filter((page) => page.key !== 'setup')) {
      captures.push(
        await capture(
          guestPage,
          spec,
          baseUrl,
          outDir,
          values.lang,
          Boolean(mockDir),
          configState
        )
      )
    }
    for (const spec of userSpecs) {
      captures.push(
        await capture(
          userPage,
          spec,
          baseUrl,
          outDir,
          values.lang,
          Boolean(mockDir),
          configState
        )
      )
    }
    await guestContext.close()
    await userContext.close()
  } else {
    const guestContext = await newContext()
    const guestPage = await guestContext.newPage()
    for (const spec of guestSpecs) {
      captures.push(
        await capture(
          guestPage,
          spec,
          baseUrl,
          outDir,
          values.lang,
          Boolean(mockDir),
          configState
        )
      )
    }
    await guestContext.close()
    if (userSpecs.length) {
      if (!values.email || !values.password) {
        throw new Error('Logged-in pages require --email and --password')
      }
      const userContext = await newContext()
      const userPage = await userContext.newPage()
      await loginUser(userPage, baseUrl, values.email, values.password)
      for (const spec of userSpecs) {
        captures.push(
          await capture(
            userPage,
            spec,
            baseUrl,
            outDir,
            values.lang,
            Boolean(mockDir),
            configState
          )
        )
      }
      await userContext.close()
    }
  }

  await browser.close()

  const notFound = network.filter((entry) => entry.status === 404)
  const unmatched = mockDir ? notFound : []
  const fixtureErrors = mockDir
    ? network.filter((entry) => entry.status >= 500 || entry.error)
    : []
  const expectedFixtures = mockDir
    ? [...new Set(FIXTURE_ROUTES.map(([, , fixture]) => fixture))].sort()
    : []
  const diskFixtures = mockDir ? await listFixtureFiles(mockDir) : []
  const missingFixtures = mockDir
    ? expectedFixtures.filter((fixture) => !diskFixtures.includes(fixture))
    : []
  const unmappedFixtures = mockDir
    ? diskFixtures.filter((fixture) => !expectedFixtures.includes(fixture))
    : []
  const fixturesHit = mockDir
    ? [...new Set(network.map((entry) => entry.fixture).filter(Boolean))].sort()
    : []
  const fixturesUnhit = mockDir
    ? expectedFixtures.filter((fixture) => !fixturesHit.includes(fixture))
    : []
  const manifest = {
    generatedAt: new Date().toISOString(),
    baseUrl,
    lang: values.lang,
    mock: mockDir,
    viewport: { ...effectiveViewport, deviceScaleFactor: z, zoom: z },
    zoom: z,
    configState,
    externalFulfilledCount: externalFulfilled.length,
    externalFulfilledOrigins: [
      ...new Set(externalFulfilled.map((entry) => entry.origin)),
    ].sort(),
    expectedCaptureCount: specs.length,
    actualCaptureCount: captures.length,
    authNote,
    captures,
    network,
    unmatched,
    notFound,
    fixtureErrors,
    expectedFixtures,
    missingFixtures,
    unmappedFixtures,
    fixturesHit,
    fixturesUnhit,
    consoleErrorCount: captures.reduce(
      (sum, shot) => sum + shot.consoleErrors.length,
      0
    ),
    pageErrorCount: captures.reduce(
      (sum, shot) => sum + shot.pageErrors.length,
      0
    ),
  }
  await writeFile(
    path.join(outDir, 'manifest.json'),
    `${JSON.stringify(manifest, null, 2)}\n`
  )
  await writeFile(
    path.join(outDir, 'network.jsonl'),
    `${network.map((entry) => JSON.stringify(entry)).join('\n')}\n`
  )
  await writeFile(path.join(outDir, 'manifest.md'), writeMarkdown(manifest))

  console.log(`Captured ${captures.length}/${specs.length} page(s) in ${outDir}`)
  for (const shot of captures) {
    console.log(
      `- ${shot.file} ${shot.finalPath} (${shot.screenshotBytes}B)${shot.warnings.length ? ` [${shot.warnings.join('; ')}]` : ''}`
    )
  }
  if (mockDir) {
    console.log(
      `Fixtures: hit=${fixturesHit.length}/${expectedFixtures.length} missing=${missingFixtures.length} unmapped=${unmappedFixtures.length} errors=${fixtureErrors.length}`
    )
    if (missingFixtures.length)
      console.warn(`Missing fixtures: ${missingFixtures.join(', ')}`)
    if (unmappedFixtures.length)
      console.warn(`Unmapped fixtures: ${unmappedFixtures.join(', ')}`)
    if (fixtureErrors.length)
      console.warn(`Fixture read errors: ${fixtureErrors.length}`)
  }
  if (unmatched.length) {
    console.warn(`Unmatched mocked API requests: ${unmatched.length}`)
    for (const entry of unmatched)
      console.warn(`- ${entry.method} ${entry.path}`)
  }
  if (!mockDir && notFound.length) {
    console.log(`API 404s: ${notFound.length}`)
    for (const entry of notFound) console.log(`- ${entry.method} ${entry.path}`)
  }
  if (
    captures.length !== specs.length ||
    captures.some((shot) => shot.warnings.length) ||
    unmatched.length > 0 ||
    fixtureErrors.length > 0 ||
    missingFixtures.length > 0 ||
    unmappedFixtures.length > 0 ||
    manifest.consoleErrorCount > 0 ||
    manifest.pageErrorCount > 0
  ) {
    process.exitCode = 1
  }
}

main().catch((error) => {
  console.error(error)
  process.exit(1)
})
