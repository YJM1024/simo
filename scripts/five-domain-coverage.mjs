// Run from any directory. Outputs stay separate per layer and invocation.
import { createHash } from 'node:crypto'
import { closeSync, existsSync, mkdirSync, mkdtempSync, openSync, readFileSync, readdirSync, realpathSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const backend = join(root, 'backend')
const frontend = join(root, 'frontend')
const go = process.env.GO || 'go'
const parent = resolve(process.env.SIMO_COVERAGE_OUTPUT || join(root, 'build/five-domain-coverage'))
mkdirSync(parent, { recursive: true })
const output = mkdtempSync(join(parent, `${new Date().toISOString().replaceAll(':', '-')}-`))
const minimum = 95
const goScope = './cmd/simo,./internal/...'

function revision() {
  const run = args => spawnSync('git', args, { cwd: root, encoding: 'utf8' }).stdout?.trim()
  const top = run(['rev-parse', '--show-toplevel'])
  return top && realpathSync(top) === realpathSync(root) ? run(['rev-parse', 'HEAD']) : null
}

function inputDigest() {
  const hash = createHash('sha256')
  const files = ['backend/go.mod', 'backend/go.sum', 'frontend/package.json', 'frontend/pnpm-lock.yaml', 'frontend/pnpm-workspace.yaml', 'frontend/tsconfig.json', 'frontend/vitest.config.ts', 'scripts/five-domain-coverage.mjs']
  for (const dir of ['backend/cmd', 'backend/internal', 'backend/tools', 'frontend/src', 'frontend/test', 'frontend/tests', 'frontend/testing']) {
    const base = join(root, dir)
    if (!existsSync(base)) continue
    for (const entry of readdirSync(base, { recursive: true, withFileTypes: true })) {
      if (!entry.isFile()) continue
      const path = join(entry.parentPath, entry.name).slice(root.length + 1).replaceAll('\\', '/')
      // The shipped bundle has a separate build ID and hash below.
      if (!path.startsWith('backend/internal/webui/dist/')) files.push(path)
    }
  }
  for (const file of files.sort()) {
    hash.update(file).update('\0')
    hash.update(existsSync(join(root, file)) ? createHash('sha256').update(readFileSync(join(root, file))).digest('hex') : 'absent')
    hash.update('\0')
  }
  return hash.digest('hex')
}

function embeddedFrontend() {
  const dist = join(backend, 'internal/webui/dist')
  if (!existsSync(join(dist, 'index.html'))) return null
  const assets = {}
  for (const file of readdirSync(dist, { recursive: true, withFileTypes: true })) {
    if (file.isFile()) {
      const path = join(file.parentPath, file.name)
      assets[path.slice(dist.length + 1).replaceAll('\\', '/')] = createHash('sha256').update(readFileSync(path)).digest('hex')
    }
  }
  const buildId = /<meta name="build-id" content="([^"]+)"/.exec(readFileSync(join(dist, 'index.html'), 'utf8'))?.[1]
  return { buildId: buildId ?? null, sha256: Object.fromEntries(Object.entries(assets).sort(([a], [b]) => a.localeCompare(b))) }
}

function execute(program, args, cwd, directory, stdoutName, env = process.env) {
  const stdout = openSync(join(directory, stdoutName), 'w')
  const stderr = openSync(join(directory, 'stderr.log'), 'w')
  try {
    const result = spawnSync(program, args, { cwd, env, stdio: ['ignore', stdout, stderr], windowsHide: true })
    return { args: [program, ...args], exitCode: result.status, signal: result.signal, error: result.error?.message }
  } finally {
    closeSync(stdout)
    closeSync(stderr)
  }
}

function readJSON(file) {
  return existsSync(file) ? JSON.parse(readFileSync(file, 'utf8')) : null
}

function goMeasurement(profile, modulePath) {
  if (!existsSync(profile)) return null
  // A profile may list the same instrumented block for multiple test binaries.
  const blocks = new Map()
  for (const record of readFileSync(profile, 'utf8').split(/\r?\n/)) {
    if (!record || record.startsWith('mode:')) continue
    const fields = /^(.*):([\d.,]+) (\d+) (\d+)$/.exec(record)
    if (!fields) throw new Error(`Unrecognised Go coverage record: ${record}`)
    const [, file, range, n, hits] = fields
    if (!file.startsWith(modulePath + '/internal/') && !file.startsWith(modulePath + '/cmd/simo/')) continue
    const id = file + ':' + range
    const old = blocks.get(id)
    if (old && old.statements !== Number(n)) throw new Error(`Inconsistent block size: ${id}`)
    blocks.set(id, { file, statements: Number(n), covered: Number(hits) > 0 || !!old?.covered })
  }
  const packages = {}
  const files = {}
  const statements = { covered: 0, total: 0 }
  for (const block of blocks.values()) {
    const pkg = block.file.slice(0, block.file.lastIndexOf('/'))
    const item = packages[pkg] ??= { covered: 0, total: 0 }
    const file = files[block.file] ??= { covered: 0, total: 0 }
    for (const target of [file, item, statements]) {
      target.total += block.statements
      if (block.covered) target.covered += block.statements
    }
  }
  return { statements, packages, files }
}

function meets(metric) {
  return !!metric && metric.total > 0 && metric.covered * 100 >= minimum * metric.total
}

function runGo(layer, directory) {
  const profile = join(directory, 'go.cover')
  const pattern = layer === 'unit' ? '^TestUnit' : '^TestIntegration'
  const command = execute(go, ['test', '-count=1', '-json', '-covermode=atomic', `-coverpkg=${goScope}`, `-coverprofile=${profile}`, '-run', pattern, './...'], backend, directory, 'events.jsonl')
  const counts = { passed: 0, failed: 0, skipped: 0 }
  const skippedTests = []
  for (const line of readFileSync(join(directory, 'events.jsonl'), 'utf8').split(/\r?\n/).filter(Boolean)) {
    const event = JSON.parse(line)
    if (event.Test && event.Action === 'skip') skippedTests.push(event.Package + '/' + event.Test)
    if (event.Test && !event.Test.includes('/')) {
      if (event.Action === 'pass') counts.passed++
      if (event.Action === 'skip') counts.skipped++
      if (event.Action === 'fail') counts.failed++
    }
  }
  const modulePath = /^module\s+(\S+)/m.exec(readFileSync(join(backend, 'go.mod'), 'utf8'))[1]
  const coverage = goMeasurement(profile, modulePath)
  const testsPassed = command.exitCode === 0 && counts.passed > 0 && counts.failed === 0 && skippedTests.length === 0
  return { command, counts, skippedTests, coverage, testsPassed, thresholdPassed: testsPassed && meets(coverage?.statements) }
}

function runFrontend(layer, directory) {
  const testReport = join(directory, 'tests.json')
  const args = ['node_modules/vitest/vitest.mjs', 'run', '--config', 'vitest.config.ts', '--coverage', '--reporter=json', `--outputFile=${testReport}`, `--coverage.reportsDirectory=${join(directory, 'coverage')}`]
  const command = execute(process.execPath, args, frontend, directory, 'stdout.log', { ...process.env, SIMO_TEST_LAYER: layer })
  const result = readJSON(testReport)
  const summary = readJSON(join(directory, 'coverage/coverage-summary.json'))
  const reported = new Set(Object.keys(summary || {}).map(path => path.replaceAll('\\', '/')))
  const missingSources = []
  for (const entry of readdirSync(join(frontend, 'src'), { recursive: true, withFileTypes: true })) {
    const path = join(entry.parentPath, entry.name).replaceAll('\\', '/')
    if (entry.isFile() && /\.tsx?$/.test(path) && !/\.(?:d|test|spec|test-utils)\.tsx?$|\/__tests__\//.test(path) && !reported.has(path)) {
      missingSources.push(path)
    }
  }
  const testsPassed = command.exitCode === 0 && result?.success === true && result.numPassedTests > 0 && !result.numPendingTests && !result.numTodoTests
  return {
    command,
    counts: result && { passed: result.numPassedTests, failed: result.numFailedTests, skipped: result.numPendingTests, todo: result.numTodoTests },
    coverage: summary?.total ?? null,
    missingSources,
    testsPassed,
    thresholdPassed: testsPassed && missingSources.length === 0 && meets(summary?.total?.lines),
  }
}

function show(metric) {
  if (!metric?.total) return 'unmeasured'
  return `${metric.covered}/${metric.total} (${(100 * metric.covered / metric.total).toFixed(2)}%)`
}

const report = {
  revision: revision(),
  sourceAtStart: inputDigest(),
  embeddedFrontend: embeddedFrontend(),
  startedAt: new Date().toISOString(),
  host: { platform: process.platform, arch: process.arch, node: process.version, go: spawnSync(go, ['version'], { encoding: 'utf8' }).stdout?.trim() },
  minimum,
  scope: { go: goScope, frontend: 'all frontend/src TS/TSX production files; Vitest includes unimported files', goMetric: 'statements', frontendMetric: 'lines' },
  layers: {},
}
for (const layer of ['unit', 'integration']) {
  const result = report.layers[layer] = {}
  for (const [language, run] of [['go', runGo], ['frontend', runFrontend]]) {
    const directory = join(output, layer, language)
    mkdirSync(directory, { recursive: true })
    try {
      result[language] = run(layer, directory)
    } catch (error) {
      result[language] = { error: String(error), thresholdPassed: false }
    }
    const entry = result[language]
    console.log(`${layer}/${language}: ${show(entry.coverage?.[language === 'go' ? 'statements' : 'lines'])}, testsPassed=${entry.testsPassed ?? false}`)
  }
}
report.sourceAtEnd = inputDigest()
report.finishedAt = new Date().toISOString()
report.sourceStable = report.sourceAtStart === report.sourceAtEnd
report.embeddedAssetsStable = JSON.stringify(report.embeddedFrontend) === JSON.stringify(embeddedFrontend())
const { unit, integration } = report.layers
const goTotal = unit.go.coverage?.statements.total
const webTotal = unit.frontend.coverage?.lines.total
report.denominatorsMatch = goTotal > 0 && webTotal > 0 && goTotal === integration.go.coverage?.statements.total
  && webTotal === integration.frontend.coverage?.lines.total
report.passed = report.sourceStable && report.embeddedAssetsStable && report.denominatorsMatch
  && Object.values(report.layers).every(layer => Object.values(layer).every(item => item.thresholdPassed))
writeFileSync(join(output, 'report.json'), JSON.stringify(report, null, 2) + '\n')
console.log(join(output, 'report.json'))
if (!report.passed) process.exitCode = 1
