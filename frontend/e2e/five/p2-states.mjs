import assert from 'node:assert/strict'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { setTimeout as wait } from 'node:timers/promises'

const states=['pending','blocked','queued','running','done','failed','cancelled','interrupted']

export async function run({page,baseURL,check,snapshot}) {
  const pane=page.locator('aside.inspector')
  const rows=page.locator('.session-row')
  const contents=page.getByRole('textbox',{name:'消息输入框'})
  const tasks=pane.locator('button.task-card')
  const localHome=process.env.SIMO_HOME
  assert.match(path.basename(localHome),/^simo-five-p2-states-/,'Run this suite inside a fresh isolated home')
  const archive=new DatabaseSync(path.join(localHome,'simo.db'))
  archive.exec('PRAGMA busy_timeout=5000')
  const insert=archive.prepare(`INSERT INTO tasks(id,session_id,title,kind,status,payload,progress,created_at,updated_at)
    VALUES(?,?,?,'conv',?,'{}',?,?,?)`)
  async function read(endpoint) {
    const response=await page.request.get(baseURL+endpoint)
    assert.equal(response.status(),200,endpoint)
    return response.json()
  }
  async function seed(label,fixtures) {
    await rows.filter({has:page.getByText('主会话',{exact:true})}).locator('.session-title').click()
    const previous=await rows.evaluateAll(items=>items.map(row=>row.dataset.sessionId))
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    await page.waitForFunction(existing=>!existing.includes(document.querySelector('.session-row.is-active')?.dataset.sessionId),previous)
    const current=rows.and(page.locator('.is-active'))
    const session=await current.getAttribute('data-session-id')
    await contents.fill('验收事务 '+label+'，请回复已收到。')
    await page.getByRole('button',{name:'发送',exact:true}).click()
    await page.locator('.conversation-scroll .msg.from-agent[data-session-id="'+session+'"]').waitFor()
    const now=Date.now()
    const entries=fixtures.map(([state,progress],index)=>{
      const title=label+'-'+(index+1)
      const id=session+'-qa-'+(index+1)
      insert.run(id,session,title,state,progress,now+index,now+index)
      return {title,id,state,progress}
    })
    await page.reload()
    await rows.and(page.locator('[data-session-id="'+session+'"]')).locator('.session-title').click()
    await page.locator('aside.inspector[data-session="'+session+'"]').waitFor()
    return {session,entries}
  }
  const stateCounts=async (session,...wanted)=>Object.fromEntries(await Promise.all(wanted.map(async state=>{
    const response=await read('/api/tasks?sessionId='+session+'&status='+state)
    const values=response.tasks
    assert(values.every(task=>task.status===state))
    return [state,values]
  })))

  try {
    await check({id:'AC-TASK-002-01',title:'三种真实持久化状态的任务进度由相同公开接口与页面回读',scope:'full',run:async()=>{
      const {session,entries}=await seed('三种任务进度',[['done',100],['running',40],['queued',0]])
      const lists=await stateCounts(session,'done','running','queued')
      await pane.locator('button[data-tab="tasks"]').click()
      for(const expected of entries) {
        assert.equal(lists[expected.state].length,1)
        const [task]=lists[expected.state]
        assert.equal(task.id,expected.id)
        assert.equal(task.progress,expected.progress)
        assert(Number.isInteger(task.progress) && task.progress>=0 && task.progress<=100)
        await tasks.and(pane.locator('[data-task-id="'+task.id+'"]').filter({has:page.locator('[data-task-progress="'+task.progress+'"]')})).waitFor()
      }
      await snapshot('真实任务列表完成进行排队三态百分比')
      return {session,entries}
    }})
    await check({id:'AC-TASK-002-02',title:'真实会话概览分别对上 2 个进行中、1 个排队、3 个已完成',scope:'full',run:async()=>{
      const {session}=await seed('状态计数',[['running',15],['running',21],['queued',0],['done',100],['done',100],['done',100]])
      const lists=await stateCounts(session,'done','running','queued')
      for(const [state,length] of [['done',3],['running',2],['queued',1]]) assert.equal(lists[state].length,length)
      if(await pane.getAttribute('data-tab')!=='overview') await pane.locator('button[data-tab="overview"]').click()
      const expected='2 进行中 / 1 未开始 / 3 已完成 / 0 失败'
      await pane.getByText(expected,{exact:true}).waitFor()
      await snapshot('同一会话的任务数量和三个真实接口一致')
      return {session,running:lists.running.length,queued:lists.queued.length,done:lists.done.length,observed:expected}
    }})
    await check({id:'AC-TASK-001-03',title:'八种真实持久化任务状态与任务卡的一对一文案',scope:'full',run:async()=>{
      const {session,entries}=await seed('八种任务状态',states.map(state=>[state,state==='done'?100:0]))
      const response=await read('/api/tasks?sessionId='+session)
      assert.deepEqual(response.tasks.map(task=>task.status).sort(),[...states].sort())
      await pane.locator('button[data-tab="tasks"]').click()
      const labels=[]
      for(const expected of entries) {
        const card=tasks.and(pane.locator('[data-task-id="'+expected.id+'"]'))
        await card.getByText(expected.title,{exact:true}).waitFor()
        const semantic=card.locator('.task-status')
        assert.equal(await semantic.getAttribute('data-status'),expected.state)
        labels.push((await semantic.innerText()).trim())
      }
      assert(labels.every(Boolean))
      assert.equal(new Set(labels).size,8)
      assert.equal(await tasks.count(),8)
      await snapshot('八种任务状态均显示独立文案')
      return {session,labels:Object.fromEntries(states.map((state,index)=>[state,labels[index]]))}
    }})
    await check({id:'AC-TASK-002-03',title:'普通执行器把真实任务从 10% 推进到 40%，浏览器不刷新而准确显示',scope:'full',run:async()=>{
      const created=await page.request.post(baseURL+'/api/sessions',{data:{title:'进度延迟验收',parentId:'main',draft:false}})
      assert.equal(created.status(),201)
      const session=(await created.json()).session.id
      await page.reload()
      await rows.and(page.locator('[data-session-id="'+session+'"]')).locator('.session-title').click()
      const inspector=page.locator('aside.inspector[data-session="'+session+'"]')
      await inspector.waitFor()
      const scheduled=await page.request.post(baseURL+'/api/sessions/'+session+'/tasks',{data:{tasks:[{
        title:'二十二步复核进度',steps:Array.from({length:22},(_,index)=>'核对编号 '+(index+1)),
      }]}})
      assert.equal(scheduled.status(),201)
      const {tasks:createdTasks}=await scheduled.json()
      assert.equal(createdTasks.length,1)
      const id=createdTasks[0].id
      const target='/api/tasks/'+id+'?sessionId='+session
      const card=inspector.locator('button.task-card[data-task-id="'+id+'"]')
      const overviewCard=inspector.locator('button.exec-row[data-task-id="'+id+'"]')
      // The first accepted write and the user's fresh projection are distinct. In that interval
      // the tasks button can still show the preceding empty view.
      await card.or(overviewCard).waitFor()
      if(await inspector.getAttribute('data-tab')!=='tasks') {
        await inspector.locator('button[data-tab="tasks"]:not([aria-disabled="true"])').click()
      }
      await inspector.and(page.locator('[data-tab="tasks"]')).waitFor()
      await card.waitFor()
      await inspector.evaluate((element,id)=>{
        const times={}
        const sample=()=>{
          const value=element.querySelector(`button.task-card[data-task-id="${id}"] [data-task-progress]`)?.getAttribute('data-task-progress')
          if(value && !Object.hasOwn(times,value)) times[value]=Date.now()
        }
        sample()
        new MutationObserver(sample).observe(element,{childList:true,attributes:true,subtree:true})
        window.qaTaskProgressSamples=times
      },id)
      let api40At
      const deadline=Date.now()+14000
      while(!api40At && Date.now()<deadline){
        const {task}=await read(target)
        if(task.status==='running' && task.progress===40) api40At=Date.now()
        else await wait(100)
      }
      assert(api40At,'没有从正式任务接口读到正在运行的 40%')
      const progressEvents=archive.prepare(`SELECT id,at,json_extract(payload,'$.progress') AS progress FROM events
        WHERE type='task.progress' AND json_extract(payload,'$.taskId')=? ORDER BY id`).all(id)
      const ten=progressEvents.find(event=>event.progress===10)
      const forty=progressEvents.find(event=>event.progress===40)
      assert(ten && forty && ten.id<forty.id,'持久执行事件中必须依次出现实际 10% 和 40%')
      await page.waitForFunction(()=>Boolean(window.qaTaskProgressSamples?.['40']),null,{timeout:5000})
      const inChrome=await page.evaluate(()=>window.qaTaskProgressSamples)
      const lagMs=Math.max(0,inChrome['40']-api40At)
      assert(lagMs<=5000)
      await card.locator('[data-task-progress="40"]').waitFor()
      await snapshot('真实任务的无刷新四成进度')
      return {session,id,apiProgress:40,api40At,progressEvents:[ten,forty],chromeSamples:inChrome,lagMs}
    }})
  } finally { archive.close() }
}
