import { expectedCases } from './check-plan.mjs'

export function moduleForSuite(name) {
  if (name.endsWith('-restart')) return name.slice(0, -'-restart'.length)
  if (name === 'p5-ranking') return 'p5-more'
  if (name === 'p5-r1' || name === 'p5-r2') return 'p5'
  return name
}

// Count observed cases even on failure so a terminated runner retains its evidence.
export function reviewSuite(name, report, processResult, domain = /^p\d+/.exec(name)?.[0]) {
  const problems = []
  const module = moduleForSuite(name)
  const receipts = Array.isArray(report?.checks) ? report.checks : []
  const checks = report?.format === 2
    ? receipts.filter(item => item.suite === name && item.domain === domain)
    : receipts.filter(item => item.domain === domain)
  const failed = checks.filter(item => item.result === 'failed').length
  const pending = checks.filter(item => !['passed','failed'].includes(item.result) || !item.finishedAt).length
  if (!report || !Array.isArray(report.checks)) problems.push('Missing browser report or case list')
  if (report?.format !== undefined && report.format !== 2) problems.push('Unsupported browser report format')
  if (!report?.finishedAt) problems.push('Browser report has no final timestamp')
  if (!Number.isInteger(processResult?.code) || processResult.signal || (processResult.code !== 0 && failed === 0)) problems.push('Browser process did not exit successfully')
  if (!Array.isArray(report?.issues) || report.issues.some(issue => !issue || ((!issue.domain || issue.domain === domain) && (!issue.suite || issue.suite === module)))) {
    problems.push('Browser runner reported an interruption')
  }
  const fileSource = name === 'p4-more' ? checks.find(item => item.id === 'AC-FILE-005-01')?.observed?.source : null
  const legacyWorkspace = typeof fileSource === 'string' && !fileSource.startsWith('artifacts/')
  const plan = expectedCases(name, report?.suites?.[module]?.sha256, domain, {...report?.options,model:report?.model,legacyWorkspace})
  const missing = []
  const unexpected = []
  if (!plan?.length) problems.push('No expected cases registered for ' + name)
  else {
    const remaining = [...checks]
    for (const entry of plan) {
      const [id,title] = Array.isArray(entry) ? entry : [entry]
      const index = remaining.findIndex(item => item.id === id && (title === undefined || item.title === title))
      if (index === -1) missing.push(entry)
      else remaining.splice(index,1)
    }
    unexpected.push(...remaining.map(item => ({id:item.id,title:item.title})))
    if (missing.length || unexpected.length) problems.push('Recorded cases differ from the suite plan')
  }
  if (pending) problems.push('An observed case did not finish')
  if (report?.format === 2) {
    const executions = report.executions?.filter(item => item.suite === name && item.domain === domain)
    if (executions?.length !== 1 || !executions[0].returnedAt || !executions[0].finishedAt) {
      problems.push('Browser suite did not return and finish cleanup')
    }
    if (!report.plannedSuites?.some(item => item.suite === name && item.domain === domain)) problems.push('Suite absent from the run plan')
  }
  return {status: problems.length ? 'incomplete' : failed ? 'failed' : 'passed',
    checks:checks.length, failed, pending, expected:plan?.length ?? null, missing, unexpected, problems }
}

export function reviewRun(manifest, loadReport) {
  const expected = Array.isArray(manifest?.replay?.suites) ? manifest.replay.suites : []
  const rows = Array.isArray(manifest?.suites) ? manifest.suites : []
  const problems = []
  if (!expected.length || new Set(expected).size !== expected.length) problems.push('Missing or duplicate requested suites')
  if (manifest?.format === 2 && (!manifest.finishedAt || manifest.state === 'running')) problems.push('Suite collection did not finish')
  const byName = new Map()
  for (const entry of rows) {
    if (!expected?.includes(entry.suite) || byName.has(entry.suite)) problems.push('Unexpected or duplicate suite: ' + entry.suite)
    byName.set(entry.suite,entry)
  }
  const suites = []
  for (const name of new Set(expected || [])) {
    const item = byName.get(name)
    let report
    try { report = loadReport(name) } catch (error) { problems.push(name + ': ' + error.message) }
    const processResult = item && (Object.hasOwn(item,'browserExit') ? {code:item.browserExit,signal:item.browserSignal} : {code:item.exit})
    const result = reviewSuite(name, report, processResult)
    if (!item || !item.finishedAt || item.error || item.exit !== 0 || (manifest.format === 2 && item.status !== 'passed')) {
      result.problems.push(item?.error || 'Missing or unsuccessful isolated suite completion')
      if (result.status === 'passed') result.status='incomplete'
    }
    suites.push({suite:name,...result})
  }
  return {complete:problems.length===0 && suites.length>0 && suites.every(s=>s.status==='passed'),problems,suites}
}
