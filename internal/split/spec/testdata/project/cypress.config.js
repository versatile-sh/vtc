const { defineConfig } = require('cypress')

module.exports = defineConfig({
  retries: { runMode: 1, openMode: 0 },
  video: true,
  e2e: {
    supportFile: false,
    setupNodeEvents (on) {
      on('task', { attempt: () => process.env.GITHUB_RUN_ATTEMPT || '1' })
    },
  },
})
