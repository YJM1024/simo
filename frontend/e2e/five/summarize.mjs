// Convert one isolated candidate's raw browser results into the product denominator.
// Usage: node summarize.mjs OUTPUT_DIR
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

import { reviewRun } from './report-completion.mjs'

const here=fileURLToPath(new URL('../../../',import.meta.url))
const source=fs.readFileSync(path.join(here,'docs/testing/FIVE-DOMAIN-COVERAGE.md'),'utf8')
const [directory,...rechecks]=process.argv.slice(2)
assert(directory,'Point to a completed isolated run')
const out=path.resolve(directory)
const manifest=JSON.parse(fs.readFileSync(path.join(out,'summary.json'),'utf8'))
const domainFor={CONV:'P1',SYNC:'P1',TASK:'P2',WORK:'P3',FILE:'P4',MEM:'P5'}
const actions=new Map()
const sources=new Map()
const collectionProblems=[]
function recordCollection(run,dir) {
  const readReport=name=>JSON.parse(fs.readFileSync(path.join(dir,name,'report.json'),'utf8'))
  const reviewed=reviewRun(run,readReport)
  collectionProblems.push(...reviewed.problems.map(problem=>({dir:path.relative(out,dir),problem})))
  for(const result of reviewed.suites) {
    const previous=sources.get(result.suite)
    if(previous) superseded.push(path.relative(out,path.join(previous.dir,result.suite,'report.json')))
    const suite=run.suites.find(item=>item.suite===result.suite) || {suite:result.suite}
    sources.set(result.suite,{suite,dir,result})
  }
}
const superseded=[]
recordCollection(manifest,out)
for (const name of rechecks) {
  const dir=path.resolve(name)
  const later=JSON.parse(fs.readFileSync(path.join(dir,'summary.json'),'utf8'))
  assert.equal(later.build.sourceSHA256,manifest.build.sourceSHA256)
  assert.equal(later.build.buildId,manifest.build.buildId)
  recordCollection(later,dir)
}
const completion={complete:collectionProblems.length===0 && [...sources.values()].every(({result})=>result.status==='passed'),
  problems:collectionProblems,suites:[...sources.values()].map(({result})=>result)}
fs.writeFileSync(path.join(out,'browser-completion.json'),JSON.stringify(completion,null,2)+'\n')
if(!completion.complete) process.exitCode=1
let originalImages=0
for (const {suite,dir,result} of sources.values()) {
  const folder=path.relative(out,path.join(dir,suite.suite))
  const reportFile=path.join(dir,suite.suite,'report.json')
  if (!fs.existsSync(reportFile)) continue
  let report
  try { report=JSON.parse(fs.readFileSync(reportFile,'utf8')) } catch { continue }
  assert(['mock','scripted-loopback'].includes(report.model) && report.build.buildId===manifest.build.buildId)
  for (const shot of report.screenshots) {
    const bytes=fs.readFileSync(path.join(dir,suite.suite,shot.filename))
    assert.equal(createHash('sha256').update(bytes).digest('hex'),shot.sha256,'Original screenshot hash '+shot.filename)
  }
  originalImages+=report.screenshots.length
  for (const item of report.checks) {
    const items=actions.get(item.id) || []
    const screenshots=item.screenshots ?? []
    assert(Array.isArray(screenshots))
    for (const image of screenshots) assert(fs.existsSync(path.join(dir,suite.suite,image)))
    const searchResponse=suite.suite==='p1' && ['AC-CONV-003-01','AC-CONV-003-03'].includes(item.id)
    const fileResponse=suite.suite==='p4' && (['AC-FILE-001-03','AC-FILE-001-04','AC-FILE-006-01','AC-FILE-006-03','AC-FILE-006-04','AC-FILE-003-01'].includes(item.id)
      || item.id==='AC-FILE-001-01' && item.scope==='full')
    const groupProjection=suite.suite==='p1-tasks-ui' && (['AC-CONV-008-02','AC-CONV-009-11'].includes(item.id) || item.title.includes('51项'))
    const method=suite.suite==='p2'?(item.id==='AC-TASK-001-05'?'页面、受控 HTTP 故障与真实服务':'页面与同实例只读接口对照'):
      searchResponse || fileResponse || groupProjection?'网站正常操作，并对照该页面真实响应':'浏览器操作与页面观察'
    const qualifiedResult=result.status==='incomplete' && item.result!=='failed'?'incomplete':item.result
    items.push({...item,screenshots,observedResult:item.result,result:qualifiedResult,suite:suite.suite,folder,method:item.method || method,model:report.model,source:folder+'/report.json'})
    actions.set(item.id,items)
  }
}
const rows=[]
const contractModes=new Map([...source.matchAll(/^\| `(AC-[A-Z]+-\d{3}-\d{2})` \|([^\n]+)\| (网页|联合) · [^\n]+$/gm)].map(match=>[match[1],match[3]]))
for (const m of source.matchAll(/^\| `(AC-([A-Z]+)-(\d{3})-\d{2})` \| ([^|]+)/gm)) {
  const id=m[1],items=actions.get(id)||[]
  const failed=items.some(c=>c.result==='failed')
  const status=failed && items.some(c=>c.result==='passed') ? '已观察到不同结果' : failed ? '网页用例失败' :
    items.some(c=>c.result==='passed' && c.scope==='full') ? '用例声明整项通过，待核对' :
    items.some(c=>c.result==='passed') ? '部分条件通过' : '本轮网页未覆盖'
  const pure=items.filter(item=>item.method==='浏览器操作与页面观察' && item.result==='passed')
  const pureFull=pure.some(item=>item.scope==='full')
  rows.push({domain:domainFor[m[2]],prd:'PRD-'+m[2]+'-'+m[3],id,title:m[4].trim(),status,
    contractEvidence:contractModes.get(id),pureObserved:pure.length>0,pureFullClaim: pureFull,
    pureFullEligible: pureFull && contractModes.get(id)==='网页',checks:items})
}
assert.equal(rows.length,141)
assert.equal(new Set(rows.map(r=>r.id)).size,141)
assert.equal(new Set(rows.map(r=>r.prd)).size,37)
const official=new Set(rows.map(r=>r.id))
const extraChecks=[...actions].filter(([id])=>!official.has(id)).flatMap(([,value])=>value)
const count=[...actions.values()].flat().length
const observed=rows.filter(row=>row.checks.length>0).length
const findings=rows.filter(row=>row.checks.some(c=>c.result==='failed'))
const failedAttempts=[...actions.values()].flat().filter(c=>c.result==='failed').length
const reachedPRDs=new Set(rows.filter(row=>row.checks.length>0).map(row=>row.prd)).size
const countsFor=group=>({
  productACs:group.length,
  purePassedAtLeastOneCondition:group.filter(r=>r.pureObserved).length,
  completeClaimFromPureSteps:group.filter(r=>r.pureFullClaim).length,
  pureCompleteClaimAndEligibleContract:group.filter(r=>r.pureFullEligible).length,
  completeClaimAnyMethod:group.filter(r=>r.checks.some(c=>c.result==='passed' && c.scope==='full')).length,
  passedAtLeastOneConditionAnyMethod:group.filter(r=>r.checks.some(c=>c.result==='passed')).length,
  mixedOrPureFailures:group.filter(r=>r.checks.some(c=>c.result==='failed')).length,
})
const byDomain=Object.fromEntries(['P1','P2','P3','P4','P5'].map(domain=>[domain,countsFor(rows.filter(r=>r.domain===domain))]))
const counts=countsFor(rows)
fs.writeFileSync(path.join(out,'browser-ac.json'),JSON.stringify({completion,build:manifest.build.buildId,count,originalImages,observed,failedAttempts,reachedPRDs,counts,byDomain,superseded,extraChecks,rows},null,2)+'\n')
const note=['# 五域独立网页复核','','构建 '+manifest.build.buildId+'。运行环境为本机系统 Chrome 与隔离 mock 服务。每个用例只按实际断言归类。受控 HTTP 故障、只读接口对照与浏览器点击可以出现在同一用例。详细分层以逐条记录为准。','',
  '只由普通页面操作和可见结果证实至少一个条件的 AC 有 '+counts.purePassedAtLeastOneCondition+'/141。脚本用这些操作声明完成的有 '+counts.completeClaimFromPureSteps+' 项，其中 '+counts.pureCompleteClaimAndEligibleContract+' 项的正式契约允许纯网页独立完成。纳入接口响应、文件及其他明确记录的方法后，共有 '+counts.completeClaimAnyMethod+' 项有脚本整项声明。产品签收还需逐项核对触发条件与独立原始记录。','',
  '记录 '+count+' 次检查、'+failedAttempts+' 次失败、'+originalImages+' 张原图。至少覆盖一项条件的产品功能 '+reachedPRDs+'/37，产品 AC '+observed+'/141。共有 '+findings.length+' 条 AC 留有失败记录。其他 '+extraChecks.length+' 次补充检查保留在原始结果。','',
  '执行中派生与审批写文件专测使用冻结二进制的任务执行器和本机脚本化模型。其余场景使用程序内置 mock。网页「整项」仅指脚本声明的范围；真实模型、Windows、独立的 Go 与组件验收分别登记。每份报告保留服务路径、测试模型类型、原图和实际可见值。','',
  '| 功能 | 产品 AC | 用例声明整项通过 | 部分 | 失败 | 不同场景有通过和失败 | 本轮网页未覆盖 |','|---|---:|---:|---:|---:|---:|---:|']
const options=['用例声明整项通过，待核对','部分条件通过','网页用例失败','已观察到不同结果','本轮网页未覆盖']
for (const prd of new Set(rows.map(r=>r.prd))) {
  const group=rows.filter(r=>r.prd===prd)
  note.push('| '+[prd,group.length,...options.map(s=>group.filter(r=>r.status===s).length)].join(' | ')+' |')
}
const details=['# 五域网页逐项证据','','每行对应一条产品 AC。截图与浏览器实际操作记录来自同一次运行。没有单独截图的断言可以打开相应 JSON 查看实际值。',
  '','| 产品 AC | 观察目标 | 结果 | 证据 |','|---|---|---|---|']
const compact=value=>String(value).replaceAll('|','／').replaceAll('\n',' ')
const link=(caption,relative)=>'['+caption+']('+relative.split('/').map(encodeURIComponent).join('/')+')'
for (const row of rows) {
  const evidence=row.checks.map((check,i)=>{
    const shots=check.screenshots.map((name,j)=>link('图 '+(i+1)+'.'+(j+1),check.folder+'/'+name))
    return [link(check.suite+' '+(check.result==='passed'?'通过':'失败'),check.source),...shots].join(' · ')
  }).join('<br>')
  details.push('| '+[row.id,compact(row.title),row.status,evidence || '未在本轮网页运行'].join(' | ')+' |')
}
fs.writeFileSync(path.join(out,'逐项网页证据.md'),details.join('\n')+'\n')
note.push('','[141 条逐项结果与可点击原图](逐项网页证据.md) · [机器可读实际值和错误](browser-ac.json)')
const gallery=[]
for (const [id,label,needle] of [
  ['AC-CONV-011-02','原工作继续，执行中发现的事项交给下级','原工作继续'],
  ['AC-CONV-009-08','收起时的三个右栏入口','竖条'],
  ['AC-TASK-003-03','审批写入后的结束回执与公开文件名','成功结束'],
  ['AC-TASK-006-06','任务预算用尽并停在第二步','等待预算'],
  ['AC-WORK-005-01','工作台自定义视图的真实数据',''],
  ['AC-FILE-003-02','工作台预览实际生成的文件','预览'],
  ['AC-MEM-005-01','开启向量检索后的索引和巩固',''],
  ['AC-MEM-006-01','旧库迁移后用原内容搜索','查到历史']
]) {
  const row=rows.find(entry=>entry.id===id)
  const options=row?.checks.flatMap(check=>check.screenshots.filter(n=>n.includes(needle) && !n.includes('failure')).map(name=>({name,suite:check.suite,folder:check.folder}))) || []
  const chosen=options.find(o=>o.suite==='p5-r2') || options[0]
  if(chosen) gallery.push('- '+link(label,chosen.folder+'/'+chosen.name))
}
if(!completion.complete) note.splice(1,0,'','本次网页验收没有完整通过。中断场景保留原件及已观察的失败，完整性明细见 [逐套运行结果](browser-completion.json)。')
if(gallery.length) note.push('','## 关键原图','',...gallery)
if(superseded.length) note.push('','## 同一构建上的复查','','汇总采用每套最后一次完整运行。保留原始记录供检查触发差异。',
  ...superseded.map(p=>'- '+link(p,p)))
fs.writeFileSync(path.join(out,'网页验收索引.md'),note.join('\n')+'\n')
console.log(Object.fromEntries(options.map(s=>[s,rows.filter(r=>r.status===s).length])))
