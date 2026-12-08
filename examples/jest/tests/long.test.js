const { wait } = require('../src/wait');
const { total } = require('../src/shop');

describe('ledger [long] (2–5 s)', () => {
  test('posts a "quoted" entry: $5.00 + 0% fee', async () => {
    await wait(2000);
    expect(total([500], 0)).toBe(500);
  });
  test('reconciles a.*b?|c^ (regex chars) & ünïcödé — ok', async () => {
    await wait(2000);
    expect(total([500, -200], 0)).toBe(300);
  });
  test("closes the book {braces} \\ back/slash 'single'", async () => {
    await wait(5000);
    expect(total([500, -500], 0)).toBe(0);
  });
});
