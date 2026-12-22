it('fails in the first attempt of its job', () => {
  cy.task('attempt').then((attempt) => expect(attempt).not.to.equal('1'))
})
