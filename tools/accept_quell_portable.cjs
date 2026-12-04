/* Live local API and production UI acceptance. Supply playwright-core and
 * axe-core through NODE_PATH, and an installed Chromium path in QUELL_BROWSER. */
const assert = require('node:assert/strict')
const { chromium } = require('playwright-core')
const axe = require('axe-core')

async function main() {
  const base = new URL(process.argv[2])
  if (!['127.0.0.1', 'localhost'].includes(base.hostname)) throw Error('Use a local preview.')
  const browser = await chromium.launch({ executablePath: process.env.QUELL_BROWSER, headless: true })
  try {
    for (const width of [390, 1440]) {
      const page = await browser.newPage({ viewport: { width, height: 900 } })
      await page.goto(new URL('/quell/optimize', base).href)
      await page.getByRole('heading', { name: 'Optimization explorer', exact: true }).waitFor()
      const panel = page.locator('section').filter({ has: page.getByRole('heading', { name: 'Portable compatibility', exact: true }) })
      await page.getByLabel('Source', { exact: true }).fill('PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nMEASURE\n')
      await panel.getByLabel('Static parameter bindings (JSON)').fill('{"theta":0.4}')
      await panel.getByLabel('Observable names', { exact: true }).fill('z')
      const check = panel.getByRole('button', { name: 'Check compatibility', exact: true })
      await check.focus()
      assert(await check.evaluate(button => button.matches(':focus-visible')))
      await page.keyboard.press('Enter')
      await panel.getByText('Supported', { exact: true }).waitFor({ timeout: 20000 })
      await panel.getByRole('button', { name: 'Generate portable plan' }).click()
      await panel.getByText('compiler_checked', { exact: true }).first().waitFor({ timeout: 20000 })
      const run = panel.getByRole('button', { name: 'Execute selected variant' })
      await run.click()
      await panel.getByRole('heading', { name: 'Execution history' }).waitFor({ timeout: 20000 })
      const first = panel.locator('details').filter({ has: page.locator('summary', { hasText: 'local-statevector' }) }).first()
      const result = JSON.parse(await first.locator('pre').textContent())
      assert(Math.abs(result.expectations.z - Math.cos(.4)) < 1e-10)
      assert.equal(Object.values(result.counts).reduce((a, b) => a + b, 0), 128)
      await panel.getByLabel('Execution engine').selectOption('density-matrix')
      assert(await run.isDisabled())
      await panel.getByRole('button', { name: 'Generate portable plan' }).click()
      await panel.getByText('compiler_checked', { exact: true }).first().waitFor({ timeout: 20000 })
      await run.click()
      await panel.locator('summary').filter({ hasText: 'density-matrix' }).waitFor({ timeout: 30000 })
      const density = panel.locator('details').filter({ has: page.locator('summary', { hasText: 'density-matrix' }) }).first()
      const densityResult = JSON.parse(await density.locator('pre').textContent())
      assert(Math.abs(densityResult.expectations.z - result.expectations.z) < 1e-10)
      await panel.getByRole('button', { name: 'Load portable benchmarks' }).click()
      await panel.getByRole('cell', { name: 'portable_bell_2', exact: false }).first().waitFor({ timeout: 15000 })
      await panel.getByLabel('Static parameter bindings (JSON)').fill('{invalid')
      await check.click()
      await panel.getByRole('alert').first().waitFor()
      assert(await run.isDisabled())
      await panel.getByLabel('Static parameter bindings (JSON)').fill('')
      await panel.getByLabel('Observable names', { exact: true }).fill('')
      await panel.getByLabel('Execution engine').selectOption('local-statevector')
      await panel.getByLabel('Classical register views (JSON)').fill('{"first":[0],"second":[1]}')
      await page.getByLabel('Source', { exact: true }).fill('H 0\nCNOT 0 2\nMEASURE 0 -> c[1]\nMEASURE 2 -> c[0]\nRESET 0\nRESET 2\n')
      await check.click()
      await panel.getByText('Supported', { exact: true }).waitFor({ timeout: 20000 })
      await panel.getByRole('button', { name: 'Generate portable plan' }).click()
      await panel.getByText('compiler_checked', { exact: true }).first().waitFor({ timeout: 20000 })
      await run.click()
      await page.waitForFunction(() => [...document.querySelectorAll('details pre')].some(el => el.textContent.includes('classical_readouts') && el.textContent.includes('first')))
      const recorded = JSON.parse(await panel.locator('details').filter({ has: page.locator('summary', { hasText: 'local-statevector' }) }).first().locator('pre').textContent())
      assert.deepEqual(recorded.counts, { '000': 128 })
      assert.deepEqual(recorded.classical_readouts.first, recorded.classical_readouts.second)
      assert.equal(Object.values(recorded.classical_readouts.first).reduce((a, b) => a + b, 0), 128)
      await panel.getByRole('button', { name: 'Probe engine availability' }).click()
      await page.waitForFunction(() => [...document.querySelectorAll('td')].filter(el => el.textContent.trim() === 'AVAILABLE').length >= 4, null, { timeout: 120000 })
      assert((await panel.getByRole('cell', { name: 'AVAILABLE', exact: true }).count()) >= 4)
      assert((await panel.getByRole('cell', { name: 'BLOCKED_EXTERNAL', exact: false }).count()) >= 3)
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1))
      await page.evaluate(axe.source)
      const failures = await panel.evaluate(async el => (await window.axe.run(el, { runOnly: ['color-contrast', 'button-name', 'label', 'aria-valid-attr-value'] })).violations.map(v => ({ id: v.id, targets: v.nodes.map(n => n.target) })))
      assert.deepEqual(failures, [])
      console.log(JSON.stringify({ width, planReplay: true, parameters: true, observableZ: result.expectations.z, densityZ: densityResult.expectations.z, benchmarkHistory: true, invalidParameters: true, classicalReadoutsSurviveReset: true, accessibilityViolations: failures.length }))
      await page.close()
    }
  } finally { await browser.close() }
}

main().catch(error => { console.error(error); process.exitCode = 1 })








