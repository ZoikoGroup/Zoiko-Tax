// Runs tests/*.test.mjs against the TypeScript sources. There is no DOM and no test
// framework dependency: esbuild (already installed with vite) turns the TypeScript
// the tests import into plain JavaScript in a temp folder, and `node --test` runs it.
import { build } from 'esbuild'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, readdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const entries = readdirSync(here).filter((f) => f.endsWith('.test.mjs')).map((f) => join(here, f))
const out = mkdtempSync(join(tmpdir(), 'ztax-fe-tests-'))
let code = 1
try {
  // `jsx: 'automatic'` compiles .tsx the way the app does (react-jsx), so a test can render a real
  // component with react-dom/server. The banner gives the bundled Node build of react-dom/server the
  // `require` it asks for; neither adds a dependency.
  await build({
    entryPoints: entries, bundle: true, platform: 'node', format: 'esm', outdir: out, outExtension: { '.js': '.mjs' }, logLevel: 'error',
    jsx: 'automatic',
    banner: { js: "import { createRequire as __ztaxCreateRequire } from 'node:module'; const require = __ztaxCreateRequire(import.meta.url);" },
  })
  const files = readdirSync(out).filter((f) => f.endsWith('.mjs')).map((f) => join(out, f))
  code = spawnSync(process.execPath, ['--test', ...files], { stdio: 'inherit' }).status ?? 1
} finally {
  rmSync(out, { recursive: true, force: true })
}
process.exit(code)
