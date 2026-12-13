const { slug } = require('../src/text')

test('slugs one word', () => {
  expect(slug('Word')).toBe('word')
})
