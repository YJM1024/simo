import assert from 'node:assert/strict'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { propose } from './model-fixture.mjs'

export async function run({page,baseURL,check,snapshot}) {
  const home=process.env.SIMO_HOME
  assert(home,'Use isolated.mjs with a fresh test home')
  const database=new DatabaseSync(path.join(home,'simo.db'),{readOnly:true})
  const countMessages=database.prepare('SELECT COUNT(*) AS n FROM messages WHERE task_id=?')
  const countArtifacts=database.prepare('SELECT COUNT(*) AS n FROM task_artifacts WHERE task_id=?')
  const row=database.prepare('SELECT status,updated_at FROM tasks WHERE id=?')
  const dbSteps=database.prepare('SELECT status FROM task_steps WHERE task_id=?')
  const capture=id=>({messages:countMessages.get(id).n,artifacts:countArtifacts.get(id).n})
  const source='网页与本次隔离实例的只读数据库'
  let task,session,firstDB,lastDB,begin,end,firstView,lastView
  try {
    await check({id:'AC-TASK-006-01',scope:'full',title:'取消运行任务后在五秒内核对页面、实际响应和数据库步骤',run:async()=>{
      const created=await propose(page,'请按三步处理取消窗口验收：1. 整理下周排期 2. 比较登记项目 3. 汇总本轮结果。')
      session=created.id
      await created.plan.getByRole('button',{name:'确认执行'}).click()
      const pane=page.locator('aside.inspector[data-session="'+session+'"]')
      await pane.locator('button[data-tab="tasks"]').click()
      const started=page.locator('.conversation-scroll .msg-progress[data-session-id="'+session+'"]').filter({hasText:'任务开始'}).first()
      await started.waitFor({timeout:30000})
      task=await started.getAttribute('data-task-id')
      assert(task)
      const card=pane.locator('button.task-card[data-task-id="'+task+'"]')
      await card.locator('.task-status[data-status="running"]').waitFor({timeout:3000})
      const cancel=pane.locator('#task-list').getByRole('button',{name:/取消任务/})
      const observed=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname.endsWith('/tasks/'+task+'/cancel'))
      await cancel.click()
      const cancelResponse=await observed
      assert.equal(cancelResponse.status(),200)
      assert.equal((await cancelResponse.json()).task.status,'cancelled')
      const finished=await page.request.get(baseURL+'/api/tasks/'+task+'?sessionId='+session)
      assert.equal(finished.status(),200)
      assert.equal((await finished.json()).task.status,'cancelled')
      const elapsedMs=Date.now()-cancelResponse.request().timing().startTime
      assert(elapsedMs>=0&&elapsedMs<=5000)
      const steps=dbSteps.all(task)
      assert(!steps.some(step=>step.status==='running'))
      await card.locator('.task-status[data-status="cancelled"]').waitFor({timeout:5000})
      const endMsg=page.locator('.conversation-scroll .msg[data-task-id="'+task+'"]').filter({hasText:'任务结束'})
      await endMsg.waitFor()
      assert.match(await endMsg.innerText(),/取消/)
      assert.equal(await cancel.count(),0)
      await snapshot('取消后同一任务与结束消息')
      return {session,task,elapsedMs,steps:steps.map(step=>step.status),ended:await endMsg.innerText()}
    }})
    await check({id:'AC-TASK-006-03',scope:'partial',title:'真实等候30秒，重载前后同一取消任务的消息、结束回执和公开交付物无增量',run:async()=>{
      assert(task)
      async function visible() {
        const pane=page.locator('aside.inspector[data-session="'+session+'"]')
        if(await pane.getAttribute('data-tab')!=='tasks') await pane.locator('button[data-tab="tasks"]').click()
        const card=pane.locator('button.task-card[data-task-id="'+task+'"]')
        await card.click()
        const detail=page.getByRole('dialog',{name:'任务详情'})
        await detail.locator('.task-detail-meta').waitFor()
        assert.equal(await detail.getAttribute('data-task-id'),task)
        const files=await detail.locator('.task-files li').allInnerTexts()
        await detail.getByRole('button',{name:'关闭任务详情'}).click()
        const rendered=page.locator('.conversation-scroll .msg[data-task-id="'+task+'"]')
        const ids=await rendered.evaluateAll(nodes=>nodes.map(n=>n.dataset.messageId))
        assert(ids.every(Boolean))
        assert.equal(await rendered.filter({hasText:'任务结束'}).count(),1)
        return {ids,files}
      }
      firstView=await visible()
      begin=Date.now()
      firstDB=capture(task)
      await snapshot('三十秒观察窗口开始')
      await new Promise(resolve=>setTimeout(resolve,30000))
      lastDB=capture(task)
      end=Date.now()
      await page.reload({waitUntil:'domcontentloaded'})
      await page.locator('.session-row[data-session-id="'+session+'"] .session-title').click()
      lastView=await visible()
      assert.deepEqual(lastView,firstView)
      assert(end-begin>=30000)
      await snapshot('三十秒后重新打开任务仍为相同结果')
      return {session,task,windowMs:end-begin,before:firstView,after:lastView}
    }})
    await check({id:'AC-TASK-006-03',scope:'full',method:source,title:'同次30秒窗口前后只读统计持久化消息和任务产物，增量均为零',run:async()=>{
      assert(firstView && lastView)
      assert.equal(row.get(task).status,'cancelled')
      assert(firstDB.messages>0)
      assert.deepEqual(lastDB,firstDB)
      assert(end-begin>=30000)
      await snapshot('取消任务再次读回且持久化计数稳定')
      return {task,begin,end,windowMs:end-begin,before:firstDB,after:lastDB,tables:['messages','task_artifacts']}
    }})
    await check({id:'AC-TASK-006-02',scope:'full',method:'页面与同实例正式接口及只读数据库',
      title:'对已取消的同一任务再次取消，正式接口成功且真实终态与毫秒更新时间均保持',run:async()=>{
      assert(task)
      const url=baseURL+'/api/tasks/'+task
      const read=async()=>{
        const response=await page.request.get(url+'?sessionId='+encodeURIComponent(session))
        assert.equal(response.status(),200)
        return (await response.json()).task
      }
      const before=await read()
      const beforeRow=row.get(task)
      const response=await page.request.post(url+'/cancel')
      assert.equal(response.status(),200)
      const after=await read()
      assert.equal(before.status,'cancelled')
      assert.equal(after.status,before.status)
      assert.equal(after.updatedAt,before.updatedAt)
      assert.equal(row.get(task).updated_at,beforeRow.updated_at)
      assert(!dbSteps.all(task).some(s=>s.status==='running'))
      await snapshot('再次取消同一任务保持已取消')
      return {session,task,before:{status:before.status,updatedAt:before.updatedAt},after:{status:after.status,updatedAt:after.updatedAt},code:response.status()}
    }})
  } finally {database.close()}
}
