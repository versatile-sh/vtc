const { add } = require('../src/math')

function spin(ms) {
  const end = Date.now() + ms
  let n = 0
  while (Date.now() < end) {
    n += 1
  }
  return n
}

describe('slow', () => {
  for (let i = 0; i < 6; i++) {
    test(`spins ${i} (a+b)`, () => {
      spin(60)
      expect(add(i, i)).toBe(2 * i)
    })
  }
})
