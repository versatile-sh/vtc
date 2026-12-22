it('fails after a minute in the first attempt', { retries: 0 }, () => {
  cy.task('attempt').then((attempt) => {
    if (attempt === '1') cy.wait(60000).then(() => { throw new Error('broken in the first attempt') })
  })
})
