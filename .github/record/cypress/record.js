const fs = require('fs')
const cypress = require('cypress')
const [out, ...args] = process.argv.slice(2)
const main = async () => {
  const options = await cypress.cli.parseRunArguments(['cypress', 'run', ...args])
  const result = await cypress.run(options)
  const c = result.config || {}
  const picked = { ...result, config: { keys: Object.keys(c).length, specPattern: c.specPattern, excludeSpecPattern: c.excludeSpecPattern, additionalIgnorePattern: c.additionalIgnorePattern } }
  fs.writeFileSync(out, JSON.stringify(picked, null, 2))
  console.log('EXIT-SHAPE', out, result.status, result.totalFailed)
}
main().catch((e) => { fs.writeFileSync(out, JSON.stringify({ thrown: String(e && e.stack) }, null, 2)) })
