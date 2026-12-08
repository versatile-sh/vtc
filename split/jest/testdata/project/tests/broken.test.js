const { add } = require('../src/math')

describe('broken', () => {
  test('fails on purpose', () => {
    expect(add(1, 1)).toBe(3)
  })
  test('passes next to it', () => {
    expect(add(1, 1)).toBe(2)
  })
})
