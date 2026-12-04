/* Run against a local platform preview. Supply playwright-core and axe-core
 * through NODE_PATH. Use QUELL_BROWSER for the installed Chromium executable. */
const assert = require('node:assert/strict')
const { chromium } = require('playwright-core')
const axe = require('axe-core')

const base = new URL(process.argv[2] || 'http://127.0.0.1:15238')
if (!['localhost', '127.0.0.1', '[::1]'].includes(base.hostname)) {
  throw new Error('Use a local Quell preview.')
}
const root = '#sec-quell.act'
const seeds = ['/quell', '/quell/install', '/quell/develop', '/quell/learn',
  '/quell/examples', '/quell/why-quell', '/quell/compare', '/quell/migrate',
  '/quell/optimize', '/quell/performance']
const requested = process.argv.slice(3)
const external = new Set()
const failures = []

async function check(label, fn) {
  try { await fn() } catch (error) { failures.push({ label, message: error.message }) }
}

async function main() {
  const browser = await chromium.launch({executablePath: process.env.QUELL_BROWSER, headless: true})
  try {
    for (const width of [390, 1440]) {
      const context = await browser.newContext({
        viewport: {width, height: 900}, permissions: ['clipboard-read', 'clipboard-write'],
      })
      const page = await context.newPage()
      const routes = new Set(requested.length ? requested : seeds)
      for (const path of routes) {
        if (routes.size > 160) throw new Error('Quell route crawl exceeded 160 routes.')
        const response = await page.goto(new URL(path, base).href, {waitUntil:'domcontentloaded'})
        assert(response.ok(), path)
        const active = page.locator(root)
        try {
          await active.getByRole('heading', {level: 1}).waitFor({timeout:10000})
        } catch (error) {
          failures.push({label: width + ' ' + path, message: 'Quell page heading missing at ' + page.url()})
          continue
        }
        for (const href of await active.locator('a[href]').evaluateAll(anchors => anchors.map(a => a.href))) {
          const url = new URL(href)
          if (!requested.length && url.origin === base.origin && /^\/quell(?:\/|$)/.test(url.pathname)) routes.add(url.pathname)
          if (url.origin !== base.origin && ['http:', 'https:'].includes(url.protocol)) external.add(href)
        }
        await check(`${width} ${path} layout`, async () => {
          assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1))
        })
        await page.evaluate(axe.source)
        await check(`${width} ${path} accessibility`, async () => {
          const result = await page.evaluate(async selector => {
            const { violations, incomplete } = await window.axe.run(selector, {
              runOnly: ['color-contrast', 'button-name', 'link-name', 'label', 'aria-valid-attr-value'],
            })
            return { violations, incomplete }
          }, root)
          assert.deepEqual(result.violations.map(v => ({ id: v.id, nodes: v.nodes.map(n => n.target) })), [])
          if (result.incomplete.length) console.log('Manual accessibility review', width, path, result.incomplete.map(i => i.id))
        })
      }
      console.log('Checked Quell route candidates', width, routes.size)
      await check(`${width} keyboard and copy`, async () => {
        await page.goto(new URL('/quell/install', base).href)
        const copy = page.locator(root).getByRole('button', { name: 'Copy code' }).first()
        const navigation = page.locator(root).getByRole('link', { name: 'Learn', exact: true }).first()
        await navigation.focus()
        await page.keyboard.press('Enter')
        await page.waitForURL('**/quell/learn')
        await page.goto(new URL('/quell/install', base).href)
        await copy.focus()
        await page.keyboard.press('Tab')
        assert(await page.evaluate(() => document.activeElement?.matches(':focus-visible')))
        assert(await page.evaluate(() => document.activeElement?.closest('#sec-quell.act')))
        await copy.focus()
        await page.keyboard.press('Enter')
        await page.locator(root).getByText('Copied', { exact: true }).waitFor({timeout: 5000})
        assert.match(await page.evaluate(() => navigator.clipboard.readText()), /quell version/)
      })
      await check(`${width} announced form error`, async () => {
        await page.goto(new URL('/quell/optimize', base).href)
        const active = page.locator(root)
        const tool = active.getByRole('button', {name:'Run CPU tool'})
        await active.getByLabel('Operation').selectOption('sweep')
        const parameters = active.getByLabel('Parameter sets')
        await parameters.fill('{')
        await tool.click()
        const alert = active.getByRole('alert')
        await alert.waitFor({timeout: 5000})
        assert((await alert.textContent()).trim())
      })
      await context.close()
    }
    for (const href of external) {
      await check(`external ${href}`, async () => {
        const response = await fetch(href, {signal: AbortSignal.timeout(10000)})
        await response.body?.cancel()
        assert(response.ok, `HTTP ${response.status}`)
      })
    }
    console.log('External links checked', external.size)
  } finally {
    await browser.close()
  }
  if (failures.length) { console.error(JSON.stringify(failures, null, 2)); process.exitCode = 1 }
}

main().catch(error => { console.error(error); process.exitCode = 1 })
