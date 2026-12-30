import { createHash } from 'node:crypto'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { join, relative } from 'node:path'

const here = import.meta.dirname
const { kit, files } = JSON.parse(readFileSync(join(here, 'kit.lock.json'), 'utf8'))
const found = readdirSync(here, { recursive: true, withFileTypes: true })
  .filter((entry) => entry.isFile() && entry.name !== 'kit.lock.json')
  .map((entry) => relative(here, join(entry.parentPath, entry.name)))
const hash = (file) => createHash('sha256').update(readFileSync(file)).digest('hex').slice(0, 16)
const wrong = [
  ...Object.keys(files)
    .filter((file) => !existsSync(join(here, file)))
    .map((file) => `missing: ${file}`),
  ...found.filter((file) => !(file in files)).map((file) => `not of the kit: ${file}`),
  ...found
    .filter((file) => file in files && files[file] !== hash(join(here, file)))
    .map((file) => `changed: ${file}`),
]
if (wrong.length > 0) {
  console.error(
    `The copy of the kit ${kit} was edited here. Change the kit and sync it again.\n${wrong.join('\n')}`,
  )
  process.exit(1)
}
console.log(`kit ${kit}: ${found.length} files as delivered`)
