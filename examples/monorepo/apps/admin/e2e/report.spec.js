const { test, expect } = require('@playwright/test');
const { wait } = require('../../../packages/shared/src/price');
const { line } = require('../src/report');

test('report line for sales', async () => {
  await wait(1000);
  expect(line('sales', 12000)).toBe('sales: $120.00');
});

test('report line for refunds', async () => {
  await wait(1000);
  expect(line('refunds', 0)).toBe('refunds: $0.00');
});
