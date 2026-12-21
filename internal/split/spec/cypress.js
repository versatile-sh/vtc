'use strict'

const fs = require('fs')
const path = require('path')

const [folder, args, ...specs] = process.argv.slice(1)
const own = path.resolve(process.env.VTC_RESULTS.replace(/\.json$/, '') + '-files')

process.env.CYPRESS_SCREENSHOTS_FOLDER = path.join(own, 'screenshots')
process.env.CYPRESS_VIDEOS_FOLDER = path.join(own, 'videos')
process.env.CYPRESS_DOWNLOADS_FOLDER = path.join(own, 'downloads')

const freeDisplay = () => {
  let number = 100 + (process.pid % 50000)
  while (fs.existsSync(`/tmp/.X${number}-lock`)) number++
  return String(number)
}

if (process.platform === 'linux' && !process.env.DISPLAY && !process.env.XVFB_DISPLAY_NUM) {
  process.env.XVFB_DISPLAY_NUM = freeDisplay()
}

const list = (value) => (Array.isArray(value) ? value : value ? [value] : [])

const testOf = (test) => ({
  title: list(test.title),
  state: test.state,
  duration: test.duration,
  message: test.displayError || '',
  attempts: list(test.attempts).map((attempt) => attempt.state),
})

const shotOf = (shot) => ({
  path: shot.path,
  name: shot.name || '',
  taken_at: shot.takenAt || '',
  width: shot.width,
  height: shot.height,
})

const runOf = ({ spec, stats = {}, error, video, screenshots, tests }) => ({
  spec: spec.relative,
  started_at: stats.startedAt || '',
  ended_at: stats.endedAt || '',
  duration: stats.duration,
  failures: stats.failures || 0,
  error: error ? String(error) : '',
  video: video || '',
  screenshots: list(screenshots).map(shotOf),
  tests: list(tests).map(testOf),
})

const main = async () => {
  const cypress = require(require.resolve('cypress', { paths: [process.cwd()] }))
  const options = await cypress.cli.parseRunArguments(['cypress', 'run', ...JSON.parse(args)])
  const result = await cypress.run({ ...options, spec: specs.join(',') })
  const config = result.config || {}
  const runs = list(result.runs).map(runOf)
  const refused = result.status === 'failed'
  fs.writeFileSync(
    path.join(folder, 'cypress.json'),
    JSON.stringify({
      version: result.cypressVersion || '',
      browser: { name: result.browserName || '', version: result.browserVersion || '' },
      error: refused ? result.message || 'Cypress could not run' : '',
      include: list(config.specPattern),
      exclude: list(config.excludeSpecPattern),
      runs,
    }),
  )
  if (refused || result.totalFailed > 0 || runs.some((run) => run.error || run.failures > 0)) {
    process.exitCode = 1
  }
}

main().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
