import { expect, invoice, test } from './site.js';

test.use({ suite: 'routes' });

const routes = [
  ['overview', '/', 'overview', /Wall time on main/, 2],
  ['runs', '/runs', 'runs', 'Runs'],
  ['run', '/run/:run', 'runs/:run', /.+/],
  ['shard', '/run/:run/shard/:step', 'diagnose/:run/:step', /.+/],
  ['tests', '/test', 'test', 'Test history'],
  ['test-history', `/test?name=${encodeURIComponent(invoice)}`, `test?name=${encodeURIComponent(invoice)}`, 'TestInvoiceExport'],
  ['flaky', '/flaky', 'flaky', '1 flaky test'],
  ['insights', '/insights', 'insights', 'Prompts for your coding agent'],
  ['finding', '/insights/:finding', 'insights?n=:finding', 'Prompts for your coding agent'],
  ['agent', '/agent', 'agent', 'Agent handoff'],
  ['pull-requests', '/prs', 'prs', 'Branches against main'],
  ['pull-request', '/pr/feat/split-close', 'prs/feat/split-close', /^feat\/split-close /],
  ['setup', '/setup', 'setup', 'Set up local runs'],
  ['error', '/run/999', 'runs/999', 'This view could not load', 2],
];

let params;
test.beforeAll(async ({ site }) => {
  const { runs } = await site.data('runs');
  const failed = runs.find(run => run.branch === 'main' && run.status === 'failed');
  expect(failed, 'Demo must contain a failed main run').toBeDefined();
  const run = await site.data(`runs/${failed.n}`);
  const { findings } = await site.data('insights');
  expect(findings.length, 'Demo must contain findings').toBeGreaterThan(0);
  params = { run: failed.n, step: run.slowest, finding: findings[0].n };
});

function resolve(pattern) {
  return pattern.replace(/:(run|step|finding)\b/g, (_, key) => encodeURIComponent(params[key]));
}

for (const width of [1440, 390]) {
  for (const [name, hash, api, heading, level = 1] of routes) {
    test(`${name} renders at ${width}px`, async ({ page, site }, testInfo) => {
      const endpoint = site.url(`api/${resolve(api)}`);
      const errorRoute = name === 'error';
      const failures = [];
      page.on('pageerror', err => failures.push(err.message));
      page.on('console', msg => {
        if (msg.type() !== 'error') return;
        if (errorRoute && msg.location().url === endpoint && msg.text().includes('404')) return;
        failures.push(msg.text());
      });
      page.on('requestfailed', request => failures.push(`${request.url()}: ${request.failure()?.errorText}`));
      page.on('response', response => {
        if (response.status() < 400) return;
        if (errorRoute && response.url() === endpoint && response.status() === 404) return;
        failures.push(`${response.url()}: HTTP ${response.status()}`);
      });

      await page.setViewportSize({ width, height: 900 });
      const [response] = await Promise.all([
        page.waitForResponse(res => res.url() === endpoint),
        page.goto(site.url(`#${resolve(hash)}`)),
      ]);
      expect(response.status()).toBe(errorRoute ? 404 : 200);
      await expect(page.getByRole('main').getByRole('heading', { name: heading, level })).toBeVisible();
      if (errorRoute) {
        const id = response.request().headers()['x-request-id'];
        expect(id).toMatch(/^vtc-[a-f0-9]{5}$/);
        await expect(page.locator('#req')).toHaveText(`GET /api/runs/999 · ${id}`);
      }

      await page.waitForFunction(() => [...document.querySelectorAll('link[rel="stylesheet"]')].every(link => link.sheet));
      const path = testInfo.outputPath(`${name}-${width}.png`);
      await page.screenshot({ path, fullPage: true, animations: 'disabled' });
      await testInfo.attach(`${name} at ${width}px`, { path, contentType: 'image/png' });
      expect(failures).toEqual([]);
      if (width === 390) {
        const layout = await page.evaluate(() => ({
          viewport: document.documentElement.clientWidth,
          page: document.scrollingElement.scrollWidth,
          body: document.body.scrollWidth,
        }));
        const overflowing = await page.evaluate(() => [...document.querySelectorAll('main *')]
          .filter(el => el.getBoundingClientRect().right > innerWidth)
          .slice(0, 12)
          .map(el => `${el.tagName}.${el.getAttribute('class') ?? ''}`));
        expect(layout, `Elements beyond the viewport: ${overflowing.join(', ')}`)
          .toEqual({ viewport: width, page: width, body: width });
      }
    });
  }
}

test('does not serve browser test source as a UI asset', async ({ request, site }) => {
  const response = await request.get(site.url('e2e/playwright.config.js'));
  expect(response.status()).toBe(404);
});
