'use strict'

const fs = require('fs')
const path = require('path')
const { pathToFileURL } = require('url')

const beside = (name) => path.join(__dirname, name)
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

const runOf = ({ spec, stats, error, video, screenshots, tests }) => ({
  spec: spec.relative,
  started_at: stats?.startedAt || '',
  ended_at: stats?.endedAt || '',
  duration: stats?.duration,
  failures: stats?.failures || 0,
  error: error ? String(error) : '',
  video: video || '',
  screenshots: list(screenshots).map(shotOf),
  tests: list(tests).map(testOf),
})

const isFailed = (run) => run.error !== '' || run.failures > 0

const milliseconds = (value) => (value >= 0 ? Math.round(value) : undefined)

const statusOf = ({ state, attempts }) => {
  if (state === 'passed' && attempts.includes('failed')) return 'flaky'
  return { pending: 'skipped', skipped: 'not_run' }[state] || state
}

const progressOf = (test) => ({
  title: test.title,
  status: statusOf(test),
  duration_ms: milliseconds(test.duration),
  retries: test.attempts.length > 0 ? test.attempts.length - 1 : undefined,
})

const maxLine = 1 << 20

const say = (spec, status, more = {}) => {
  if (!process.env.VTC_SPEC_PROGRESS) return
  const line = { type: 'spec', at: new Date().toISOString(), spec: spec.split('\\').join('/'), status, ...more }
  const text = JSON.stringify(line)
  try {
    fs.appendFileSync(process.env.VTC_SPEC_PROGRESS, `${Buffer.byteLength(text) < maxLine ? text : JSON.stringify({ ...line, tests: undefined })}\n`)
  } catch (error) {
    console.error(`vtc: ${error.message}`)
  }
}

const handlersOf = () => {
  const seen = new Set()
  const once = (event, handler) => (subject, ...rest) => {
    const key = `${event} ${subject?.relative}`
    if (seen.has(key)) return
    seen.add(key)
    handler(subject, ...rest)
  }
  return {
    'before:run': once('before:run', () => fs.writeFileSync(beside('began'), '')),
    'before:spec': once('before:spec', (spec) => say(spec.relative, 'running')),
    'after:spec': once('after:spec', (spec, results) => {
      const run = runOf({ ...results, spec })
      const unnamed = isFailed(run) && run.tests.length === 0
      say(run.spec, isFailed(run) ? 'failed' : 'passed', { duration_ms: milliseconds(run.duration), tests: unnamed ? undefined : run.tests.map(progressOf) })
    }),
  }
}

const settings = () => JSON.parse(fs.readFileSync(beside('settings.json'), 'utf8'))

const watched = (section, handlers, shown) => {
  const setup = section?.setupNodeEvents
  if (!section || (setup && typeof setup !== 'function')) return section
  return {
    ...section,
    setupNodeEvents: async (on, config) => {
      for (const [event, handler] of Object.entries(handlers)) on(event, handler)
      if (!setup) return undefined
      const both = (event, theirs) => {
        const ours = handlers[event]
        on(event, ours && typeof theirs === 'function' ? async (...args) => {
          await ours(...args)
          return theirs(...args)
        } : theirs)
      }
      const changed = await setup(both, { ...config, configFile: shown })
      return changed && { ...changed, configFile: config.configFile }
    },
  }
}

const around = (loaded) => {
  const config = loaded.default || loaded
  if (typeof config !== 'object') return config
  const handlers = handlersOf()
  const out = { ...config }
  for (const type of ['e2e', 'component']) {
    if (type in config) out[type] = watched(config[type], handlers, settings().shown)
  }
  return out
}

const isModule = (file) => {
  const kind = path.extname(file).toLowerCase()[1]
  if (kind === 'm' || kind === 'c') return kind === 'm'
  for (let dir = path.dirname(file); ; dir = path.dirname(dir)) {
    try {
      return JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8')).type === 'module'
    } catch (error) {
      if (error.code !== 'ENOENT' || dir === path.dirname(dir)) return false
    }
  }
}

const configAround = (given) => {
  const names = given ? [given] : fs.readdirSync('.').filter((name) => /^cypress\.config\.[cm]?[jt]s$/.test(name))
  if (names.length !== 1) return undefined
  const file = path.resolve(names[0])
  fs.writeFileSync(beside('settings.json'), JSON.stringify({ file, shown: names[0] }))
  if (isModule(file)) {
    const url = JSON.stringify(pathToFileURL(file).href)
    fs.writeFileSync(beside('config.mjs'), `import vtc from './vtc.cjs'\nimport * as loaded from ${url}\nexport default vtc.around(loaded)\n`)
    return beside('config.mjs')
  }
  fs.writeFileSync(beside('config.cjs'), `module.exports = require('./vtc.cjs').around(require(${JSON.stringify(file)}))\n`)
  return beside('config.cjs')
}

const freeDisplay = () => {
  let number = 100 + (process.pid % 50000)
  while (fs.existsSync(`/tmp/.X${number}-lock`)) number++
  return String(number)
}

const prepare = () => {
  const own = path.resolve(process.env.VTC_RESULTS.replace(/\.json$/, '') + '-files')
  process.env.CYPRESS_SCREENSHOTS_FOLDER = path.join(own, 'screenshots')
  process.env.CYPRESS_VIDEOS_FOLDER = path.join(own, 'videos')
  process.env.CYPRESS_DOWNLOADS_FOLDER = path.join(own, 'downloads')
  if (process.platform === 'linux' && !process.env.DISPLAY && !process.env.XVFB_DISPLAY_NUM) {
    process.env.XVFB_DISPLAY_NUM = freeDisplay()
  }
}

const isRefused = (result) => result.status === 'failed'

const main = async ([given, ...specs]) => {
  prepare()
  const cypress = require(require.resolve('cypress', { paths: [process.cwd()] }))
  const options = { ...(await cypress.cli.parseRunArguments(['cypress', 'run', ...JSON.parse(given)])), spec: specs.join(',') }
  const configFile = process.env.VTC_SPEC_PROGRESS && configAround(options.configFile)
  let result = await cypress.run(configFile ? { ...options, configFile } : options)
  if (configFile && isRefused(result) && !fs.existsSync(beside('began'))) {
    console.error('vtc: Cypress did not start with the configuration that vtc puts around the one of the project; starting it with the one of the project, so progress.ndjson tells of its specs only at the end')
    result = await cypress.run(options)
  }
  const config = result.config || {}
  const runs = list(result.runs).map(runOf)
  fs.writeFileSync(
    beside('cypress.json'),
    JSON.stringify({
      version: result.cypressVersion || '',
      browser: { name: result.browserName || '', version: result.browserVersion || '' },
      error: isRefused(result) ? result.message || 'Cypress could not run' : '',
      include: list(config.specPattern),
      exclude: list(config.excludeSpecPattern),
      runs,
    }),
  )
  if (isRefused(result) || result.totalFailed > 0 || runs.some(isFailed)) {
    process.exitCode = 1
  }
}

if (require.main === module) {
  main(process.argv.slice(2)).catch((error) => {
    console.error(error)
    process.exitCode = 1
  })
} else {
  process.chdir(path.dirname(settings().file))
  module.exports = { around }
}
