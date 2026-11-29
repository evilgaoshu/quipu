// Fails the production build if mock code leaked into it.
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'

const root = process.argv[2] ?? 'dist'
const banned = [/mockServiceWorker/, /\[MSW\]/, /QUIPU_MOCK_DB/]
let bad = 0

function walk(dir) {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) {
      walk(p)
      continue
    }
    if (name === 'mockServiceWorker.js') {
      console.error(`check-dist: ${p} must not be in a production build`)
      bad++
      continue
    }
    if (!/\.(js|html|css)$/.test(name)) continue
    const text = readFileSync(p, 'utf8')
    for (const re of banned) {
      if (re.test(text)) {
        console.error(`check-dist: ${p} contains ${re}`)
        bad++
      }
    }
  }
}

walk(root)
if (bad) process.exit(1)
console.log(`check-dist: ${root} is clean`)
