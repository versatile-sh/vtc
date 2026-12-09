import { test, expect } from '@playwright/test';
import { wait } from './wait';

const prices: Record<string, number> = { tea: 450, cake: 1200, bread: 700 };

const cases: Array<[string, number, number]> = [
  ['tea', 20, 450],
  ['cake', 30, 1200],
  ['bread', 40, 700],
  ['soup', 50, 0],
  ['empty', 60, 0],
  ['TEA', 60, 0],
  ['spaced tea', 70, 0],
  ['te', 80, 0],
  ['cakes', 90, 0],
  ['bread again', 100, 0],
];

test.describe('catalog', () => {
  for (const [code, ms, want] of cases) {
    test(`price of ${code} after ${ms} ms`, async () => {
      await wait(ms);
      expect(prices[code] ?? 0).toBe(want);
    });
  }
});
