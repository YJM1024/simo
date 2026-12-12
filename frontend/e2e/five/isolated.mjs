// Usage: node isolated.mjs BUILD.json OUTPUT_DIR FIRST_PORT [p1,p1-sync,p2,p2-ui,p3,p4,p5]
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import fs from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createRequire } from 'node:module'
import net from 'node:net'
import {gunzipSync} from 'node:zlib'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { startFixture } from './model-fixture.mjs'
import { moduleForSuite, reviewSuite } from './report-completion.mjs'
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
async function verifyService(processHandle,address,expectedHome) {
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
  if (expectedHome) {
    const infoResponse=await fetch(base+'/api/system/info',{redirect:'error'})
    assert(infoResponse.ok,'Isolated service information unavailable at '+address)
    const info=await infoResponse.json()
    assert.equal(typeof info.dataDirectory,'string','Missing isolated data directory')
    assert.equal(path.relative(expectedHome,info.dataDirectory),'','Port is not serving the current isolated home')
    assert.equal(processHandle.exitCode,null,'Isolated server exited before the browser was opened')
  }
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

const collection={format:2,state:'running',startedAt:new Date().toISOString(),build,replay,suites:summaries}
const saveCollection=()=>{
  const target=path.join(out,'summary.json')
  fs.writeFileSync(target+'.tmp',JSON.stringify(collection,null,2)+'\n')
  fs.renameSync(target+'.tmp',target)
}
assert.equal(new Set(suites).size,suites.length,'Duplicate suite in the run plan')
saveCollection()
async function runIsolated(index,suite) {
  const domain=/^p(?:10|[1-9])(?=-|$)/.exec(suite)?.[0]
  assert(domain && (knownSuite(domain,suite) || ['p5-r1','p5-r2','p5-ranking','p5-upgrade-restart','p1-persistence-restart','p1-wire-restart','p2-recovery-restart'].includes(suite)), 'Unknown suite: '+suite)
  // The deployment criterion exercises the product's documented default address.
  // Reserve it across the plan even when another suite's dynamic range crosses it.
  const defaultDeployment = suite==='p1-domain-environment'
  const dynamicPort = firstPort+index
  const port = defaultDeployment ? 8787 : dynamicPort + (firstPort<=8787 && dynamicPort>=8787 ? 1 : 0)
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
  if(suite==='p1-content'){
    const artifact=new URL('./fixtures/legacy-card.sqlite.gz',import.meta.url)
    const metadata=JSON.parse(fs.readFileSync(new URL('./fixtures/legacy-card.json',import.meta.url),'utf8'))
    const input=fs.readFileSync(artifact)
    assert.equal(createHash('sha256').update(input).digest('hex'),metadata.gzipSHA256)
    const db=gunzipSync(input)
    assert.equal(createHash('sha256').update(db).digest('hex'),metadata.databaseSHA256)
    fs.writeFileSync(path.join(home,'simo.db'),db,{flag:'wx',mode:0o600})
  }
  if (!restart) restartHomes.set(suite,home)
  const env={...process.env,...build.env,SIMO_HOME:home,SIMO_MODEL:'mock',SIMO_LLM:'mock',SIMO_TEST_MODEL:'mock'}
  if(suite==='p8'&&!restart){
    delete env.SIMO_MODEL
    delete env.SIMO_LLM
    delete env.SIMO_LLM_MODEL
  }
  if ((domain==='p9' || suite==='p8-entry') && !restart) {
    const fixture=path.join(dir,'mcp-acceptance-fixture.mjs')
    fs.writeFileSync(fixture,`import readline from 'node:readline';\nlet initialized=false;\nconst input=readline.createInterface({input:process.stdin});\ninput.on('line',line=>{let q;try{q=JSON.parse(line)}catch{return}if(q.method==='notifications/initialized'){initialized=true;return}if(!q.id)return;let result={};if(q.method==='initialize'){result={protocolVersion:'2025-11-25',capabilities:{tools:{}},serverInfo:{name:'acceptance-echo',version:'1.0.0'}}}else if(q.method==='tools/list'){result={tools:[{name:'echo',description:'Acceptance echo tool',inputSchema:{type:'object',properties:{message:{type:'string'}},required:['message'],additionalProperties:false}}]}}else if(q.method==='tools/call'){if(!initialized||q.params?.name!=='echo')process.exit(7);result={content:[{type:'text',text:'echo:'+String(q.params.arguments?.message||'')}]}}else{process.exit(6)}process.stdout.write(JSON.stringify({jsonrpc:'2.0',id:q.id,result})+'\\n')})\n`,{mode:0o600})
    fs.writeFileSync(path.join(home,'mcp.local.json'),JSON.stringify({servers:[{id:'acceptance-echo',name:'Acceptance echo',transport:'stdio',command:process.execPath,args:[fixture],allowTools:['echo']},{id:'acceptance-unavailable',name:'Unavailable acceptance MCP',transport:'stdio',command:path.join(home,'missing-mcp-executable'),args:[],allowTools:['echo']}]}),{mode:0o600})
    fs.writeFileSync(path.join(home,'cli.local.json'),JSON.stringify({tools:[{id:'version_probe',name:'SIMO version probe',description:'Runs only the registered SIMO version command for local acceptance.',command:path.resolve(binary),args:['version'],parameters:{},scope:'global'}]}),{mode:0o600})
    const skillDir=path.join(home,'skills','acceptance-note')
    fs.mkdirSync(skillDir,{recursive:true,mode:0o700})
    fs.writeFileSync(path.join(skillDir,'SKILL.md'),'---\nname: Acceptance note\ndescription: Safe local acceptance documentation fixture\nversion: 1.0.0\n---\nThis installed skill is a harmless local documentation sample.\n',{mode:0o600})
    fs.mkdirSync(path.join(home,'skills','unavailable-note'),{recursive:true,mode:0o700})
  }
  for (const key of ['SIMO_MEMORY_CONSOLIDATE','SIMO_CHROME','SIMO_PYTHON']) {
    if (build[key]) env[key]=build[key]
  }
  if (suite==='p5-ranking') Object.assign(env,{SIMO_RECALL_R2:'0',SIMO_RECALL_VECTOR:'0'})
  const modelFixture=suite==='p2-recovery-restart'?'p2-recovery':suite==='p9-boundaries'?'p9':suite==='p1-overview'?'p1-content':suite==='p8-entry'?'p1-stop':suite
  const productURL='http://'+address
  const provider=['p1-progress','p1-content','p1-stop','p1-wire','p1-queues','p1-task-boundaries','p2-token-budget','p2-file','p2-recovery','p4-more','p4-invalid-generation','p8','p9'].includes(modelFixture)
    ?await startFixture(modelFixture,suite==='p1-stop'?productURL:undefined):null
  if (provider && suite!=='p8') Object.assign(env,{SIMO_BASE_URL:provider.url,SIMO_API_KEY:'fixture-only',SIMO_MODEL:'real',SIMO_LLM:'real',SIMO_LLM_MODEL:'local-fixture',
    SIMO_TEST_MODEL:'scripted-loopback',SIMO_PROVIDER:'deepseek',DEEPSEEK_BASE_URL:provider.url,DEEPSEEK_API_KEY:'fixture-only'})
  if (suite==='p8') fs.writeFileSync(path.join(home,'config.local.json'),JSON.stringify({llm:'real',provider:'deepseek',baseURL:provider.url,apiKey:'fixture-only',model:'local-fixture'}),{mode:0o600})
  if (suite==='p10-domain') env.SIMO_DEBUG='1'
  if (suite==='p2-budget') env.SIMO_TASK_MAX_STEPS='1'
  if (suite==='p2-token-budget') env.SIMO_TASK_MAX_TOKENS='10'
  if (suite==='p2-states') env.SIMO_TASK_MAX_STEPS='9'
  if (suite==='p5-r1' || suite==='p5-r2') {
    const enabled=suite==='p5-r2'?'1':'0'
    Object.assign(env,{SIMO_RECALL_R2:enabled,SIMO_RECALL_VECTOR:enabled,
      SIMO_EXPECT_RECALL_MODE:enabled==='1'?'R2':'R1',SIMO_EXPECT_VECTOR:enabled})
  }
  const log=fs.openSync(path.join(dir,'server.log'),'wx')
  const serveArgs=['serve','-addr',address]
  if(provider&&suite!=='p8')serveArgs.push('-model','real')
  else if(suite!=='p8')serveArgs.push('-model','mock')
  let server=spawn(binary,serveArgs,{env,stdio:['ignore',log,log]})
  fs.closeSync(log)
  let exited=once(server,'exit')
  env.SIMO_TEST_SERVER_PID=String(server.pid)
  env.SIMO_TEST_RESTART=restart?'1':'0'
  let comparison,comparisonExit
  const summary={suite,port,home,pid:server.pid,scope:'system Chrome + local mock service',startedAt:new Date().toISOString()}
  if (provider) Object.assign(summary,{scope:'system Chrome + production executor + scripted local HTTP model', modelURL:provider.url})
  if (upgrade) Object.assign(summary,{fixtureTree,restart})
  try {
    summary.assets=await verifyService(server,address,defaultDeployment ? home : undefined)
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
    const moduleName=moduleForSuite(suite)
    env.SIMO_ISOLATED_BROWSER_SUITE=suite
    const canRestart = suite==='p1-resilience' || suite==='p1-sync' || suite==='p1-domain-environment'
    const child=spawn(process.execPath,[runner,'--domains',domain,'--suite',moduleName,
      '--base',provider?.browserURL??productURL,'--out',dir,'--build',path.resolve(buildFile)],{env,stdio:canRestart?['inherit','inherit','inherit','ipc']:'inherit'})
    if(canRestart) {
      let restarting=false
      child.on('message',async request=>{
        if(request?.type!=='restart-isolated-product'||restarting)return
        restarting=true
        try {
          const oldPid=server.pid
          await stop(server,exited,'SIGKILL')
          const log=fs.openSync(path.join(dir,'verified-restart.log'),'a')
          try { server=spawn(binary,serveArgs,{env,stdio:['ignore',log,log]}) } finally { fs.closeSync(log) }
          exited=once(server,'exit')
          const assets=await verifyService(server,address,defaultDeployment ? home : undefined)
          const observation={oldPid,newPid:server.pid,buildId:build.buildId,assets}
          assert.notEqual(oldPid,server.pid)
          ;(summary.observedRestarts??=[]).push(observation)
          child.send({type:'restart-isolated-result',observation})
        } catch(error) {
          if(child.connected)child.send({type:'restart-isolated-result',error:String(error)})
        } finally { restarting=false }
      })
    }
    const [code,signal]=await once(child,'exit')
    summary.browserExit=code
    summary.browserSignal=signal
    const report=JSON.parse(fs.readFileSync(path.join(dir,'report.json'),'utf8'))
    const review=reviewSuite(suite,report,{code,signal},domain)
    Object.assign(summary,review,{issues:report.issues?.length ?? null})
    summary.exit=review.status==='passed'?0:1
    if(review.status==='incomplete') throw new Error(review.problems.join('; '))
      if(suite==='p8'&&!restart){
        const scenario=report.checks.find(item=>item.id==='AC-SYS-004-01'&&item.result==='passed')
        assert(scenario?.observed?.stagedForRestart,'P8 browser flow did not stage a real restore for restart')
        const observed=scenario.observed
        const pendingPath=path.join(home,'backups','pending.json')
        assert(fs.existsSync(pendingPath),'P8 browser did not leave the restore journal for startup recovery')
        const pending=JSON.parse(fs.readFileSync(pendingPath,'utf8'))
        assert.equal(pending.id,observed.backupId)
        summary.recovery={pendingId:pending.id,beforeMarker:observed.beforeMarker,afterMarker:observed.afterMarker}
        await stop(server,exited)
        const restartLog=fs.openSync(path.join(dir,'server-restart.log'),'wx')
        const restartEnv={...env,SIMO_TEST_RESTART:'1'}
        server=spawn(binary,serveArgs,{env:restartEnv,stdio:['ignore',restartLog,restartLog]})
        fs.closeSync(restartLog)
        exited=once(server,'exit')
        summary.recovery.restartPid=server.pid
        summary.recovery.assets=await verifyService(server,address,defaultDeployment ? home : undefined)
        const historyResponse=await fetch('http://'+address+'/api/sessions/main/messages/all')
        assert.equal(historyResponse.status,200,'restored chat history endpoint must be available')
        const history=await historyResponse.json()
        const texts=(history.messages??[]).map(message=>message.text)
        assert(texts.some(text=>text.includes(observed.beforeMarker)),'restored backup must contain pre-backup user data')
        assert(!texts.some(text=>text.includes(observed.afterMarker)),'restore must remove post-backup mutation')
        const result=JSON.parse(fs.readFileSync(path.join(home,'backups','last-result.json'),'utf8'))
        assert.equal(result.id,observed.backupId)
        assert.equal(result.kind,'restore')
        assert.equal(result.success,true)
        const auditResponse=await fetch('http://'+address+'/api/system/audit?limit=50')
        assert.equal(auditResponse.status,200)
        const audit=await auditResponse.json()
        assert((audit.events??[]).some(event=>event.type==='system.backup.applied'&&event.action==='backup.restore'&&event.result==='applied'),
          'startup recovery must be recorded in the persisted audit log')
        const modelResponse=await fetch('http://'+address+'/api/settings/model')
        assert.equal(modelResponse.status,200,'model settings endpoint must be available after restart')
        const modelState=await modelResponse.json()
        const expectedModel=report.checks.find(item=>item.id==='AC-SET-001-01')?.observed?.savedModel
        if(expectedModel){assert.equal(modelState.model.name,expectedModel,'saved model selection must be active after restart');summary.recovery.appliedModel=expectedModel}
        summary.recovery={...summary.recovery,result,restoredBeforeMarker:true,removedAfterMarker:true,auditApplied:true,historyMessages:texts.length}

        const require=createRequire(import.meta.url)
        const playwright=require(process.env.PLAYWRIGHT_MODULE||'@playwright/test')
        const browser=await playwright.chromium.launch({headless:true,...(process.env.CHROME_BIN?{executablePath:process.env.CHROME_BIN}:{channel:'chrome'})})
        try{
          const page=await browser.newPage({viewport:{width:1600,height:1000},locale:'zh-CN'})
          await page.goto('http://'+address,{waitUntil:'domcontentloaded'})
          const main=page.locator('.session-row[data-session-id="main"]')
          await main.waitFor()
          await main.click()
          await page.getByText(observed.beforeMarker,{exact:true}).waitFor()
          const image=await page.screenshot({path:path.join(dir,'p8-post-restart-restored.png'),animations:'disabled'})
          summary.recovery.screenshot={file:'p8-post-restart-restored.png',sha256:createHash('sha256').update(image).digest('hex'),browserVersion:browser.version()}
          await page.close()
        }finally{await browser.close()}
      }
  } catch(err) {
    summary.error=String(err?.message || err)
    summary.status='incomplete'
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
    saveCollection()
  }
}
for (const [index,suite] of suites.entries()) {
  try { await runIsolated(index,suite) }
  catch(error) {
    let report
    try { report=JSON.parse(fs.readFileSync(path.join(out,suite,'report.json'),'utf8')) } catch {}
    const result=reviewSuite(suite,report,undefined)
    const summary=summaries.find(item=>item.suite===suite) || {suite,...(suite==='p1-domain-environment'?{port:8787}:{})}
    Object.assign(summary,result,{exit:1,status:'incomplete',error:String(error?.message || error),finishedAt:new Date().toISOString()})
    if(!summaries.includes(summary)) summaries.push(summary)
    saveCollection()
  }
}
collection.finishedAt=new Date().toISOString()
collection.state=summaries.length===suites.length && summaries.every(item=>item.status==='passed')?'passed':'failed'
saveCollection()
if(collection.state!=='passed') process.exitCode=1
