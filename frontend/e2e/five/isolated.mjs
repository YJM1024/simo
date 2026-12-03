// Usage: node isolated.mjs BUILD.json OUTPUT_DIR FIRST_PORT [p1,p1-sync,p2,p2-ui,p3,p4,p5]
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import fs from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { startFixture } from './model-fixture.mjs'
import { allSuites, knownSuite } from './suites.mjs'

const [buildFile, output, start, list]=process.argv.slice(2)
assert(buildFile && output && start,'Provide BUILD.json OUTPUT_DIR FIRST_PORT')
const build=JSON.parse(fs.readFileSync(buildFile,'utf8'))
const binary=build.binary || build.executable
assert.equal(createHash('sha256').update(fs.readFileSync(binary)).digest('hex'), build.sha256 || build.binarySHA256)
const suites=list === 'all' ? allSuites : (list ?? 'p1,p1-sync,p1-rail,p2,p2-ui,p3,p4,p5').split(',')
const out=path.resolve(output)
const runner=fileURLToPath(new URL('./run.mjs',import.meta.url))
const root=fileURLToPath(new URL('../../../',import.meta.url))
const summaries=[]
const restartHomes = new Map()
const fixtureTree='21dfd2ab14251e89ffa7a93f94814d0d1a59591b'
function installHistoricalFixture(home) {
  const ref='08a47ca:.m8-eval-home'
  assert.equal(execFileSync('git',['rev-parse',ref],{cwd:root,encoding:'utf8'}).trim(),fixtureTree)
  for (const name of ['agentd.db','agentd.db-wal','agentd.db-shm']) {
    const data=execFileSync('git',['show',ref+'/'+name],{cwd:root,maxBuffer:64*1024*1024})
    fs.writeFileSync(path.join(home,name),data,{flag:'wx',mode:0o600})
  }
}
fs.mkdirSync(out,{recursive:true})
assert(!fs.existsSync(path.join(out,'summary.json')),'Choose a new output directory')
const firstPort=Number(start)
assert(Number.isInteger(firstPort) && firstPort>=1024 && firstPort+suites.length<65536)
const pause=ms=>new Promise(resolve=>setTimeout(resolve,ms))
const sha=file=>createHash('sha256').update(fs.readFileSync(file)).digest('hex')
async function verifyService(processHandle,address) {
  const base='http://'+address
  let ready=false
  for (let i=0;i<100 && processHandle.exitCode===null;i++) {
    try {
      const response=await fetch(base+'/api/health',{signal:AbortSignal.timeout(500)})
      ready=response.ok && (await response.json()).ready===true
    } catch { /* startup is observed at the normal service endpoint */ }
    if (ready) break
    await pause(100)
  }
  assert(ready && processHandle.exitCode===null,'Frozen service did not become ready at '+address)
  const homepage=await fetch(base+'/')
  assert(homepage.ok && (await homepage.text()).includes('content="'+build.buildId+'"'),'Unexpected build at '+address)
  const assets={}
  for (const [asset,expected] of Object.entries(build.servedAssets || {})) {
    const filename=asset.replace(/^assets\//,'')
    assert(['app.css','app.js'].includes(filename))
    const response=await fetch(base+'/assets/'+encodeURIComponent(filename))
    assert(response.ok,'Missing frozen asset '+asset)
    const actual=createHash('sha256').update(Buffer.from(await response.arrayBuffer())).digest('hex')
    assert.equal(actual,expected,'Different asset '+asset+' at '+address)
    assets[asset]=actual
  }
  return assets
}
async function stop(processHandle,exited,signal='SIGTERM') {
  if (!processHandle || processHandle.exitCode!==null) return
  processHandle.kill(signal)
  const timer=setTimeout(()=>processHandle.kill('SIGKILL'),5000)
  try { await exited } finally { clearTimeout(timer) }
}
const replay={manifest:path.resolve(buildFile),entry:'frontend/e2e/five/isolated.mjs',suites,
  initialPort:firstPort,expectScopedOwner:process.env.SIMO_EXPECT_SCOPED_OWNER || '0',
  scriptSHA256:sha(fileURLToPath(import.meta.url)),fixtureSHA256:sha(fileURLToPath(new URL('./model-fixture.mjs',import.meta.url)))}

for (const [index,suite] of suites.entries()) {
  const domain=/^p(?:10|[1-9])(?=-|$)/.exec(suite)?.[0]
  assert(domain && (knownSuite(domain,suite) || ['p5-r1','p5-r2','p5-ranking','p5-upgrade-restart','p1-persistence-restart','p1-wire-restart','p2-recovery-restart'].includes(suite)), 'Unknown suite: '+suite)
  const port=firstPort+index
  const address='127.0.0.1:'+port
  const probe=net.createServer()
  await new Promise((resolve,reject)=>probe.once('error',reject).listen(port,'127.0.0.1',resolve))
  await new Promise(resolve=>probe.close(resolve))
  const dir=path.join(out,suite)
  fs.mkdirSync(dir)
  const upgrade=suite.startsWith('p5-upgrade')
  const restart=suite.endsWith('-restart')
  const initialSuite=restart?suite.slice(0,-'-restart'.length):suite
  if (restart) assert(restartHomes.has(initialSuite),'Run '+initialSuite+' before '+suite)
  const home=restart?restartHomes.get(initialSuite):fs.mkdtempSync(path.join(os.tmpdir(),'simo-five-'+suite+'-'))
  if (upgrade && !restart) installHistoricalFixture(home)
  if (!restart) restartHomes.set(suite,home)
  const env={...process.env,...build.env,SIMO_HOME:home,SIMO_MODEL:'mock',SIMO_LLM:'mock',SIMO_TEST_MODEL:'mock'}
  if (domain==='p9' && !restart) {
    const fixture=path.join(dir,'mcp-acceptance-fixture.mjs')
    fs.writeFileSync(fixture,`import readline from 'node:readline';\nlet initialized=false;\nconst input=readline.createInterface({input:process.stdin});\ninput.on('line',line=>{let q;try{q=JSON.parse(line)}catch{return}if(q.method==='notifications/initialized'){initialized=true;return}if(!q.id)return;let result={};if(q.method==='initialize'){result={protocolVersion:'2025-11-25',capabilities:{tools:{}},serverInfo:{name:'acceptance-echo',version:'1.0.0'}}}else if(q.method==='tools/list'){result={tools:[{name:'echo',description:'Acceptance echo tool',inputSchema:{type:'object',properties:{message:{type:'string'}},required:['message'],additionalProperties:false}}]}}else if(q.method==='tools/call'){if(!initialized||q.params?.name!=='echo')process.exit(7);result={content:[{type:'text',text:'echo:'+String(q.params.arguments?.message||'')}]}}else{process.exit(6)}process.stdout.write(JSON.stringify({jsonrpc:'2.0',id:q.id,result})+'\\n')})\n`,{mode:0o600})
    fs.writeFileSync(path.join(home,'mcp.local.json'),JSON.stringify({servers:[{id:'acceptance-echo',name:'Acceptance echo',transport:'stdio',command:process.execPath,args:[fixture],allowTools:['echo']}]}),{mode:0o600})
  }
  for (const key of ['SIMO_MEMORY_CONSOLIDATE','SIMO_CHROME','SIMO_PYTHON']) {
    if (build[key]) env[key]=build[key]
  }
  if (suite==='p5-ranking') Object.assign(env,{SIMO_RECALL_R2:'0',SIMO_RECALL_VECTOR:'0'})
  const modelFixture=suite==='p2-recovery-restart'?'p2-recovery':suite
  const provider=['p1-progress','p1-content','p1-stop','p1-wire','p2-file','p2-recovery','p4-more'].includes(modelFixture)?await startFixture(modelFixture):null
  if (provider) Object.assign(env,{SIMO_BASE_URL:provider.url,SIMO_API_KEY:'fixture-only',SIMO_MODEL:'real',SIMO_LLM:'real',SIMO_LLM_MODEL:'local-fixture',
    SIMO_TEST_MODEL:'scripted-loopback',SIMO_PROVIDER:'deepseek',DEEPSEEK_BASE_URL:provider.url,DEEPSEEK_API_KEY:'fixture-only'})
  if (suite==='p2-budget') env.SIMO_TASK_MAX_STEPS='1'
  if (suite==='p5-r1' || suite==='p5-r2') {
    const enabled=suite==='p5-r2'?'1':'0'
    Object.assign(env,{SIMO_RECALL_R2:enabled,SIMO_RECALL_VECTOR:enabled,
      SIMO_EXPECT_RECALL_MODE:enabled==='1'?'R2':'R1',SIMO_EXPECT_VECTOR:enabled})
  }
  const log=fs.openSync(path.join(dir,'server.log'),'wx')
  const server=spawn(binary,['serve','-addr',address,'-model',provider?'real':'mock'],{env,stdio:['ignore',log,log]})
  fs.closeSync(log)
  const exited=once(server,'exit')
  env.SIMO_TEST_SERVER_PID=String(server.pid)
  env.SIMO_TEST_RESTART=restart?'1':'0'
  let comparison,comparisonExit
  const summary={suite,port,home,pid:server.pid,scope:'system Chrome + local mock service',startedAt:new Date().toISOString()}
  if (provider) Object.assign(summary,{scope:'system Chrome + production executor + scripted local HTTP model', modelURL:provider.url})
  if (upgrade) Object.assign(summary,{fixtureTree,restart})
  try {
    summary.assets=await verifyService(server,address)
    if (suite==='p5-ranking') {
      const freePort=net.createServer()
      await new Promise((resolve,reject)=>freePort.once('error',reject).listen(0,'127.0.0.1',resolve))
      const peer='127.0.0.1:'+freePort.address().port
      await new Promise(resolve=>freePort.close(resolve))
      const otherHome=fs.mkdtempSync(path.join(os.tmpdir(),'simo-five-recall-r2-'))
      const secondLog=fs.openSync(path.join(dir,'r2-server.log'),'wx')
      comparison=spawn(binary,['serve','-addr',peer,'-model','mock'],{
        env:{...env,SIMO_HOME:otherHome,SIMO_RECALL_R2:'1',SIMO_RECALL_VECTOR:'1'},
        stdio:['ignore',secondLog,secondLog]})
      fs.closeSync(secondLog)
      comparisonExit=once(comparison,'exit')
      const served=await verifyService(comparison,peer)
      env.SIMO_P5_COMPARE_RECALL_BASE_URL='http://'+peer
      summary.comparison={r1:'http://'+address,r2:'http://'+peer,r2Home:otherHome,assets:served,buildId:build.buildId}
    }
    const moduleName=restart?initialSuite:suite==='p5-ranking'?'p5-more':suite.startsWith('p5-r')?'p5':suite
    const child=spawn(process.execPath,[runner,'--domains',domain,'--suite',moduleName,
      '--base','http://'+address,'--out',dir,'--build',path.resolve(buildFile)],{env,stdio:'inherit'})
    const [code]=await once(child,'exit')
    summary.exit=code
    const report=JSON.parse(fs.readFileSync(path.join(dir,'report.json'),'utf8'))
    assert(report.finishedAt,'Browser checks did not finish')
    summary.checks=report.checks.length
    summary.failed=report.checks.filter(item=>item.result==='failed').length
    summary.issues=report.issues.length
  } catch(err) {
    summary.error=String(err?.message || err)
    summary.exit=1
  } finally {
    const interrupted=path.join(dir,'restart-fixture.json')
    const crash=suite==='p1-wire' && fs.existsSync(interrupted)
    await Promise.all([stop(server,exited,crash?'SIGKILL':'SIGTERM'),stop(comparison,comparisonExit)])
    if(crash) {
      const fixture=JSON.parse(fs.readFileSync(interrupted,'utf8'))
      const db=new DatabaseSync(path.join(home,'simo.db'),{readOnly:true})
      try {
        const persisted=db.prepare('SELECT status FROM messages WHERE id=? AND session_id=?').get(fixture.replyId,'main')
        summary.crash={processId:server.pid,signal:server.signalCode,replyId:fixture.replyId,persistedStatus:persisted?.status??null}
        fs.writeFileSync(path.join(dir,'crash-observed.json'),JSON.stringify(summary.crash,null,2)+'\n')
      } finally { db.close() }
    }
    if (provider) await provider.close()
    summary.finishedAt=new Date().toISOString()
    summaries.push(summary)
    fs.writeFileSync(path.join(out,'summary.json'),JSON.stringify({build,replay,suites:summaries},null,2)+'\n')
  }
}
if (summaries.some(item=>item.exit!==0)) process.exitCode=1
