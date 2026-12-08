import { test, expect } from '@playwright/test';
import { wait } from './wait';

test.describe('rates', () => {
  for (let i = 0; i < 100; i++) {
    test(`case ${String(i).padStart(3, '0')}`, async () => {
      await wait(4);
      expect((i * 100 * 10000) / 10000).toBe(i * 100);
    });
  }
});
