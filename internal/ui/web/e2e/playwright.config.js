import { defineConfig } from '@playwright/test';
import { fileURLToPath } from 'node:url';

process.env.PLAYWRIGHT_BROWSERS_PATH ??= fileURLToPath(new URL('.cache/browsers', import.meta.url));

export default defineConfig({
  globalSetup: './setup.js',
  testMatch: '*.spec.js',
  forbidOnly: Boolean(process.env.CI),
  timeout: 60_000,
  use: { browserName: 'chromium', trace: 'retain-on-failure' },
});
