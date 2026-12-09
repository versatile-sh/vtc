const { test, expect } = require('@playwright/test');
const { wait } = require('../../../packages/shared/src/price');
const { line } = require('../src/report');

test('export header', async () => {
  await wait(1000);
  expect(line('total', 100)).toBe('total: $1.00');
});

test('export footer', async () => {
  await wait(1000);
  expect(line('fees', 5)).toBe('fees: $0.05');
});
