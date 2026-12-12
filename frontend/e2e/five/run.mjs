import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { expectedCases } from './check-plan.mjs'
import { reviewSuite } from './report-completion.mjs'
import { knownSuite,standardSuites } from './suites.mjs'

// Start a fresh local server on isolated SIMO_HOME before running the suite.
// Usage: node frontend/e2e/five/run.mjs --base http://127.0.0.1:32964 --out /tmp/evidence
// --probe exercises five entry points. --domains p1,p2 runs the selected acceptance modules.
const args = process.argv.slice(2)
function option(name) {
  const i = args.indexOf(name)
  return i >= 0 ? args[i + 1] : ''
}
const base = new URL(option('--base'))
assert(['127.0.0.1', 'localhost', '[::1]'].includes(base.hostname), 'Use an isolated loopback server')
assert(option('--out'), 'Specify an evidence directory using --out')
const out = path.resolve(option('--out'))
mkdirSync(out, { recursive: true })
assert(!existsSync(path.join(out, 'report.json')), 'Use a fresh evidence directory for every run')
const manifest = option('--build')
const require = createRequire(import.meta.url)
const playwright = require(process.env.PLAYWRIGHT_MODULE || '@playwright/test')
const root = fileURLToPath(new URL('../../../', import.meta.url))
const head = execFileSync('git', ['rev-parse', 'HEAD'], {cwd: root, encoding: 'utf8'}).trim()
const domains = (option('--domains') || 'p1,p2,p3,p4,p5').split(',')
const onlySuite = option('--suite')
const fileSHA=file=>createHash('sha256').update(readFileSync(file)).digest('hex')
assert(domains.length && domains.every(d => Object.hasOwn(standardSuites, d)), 'Unknown product domain')
const report = { format:2, options:{groupPaging:process.env.SIMO_TEST_GROUP_PAGING==='1',compareRecall:Boolean(process.env.SIMO_P5_COMPARE_RECALL_BASE_URL)}, plannedSuites:[], executions:[], startedAt: new Date().toISOString(), base: base.href, sourceHead: head,
  sourceStatus: execFileSync('git', ['status', '--porcelain'], {cwd: root, encoding:'utf8'}).trimEnd(),
  build: manifest ? JSON.parse(readFileSync(manifest, 'utf8')) : null,
  model: process.env.SIMO_TEST_MODEL || 'unspecified', host: process.platform,
  runnerSHA256:fileSHA(fileURLToPath(import.meta.url)), suites:{}, checks: [], screenshots: [], issues: [] }
if (report.build?.sourceHead) assert.equal(report.build.sourceHead, head, 'Browser checks are running against a different source revision')
const save = () => {
  const target = path.join(out,'report.json')
  writeFileSync(target+'.tmp',JSON.stringify(report,null,2)+'\n')
  renameSync(target+'.tmp',target)
}
const suites = domains.flatMap(domain => {
  const names = args.includes('--probe') ? ['probe'] : onlySuite
    ? (knownSuite(domain,onlySuite) ? [onlySuite] : []) : standardSuites[domain]
  return names.map(name => {
    const restart=process.env.SIMO_TEST_RESTART==='1' && ['p1-persistence','p1-wire','p2-recovery','p5-upgrade'].includes(name)
    return {domain,name,suite:process.env.SIMO_ISOLATED_BROWSER_SUITE || (restart ? name+'-restart' : name)}
  })
}).filter(suite => !onlySuite || suite.name === onlySuite)
assert(suites.length, 'No matching suite selected')
report.plannedSuites = suites.map(({domain,suite}) => ({domain,suite}))
save()
let browser
try {
  browser = await playwright.chromium.launch({headless:true, ...(process.env.CHROME_BIN ? {executablePath: process.env.CHROME_BIN} : {channel:'chrome'})})
  report.browserVersion = browser.version()
  for (const {domain, name, suite: suiteName} of suites) {
    const execution = {domain,suite:suiteName,startedAt:new Date().toISOString()}
    report.executions.push(execution)
    save()
    const context = await browser.newContext({viewport:{width:1600,height:1000}, locale:'zh-CN', deviceScaleFactor:1})
    const page = await context.newPage()
    page.setDefaultTimeout(8000)
    async function snapshot(name,target=page) {
      const safeName = String(name).replace(/[^\p{L}\p{N}_.-]+/gu, '-').slice(0, 80)
      const filename = domain + '-' + String(report.screenshots.length+1).padStart(3, '0') + '-' + safeName + '.png'
      const image = await target.screenshot({path:path.join(out,filename), animations:'disabled',timeout:12000})
      report.screenshots.push({domain, filename, url:target.url(), at:new Date().toISOString(), sha256:createHash('sha256').update(image).digest('hex')})
      save()
      return filename
    }
    async function check({id,title,run,scope='partial',method}) {
      assert(['partial','full','probe'].includes(scope))
      const before = report.screenshots.length
      const item = {domain,suite:suiteName,id,title,scope,result:'running',...(method?{method}:{}),startedAt:new Date().toISOString()}
      report.checks.push(item)
      save()
      try {
        const result = await run()
        if (result !== undefined) item.observed = result
        item.result = 'passed'
      } catch (err) {
        item.result = 'failed'
        item.error = String(err?.message || err).slice(0,2500)
        if(err?.observed!==undefined) item.observed=err.observed
        await snapshot(id + '-failure').catch(() => {})
      }
      item.screenshots = report.screenshots.slice(before).map(x => x.filename)
      item.finishedAt = new Date().toISOString()
      save()
      return item
    }
    try {
      const url = new URL('./' + name + '.mjs', import.meta.url)
      report.suites[name]={sha256:fileSHA(fileURLToPath(url))}
      const suite = await import(url)
      await page.goto(base.href, {waitUntil:'domcontentloaded'})
      const servedBuild=await page.locator('meta[name="build-id"]').getAttribute('content')
      report.suites[name].servedBuild=servedBuild
      if (report.build?.buildId) assert.equal(servedBuild,report.build.buildId,'网页与冻结的验收构建不一致')
      await page.locator('.session-row[data-session-id="main"]').waitFor()
      assert(expectedCases(suiteName,report.suites[name].sha256,domain,{...report.options,model:report.model})?.length, 'Suite has no registered expected cases')
      await suite.run({domain,page,context,baseURL:base.origin,check,snapshot,out})
      execution.returnedAt = new Date().toISOString()
    } catch (err) {
      report.issues.push({domain, suite:name, error:String(err?.message || err).slice(0,2500)})
      await snapshot(domain + '-interrupted').catch(() => {})
    } finally {
      await context.close()
      execution.finishedAt = new Date().toISOString()
      save()
    }
  }
} catch (error) {
  report.issues.push({error:String(error?.message || error).slice(0,2500)})
} finally {
  try { await browser?.close() } catch(error) { report.issues.push({error:String(error)}) }
  report.finishedAt = new Date().toISOString()
  report.completion = suites.map(({domain,suite}) => ({suite,domain,...reviewSuite(suite,report,{code:0},domain)}))
  save()
}
console.log(JSON.stringify({report:path.join(out,'report.json'),checks:report.checks.length,
  incomplete:report.issues.length,failed:report.checks.filter(c=>c.result==='failed').length,images:report.screenshots.length}))
if (report.issues.length || report.completion.some(item=>item.status!=='passed')) process.exitCode=1
