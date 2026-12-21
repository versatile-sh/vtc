it('fails on every attempt', () => {
  cy.wrap('left', { timeout: 10 }).should('equal', 'right')
})

it('passes after it', () => {
  expect(true).to.equal(true)
})
