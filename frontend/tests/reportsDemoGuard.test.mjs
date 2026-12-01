import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join, relative, sep } from 'node:path'
import { describe, test } from 'node:test'

import { reportsDemoEnabled } from '../src/platform/reportsDemo.ts'

const SRC = join(process.cwd(), 'src')
const read = (...parts) => readFileSync(join(SRC, ...parts), 'utf8')
const squash = (s) => s.replace(/\s+/g, ' ')
const code = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '')
const sources = (dir) => readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
  const p = join(dir, e.name)
  return e.isDirectory() ? sources(p) : /\.(ts|tsx)$/.test(e.name) ? [p] : []
})
const rel = (file) => relative(SRC, file).split(sep).join('/')

describe('whether the Reports demo exists in this build', () => {
  test('it is enabled in development', () => {
    assert.equal(reportsDemoEnabled(false), true)
  })

  test('it is disabled in production', () => {
    assert.equal(reportsDemoEnabled(true), false)
  })
})

describe('the menu, the route and the loading all ask the same function', () => {
  test('the sidebar entry sits behind reportsDemoEnabled(import.meta.env.PROD)', () => {
    const src = squash(read('components', 'layout', 'Sidebar.tsx'))
    assert.match(src, /import \{ reportsDemoEnabled \} from '\.\.\/\.\.\/platform\/reportsDemo'/)
    assert.match(src, /REPORTS_DEMO_ENTRY: readonly NavChild\[\] = reportsDemoEnabled\(import\.meta\.env\.PROD\) \? \[\{ id: 'reports\.analytics', label: 'Executive Analytics \(demo\)', target: at\('reports-demo'\) \}\] : \[\]/)
    assert.match(src, /\.\.\.REPORTS_DEMO_ENTRY,/)
    // The entry is written once, and only inside the guarded constant.
    assert.equal((src.match(/Executive Analytics/g) ?? []).length, 1)
    assert.equal((src.match(/'reports\.analytics'/g) ?? []).length, 1)
  })

  test('the route shows the demo only behind the same function, and falls back to Home', () => {
    const src = squash(read('App.tsx'))
    assert.match(src, /import \{ reportsDemoEnabled \} from '\.\/platform\/reportsDemo'/)
    assert.match(src, /case 'reports-demo': .*return reportsDemoEnabled\(import\.meta\.env\.PROD\) \? <ReportsDemoRoute \/> : <HomePage \{\.\.\.page\} capabilities=\{capabilities\} \/>/)
  })

  test('the page is loaded by a dynamic import behind the same function', () => {
    const src = squash(read('pages', 'ReportsDemoRoute.tsx'))
    assert.match(src, /import \{ reportsDemoEnabled \} from '\.\.\/platform\/reportsDemo'/)
    assert.match(src, /reportsDemoEnabled\(import\.meta\.env\.PROD\) \? lazy\(\(\) => import\('\.\/ReportsDemoPage'\)/)
    assert.ok(!/from '\.\/ReportsDemoPage'/.test(src), 'the page must not be imported statically')
  })

  test('no file decides on its own: every use of the production flag goes through the function', () => {
    const offenders = []
    for (const file of sources(SRC)) {
      const src = code(readFileSync(file, 'utf8'))
      for (const m of src.matchAll(/import\.meta\.env\.(PROD|DEV|MODE)/g)) {
        // The only reads are the three arguments to reportsDemoEnabled(...).
        const before = src.slice(Math.max(0, m.index - 22), m.index)
        if (!/reportsDemoEnabled\($/.test(before)) offenders.push(`${rel(file)}: ${m[0]}`)
      }
    }
    assert.deepEqual(offenders, [])
  })
})

describe('nothing reaches the demo code except through the guard', () => {
  const DEMO_IMPORT = /(?:from\s+|import\()\s*['"]([^'"]*(?:reportsDemo\/|ReportsDemoPage|\/demoAi)[^'"]*)['"]/g
  // The demo's own files, and the one guarded loader (a dynamic import, not a static one).
  const inDemo = (file) => file.startsWith('pages/reportsDemo/') || file === 'pages/ReportsDemoPage.tsx' || file === 'platform/demoAi.ts'

  test('only the demo itself and the guarded loader import the demo code', () => {
    const outside = []
    for (const file of sources(SRC)) {
      const name = rel(file)
      if (inDemo(name)) continue
      for (const m of readFileSync(file, 'utf8').matchAll(DEMO_IMPORT)) outside.push(`${name} -> ${m[1]}`)
    }
    assert.deepEqual(outside, ['pages/ReportsDemoRoute.tsx -> ./ReportsDemoPage'])
  })

  test('the demo address is written once, in the demo service file', () => {
    const holders = sources(SRC).filter((f) => /localhost:18090/.test(readFileSync(f, 'utf8'))).map(rel)
    assert.deepEqual(holders, ['platform/demoAi.ts'])
  })

  test('App.tsx and Sidebar.tsx never name the page or its service', () => {
    for (const file of [read('App.tsx'), read('components', 'layout', 'Sidebar.tsx')]) {
      assert.ok(!/ReportsDemoPage|demoAi|reportsDemo\//.test(file))
    }
  })

  test('the type reference for import.meta.env is in place', () => {
    assert.match(read('vite-env.d.ts'), /<reference types="vite\/client" \/>/)
  })
})
