it('passes on the second attempt', () => {
  expect(Cypress.currentRetry).to.equal(1)
})
