import { test, expect } from '@playwright/test';

test.describe.serial('checkout flow', () => {
  test('adds item', async () => {});
  test('pays [card] "now"', async () => {});
});

test.describe('configured', () => {
  test.describe.configure({ mode: 'serial' });
  test('first', async () => {});
  test('second', async () => {});
});

test.describe('plain', () => {
  test('free one', async () => {});
  test('free two', async () => {});
});
