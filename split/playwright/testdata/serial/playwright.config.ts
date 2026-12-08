import { defineConfig } from '@playwright/test';

export default defineConfig({
  retries: 1,
  testDir: './tests',
  projects: [{ name: 'alpha' }, { name: 'beta' }],
});
