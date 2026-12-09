import { test, expect } from '@playwright/test';
import { wait } from './wait';

test.describe.configure({ mode: 'serial' });

test.describe('accounts', () => {
  let frozen = false;
  test.beforeAll(async () => {
    await wait(2000);
  });
  test('open', async () => {
    await wait(1000);
    expect(frozen).toBe(false);
  });
  test('freeze', async () => {
    await wait(1000);
    frozen = true;
    expect(frozen).toBe(true);
  });
});
