const assert = require('node:assert/strict')
const { chromium } = require('playwright-core')
const axe = require('axe-core')
async function main() {
  const base = new URL(process.argv[2]); assert(['127.0.0.1', 'localhost'].includes(base.hostname))
  const browser = await chromium.launch({ executablePath: process.env.QUELL_BROWSER, headless: true })
  try {
    for (const width of [390, 1440]) {
      const page = await browser.newPage({ viewport: { width, height: 900 } })
      await page.goto(new URL('/quell/optimize', base).href)
      const panel = page.getByRole('region', { name: 'Logical and QEC inspection', exact: true })
      const button = panel.getByRole('button', { name: 'Run QEC request', exact: true })
      const action = panel.getByLabel('QEC action', { exact: true })
      const options = panel.getByLabel('QEC options (JSON)', { exact: true })
      const execute = async value => { await action.selectOption(value); await button.click(); await panel.getByRole('heading', { name: 'QEC evidence', exact: true }).waitFor({ timeout: 95000 }); return JSON.parse(await panel.locator('pre').textContent()) }
      assert.equal(await panel.locator('pre').count(), 0)
      const plan = await execute('inspect'); assert.equal(plan.code.quantum_distance, 1); assert.equal(plan.code.x_distance, 3)
      await options.fill(JSON.stringify({ rounds: 3, shots: 1, seed: 42, injections: [{ round: 2, shot: 0, qubit: 1, pauli: 'X' }] }))
      const run = await execute('run'); assert.equal(run.shots[0].rounds[1].observed, '11'); assert.equal(run.shots[0].rounds[2].detection_events, '00')
      const history = panel.getByRole('region', { name: 'Time-indexed syndrome history', exact: true })
      await button.focus(); await page.keyboard.press('Tab'); assert(await history.evaluate(el => el === document.activeElement && el.matches(':focus-visible') && getComputedStyle(el).outlineStyle !== 'none'))
      await panel.getByLabel('QEC code', { exact: true }).selectOption('rotated-surface/3')
      await options.fill('{"rounds":3,"shots":1,"seed":42}')
      const surface = await execute('reference'); assert.equal(surface.status, 'TESTED_WITH_TOLERANCE'); assert(surface.maximum_error <= 1e-10)
      await options.fill('{"decoder":"mwpm"}'); await action.selectOption('inspect'); await button.click(); await panel.getByRole('alert').waitFor(); assert((await panel.getByRole('alert').textContent()).includes('none'))
      await options.fill('{bad'); await button.click(); await panel.getByRole('alert').waitFor()
      await page.evaluate(axe.source)
      const violations = await panel.evaluate(async element => (await window.axe.run(element, { runOnly: ['color-contrast', 'button-name', 'label', 'aria-valid-attr-value'] })).violations.map(v => v.id))
      assert.deepEqual(violations, []); assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1))
      console.log(JSON.stringify({ width, realInspection: true, trueQuantumDistance: 1, syndrome: '11', seededHistory: true, denseSurfaceReference: surface.maximum_error, invalidDecoder: true, malformed: true, keyboardFocus: true, selectedAxeViolations: violations.length }))
      await page.close()
    }
  } finally { await browser.close() }
}
main().catch(e => { console.error(e); process.exitCode = 1 })
