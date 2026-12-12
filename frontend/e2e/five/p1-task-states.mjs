import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { realpathSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import {clickEpochMs, installDeadlineSampler} from './deadline-sample.mjs'

// Intermediate executor states are deterministic SQLite fixtures. Each session
// is created first by the running application's session API. No test injects DOM,
// rewrites browser responses, or mutates an existing session or task.
const method='真实网页与隔离数据库前置'
const sequence=n=>Array.from({length:n},(_,i)=>i+1)
const delay=ms=>new Promise(resolve=>setTimeout(resolve,ms))
const id=prefix=>prefix+'-'+randomUUID().replaceAll('-','').slice(0,16)

async function install(baseURL) {
  assert.equal(new URL(baseURL).hostname,'127.0.0.1')
  const home=realpathSync(process.env.SIMO_HOME)
  assert.equal(path.dirname(home),realpathSync(tmpdir()))
  assert.match(path.basename(home),/^simo-five-p1-task-states-[a-zA-Z0-9]{6}$/)
  const dbPath=realpathSync(path.join(home,'simo.db'))
  assert.equal(path.dirname(dbPath),home)
  const sessions={}
  for (const label of ['详情','空角标','十个','十一个','混合筛选','三个分组','六四分组','五十一项分页','八节点','二十一节点']) {
    const title='状态样例-'+label+'-'+randomUUID().slice(0,8)
    const res=await fetch(new URL('/api/sessions',baseURL),{method:'POST',headers:{'content-type':'application/json'},
      body:JSON.stringify({title,parentId:'main',draft:false})})
    assert.equal(res.status,201)
    const {session}=await res.json()
    assert.equal(session.title,title)
    sessions[label]={id:session.id,title}
  }
  // Prove the selected loopback service uses this exact ephemeral database.
  const probe=new DatabaseSync(dbPath,{readOnly:true})
  try {
    const get=probe.prepare('SELECT title FROM sessions WHERE id=?')
    for(const session of Object.values(sessions)) assert.equal(get.get(session.id).title,session.title)
  } finally {probe.close()}
  const db=new DatabaseSync(dbPath)
  db.exec('PRAGMA busy_timeout=5000')
  const now=Date.now()-50000
  const insertTask=db.prepare(`INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at,mode,
    order_index,started_at,finished_at,progress,steps,depends_on_json,waiting_reason,fail_reason)
    VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
  const insertStep=db.prepare('INSERT INTO task_steps(id,task_id,seq,title,status,summary,started_at,finished_at) VALUES(?,?,?,?,?,?,?,?)')
  const insertTrace=db.prepare('INSERT INTO task_traces(id,task_id,step_id,seq,category,tool,text,at) VALUES(?,?,?,?,?,?,?,?)')
  const insertDep=db.prepare('INSERT INTO task_deps(task_id,dep_id,join_mode,created_at) VALUES(?,?,?,?)')
  function task(session,index,title,status='running',mode='plan',steps=[],deps=[]) {
    const taskId=id('task'), terminal=['done','failed'].includes(status), start=!['pending','queued'].includes(status)?now:0
    insertTask.run(taskId,session.id,title,'mock',status,title,now+index,now+index,mode,index,start,terminal?now+index:0,
      status==='done'?100:status==='running'?Math.round(100*steps.filter(s=>s.status==='done').length/Math.max(1,steps.length)):0,
      JSON.stringify(steps),JSON.stringify(deps),status==='pending' && deps.length?'dependency':'',status==='failed'?'证据缺失':'')
    for(const s of steps) insertStep.run(s.id,taskId,s.seq,s.title,s.status,s.status==='done'?'已复核':'',
      s.status==='pending'?0:now+s.seq,s.status==='done'?now+s.seq+10:0)
    for(const dep of deps) insertDep.run(taskId,dep,'all',now)
    return taskId
  }
  function trace(taskId,stepId,seq){
    const category=['think','action','observe'][(seq-1)%3]
    const text='核对记录 '+seq
    insertTrace.run(id('trace'),taskId,stepId,seq,category,category==='action'?'read':'',text,now+seq*1000)
  }
  try {
    db.exec('BEGIN IMMEDIATE')
    const steps=sequence(8).map(seq=>({id:id('step'),title:'第'+seq+'步 核对凭证',seq,
      status:seq<=5?'done':seq===6?'running':'pending'}))
    const plan=task(sessions['详情'],0,'八步凭证复核','running','plan',steps)
    for(const n of sequence(5)) trace(plan,steps[n-1].id,n)
    for(const n of sequence(8)) trace(plan,steps[5].id,5+n)
    const explore=task(sessions['详情'],1,'资料逐条核验','running','explore')
    for(const n of sequence(14)) trace(explore,'',n)
    for(const [label,count] of [['十个',10],['十一个',11]]) {
      for(const n of sequence(count)) task(sessions[label],n,'进行中的核对 '+n)
    }
    const mixed=['pending','done','running','pending','failed','pending','done','running','pending','done','pending'].map((status,i)=>{
      const title='账单核对 '+(i+1)
      return {id:task(sessions['混合筛选'],i,title,status),title,status}
    })
    const groups=['done','running','queued'].map((status,i)=>{
      const title=['费用报表已提交','核验当月金额','等待结算凭证'][i]
      const state=status==='queued'?'pending':status
      return {id:task(sessions['三个分组'],i,title,status),title,state}
    })
    for (const [status,size] of [['done',6],['running',4]]) {
      for(const index of sequence(size)) task(sessions['六四分组'],index,'核对 '+status+' '+index,status)
    }
    const paged=sequence(51).map(index=>{
      const title='已完成分页任务 '+String(index).padStart(2,'0')
      return {id:task(sessions['五十一项分页'],index,title,'done'),title}
    })
    const graph=[]
    for(const [i,state] of ['done','done','done','done','running','pending','failed','pending'].entries()) {
      graph.push(task(sessions['八节点'],i,'复核节点 '+(i+1),state,'plan',[],i===7?[graph[6]]:[]))
    }
    const large=[]
    for (const n of sequence(21)) {
      // Five initial nodes, then a single chain; the first downstream node
      // requires all five to preserve an unambiguous five-node maximum layer.
      const deps=n<=5?[]:n===6?[...large]:[large.at(-1)]
      large.push(task(sessions['二十一节点'],n,'大图节点 '+n,n<=5?'done':'pending','plan',[],deps))
    }
    const fixture={database:dbPath,preparation:'使用服务端公开 API 新建此清单中的会话，SQLite 事务只插入这些会话的任务、步骤、轨迹和依赖。',sessions:{}}
    const count=db.prepare(`SELECT
      (SELECT count(*) FROM tasks WHERE session_id=:session) AS tasks,
      (SELECT count(*) FROM task_steps WHERE task_id IN (SELECT id FROM tasks WHERE session_id=:session)) AS task_steps,
      (SELECT count(*) FROM task_traces WHERE task_id IN (SELECT id FROM tasks WHERE session_id=:session)) AS task_traces,
      (SELECT count(*) FROM task_deps WHERE task_id IN (SELECT id FROM tasks WHERE session_id=:session)) AS task_deps`)
    for (const [label,session] of Object.entries(sessions))
      fixture.sessions[label]={id:session.id,...count.get({session:session.id})}
    db.exec('COMMIT')
    return {sessions,plan,explore,steps,graph,large,mixed,groups,paged,now,fixture}
  } catch(error) {
    db.exec('ROLLBACK')
    throw error
  } finally {db.close()}
}

export async function run({page,baseURL,check,snapshot}) {
  await page.addInitScript(installDeadlineSampler)
  const f=await install(baseURL)
  await page.reload()
  const pane=page.getByRole('complementary',{name:'会话右栏'})
  const rail=pane.getByRole('navigation',{name:'右栏导航'})
  const tasksTab=rail.locator('button[data-tab="tasks"]')
  const detail=page.getByRole('dialog',{name:'任务详情',exact:true})
  const graph=page.getByRole('dialog',{name:'任务图',exact:true})
  async function select(label) {
    const session=f.sessions[label]
    const row=page.locator('.session-row[data-session-id="'+session.id+'"]')
    await row.locator('.session-title').click()
    await row.and(page.locator('.is-active')).waitFor()
    await page.locator('aside.inspector[data-session="'+session.id+'"]').waitFor()
  }
  async function showTask(taskId) {
    await select('详情')
    if(await pane.getAttribute('data-tab')!=='tasks' || await pane.getAttribute('data-collapsed')==='true') await tasksTab.click()
    return clickEpochMs(pane.locator('button.task-card[data-task-id="'+taskId+'"]'))
  }
  await check({id:'AC-CONV-009-05',scope:'full',method,title:'按序显示八步，第六步默认展开八条轨迹，第五步可回看，第七步没有操作',run:async()=>{
    const opened=await showTask(f.plan)
    const openSample=await page.evaluate(({epoch,task,titles})=>window.simoDeadlineSample(epoch-performance.timeOrigin,1000,()=>{
      const dialog=document.querySelector('[aria-label="任务详情"][data-task-id="'+CSS.escape(task)+'"]')
      const steps=[...(dialog?.querySelectorAll('li.task-step')??[])]
      const sixth=steps[5]
      return {titles:steps.map(node=>node.querySelector('.task-step-title')?.textContent),
        expanded:sixth?.querySelector('button')?.getAttribute('aria-expanded'),
        traces:sixth?.querySelectorAll('.task-trace').length??0}
    },state=>JSON.stringify(state.titles)===JSON.stringify(titles)&&state.expanded==='true'&&state.traces===8),
    {epoch:opened,task:f.plan,titles:f.steps.map(step=>step.title)})
    await detail.locator('h2').waitFor()
    assert.equal(await detail.getAttribute('data-task-id'),f.plan)
    const steps=detail.locator('li.task-step')
    await steps.nth(7).waitFor()
    assert.deepEqual(await steps.locator('.task-step-title').allTextContents(),f.steps.map(s=>s.title))
    assert.deepEqual(await steps.evaluateAll(nodes=>nodes.map(n=>n.dataset.status)),f.steps.map(s=>s.status))
    const fifth=steps.nth(4),sixth=steps.nth(5),seventh=steps.nth(6)
    assert.equal(await sixth.getByRole('button').first().getAttribute('aria-expanded'),'true')
    assert.equal(await sixth.locator('.task-trace').count(),8)
    assert.match(await sixth.locator('.task-step-head').innerText(),/轨迹 8 条 · 进行中/)
    await snapshot('第六步默认展开八条操作轨迹')
    const toggle=fifth.locator('button.task-step-head')
    assert.equal(await toggle.getAttribute('aria-expanded'),'false')
    const fifthClick=await clickEpochMs(toggle)
    const fifthSample=await page.evaluate(epoch=>window.simoDeadlineSample(epoch-performance.timeOrigin,500,()=>{
      const fifth=document.querySelectorAll('[aria-label="任务详情"] li.task-step')[4]
      return {expanded:fifth?.querySelector('button')?.getAttribute('aria-expanded'),
        tracks:[...(fifth?.querySelectorAll('.task-trace')??[])].map(node=>node.textContent)}
    },state=>state.expanded==='true'&&state.tracks.length===1&&state.tracks[0].includes('核对记录 5')),fifthClick)
    assert.equal(await toggle.getAttribute('aria-expanded'),'true')
    assert.equal(await fifth.locator('.task-trace').count(),1)
    assert.match(await fifth.locator('.task-trace').innerText(),/核对记录 5/)
    const expanded=()=>steps.locator('.task-step-head[aria-expanded="true"]').evaluateAll(nodes=>nodes.map(n=>n.parentElement.dataset.stepId))
    const before=await expanded()
    assert.equal(await seventh.locator('button,[role="button"],[tabindex]').count(),0)
    const seventhClick=await clickEpochMs(seventh.locator('.task-step-title'))
    const seventhSample=await page.evaluate(({epoch,before})=>window.simoDeadlineSample(epoch-performance.timeOrigin,500,()=>{
      const dialog=document.querySelector('[aria-label="任务详情"]')
      const seventh=dialog?.querySelectorAll('li.task-step')[6]
      return {interactive:seventh?.querySelectorAll('button,[role="button"],[tabindex]').length,
        expanded:[...(dialog?.querySelectorAll('.task-step-head[aria-expanded="true"]')??[])].map(node=>node.parentElement.dataset.stepId)}
    },state=>state.interactive===0&&JSON.stringify(state.expanded)===JSON.stringify(before)),{epoch:seventhClick,before})
    assert.deepEqual(await expanded(),before)
    await snapshot('第五步可回看第七步无入口')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    return {fixture:f.fixture,task:f.plan,stepCount:8,defaultTraces:8,archivedTraces:1,expanded:before,
      deadlineSamples:{open:openSample,fifth:fifthSample,seventh:seventhSample}}
  }})
  await check({id:'AC-CONV-009-06',scope:'full',method,title:'边做边想详情展示十四条按时间排序的只读轨迹，无步骤和分组',run:async()=>{
    if(await detail.isVisible()) await detail.getByRole('button',{name:'关闭任务详情'}).click()
    const opened=await showTask(f.explore)
    const openSample=await page.evaluate(({epoch,task,at})=>window.simoDeadlineSample(epoch-performance.timeOrigin,1000,()=>{
      const dialog=document.querySelector('[aria-label="任务详情"][data-task-id="'+CSS.escape(task)+'"]')
      const tracks=[...(dialog?.querySelectorAll('.task-timeline > li.task-trace')??[])]
      return {steps:dialog?.querySelectorAll('.task-steps,.task-step').length,groups:dialog?.querySelectorAll('.task-timeline').length,
        controls:tracks.reduce((total,track)=>total+track.querySelectorAll('button,[aria-expanded],details,ol,ul').length,0),
        times:tracks.map(node=>Date.parse(node.querySelector('time')?.dateTime))}
    },state=>state.steps===0&&state.groups===1&&state.controls===0&&state.times.length===14&&
      state.times.every((value,index)=>value===at+(index+1)*1000)),{epoch:opened,task:f.explore,at:f.now})
    await detail.locator('h2').waitFor()
    assert.equal(await detail.getAttribute('data-task-id'),f.explore)
    const rows=detail.locator('.task-timeline > li.task-trace')
    await rows.nth(13).waitFor()
    assert.equal(await detail.locator('.task-timeline').count(),1)
    assert.equal(await detail.locator('.task-steps,.task-step').count(),0)
    assert.equal(await rows.count(),14)
    assert.equal(await rows.locator('button,[aria-expanded],details,ol,ul').count(),0)
    const timeline=await rows.evaluateAll(nodes=>nodes.map(n=>({seq:Number(n.dataset.traceSeq),
      at:Date.parse(n.querySelector('time').dateTime),label:n.querySelector('.task-trace-text').textContent})))
    assert.deepEqual(timeline.map(t=>t.seq),sequence(14))
    assert.deepEqual(timeline.map(t=>t.at),sequence(14).map(n=>f.now+n*1000))
    assert.deepEqual(timeline.map(t=>t.label),sequence(14).map(n=>'核对记录 '+n))
    assert.equal(await rows.and(page.locator('.is-current')).count(),1)
    assert.equal(await rows.last().evaluate(n=>n.classList.contains('is-current')),true)
    await rows.first().scrollIntoViewIfNeeded()
    await snapshot('十四条无分组轨迹起点')
    await rows.last().scrollIntoViewIfNeeded()
    await snapshot('十四条无分组轨迹终点')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    return {task:f.explore,timeline,deadlineSample:openSample}
  }})
  await check({id:'AC-CONV-009-09',scope:'full',method,title:'当前会话分别有零、二、十和十一个进行中任务，任务角标不显示两位数',run:async()=>{
    if(await detail.isVisible()) await detail.getByRole('button',{name:'关闭任务详情'}).click()
    const observed=[]
    for(const [label,count,expected] of [['空角标',0,null],['详情',2,'2'],['十个',10,'9+'],['十一个',11,'9+']]) {
      const session=f.sessions[label].id
      const beforeSelection=await page.evaluate(()=>performance.now())
      const readProjection=page.waitForResponse(response=>response.request().method()==='GET'&&
        new URL(response.url()).pathname==='/api/sessions/'+session+'/spec-projection'&&(response.ok()||response.status()===304))
      const [response]=await Promise.all([readProjection,select(label)])
      // Resource Timing and the badge sampler share the same document clock.
      // Ignore earlier reads of this session from the other subcases.
      const projectionTiming=await page.waitForFunction(({url,beforeSelection})=>{
        const entry=performance.getEntriesByName(url,'resource').find(item=>item.initiatorType==='fetch' &&
          item.startTime>=beforeSelection && item.responseStart>=item.startTime)
        return entry && {startTime:entry.startTime,responseStart:entry.responseStart,responseEnd:entry.responseEnd}
      },{url:response.url(),beforeSelection},{timeout:1000})
      let timing
      try { timing=await projectionTiming.jsonValue() } finally { await projectionTiming.dispose() }
      const dataSample=await page.evaluate(({responseStart,session,expected})=>window.simoDeadlineSample(responseStart,5000,()=>{
        const tab=document.querySelector('aside[data-session="'+CSS.escape(session)+'"] button[data-tab="tasks"]')
        const badges=[...(tab?.querySelectorAll('.insp-badge')??[])]
        return {selected:Boolean(tab),badges:badges.map(node=>node.textContent),twoDigit:badges.filter(node=>/^\d{2,}$/.test(node.textContent)).length}
      },state=>state.selected&&state.twoDigit===0&&(expected===null?state.badges.length===0:
        state.badges.length===1&&state.badges[0]===expected)),{responseStart:timing.responseStart,session,expected})
      assert(dataSample.armedAfterMs>=0,'The scope response must precede the sampled DOM observation')
      const badge=tasksTab.locator('.insp-badge')
      const text=await badge.count()?await badge.innerText():null
      assert.equal(text,expected)
      assert.equal(await badge.count(),expected===null?0:1)
      assert(!/^\d{2,}$/.test(text || ''))
      await snapshot('进行中'+count+'个任务的角标')
      observed.push({session,running:count,badge:text,projection:{url:response.url(),status:response.status(),...timing},dataSample})
    }
    return observed
  }})
  async function selectTasks(label) {
    await select(label)
    if(await pane.getAttribute('data-tab')!=='tasks' || await pane.getAttribute('data-collapsed')==='true')
      await tasksTab.click()
    await page.locator('aside.inspector[data-tab="tasks"][data-collapsed="false"]').waitFor()
  }
  await check({id:'AC-CONV-009-12',scope:'full',method,title:'混合状态的11个任务按四个筛选显示11/2/1/3，未开始的五项只在全部出现',run:async()=>{
    await selectTasks('混合筛选')
    const filters=pane.getByRole('group',{name:'任务筛选'})
    const cards=pane.locator('#task-list button.task-card')
    const cases=[['全部','all',11],['进行中','running',2],['失败','failed',1],['已完成','done',3]]
    const observed=[]
    assert.equal(await filters.getByRole('button').count(),4)
    assert.equal(await filters.getByRole('button',{name:/未开始/}).count(),0)
    for(const [label,status,n] of cases) {
      const chip=filters.getByRole('button',{name:new RegExp('^'+label+'\\s*'+n+'$')})
      await chip.click()
      await delay(300)
      assert.equal(await filters.locator('[aria-pressed="true"]').count(),1)
      assert.equal(await chip.getAttribute('aria-pressed'),'true')
      const rows=await cards.evaluateAll(ns=>ns.map(el=>({id:el.dataset.taskId,status:el.dataset.status,
        title:el.querySelector('.task-card-title').textContent,display:el.querySelector('.task-status').textContent})))
      assert.equal(rows.length,n)
      const expected=f.mixed.filter(t=>status==='all' || t.status===status).map(t=>[t.id,t.title,t.status]).sort()
      assert.deepEqual(rows.map(t=>[t.id,t.title,t.status]).sort(),expected)
      assert.equal(rows.filter(t=>t.display==='未开始').length,status==='all'?5:0)
      await snapshot('混合任务筛选-'+label+'-'+n+'项')
      observed.push({filter:label,rows})
    }
    return {session:f.sessions['混合筛选'].id,observed,sampleMs:300}
  }})
  await check({id:'AC-TASK-001-01',scope:'full',method,
    title:'默认三行和任务投影响应一致，展开最多50条，显式下一页可读第51条并还原顺序',run:async()=>{
    const session=f.sessions['三个分组'].id
    const response=page.waitForResponse(r=>{
      const u=new URL(r.url())
      return r.request().method()==='GET' && r.status()===200 && u.pathname==='/api/sessions/'+session+'/spec-projection' && u.searchParams.get('taskLimit')==='3'
    })
    const [res]=await Promise.all([response,selectTasks('三个分组')])
    const projection=await res.json()
    await pane.getByRole('button',{name:'按执行状态分组',exact:true}).click()
    const groups=pane.getByRole('region',{name:'按执行状态分组'})
    const rows=groups.locator('.exec-group')
    await rows.nth(2).waitFor()
    assert.equal(await rows.count(),3)
    assert.equal(await groups.locator('.task-row').count(),3)
    assert.equal(projection.taskItems.length,3)
    assert.deepEqual((await groups.locator('.exec-title').allInnerTexts()).sort(),projection.taskItems.map(item=>item.title).sort())
    const observed=[]
    for (const [label,state] of [['已完成','done'],['进行中','running'],['未开始','pending']]) {
      const row=rows.filter({has:page.getByText(label,{exact:true})})
      assert.equal(await row.locator('.exec-head').getAttribute('aria-expanded'),'false')
      assert.equal(await row.locator('.exec-count').innerText(),'1/1')
      const titles=await row.locator('.task-row .exec-title').allInnerTexts()
      const api=projection.tasks[state]
      assert.equal(api.total,1)
      assert.deepEqual(api.items.map(t=>({id:t.id,title:t.title,state:t.state})),f.groups.filter(t=>t.state===state))
      assert.deepEqual(titles,api.items.map(t=>t.title))
      observed.push({label,state,titles})
    }
    await snapshot('任务页的三个执行状态分组与真实投影一致')
    await pane.getByRole('button',{name:'返回任务列表'}).click()
    const large=f.sessions['五十一项分页'].id
    await selectTasks('五十一项分页')
    await pane.getByRole('button',{name:'按执行状态分组',exact:true}).click()
    const done=groups.locator('.exec-group').filter({has:page.getByText('已完成',{exact:true})})
    await done.locator('.exec-count').getByText('3/51',{exact:true}).waitFor()
    assert.equal(await done.locator('.task-row').count(),3)
    const firstResponse=page.waitForResponse(r=>{
      const u=new URL(r.url())
      return r.status()===200 && u.pathname==='/api/sessions/'+large+'/spec-projection' && u.searchParams.get('taskLimit')==='50'
    })
    await done.locator('.exec-head').click()
    const largeProjection=(await (await firstResponse).json()).tasks.done
    await done.locator('.exec-count').getByText('50/51',{exact:true}).waitFor()
    const idByTitle=new Map(f.paged.map(item=>[item.title,item.id]))
    const ordered=async()=> (await done.locator('.task-row .exec-title').allInnerTexts())
      .map(title=>({title,id:idByTitle.get(title)}))
    const first=await ordered()
    assert.equal(first.length,50)
    assert.deepEqual(first,largeProjection.items.map(item=>({id:item.id,title:item.title})))
    await snapshot('默认3项展开后上限严格为50项')
    const secondResponse=page.waitForResponse(r=>{
      const u=new URL(r.url())
      return r.status()===200 && u.pathname==='/api/sessions/'+large+'/spec-projection/tasks/done'
    })
    const [tailResponse]=await Promise.all([secondResponse,done.getByRole('button',{name:'下一页',exact:true}).click()])
    assert.equal(new URL(tailResponse.url()).searchParams.get('after'),first.at(-1).id)
    const tail=await tailResponse.json()
    assert.equal(tail.items.length,1)
    await done.locator('.exec-count').getByText('1/51',{exact:true}).waitFor()
    const second=await ordered()
    assert.deepEqual(second,tail.items.map(item=>({id:item.id,title:item.title})))
    assert.deepEqual([...first,...second].map(item=>item.id).sort(),f.paged.map(item=>item.id).sort())
    assert.equal(await done.getByRole('button',{name:'下一页',exact:true}).isDisabled(),true)
    await snapshot('实际下一页显示单独的第51条任务')
    await done.getByRole('button',{name:'上一页',exact:true}).click()
    await done.locator('.exec-count').getByText('50/51',{exact:true}).waitFor()
    assert.deepEqual(await ordered(),first)
    await snapshot('上一页原有50条标识和顺序完整保留')
    await pane.getByRole('button',{name:'返回任务列表'}).click()
    return {session,source:res.url(),taskLimit:3,observed,paged:{session:large,firstCount:first.length,secondCount:second.length,
      firstIds:first.map(item=>item.id),tail:second[0],previousPageRetained:true}}
  }})
  await check({id:'AC-CONV-008-05',scope:'full',method,title:'六项和四项任务都在一秒内展开，补取 500 保持此前三条且可原位重试',run:async()=>{
    const session=f.sessions['六四分组'].id
    const chronology=[]
    const mark=(event,detail={})=>chronology.push({event,at:Date.now(),...detail})
    const path='/api/sessions/'+session+'/spec-projection'
    await page.evaluate(targetSession=>{
      const nativeAdd=WebSocket.prototype.addEventListener
      WebSocket.prototype.addEventListener=function(type, listener, options){
        if(type!=='message' || typeof listener!=='function') return nativeAdd.call(this,type,listener,options)
        const wrapped=function(event){
          let frame
          try { frame=JSON.parse(event.data) } catch { return listener.call(this,event) }
          if(frame.type!=='subscribed' || frame.data?.sessionId!==targetSession || window.simoReleaseProjectionAck)
            return listener.call(this,event)
          window.simoReleaseProjectionAck=()=>listener.call(this,event)
        }
        return nativeAdd.call(this,type,wrapped,options)
      }
      window.simoRestoreProjectionSocket=()=>{WebSocket.prototype.addEventListener=nativeAdd}
    },session)
    page.on('response',response=>{
      const uri=new URL(response.url())
      if(uri.pathname===path) mark('projection-response',{taskLimit:uri.searchParams.get('taskLimit'),status:response.status()})
    })
    await selectTasks('六四分组')
    await pane.getByRole('button',{name:'按执行状态分组',exact:true}).click()
    const groups=pane.getByRole('region',{name:'按执行状态分组'})
    const group=name=>groups.locator('.exec-group').filter({has:page.getByText(name,{exact:true})})
    const six=group('已完成'), four=group('进行中')
    const titles=group=>group.locator('.task-row .exec-title').allInnerTexts()
    await six.locator('.exec-count').getByText('3/6',{exact:true}).waitFor()
    const saved=await titles(six)
    assert.equal(saved.length,3)
    assert.equal((await titles(four)).length,3)
    const matches=url=>url.pathname===path && url.searchParams.get('taskLimit')==='50'
    let hit=0
    const injected=route=>{
      hit++
      return hit===1?route.fulfill({status:500,json:{error:'隔离测试：首次补取返回 500'}}):route.continue()
    }
    await page.route(matches,injected)
    const sampleGroup=(epoch,groupName,count,shown,alerts,initialTitles=null)=>page.evaluate(
      ({epoch,groupName,count,shown,alerts,initialTitles})=>window.simoDeadlineSample(epoch-performance.timeOrigin,1000,()=>{
        const group=[...document.querySelectorAll('.exec-group')].find(node=>node.querySelector('.exec-name')?.textContent===groupName)
        return {count:group?.querySelector('.exec-count')?.textContent,
          titles:[...(group?.querySelectorAll('.task-row .exec-title')??[])].map(node=>node.textContent),
          alerts:group?.querySelectorAll('[role="alert"]').length}
      },state=>state.count===count&&state.titles.length===shown&&state.alerts===alerts&&
        (!initialTitles||JSON.stringify(state.titles)===JSON.stringify(initialTitles))),{epoch,groupName,count,shown,alerts,initialTitles})
    let sixMs
    let failedSample,sixSample
    try {
      const failed=page.waitForResponse(response=>matches(new URL(response.url())) && response.status()===500)
      const epoch=await clickEpochMs(six.locator('.exec-head'))
      const [observedFailure]=await Promise.all([sampleGroup(epoch,'已完成','3/6',3,1,saved),failed])
      failedSample=observedFailure
      await six.getByRole('alert').waitFor()
      assert.equal(await six.getByRole('alert').count(),1)
      assert.deepEqual(await titles(six),saved)
      assert.equal(await six.locator('.exec-count').innerText(),'3/6')
      assert.equal(await four.locator('.exec-count').innerText(),'3/4')
      await snapshot('首次补取500仍保留三条且错误只在当前组')
      try {
        await page.waitForFunction(()=>typeof window.simoReleaseProjectionAck==='function',{},{timeout:2000})
        mark('server-subscribe-confirmed',{session})
        const background=page.waitForResponse(r=>new URL(r.url()).pathname===path &&
          new URL(r.url()).searchParams.get('taskLimit')==='3' && (r.ok() || r.status()===304),{timeout:2000})
        mark('forward-actual-ack',{session})
        await page.evaluate(()=>window.simoReleaseProjectionAck())
        const real=await background
        await real.finished()
        await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))))
        mark('after-actual-background-reconcile',{status:real.status(),count:await six.locator('.exec-count').innerText(),
          titles:await titles(six),alerts:await six.getByRole('alert').count(),combinedTasks:(await page.request.get(new URL('/api/sessions/'+session+'/tasks?limit=50',baseURL).href)).status()})
        assert.equal(await six.getByRole('alert').count(),1,'the three-item background refresh cannot erase the group error')
        assert.deepEqual(await titles(six),saved)
      } catch(cause) { cause.observed={session,storedInitial:saved,chronology}; throw cause }
      const retried=page.waitForResponse(response=>matches(new URL(response.url())) && response.status()===200)
      const sixStart=Date.now()
      const retryEpoch=await clickEpochMs(six.getByRole('button',{name:'重试'}))
      const [observedRetry,elapsed]=await Promise.all([sampleGroup(retryEpoch,'已完成','6/6',6,0),(async()=>{
        await retried
        await six.locator('.exec-count').getByText('6/6',{exact:true}).waitFor({timeout:1000})
        return Date.now()-sixStart
      })()])
      sixSample=observedRetry
      sixMs=elapsed
      assert(sixMs<=1000)
    } finally {
      await page.unroute(matches,injected)
      await page.evaluate(()=>window.simoRestoreProjectionSocket())
    }
    const fourStart=Date.now()
    const fourEpoch=await clickEpochMs(four.locator('.exec-head'))
    const [fourSample,fourMs]=await Promise.all([sampleGroup(fourEpoch,'进行中','4/4',4,0),(async()=>{
      await four.locator('.exec-count').getByText('4/4',{exact:true}).waitFor({timeout:1000})
      return Date.now()-fourStart
    })()])
    assert(fourMs<=1000)
    assert.equal((await titles(six)).length,6)
    assert.equal((await titles(four)).length,4)
    assert.equal(await six.getByRole('alert').count(),0)
    assert.equal(hit,2)
    await snapshot('重试后六条可读、另一组展开为四条')
    await pane.getByRole('button',{name:'返回任务列表'}).click()
    return {session,sixMs,fourMs,requests:hit,failedResponse:500,restoredCounts:[6,4],chronology,
      deadlineSamples:{failed:failedSample,retried:sixSample,other:fourSample}}
  }})
  async function openGraph(label,n) {
    await select(label)
    const opened=await clickEpochMs(page.getByRole('button',{name:'任务图',exact:true}))
    const sample=await page.evaluate(({epoch,n,failed,downstream})=>window.simoDeadlineSample(epoch-performance.timeOrigin,1000,()=>{
      const dialog=document.querySelector('[role="dialog"][aria-label="任务图"]')
      const nodes=[...(dialog?.querySelectorAll('.task-graph-node')??[])]
      const edges=[...(dialog?.querySelectorAll('path.task-graph-edge[data-style="dashed"]')??[])]
      return {nodes:nodes.map(node=>({id:node.dataset.taskId,status:node.dataset.status})),
        dashed:edges.map(node=>({from:node.dataset.from,to:node.dataset.to}))}
    },state=>state.nodes.length===n&&(n!==8||(
      JSON.stringify(state.nodes.map(node=>node.status).sort())===JSON.stringify(['done','done','done','done','failed','pending','pending','running'])&&
      state.nodes.some(node=>node.id===downstream&&node.status==='pending')&&state.dashed.length===1&&
      state.dashed[0].from===failed&&state.dashed[0].to===downstream))),{epoch:opened,n,failed:f.graph[6],downstream:f.graph[7]})
    await graph.locator('.task-graph-node').nth(n-1).waitFor()
    assert.equal(await graph.locator('.task-graph-node').count(),n)
    return sample
  }
  const nodes=graph.locator('.task-graph-node')
  let smallGraph
  await check({id:'AC-CONV-009-13',scope:'partial',method,title:'八节点包含四种状态，失败节点连接未开始节点的虚线可定位到下游任务',run:async()=>{
    const deadlineSample=await openGraph('八节点',8)
    const states=await nodes.evaluateAll(ns=>ns.map(n=>n.dataset.status))
    assert.deepEqual([...states].sort(),['done','done','done','done','failed','pending','pending','running'])
    const edge=graph.locator('path.task-graph-edge[data-style="dashed"]')
    assert.equal(await edge.count(),1)
    assert.equal(await edge.getAttribute('data-from'),f.graph[6])
    assert.equal(await edge.getAttribute('data-to'),f.graph[7])
    assert.equal(await edge.getAttribute('stroke-dasharray'),'4 3')
    const next=graph.locator('[data-task-id="'+f.graph[7]+'"]')
    assert.equal(await next.getAttribute('data-status'),'pending')
    await snapshot('失败节点与未开始下游间的虚线')
    await next.click()
    await detail.locator('h2').waitFor()
    assert.equal(await detail.getAttribute('data-task-id'),f.graph[7])
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    smallGraph={states,failed:f.graph[6],downstream:f.graph[7],deadlineSample}
    return smallGraph
  }})
  await check({id:'AC-CONV-009-13',scope:'full',method,title:'八节点依赖正常，二十一节点图首层4+1可见、轴向滚动、无重叠且能返回',run:async()=>{
    assert(smallGraph,'八节点依赖结果尚未验证')
    await openGraph('二十一节点',21)
    const geometry=await graph.evaluate(el=>{
      const canvas=el.querySelector('.task-graph-canvas'),bounds=el.querySelector('.task-graph-body')
      const nodes=[...canvas.querySelectorAll('.task-graph-node')].map(n=>{const r=n.getBoundingClientRect();return {id:n.dataset.taskId,x:r.x,y:r.y,w:r.width,h:r.height}})
      const rect=el.getBoundingClientRect(), close=el.querySelector('[aria-label="关闭任务图"]').getBoundingClientRect()
      return {nodes,scale:canvas.getBoundingClientRect().width/canvas.offsetWidth,sw:bounds.scrollWidth,cw:bounds.clientWidth,
        sh:bounds.scrollHeight,ch:bounds.clientHeight,viewport:innerHeight,dialogTop:rect.top,dialogBottom:rect.bottom,
        closeTop:close.top,closeBottom:close.bottom,cssSpacing80:getComputedStyle(el).getPropertyValue('--space-80')}
    })
    const five=f.large.slice(0,5).map(id=>geometry.nodes.find(n=>n.id===id))
    assert.equal(new Set(five.slice(0,4).map(n=>n.y)).size,1)
    assert(five[4].y>five[0].y)
    assert.equal(new Set(five.slice(0,4).map(n=>n.x)).size,4)
    assert.equal(geometry.scale,1)
    assert(geometry.sh>geometry.ch || geometry.sw>geometry.cw)
    for (const [i,a] of geometry.nodes.entries()) for(const b of geometry.nodes.slice(i+1))
      assert(a.x+a.w<=b.x+1 || b.x+b.w<=a.x+1 || a.y+a.h<=b.y+1 || b.y+b.h<=a.y+1)
    await snapshot('二十一节点打开时的实际画面')
    if(geometry.closeTop<0 || geometry.closeBottom>geometry.viewport || five.some(n=>n.y<0 || n.y+n.h>geometry.viewport)) {
      throw Object.assign(new Error('打开21节点图时关闭按钮或首层任务在屏幕外，无法从首层浏览该图'),{
        observed:{...geometry,smallGraph,fixture:f.fixture}
      })
    }
    const body=graph.locator('.task-graph-body')
    await body.hover()
    await page.mouse.wheel(0,geometry.sh)
    await page.waitForFunction(()=>{const el=document.querySelector('.task-graph-body');return el && el.scrollTop+el.clientHeight>=el.scrollHeight-2})
    await snapshot('二十一节点画布滚动到末尾')
    await page.keyboard.press('Escape')
    await graph.waitFor({state:'hidden'})
    const previousViewport=page.viewportSize()
    let compact
    try {
      await page.setViewportSize({width:1280,height:600})
      await openGraph('二十一节点',21)
      compact=await graph.evaluate((el,ids)=>{
        const rect=el.getBoundingClientRect(),body=el.querySelector('.task-graph-body')
        const close=el.querySelector('[aria-label="关闭任务图"]').getBoundingClientRect()
        const box=body.getBoundingClientRect()
        const firstLayer=ids.map(id=>el.querySelector('[data-task-id="'+id+'"]').getBoundingClientRect())
        return {viewport:innerHeight,height:rect.height,top:rect.top,bottom:rect.bottom,
          closeTop:close.top,closeBottom:close.bottom,scrollHeight:body.scrollHeight,bodyHeight:body.clientHeight,
          firstLayerVisible:firstLayer.every(r=>r.top>=box.top && r.bottom<=box.bottom && r.left>=box.left && r.right<=box.right)}
      },f.large.slice(0,5))
      assert.equal(geometry.dialogBottom-geometry.dialogTop,620)
      assert.equal(compact.height,compact.viewport-80)
      assert(compact.top>=0 && compact.bottom<=compact.viewport && compact.closeTop>=0 && compact.closeBottom<=compact.viewport)
      assert(compact.firstLayerVisible && compact.scrollHeight>compact.bodyHeight)
      await snapshot('1280×600首层五节点与关闭按钮')
      await graph.getByRole('button',{name:'关闭任务图'}).click()
      await graph.waitFor({state:'hidden'})
    } finally {await page.setViewportSize(previousViewport)}
    return {smallGraph,scale:geometry.scale,firstLayer:five,scrollWidth:geometry.sw,scrollHeight:geometry.sh,
      desktop:{height:geometry.dialogBottom-geometry.dialogTop,top:geometry.dialogTop,bottom:geometry.dialogBottom,
        closeTop:geometry.closeTop,closeBottom:geometry.closeBottom,viewport:geometry.viewport},compact}
  }})
}
