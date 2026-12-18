import { expect, test } from './site.js';

test.use({ suite: 'states' });

test('shows the loading skeleton while the Runs API is pending', async ({ page, site }) => {
  let resume;
  const pending = new Promise(resolve => { resume = resolve; });
  await page.route('**/api/runs', async route => {
    await pending;
    await route.continue();
  });
  await page.goto(site.url('#/runs'));
  try {
    await expect(page.getByRole('heading', { name: 'Fetching runs' })).toBeVisible();
    await expect(page.locator('[aria-busy="true"] .skel')).toHaveCount(5);
  } finally {
    resume();
  }
  await expect(page.getByRole('heading', { name: 'Runs', exact: true })).toBeVisible();
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0);
});

test('announces new saved results and refreshes the open page', async ({ page, site }) => {
  const { total } = await site.data('runs');
  await page.goto(site.url('#/runs'));
  await expect(page.getByText(`${total} runs across all branches.`, { exact: false })).toBeVisible();
  const stale = page.getByText('Stale data', { exact: true });
  await expect(stale).toHaveCount(0);
  await site.recordRun();
  await expect(stale).toBeVisible({ timeout: 15_000 });
  await expect(page.getByText(/new run records arrived/)).toBeVisible();
  await expect(page.getByText(`${total} runs across all branches.`, { exact: false })).toBeVisible();
  await page.getByRole('button', { name: 'Refresh results' }).click();
  await expect(page.getByText(`${total + 1} runs across all branches.`, { exact: false })).toBeVisible();
  await expect(stale).toHaveCount(0);
});
