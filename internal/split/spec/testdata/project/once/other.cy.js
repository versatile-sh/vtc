describe('the shard that passes in the first attempt', () => {
  it('is not run again', () => {
    expect('a job that passed').to.be.a('string')
  })

  it('leaves its record for the check', () => {
    expect('of every attempt').to.be.a('string')
  })
})
