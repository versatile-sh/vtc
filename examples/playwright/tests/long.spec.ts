import { test, expect } from '@playwright/test';
import { wait } from './wait';

test.describe('ledger [long] (2–5 s)', () => {
  test('posts a "quoted" entry: $5.00 + 0% fee', async () => {
    await wait(2000);
    expect(500).toBe(500);
  });
  test('reconciles a.*b?|c^ (regex chars) & ünïcödé — ok', async () => {
    await wait(2000);
    expect(500 - 200).toBe(300);
  });
  test("closes the book {braces} \\ back/slash 'single'", async () => {
    await wait(5000);
    expect(500 - 500).toBe(0);
  });
});
