// Native Linux/macOS smoke for the ZIP a user downloads from Settings.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

const [exe, output] = process.argv.slice(2)
assert(exe && output, 'Usage: node frontend/e2e/five/unix-portable.mjs SIMO NEW_REPORT_DIRECTORY')
assert(['darwin', 'linux'].includes(process.platform))
const binary = path.resolve(exe)
const out = path.resolve(output)
assert(!existsSync(out), 'A fresh output directory is required')
mkdirSync(out, { recursive: true })
const head = execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
const version = head.slice(0, 12)
const arch = process.arch === 'x64' ? 'amd64' : process.arch
const filename = 'simo-' + version + '-' + process.platform + '-' + arch + '.zip'
const zip = path.join(out, filename)
const sha = file => createHash('sha256').update(readFileSync(file)).digest('hex')
const report = { head, version, os: process.platform, arch, filename, boots: [] }
const sandbox = mkdtempSync(path.join(tmpdir(), 'simo-unix-'))
const installed = path.join(sandbox, 'extracted package')
const env = { PATH: process.env.PATH, HOME: sandbox, LANG: 'en_US.UTF-8' }

async function port() {
  const listener = createServer().listen(0, '127.0.0.1')
  await once(listener, 'listening')
  const { port } = listener.address()
  listener.close()
  await once(listener, 'close')
  return port
}

async function run(launcher, inspect) {
  const addr = '127.0.0.1:' + await port()
  const args = launcher === binary ? ['serve', '-model', 'mock'] : []
  const child = spawn(launcher, [...args, '-addr', addr], {
    cwd: sandbox, env: launcher === binary ? { ...env, SIMO_HOME: path.join(sandbox, 'build') } : env,
    stdio: ['ignore', 'ignore', 'inherit'],
  })
  const exited = once(child, 'exit')
  const boot = { program: path.basename(launcher) }
  report.boots.push(boot)
  const request = (route, options) => fetch('http://' + addr + route, { signal: AbortSignal.timeout(10000), ...options })
  const get = async (route, data) => {
    const response = await request(route, data ? {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data),
    } : {})
    assert.equal(response.status, data ? 202 : 200, route)
    return response.json()
  }
  try {
    const deadline = Date.now() + 15000
    for (;;) {
      assert.equal(child.exitCode, null, 'launcher exited during startup')
      const response = await request('/api/health').catch(error => {
        if (error.cause?.code !== 'ECONNREFUSED') throw error
      })
      if (response?.ok) {
        boot.health = await response.json()
        break
      }
      assert(Date.now() < deadline, 'service never became ready')
      await delay(50)
    }
    assert.equal(boot.health.ready, true)
    assert.equal(boot.health.checks.db, 'ok')
    const info = await get('/api/system/info')
    assert.deepEqual([info.version, info.os, info.arch], [version, process.platform, arch])
    const index = await request('/')
    assert.equal(index.status, 200)
    boot.buildId = /<meta name="build-id" content="([^"]+)"/.exec(await index.text())?.[1]
    assert(boot.buildId && boot.buildId === report.boots[0].buildId, 'different or missing embedded UI')
    if (launcher !== binary) {
      assert.equal(info.dataDirectory, path.join(installed, 'data'))
      assert.equal((await get('/api/settings/model')).model.mode, 'mock')
    }
    await inspect(get, request)
  } finally {
    child.kill('SIGTERM')
    const guard = setTimeout(() => child.kill('SIGKILL'), 10000)
    try {
      const [code, signal] = await exited
      boot.exit = { code, signal }
      assert.equal(code, 0, 'server failed to shut down cleanly')
    } finally {
      clearTimeout(guard)
    }
  }
}

try {
  await run(binary, async (get, request) => {
    const info = (await get('/api/system/package')).package
    assert.equal(info.available, true)
    assert.equal(info.filename, filename)
    assert.equal(info.downloadUrl, '/api/system/package/download')
    const response = await request(info.downloadUrl)
    assert.equal(response.status, 200)
    writeFileSync(zip, Buffer.from(await response.arrayBuffer()), { flag: 'wx' })
    report.sha256 = sha(zip)
    writeFileSync(zip + '.sha256', report.sha256 + '  ' + filename + '\n')
  })
  const entries = execFileSync('unzip', ['-Z1', zip], { encoding: 'utf8' }).trim().split('\n')
  const files = ['README.txt', 'config.example.json', 'simo', 'start.sh']
  assert.deepEqual(entries.sort(), [...files, 'manifest.json'].sort())
  execFileSync('unzip', ['-q', zip, '-d', installed])
  const manifest = JSON.parse(readFileSync(path.join(installed, 'manifest.json'), 'utf8'))
  assert.deepEqual([manifest.version, manifest.os, manifest.arch], [version, process.platform, arch])
  assert.equal(manifest.exeSha256, sha(binary))
  assert.deepEqual(manifest.files.map(f => f.path).sort(), files)
  for (const f of manifest.files) {
    const file = path.join(installed, f.path)
    assert.equal(statSync(file).size, f.size)
    assert.equal(sha(file), f.sha256)
  }
  assert.equal(sha(path.join(installed, 'simo')), manifest.exeSha256)
  report.manifest = manifest
  const start = path.join(installed, 'start.sh')
  const text = '便携包重启验证 ' + randomUUID()
  const history = '/api/messages?sessionId=main'
  await run(start, async get => {
    const accepted = await get('/api/chat', { sessionId: 'main', text })
    assert(accepted.messageId)
    report.messageId = accepted.messageId
    const deadline = Date.now() + 8000
    for (;;) {
      const messages = (await get(history)).messages
      const reply = messages.find(m => m.role === 'agent' && m.status === 'done')
      if (reply) {
        assert(messages.some(m => m.id === accepted.messageId && m.text === text))
        assert(reply.id && reply.text)
        report.reply = { id: reply.id, text: reply.text }
        break
      }
      assert(Date.now() < deadline, 'no committed reply within 8s')
      await delay(50)
    }
  })
  await run(start, async get => {
    const messages = (await get(history)).messages
    assert.equal(messages.filter(m => m.id === report.messageId && m.text === text).length, 1)
    assert.equal(messages.filter(m => m.id === report.reply.id && m.status === 'done' && m.text === report.reply.text).length, 1)
    report.restored = true
  })
  assert.equal(execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim(), head)
  report.passed = true
} finally {
  writeFileSync(path.join(out, 'native-smoke.json'), JSON.stringify(report, null, 2) + '\n')
  rmSync(sandbox, { recursive: true, force: true })
}
console.log('Verified native portable package:', zip, report.sha256)
