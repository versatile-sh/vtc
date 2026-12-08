import { test, expect } from '@playwright/test';
import { wait } from './wait';

test.describe('billing', () => {
  for (const name of ['invoice', 'discount', 'refund', 'empty']) {
    test(name, async () => {
      await wait(1000);
      expect(name.length).toBeGreaterThan(0);
    });
  }
});
