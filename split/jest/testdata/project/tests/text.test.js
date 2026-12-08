const { slug, title, pad } = require('../src/text')

describe('text', () => {
  test('slugs a title', () => {
    expect(slug(' Hello, World! ')).toBe('hello-world-')
  })
  test('titles words', () => {
    expect(title('a b c')).toBe('A B C')
  })
  test('pads short strings', () => {
    expect(pad('ab', 4)).toBe('ab  ')
  })
  test('keeps long strings', () => {
    expect(pad('abcd', 2)).toBe('abcd')
  })
})
