const { wait } = require('../src/wait');
const { total } = require('../src/shop');

describe('billing', () => {
  test('invoice', async () => {
    await wait(1000);
    expect(total([100, 200], 0)).toBe(300);
  });
  test('discount', async () => {
    await wait(1000);
    expect(total([100, 200], 50)).toBe(250);
  });
  test('refund', async () => {
    await wait(1000);
    expect(total([100], 300)).toBe(0);
  });
  test('empty', async () => {
    await wait(1000);
    expect(total([], 0)).toBe(0);
  });
});
