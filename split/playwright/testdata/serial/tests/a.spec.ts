import { test, expect } from '@playwright/test';

test('adds', async () => {
  expect(1 + 1).toBe(2);
});

test.describe('math', () => {
  test('multiplies', async () => {
    expect(2 * 3).toBe(6);
  });

  test('retries once', async ({}, info) => {
    expect(info.retry).toBe(1);
  });
});
