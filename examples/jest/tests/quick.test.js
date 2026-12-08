const { wait } = require('../src/wait');
const { price } = require('../src/shop');

describe('catalog', () => {
  const cases = [
    ['tea', 20, 450],
    ['cake', 30, 1200],
    ['bread', 40, 700],
    ['soup', 50, 0],
    ['', 60, 0],
    ['TEA', 60, 0],
    [' tea', 70, 0],
    ['te', 80, 0],
    ['cakes', 90, 0],
    ['bread again', 100, 0],
  ];
  test.each(cases)('price of %p after %i ms', async (code, ms, want) => {
    await wait(ms);
    expect(price(code)).toBe(want);
  });
});
