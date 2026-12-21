describe('sums', () => {
  it('adds', () => {
    expect(1 + 1).to.equal(2)
  })

  context('of big numbers', () => {
    it('adds', () => {
      cy.wrap(20 + 22).should('equal', 42)
      cy.screenshot('total')
    })
  })

  it.skip('divides', () => {})
})
