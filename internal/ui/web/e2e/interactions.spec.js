import { readFile } from 'node:fs/promises';
import { expect, fixBranch, invoice, test } from './site.js';

test.use({ suite: 'interactions' });

function postResponse(page, suffix) {
  return page.waitForResponse(res => res.url().endsWith(suffix) && res.request().method() === 'POST');
}

test('copies the prompt to the clipboard and downloads the same Markdown', async ({ context, page, site }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: site.url('') });
  await page.goto(site.url('#/insights'));
  await page.getByRole('button', { name: 'Copy prompt', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Copied', exact: true })).toBeVisible();
  const clipboard = await page.evaluate(() => navigator.clipboard.readText());
  expect(clipboard).toContain('## Evidence');

  const [download] = await Promise.all([
    page.waitForEvent('download'),
    page.getByRole('link', { name: 'Download prompt.md' }).click(),
  ]);
  expect(download.suggestedFilename()).toBe('prompt.md');
  expect(await readFile(await download.path(), 'utf8')).toBe(clipboard);
});

test('ignores and reopens a finding and updates the navigation counts', async ({ page, site }) => {
  const { findings } = await site.data('insights');
  const finding = findings.find(item => item.state === 'open');
  expect(finding, 'Demo must contain an open finding').toBeDefined();
  const shell = await site.data('shell');
  await page.goto(site.url(`#/insights/${finding.n}`));
  const nav = page.getByRole('navigation', { name: 'Main' });
  const insights = nav.getByRole('link', { name: /^Insights/ });
  const flaky = nav.getByRole('link', { name: /^Flaky/ });
  const count = n => n ? `Insights ${n}` : 'Insights';
  await expect(insights).toHaveText(count(shell.open_insights));
  await expect(flaky).toHaveText('Flaky 1');

  for (const ignored of [true, false]) {
    const [response] = await Promise.all([
      postResponse(page, `/insights/${finding.n}/ignore`),
      page.getByRole('button', { name: ignored ? 'Ignore' : 'Reopen', exact: true }).click(),
    ]);
    expect(response.ok()).toBe(true);
    expect(response.request().postDataJSON()).toEqual({ ignored });
    await expect(page.locator(`#finding-${finding.n}`)).toHaveAttribute('data-state', ignored ? 'ignored' : 'open');
    await expect(insights).toHaveText(count(shell.open_insights - Number(ignored)));
    await expect(flaky).toHaveText('Flaky 1');
  }
});

test('filters and pages through Runs', async ({ page, site }) => {
  const { runs, total } = await site.data('runs');
  expect(total).toBeGreaterThan(8);
  await page.goto(site.url('#/runs'));
  const displayed = page.locator('tbody td:nth-child(2) a');
  const newer = page.getByRole('button', { name: 'Newer' });
  const older = page.getByRole('button', { name: 'Older' });
  const runLinks = list => list.map(run => `#${run.n}`);
  await expect(displayed).toHaveText(runLinks(runs.slice(0, 8)));
  await expect(newer).toBeDisabled();
  await older.click();
  await expect(displayed).toHaveText(runLinks(runs.slice(8, 16)));
  await expect(page.getByRole('status')).toHaveText(`9–${Math.min(16, total)} of ${total} runs`);
  await newer.click();
  await expect(displayed).toHaveText(runLinks(runs.slice(0, 8)));

  await page.getByLabel('Branch', { exact: true }).selectOption('main');
  await page.getByLabel('Outcome').selectOption('failed');
  const failed = runs.filter(run => run.branch === 'main' && run.status === 'failed');
  expect(failed.length).toBeGreaterThan(0);
  await expect(displayed).toHaveText(runLinks(failed));
  const search = page.getByRole('searchbox', { name: 'Search runs' });
  await search.fill(failed[0].commit);
  await expect(displayed).toHaveText(runLinks(failed.filter(run => run.commit === failed[0].commit)));
  await search.fill('no-such-commit');
  await expect(page.getByText('No matching runs.')).toBeVisible();
  await expect(older).toBeDisabled();

  await search.clear();
  await page.getByLabel('Branch', { exact: true }).selectOption('');
  await page.getByLabel('Outcome').selectOption('');
  for (const [label, match] of [
    ['Had retries', run => run.retried > 0],
    ['≥10% over plan', run => run.plan_ms && run.wall_ms >= run.plan_ms * 1.1],
  ]) {
    const checkbox = page.getByRole('checkbox', { name: label });
    const matches = runs.filter(match).slice(0, 8);
    await checkbox.check();
    if (matches.length) {
      await expect(displayed).toHaveText(runLinks(matches));
    } else {
      await expect(page.getByText('No matching runs.')).toBeVisible();
    }
    await checkbox.uncheck();
  }
});

test('hands the invoice finding to an agent and shows the branch check and merge', async ({ page, site }) => {
  const { findings } = await site.data('insights');
  const finding = findings.find(item => item.subject === invoice && ['test-failure', 'test-timeout'].includes(item.kind));
  expect(finding, 'Demo must contain the invoice timeout finding').toBeDefined();
  await page.goto(site.url(`#/insights/${finding.n}`));
  await page.getByRole('button', { name: 'Hand to agent' }).click();
  await page.getByLabel('Branch the fix will live on').fill(fixBranch);
  const [response] = await Promise.all([
    postResponse(page, `/insights/${finding.n}/handoff`),
    page.getByRole('button', { name: 'Send handoff' }).click(),
  ]);
  expect(response.ok()).toBe(true);
  expect(response.request().postDataJSON()).toEqual({ branch: fixBranch });
  await expect(page.getByText('Handed off to', { exact: false })).toBeVisible();
  await page.getByRole('link', { name: 'Track handoff' }).click();
  const row = page.getByRole('row').filter({ hasText: fixBranch });
  await expect(row.getByRole('cell', { name: 'Merged', exact: true })).toBeVisible();
  await expect(row.getByRole('cell', { name: /^#\d+ passed$/ })).toBeVisible();
  await expect(row.getByRole('cell', { name: /2 \/ 5/ })).toBeVisible();
  await page.getByRole('button', { name: /^Sent/ }).click();
  await expect(row).toBeHidden();
  await page.getByRole('button', { name: /^Merged/ }).click();
  await expect(row).toBeVisible();
});
