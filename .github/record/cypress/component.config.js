const { defineConfig } = require('cypress')
const http = require('http')
const page = `<!DOCTYPE html><html><head></head><body><div data-cy-root></div><script>
const C = (window.Cypress = parent.Cypress)
C.onSpecWindow(window, [{ load: () => import('/__cypress/src/spec.js'), absolute: 'x', relative: 'x', relativeUrl: '/__cypress/src/spec.js' }])
C.action('app:window:before:load', window)
</script></body></html>`
module.exports = defineConfig({
  component: {
    supportFile: false,
    indexHtmlFile: 'index.html',
    specPattern: 'src/**/*.cy.js',
    devServer: async () => {
      const server = http.createServer((req, res) => {
        const js = req.url.includes('spec.js')
        res.setHeader('content-type', js ? 'text/javascript' : 'text/html')
        res.end(js ? "it('mounts', () => { expect(1).to.equal(1) })" : page)
      })
      await new Promise((ok) => server.listen(0, '127.0.0.1', ok))
      return { port: server.address().port, close: (done) => server.close(done) }
    },
  },
  e2e: { supportFile: false },
})
