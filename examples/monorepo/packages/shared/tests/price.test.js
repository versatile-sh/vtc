const { format, wait } = require('../src/price');

describe('format', () => {
  test('whole dollars', async () => {
    await wait(200);
    expect(format(500)).toBe('$5.00');
  });
  test('cents', async () => {
    await wait(200);
    expect(format(1234)).toBe('$12.34');
  });
  test('zero', async () => {
    await wait(200);
    expect(format(0)).toBe('$0.00');
  });
});
