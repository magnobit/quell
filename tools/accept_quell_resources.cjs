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
      const panel = page.getByRole('region', { name: 'Fault-tolerant resource estimates', exact: true })
      const input = panel.getByLabel('Logical workload and architecture (JSON)', { exact: true })
      const initial = JSON.parse(await input.inputValue())
      const button = panel.getByRole('button', { name: 'Estimate resources', exact: true })
      const execute = async request => { await input.fill(JSON.stringify(request)); await button.click(); await panel.getByRole('heading', { name: 'Resource calculation evidence', exact: true }).waitFor({ timeout: 95000 }); return JSON.parse(await panel.locator('pre').textContent()) }
      assert.equal(await panel.locator('pre').count(), 0)
      const first = await execute(initial)
      assert.equal(first.physical.total_physical_qubits, 102); assert.equal(first.duration_ns, 28000); assert.equal(first.syndrome_cycles, 28)
      assert.equal(first.counts.t_depth, 1); assert.equal(first.budget.status, 'ASSUMED_WITHIN_TARGET')
      assert(Math.abs(first.budget.conditional_union_estimate - .000170) < 1e-15)
      await button.focus(); await page.keyboard.press('Tab')
      assert(await panel.getByRole('region', { name: 'Physical-qubit resource breakdown', exact: true }).evaluate(el => el === document.activeElement && el.matches(':focus-visible') && getComputedStyle(el).outlineStyle !== 'none'))
      await panel.getByRole('button', { name: 'Verify resource replay', exact: true }).click()
      await panel.getByText('Resource replay matched the artifact and current executable identity.', { exact: true }).waitFor()
      assert.equal(JSON.parse(await panel.locator('pre').textContent()).checksum, first.checksum)
      const unknown = await execute({ ...initial, distance: 0 })
      assert.equal(unknown.status, 'NOT_ESTABLISHED'); assert.equal(unknown.physical, undefined)
      await panel.getByText('Physical-qubit quantities: NOT_ESTABLISHED. No distance recommendation inferred.', { exact: true }).waitFor()
      await input.fill(JSON.stringify({ ...initial, distance: 4 })); await button.click(); await panel.getByRole('alert').waitFor()
      await page.evaluate(axe.source)
      const violations = await panel.evaluate(async el => (await window.axe.run(el, { runOnly: ['color-contrast', 'button-name', 'label', 'aria-valid-attr-value'] })).violations.map(v => v.id))
      assert.deepEqual(violations, []); assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1))
      console.log(JSON.stringify({ width, physicalQubits: 102, syndromeCycles: 28, durationNS: 28000, tDepth: 1, replay: true, unknownDistance: true, invalidDistance: true, keyboardFocus: true, selectedAxeViolations: 0 }))
      await page.close()
    }
  } finally { await browser.close() }
}
main().catch(e => { console.error(e); process.exitCode = 1 })
