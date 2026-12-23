'use strict'

const fs = require('fs')
const path = require('path')
const { fileURLToPath, pathToFileURL } = require('url')

const beside = {
  settings: path.join(__dirname, 'settings.json'),
  config: path.join(__dirname, 'config'),
  events: path.join(__dirname, 'events'),
  cancelled: path.join(__dirname, 'cancelled'),
  report: path.join(__dirname, 'cypress.json'),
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

const browserOf = (name, version) => ({ name: name || '', version: version || '' })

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

const append = (file, text) => {
  try {
    fs.appendFileSync(file, `${text}\n`)
  } catch (error) {
    console.error(`vtc: ${error.message}`)
  }
}

const say = (spec, status, more = {}) => {
  if (!process.env.VTC_SPEC_PROGRESS) return
  const line = { type: 'spec', at: new Date().toISOString(), spec: spec.split('\\').join('/'), status, ...more }
  const text = JSON.stringify(line)
  append(process.env.VTC_SPEC_PROGRESS, Buffer.byteLength(text) < maxLine ? text : JSON.stringify({ ...line, tests: undefined }))
}

const keep = (event) => append(beside.events, JSON.stringify(event))

const handlersOf = (max) => {
  const seen = new Set()
  let failed = 0
  const once = (event, handler) => (subject, ...rest) => {
    const key = `${event} ${subject?.relative}`
    if (seen.has(key) || fs.existsSync(beside.cancelled)) return
    seen.add(key)
    handler(subject, ...rest)
  }
  return {
    'before:run': once('before:run', ({ cypressVersion, browser, config, specs }) => keep({
      version: cypressVersion || '',
      browser: browserOf(browser?.name, browser?.version),
      include: list(config?.specPattern),
      exclude: list(config?.excludeSpecPattern),
      specs: list(specs).map((spec) => spec.relative),
    })),
    'before:spec': once('before:spec', (spec) => {
      if (max && failed >= max) {
        keep({ stopped: failed })
        throw new Error(`vtc starts no other spec: ${failed} failed, as many as max-failures allows`)
      }
      say(spec.relative, 'running')
    }),
    'after:spec': once('after:spec', (spec, results) => {
      const run = runOf({ ...results, spec })
      if (isFailed(run)) failed++
      keep({ run })
      const unnamed = isFailed(run) && run.tests.length === 0
      say(run.spec, isFailed(run) ? 'failed' : 'passed', { duration_ms: milliseconds(run.duration), tests: unnamed ? undefined : run.tests.map(progressOf) })
    }),
  }
}

const settings = () => JSON.parse(fs.readFileSync(beside.settings, 'utf8'))

const watched = (section, handlers, file) => {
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
      return setup(both, { ...config, configFile: file })
    },
  }
}

const around = (loaded) => {
  const config = loaded.default || loaded
  if (typeof config !== 'object') return config
  const { file, max } = settings()
  const handlers = handlersOf(max)
  const out = { ...config }
  for (const type of ['e2e', 'component']) {
    if (type in config) out[type] = watched(config[type], handlers, file)
  }
  return out
}

const nearest = (name, dir) => {
  const found = `${dir}${path.sep}${name}`
  if (fs.existsSync(found)) return found
  const above = path.dirname(dir)
  return above === dir ? undefined : nearest(name, above)
}

const isModule = (file) => {
  const kind = path.extname(file).toLowerCase()[1]
  if (kind === 'm' || kind === 'c') return kind === 'm'
  try {
    return JSON.parse(fs.readFileSync(nearest('package.json', path.dirname(file)), 'utf8')).type === 'module'
  } catch {
    return false
  }
}

const bringTypeScript = (project) => {
  const compiler = nearest(path.join('node_modules', 'typescript'), project)
  const options = nearest('tsconfig.json', project)
  if (compiler) {
    fs.mkdirSync(path.join(beside.config, 'node_modules'))
    fs.symlinkSync(compiler, path.join(beside.config, 'node_modules', 'typescript'), 'junction')
  }
  if (options) fs.writeFileSync(path.join(beside.config, 'tsconfig.json'), JSON.stringify({ extends: path.relative(beside.config, options) }))
}

const configAround = (given, max) => {
  const names = given ? [given] : fs.readdirSync('.').filter((name) => /^cypress\.config\.[cm]?[jt]s$/.test(name))
  if (names.length !== 1) return undefined
  const url = pathToFileURL(names[0])
  const file = fileURLToPath(url)
  const namesake = `${beside.config}${path.sep}${path.basename(file)}`
  const [type, text] = isModule(file)
    ? ['module', `import vtc from '../vtc.cjs'\nimport * as loaded from ${JSON.stringify(url.href)}\nexport default vtc.around(loaded)\n`]
    : ['commonjs', `module.exports = require('../vtc.cjs').around(require(${JSON.stringify(file)}))\n`]
  fs.writeFileSync(beside.settings, JSON.stringify({ file, max }))
  fs.mkdirSync(beside.config)
  fs.writeFileSync(path.join(beside.config, 'package.json'), JSON.stringify({ type }))
  fs.writeFileSync(namesake, text)
  bringTypeScript(path.dirname(file))
  return namesake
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

const reportOf = (result) => ({
  version: result.cypressVersion || '',
  browser: browserOf(result.browserName, result.browserVersion),
  error: isRefused(result) ? result.message || 'Cypress could not run' : '',
  include: list(result.config?.specPattern),
  exclude: list(result.config?.excludeSpecPattern),
  runs: list(result.runs).map(runOf),
})

const main = async ([given, ...specs]) => {
  prepare()
  const { args, max } = JSON.parse(given)
  const cypress = require(require.resolve('cypress', { paths: [process.cwd()] }))
  const options = { ...(await cypress.cli.parseRunArguments(['cypress', 'run', ...args])), spec: specs.join(',') }
  const configFile = process.env.VTC_SPEC_PROGRESS || max ? configAround(options.configFile, max) : undefined
  let result = await cypress.run(configFile ? { ...options, configFile } : options)
  if (configFile && isRefused(result) && !fs.existsSync(beside.events)) {
    const lost = [process.env.VTC_SPEC_PROGRESS && 'progress.ndjson tells of its specs only at the end', process.env.VTC_SPEC_PROGRESS && 'a cancelled shard keeps none of them', max && 'max-failures does not stop it']
    console.error(`vtc: Cypress did not start with the configuration that vtc puts around the one of the project; starting it with the one of the project, so ${new Intl.ListFormat('en').format(lost.filter(Boolean))}`)
    result = await cypress.run(options)
  }
  const report = reportOf(result)
  fs.writeFileSync(beside.report, JSON.stringify(report))
  if (report.error || result.totalFailed > 0 || report.runs.some(isFailed)) {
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
