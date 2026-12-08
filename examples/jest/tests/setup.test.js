const { wait } = require('../src/wait');
const { total } = require('../src/shop');

describe('accounts', () => {
  beforeAll(async () => {
    await wait(2000);
  });
  test('open', async () => {
    await wait(1000);
    expect(total([], 0)).toBe(0);
  });
  test('freeze', async () => {
    await wait(1000);
    expect(total([1], 1)).toBe(0);
  });
});
