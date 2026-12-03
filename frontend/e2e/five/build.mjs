import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../../', import.meta.url))
const [destination] = process.argv.slice(2)
assert(destination, 'Usage: node frontend/e2e/five/build.mjs OUTPUT_DIR')
const out = path.resolve(destination)
const manifest = path.join(out, 'build.json')
assert(!existsSync(manifest), 'Use a fresh build output directory')
mkdirSync(out, { recursive: true })

const git = args => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trimEnd()
const sourceHead = git(['rev-parse', 'HEAD'])
const version = sourceHead.slice(0, 12)
const sourceStatus = git(['status', '--porcelain'])
const frontend = path.join(root, 'frontend')
const web = path.join(frontend, 'dist')
const backend = path.join(root, 'backend')
const embedded = path.join(backend, 'internal', 'webui', 'dist')
const binary = path.join(out, process.platform === 'win32' ? 'simo.exe' : 'simo')

execFileSync(process.execPath, ['build.mjs'], { cwd: frontend, stdio: 'inherit' })
mkdirSync(embedded, { recursive: true })
cpSync(web, embedded, { recursive: true })
execFileSync(process.env.GO || 'go', ['build', '-ldflags', '-X simo/internal/platform/system.Version=' + version,
  '-o', binary, './cmd/simo'], { cwd: backend, stdio: 'inherit' })
assert.equal(git(['rev-parse', 'HEAD']), sourceHead, 'Source revision changed during the build')
assert.equal(git(['status', '--porcelain']), sourceStatus, 'Worktree status changed during the build')

const digest = file => createHash('sha256').update(readFileSync(file)).digest('hex')
const buildId = /<meta name="build-id" content="([^"]+)"/.exec(readFileSync(path.join(embedded, 'index.html'), 'utf8'))?.[1]
assert(buildId, 'Embedded web assets have no build ID')
const servedAssets = Object.fromEntries(['app.css', 'app.js'].map(name => [name, digest(path.join(embedded, 'assets', name))]))
writeFileSync(manifest, JSON.stringify({ sourceHead, sourceStatus, version, binary, sha256: digest(binary), buildId, servedAssets }, null, 2) + '\n', { flag: 'wx' })
console.log(manifest)
