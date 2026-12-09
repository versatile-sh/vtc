const { clamp } = require('../src/math')
const { pad } = require('../src/text')

describe('mixed', () => {
  test('uses both modules', () => {
    expect(pad(String(clamp(7, 0, 5)), 3)).toBe('5  ')
  })
  test.skip('is skipped', () => {
    expect(true).toBe(false)
  })
  test.todo('later')
})
