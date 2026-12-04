const assert = require('node:assert/strict')
const { chromium } = require('playwright-core')
const axe = require('axe-core')
async function main() {
  const base = new URL(process.argv[2]); assert(['localhost', '127.0.0.1'].includes(base.hostname))
  const browser = await chromium.launch({ executablePath: process.env.QUELL_BROWSER, headless: true })
  try {
    for (const width of [390, 1440]) {
      const page = await browser.newPage({ viewport: { width, height: 900 } })
      await page.goto(new URL('/quell/optimize', base).href)
      const panel = page.getByRole('region', { name: 'Logical and QEC inspection', exact: true })
      const action = panel.getByLabel('QEC action', { exact: true })
      const options = panel.getByLabel('QEC options (JSON)', { exact: true })
      const execute = async value => { await action.selectOption(value); await panel.getByRole('button', { name: 'Run QEC request', exact: true }).click(); await panel.getByRole('heading', { name: 'QEC evidence', exact: true }).waitFor({ timeout: 95000 }); return JSON.parse(await panel.locator('pre').textContent()) }
      await panel.getByLabel('QEC decoder', { exact: true }).selectOption('repetition-reference-v1')
      await options.fill('{"rounds":3,"shots":8,"seed":42,"noise":{"x":0.08,"measurement":0.03}}')
      const first = await execute('run'); assert.equal(first.statistics.trials, 8)
      await panel.getByRole('region', { name: 'Decoder correction frames repetition-reference-v1', exact: true }).waitFor()
      assert.equal((await execute('run')).output_hash, first.output_hash)
      const pair = await execute('compare'); assert(pair.shared_visible_history_hash); assert.equal(pair.results.length, 2)
      await panel.getByLabel('QEC code', { exact: true }).selectOption('rotated-surface/3')
      await panel.getByLabel('QEC decoder', { exact: true }).selectOption('surface-mwpm-v1')
      await options.fill('{"rounds":3,"shots":4,"seed":42,"noise":{"x":0.01,"y":0.01,"z":0.01,"measurement":0.01}}')
      const surface = await execute('run'); assert.equal(surface.statistics.trials, 4)
      assert.equal(surface.shots[0].decoded.decoder, 'surface-mwpm-v1')
      const frame = panel.getByRole('region', { name: 'Decoder correction frames surface-mwpm-v1', exact: true })
      await panel.getByRole('button', { name: 'Run QEC request', exact: true }).focus()
      for (let tab = 0; tab < 3; tab++) await page.keyboard.press('Tab')
      assert(await frame.evaluate(el => el === document.activeElement && el.matches(':focus-visible') && getComputedStyle(el).outlineStyle !== 'none'))
      await page.evaluate(axe.source)
      const violations = await panel.evaluate(async el => (await window.axe.run(el, { runOnly: ['color-contrast','button-name','label','aria-valid-attr-value'] })).violations.map(v => v.id))
      assert.deepEqual(violations, []); assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1))
      await options.fill('{"rounds":33}'); await panel.getByRole('button', { name: 'Run QEC request', exact: true }).click(); await panel.getByRole('alert').waitFor()
      console.log(JSON.stringify({ width, seededReplay: true, identicalHistoryComparison: true, surfaceCorrection: true, invalidLimit: true, visibleKeyboardFocus: true, selectedAxeViolations: violations.length }))
      await page.close()
    }
  } finally { await browser.close() }
}
main().catch(e => { console.error(e); process.exitCode = 1 })
