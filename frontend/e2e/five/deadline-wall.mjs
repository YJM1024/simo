// AC-CONV-009-18 uses the host wall clock, a real Simo database, and system Chrome.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import fs from 'node:fs'
import { createRequire } from 'node:module'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { setTimeout as wait } from 'node:timers/promises'
import { startFixture } from './model-fixture.mjs'

const [buildFile, output] = process.argv.slice(2)
assert(buildFile && output, 'Usage: node deadline-wall.mjs BUILD.json NEW_REPORT_DIR')
const build = JSON.parse(fs.readFileSync(buildFile, 'utf8'))
const head = execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
assert.equal(build.sourceHead, head)
assert.equal(build.sourceStatus, '')
const binary = path.resolve(build.binary)
assert.equal(createHash('sha256').update(fs.readFileSync(binary)).digest('hex'), build.sha256)
const out = path.resolve(output)
assert(!fs.existsSync(out), 'Use a new report directory')
fs.mkdirSync(out, { recursive: true })
const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE || '@playwright/test')
const home = fs.mkdtempSync(path.join(os.tmpdir(), 'simo-deadline-'))
const fixture = await startFixture('p1-queues')
const listener = net.createServer().listen(0, '127.0.0.1')
await once(listener, 'listening')
const address = '127.0.0.1:' + listener.address().port
await new Promise(resolve => listener.close(resolve))
const base = 'http://' + address
const log = fs.openSync(path.join(out, 'server.log'), 'wx')
const child = spawn(binary, ['serve', '-addr', address, '-model', 'real'], {
  env: {
    ...process.env, SIMO_HOME: home, SIMO_BASE_URL: fixture.url, DEEPSEEK_BASE_URL: fixture.url,
    SIMO_API_KEY: 'fixture-only', DEEPSEEK_API_KEY: 'fixture-only',
    SIMO_LLM: 'real', SIMO_PROVIDER: 'deepseek', SIMO_LLM_MODEL: 'local-fixture',
  },
  stdio: ['ignore', log, log],
})
fs.closeSync(log)
const exited = once(child, 'exit')
const report = {
  id: 'AC-CONV-009-18', sourceHead: head, build, platform: process.platform, arch: process.arch,
  base, home, pid: child.pid, screenshots: [], liveReminders: [], samples: [],
}
const reportFile = path.join(out, 'report.json')
const save = () => fs.writeFileSync(reportFile, JSON.stringify(report, null, 2) + '\n')
let browser
let db

async function screenshot(page, name) {
  const filename = name + '.png'
  const png = await page.screenshot({ path: path.join(out, filename), animations: 'disabled' })
  report.screenshots.push({ filename, sha256: createHash('sha256').update(png).digest('hex') })
  save()
}

try {
  save()
  const readinessDeadline = Date.now() + 20000
  for (;;) {
    const response = await fetch(base + '/api/health', { signal: AbortSignal.timeout(1000) }).catch(() => null)
    if (response?.ok && (await response.json()).ready) break
    assert(child.exitCode === null && Date.now() < readinessDeadline, 'Frozen native service did not become ready')
    await wait(250)
  }
  browser = await chromium.launch(process.env.CHROME_BIN
    ? { executablePath: process.env.CHROME_BIN, headless: true }
    : { channel: 'chrome', headless: true })
  report.browserVersion = browser.version()
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 }, locale: 'zh-CN' })
  page.on('websocket', socket => {
    socket.on('framereceived', ({ payload }) => {
      try {
        const frame = JSON.parse(String(payload))
        if (frame.type === 'task.reminder') {
          report.liveReminders.push({ receivedAt: Date.now(), id: frame.id, data: frame.data })
          save()
        }
      } catch {
        // The real WebSocket also carries non-JSON payloads in some startup states.
      }
    })
  })
  await page.goto(base, { waitUntil: 'load' })
  assert.equal(await page.locator('meta[name="build-id"]').getAttribute('content'), build.buildId)
  const request = async (method, url, status, data) => {
    const response = await page.request.fetch(base + url, {
      method, data, timeout: 8000, headers: { 'cache-control': 'no-store' },
    })
    const text = await response.text()
    assert.equal(response.status(), status, text)
    return JSON.parse(text)
  }
  const session = (await request('POST', '/api/sessions', 201, {
    title: '真实任务等待与提醒', parentId: 'main', draft: false,
  })).session.id
  const tasks = '/api/sessions/' + session + '/tasks'
  await page.getByRole('button', { name: '刷新会话', exact: true }).click()
  await page.locator('.session-row[data-session-id="' + session + '"] .session-title').click()
  await page.locator('aside[data-session="' + session + '"]').waitFor()
  report.issuedAt = Date.now()
  report.deadlineAt = report.issuedAt + 60000
  const batch = await request('POST', tasks, 201, {
    mode: 'plan', tasks: [
      { key: 'anchor', title: '本地保持前置执行 QA-PREREQ-deadline-anchor' },
      { key: 'unlimited', title: '无时限持续等待', dependsOn: ['anchor'] },
      { key: 'timed', title: '一分钟仅提醒', dependsOn: ['anchor'], deadlineAt: report.deadlineAt },
    ],
  })
  const [anchor, unlimited, timed] = batch.tasks
  assert.equal(batch.tasks.length, 3)
  assert.equal(timed.deadlineAt, report.deadlineAt)
  assert.equal(unlimited.deadlineAt || 0, 0)
  report.taskIds = { anchor: anchor.id, unlimited: unlimited.id, timed: timed.id }
  const ids = [unlimited.id, timed.id]
  const origin = performance.now()
  db = new DatabaseSync(path.join(home, 'simo.db'), { readOnly: true })
  const rows = db.prepare('SELECT id,status,waiting_reason,deadline_at,deadline_reminded_at,attempt FROM tasks WHERE id IN (?,?) ORDER BY id')
  const events = db.prepare(`SELECT id,at,type,json_extract(payload,'$.taskId') AS reminder_task,
    json_extract(payload,'$.id') AS updated_task,json_extract(payload,'$.status') AS status FROM events
    WHERE (type='task.reminder' AND json_extract(payload,'$.taskId') IN (?,?))
    OR (type='task.updated' AND json_extract(payload,'$.id') IN (?,?)) ORDER BY id`)

  async function sample(label) {
    const at = Date.now()
    const result = { label, at, elapsedMs: performance.now() - origin, rows: rows.all(...ids), events: events.all(...ids, ...ids) }
    result.api = await Promise.all(ids.map(async id => {
      const { task } = await request('GET', tasks + '/' + id, 200)
      return { id: task.id, status: task.status, attempt: task.attempt, waitingReason: task.waitingReason }
    }))
    report.samples.push(result)
    save()
    return result
  }

  await sample('initial')
  await screenshot(page, 'initial')
  await wait(Math.max(0, report.deadlineAt + 10000 - Date.now()))
  const deadlineSample = await sample('deadline-plus-10s')
  await screenshot(page, 'deadline-plus-10s')
  while (performance.now() - origin < 30 * 60 * 1000) {
    await wait(Math.max(1, Math.min(60000, 30 * 60 * 1000 - (performance.now() - origin))))
    if (performance.now() - origin < 30 * 60 * 1000) await sample('minute-heartbeat')
  }
  const final = await sample('30-minutes-wall-clock')
  await screenshot(page, '30-minutes-wall-clock')

  const latestAllowed = report.deadlineAt + 10000
  const persisted = final.events.filter(event => event.reminder_task === timed.id)
  const live = report.liveReminders.filter(event => event.data?.taskId === timed.id)
  const waitingUnchanged = report.samples.every(({ api }) => api.length === 2 && api.every(task =>
    task.status === 'pending' && task.waitingReason === 'dependency' && task.attempt === 1
  ))
  report.result = {
    deadlineSamplingErrorMs: deadlineSample.at - latestAllowed,
    persistedCount: persisted.length,
    persistedDelayMs: persisted.map(event => event.at - report.deadlineAt),
    liveCount: live.length,
    liveDelayMs: live.map(event => event.receivedAt - report.deadlineAt),
    unlimitedReminders: final.events.filter(event => event.reminder_task === unlimited.id).length,
    automaticTerminalEvents: final.events.filter(event => ['failed', 'cancelled', 'interrupted'].includes(event.status)).length,
    elapsedMs: final.elapsedMs,
    waitingUnchanged,
  }
  save()
  assert(final.elapsedMs >= 30 * 60 * 1000)
  assert(waitingUnchanged, 'An actual waiting task left its original status or attempt')
  assert.equal(report.result.automaticTerminalEvents, 0)
  assert.equal(report.result.unlimitedReminders, 0)
  assert.equal(persisted.length, 1)
  assert(persisted[0].at >= report.deadlineAt && persisted[0].at <= latestAllowed, 'The persisted reminder missed the 10-second window')
  assert.equal(live.length, 1)
  assert(live[0].receivedAt >= report.deadlineAt && live[0].receivedAt <= latestAllowed, 'The real Chrome WebSocket reminder missed the 10-second window')
  report.passed = true
} catch (error) {
  report.passed = false
  report.error = String(error?.stack || error)
  throw error
} finally {
  save()
  db?.close()
  await browser?.close()
  if (child.exitCode === null) {
    child.kill('SIGTERM')
    const guard = setTimeout(() => child.kill('SIGKILL'), 5000)
    try { await exited } finally { clearTimeout(guard) }
  }
  await fixture.close()
}
