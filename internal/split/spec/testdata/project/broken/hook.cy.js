describe('a broken hook', () => {
  before(() => {
    throw new Error('no fixture')
  })

  it('never starts', () => {})
  it('never starts either', () => {})
})
