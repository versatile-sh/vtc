it('takes ten minutes in the first attempt', { retries: 0 }, () => {
  cy.task('attempt').then((attempt) => {
    if (attempt === '1') cy.wait(600000)
  })
})
