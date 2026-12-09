const { wait } = require('../../../packages/shared/src/price');
const { greet } = require('../src/greet');

describe('greet', () => {
  const cases = [
    ['Ana', 500, 'Hello Ana, you owe $5.00'],
    ['Bo', 0, 'Hello Bo, you owe $0.00'],
    ['Cy', 99, 'Hello Cy, you owe $0.99'],
    ['Di', 100000, 'Hello Di, you owe $1000.00'],
  ];
  test.each(cases)('greets %s', async (name, cents, want) => {
    await wait(500);
    expect(greet(name, cents)).toBe(want);
  });
});
