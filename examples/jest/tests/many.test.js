const { wait } = require('../src/wait');
const { total } = require('../src/shop');

describe('rates', () => {
  const cases = Array.from({ length: 100 }, (_, i) => [String(i).padStart(3, '0'), i * 100]);
  test.each(cases)('case %s', async (_, amount) => {
    await wait(4);
    expect(total([amount], 0)).toBe(amount);
  });
});
