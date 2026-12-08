const { add, clamp } = require('../src/math')

describe('math', () => {
  test('adds (small) numbers', () => {
    expect(add(1, 2)).toBe(3)
  })
  test('adds negatives', () => {
    expect(add(-1, -2)).toBe(-3)
  })
  test('clamps low', () => {
    expect(clamp(-5, 0, 10)).toBe(0)
  })
  test('clamps high', () => {
    expect(clamp(50, 0, 10)).toBe(10)
  })
  test('keeps inside', () => {
    expect(clamp(5, 0, 10)).toBe(5)
  })
})
