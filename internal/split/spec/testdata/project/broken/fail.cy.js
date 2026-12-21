it('fails on every attempt', () => {
  cy.wrap('left').should('equal', 'right', { timeout: 10 })
})

it('passes after it', () => {
  expect(true).to.equal(true)
})
