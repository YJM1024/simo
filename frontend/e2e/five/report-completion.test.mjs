import assert from 'node:assert/strict'
import test from 'node:test'
import { reviewRun, reviewSuite } from './report-completion.mjs'

const name='p5-accessibility'
const domain='p5'
function completeReport() {
  const stamp='2026-12-12T12:00:00.000Z'
  return {format:2,startedAt:stamp,finishedAt:stamp,plannedSuites:[{domain,suite:name}],
    executions:[{domain,suite:name,returnedAt:stamp,finishedAt:stamp}],suites:{[name]:{sha256:'fixture'}},
    issues:[],checks:[{domain,suite:name,id:'TC-P5-E3',finishedAt:stamp,result:'passed'}]}
}
function collection() {
  return {format:2,state:'passed',finishedAt:'done',replay:{suites:[name]},suites:[
    {suite:name,exit:0,browserExit:0,browserSignal:null,status:'passed',finishedAt:'done'}]}
}
test('complete older and current evidence can pass',()=>{
  const report=completeReport()
  assert.equal(reviewRun(collection(),()=>report).complete,true)
  const {format,plannedSuites,executions,...older}=report
  const legacy={replay:{suites:[name]},suites:[{suite:name,finishedAt:'done',exit:0}]}
  assert.equal(reviewRun(legacy,()=>older).complete,true)
})
test('failed case before browser interruption remains visible, missing completion fails',()=>{
  const r=completeReport()
  r.checks[0].result='failed'
  delete r.finishedAt
  const c=collection()
  c.suites[0]={suite:name,exit:1,error:'Browser checks did not finish',finishedAt:'done'}
  const summary=reviewRun(c,()=>r)
  assert.equal(summary.complete,false)
  assert.equal(summary.suites[0].failed,1)
  assert.equal(summary.suites[0].status,'incomplete')
})
test('completed failure differs from crash and from an unentered case',()=>{
  const r=completeReport()
  r.checks[0].result='failed'
  assert.equal(reviewSuite(name,r,{code:1},domain).status,'failed')
  assert.equal(reviewSuite(name,r,{code:null,signal:'SIGTERM'},domain).status,'incomplete')
  r.checks=[]
  assert.deepEqual(reviewSuite(name,r,{code:0},domain).missing,['TC-P5-E3'])
})
test('missing stage, remaining uncompleted case, absent report or missing planned suite fail even with a zero exit',()=>{
  const cases=[r=>{delete r.executions[0].returnedAt},r=>{delete r.executions[0].finishedAt},
    r=>{r.checks[0].result='running'},r=>{r.checks.push({...r.checks[0]})},r=>{r.issues.push({error:'browser close failed'})}]
  for(const damage of cases) {
    const r=completeReport()
    damage(r)
    assert.equal(reviewRun(collection(),()=>r).complete,false)
  }
  assert.equal(reviewRun(collection(),()=>{throw new Error('Report unavailable')}).complete,false)
  const c=collection()
  c.suites=[]
  assert.equal(reviewRun(c,()=>completeReport()).complete,false)
  c.suites=collection().suites
  c.replay.suites=[name,'p4']
  assert.equal(reviewRun(c,()=>completeReport()).complete,false)
  c.replay.suites=[name]
  c.state='running'
  assert.equal(reviewRun(c,()=>completeReport()).complete,false)
})
test('fixture, actual model, opt-in paging and comparison each keep their own plan',async()=>{
  const {expectedCases}=await import('./check-plan.mjs')
  assert(expectedCases('p4',null,'p4',{model:'mock'}).includes('AC-FILE-006-02'))
  assert(!expectedCases('p4',null,'p4',{model:'real'}).includes('AC-FILE-006-02'))
  assert(expectedCases('p5-ranking',null,'p5').includes('AC-MEM-004-01'))
  assert(!expectedCases('p5-more',null,'p5',{}).includes('AC-MEM-004-01'))
  const normal=expectedCases('p1-tasks-ui',null,'p1')
  const paging=expectedCases('p1-tasks-ui',null,'p1',{groupPaging:true})
  assert.equal(paging.length,normal.length+1)
  assert.equal(paging.filter(e=>Array.isArray(e)&&e[0]==='AC-CONV-008-05').length,2)
  assert.deepEqual(expectedCases('probe',null,'p4'),['entry-p4'])
})
