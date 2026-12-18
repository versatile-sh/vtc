import { execFile, spawn } from 'node:child_process';
import { cp, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { test as base } from '@playwright/test';
import { work } from './setup.js';

export const fixBranch = 'feat/fix-invoice-export';
export const invoice = 'example.com/shop/billing.TestInvoiceExport';

function start(binary, cwd) {
  const child = spawn(binary, ['ui', '--addr', '127.0.0.1:0'], { cwd });
  let stdout = '';
  let stderr = '';
  child.stderr.setEncoding('utf8').on('data', chunk => { stderr += chunk; });

  const closed = new Promise(resolve => child.once('close', resolve));
  const ready = new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('Timed out starting vtc ui')), 10_000);
    child.stdout.setEncoding('utf8').on('data', chunk => {
      stdout += chunk;
      const url = stdout.match(/^vtc ui: (http:\/\/127\.0\.0\.1:\d+\/)/m)?.[1];
      if (url) {
        clearTimeout(timer);
        resolve(url);
      }
    });
    child.once('error', err => {
      clearTimeout(timer);
      reject(err);
    });
    void closed.then(code => {
      clearTimeout(timer);
      reject(new Error(`vtc ui exited with code ${code}\n${stderr}`));
    });
  });

  return {
    ready,
    async stop() {
      child.kill('SIGINT');
      const timer = setTimeout(() => child.kill('SIGKILL'), 3_000);
      await closed;
      clearTimeout(timer);
      return stdout + stderr;
    },
  };
}

export const test = base.extend({
  suite: ['', { scope: 'worker', option: true }],
  site: [async ({ suite }, use) => {
    const cwd = await mkdtemp(join(work, `${suite}-`));
    const binary = process.env.VTC_E2E_VTC;
    let server;
    const site = {
      failed: false,
      async data(path) {
        const res = await fetch(site.url(`api/${path}`));
        if (!res.ok) throw new Error(`GET ${path} returned ${res.status}: ${await res.text()}`);
        return res.json();
      },
      async recordRun() {
        await promisify(execFile)(binary, ['run', '--gate', 'check', '--all', '--json'], {
          cwd,
          env: { ...process.env, DEMO_FLAKE: '', VTC_RUN_RECORDS: '200' },
          timeout: 45_000,
        });
      },
    };
    try {
      await cp(process.env.VTC_E2E_PROJECT, cwd, { recursive: true, verbatimSymlinks: true });
      server = start(binary, cwd);
      const origin = await server.ready;
      site.url = path => new URL(path, origin).href;
      await use(site);
    } catch (err) {
      site.failed = true;
      throw err;
    } finally {
      const log = await server?.stop();
      if (site.failed) {
        await writeFile(join(process.env.VTC_E2E_SEED, 'failed'), '');
        await writeFile(join(cwd, 'ui.log'), log ?? '');
        console.error(`E2E project retained at ${cwd}. Open it with "${binary}" ui --cwd "${cwd}"`);
      } else {
        await rm(cwd, { recursive: true, force: true });
      }
    }
  }, { scope: 'worker', timeout: 30_000 }],
  retainProject: [async ({ site }, use, testInfo) => {
    await use();
    if (testInfo.status !== testInfo.expectedStatus) site.failed = true;
  }, { auto: true }],
});

export { expect } from '@playwright/test';
