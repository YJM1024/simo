import assert from 'node:assert/strict'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'

// A timeout callback can arrive slightly early. Neither clock may shorten the observation.
export async function observeMinute(page,wall=Date.now,steady=()=>performance.now()) {
  const start=wall(),tick=steady()
  let remaining=60000
  for (;;) {
    await page.waitForTimeout(remaining)
    const actualWaitMs=wall()-start
    const elapsed=steady()-tick
    assert(elapsed<65000 && actualWaitMs<65000,'C3 minute observation exceeded its 5s scheduling allowance')
    if(actualWaitMs>=60000 && elapsed>=60000) return actualWaitMs
    remaining=Math.min(65000-Math.floor(elapsed),60000-Math.min(actualWaitMs,Math.floor(elapsed)))
  }
}

// Run the public site using only user-facing controls, rendered text, and DOM item identities.
export async function run({page,baseURL,check,snapshot}) {
  const rail=page.locator('aside.inspector')
  const rows=page.locator('.session-row')
  const sourceWork='请按三步完成月报：1. 收集反馈 2. 比较各项数据 3. 汇总本月情况。'
  const childWork='请多轮迭代完成下月项目计划：1. 整理计划要求 2. 复核各项关键目标 3. 交付工作安排。'
  let parent, child, parentTask, childTask, childTitle
  async function read(endpoint) {
    const response=await page.request.get(baseURL+endpoint)
    assert.equal(response.status(),200,endpoint)
    return response.json()
  }
  const ownedTasks=async id=>(await read('/api/tasks?sessionId='+encodeURIComponent(id))).tasks
  async function send(text) {
    const box=page.getByRole('textbox',{name:'消息输入框'})
    await box.fill(text)
    await box.press('Enter')
    await page.locator('.conversation-scroll .from-user').filter({hasText:text}).waitFor()
  }
  async function select(id) {
    await page.locator('.session-row[data-session-id="'+id+'"] .session-title').click()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
  }
  async function tab(key) {
    if (await rail.getAttribute('data-tab')!==key || await rail.getAttribute('data-collapsed')==='true') {
      await rail.locator('button[data-tab="'+key+'"]').click()
    }
    await page.locator('aside.inspector[data-tab="'+key+'"]').waitFor()
  }
  const buttons=(name)=>page.getByRole('button',{name,exact:true})
  const testcase=(n,title,run,scope='partial')=>check({id:'AC-TASK-'+n,title,scope,run})
  await testcase('004-01','普通用户先完成 C2 工作，另一次 C3 在确认前不建子会话',async()=>{
    await select('main')
    await buttons('新建会话').first().click()
    const active=rows.and(page.locator('.is-active:not([data-session-id="main"])'))
    await active.waitFor()
    parent=await active.getAttribute('data-session-id')
    await send(sourceWork)
    const c2=page.locator('.msg-plan-card[data-status="pending"][data-complexity="C2"]')
    await c2.waitFor()
    await c2.getByRole('button',{name:'确认执行'}).click()
    await page.locator('.conversation-scroll .msg').filter({hasText:'任务结束'}).waitFor({timeout:30000})
    const tasksTab=rail.locator('button[data-tab="tasks"]')
    let tasksTabFocused=false
    for(let attempt=0;attempt<240;attempt++){
      if(await tasksTab.evaluate(node=>document.activeElement===node)){tasksTabFocused=true;break}
      await page.keyboard.press('Tab')
    }
    assert.equal(tasksTabFocused,true,'keyboard navigation must reach the owning session Tasks tab')
    await page.keyboard.press('Enter')
    await page.locator('aside.inspector[data-tab="tasks"]').waitFor()
    const parentRow=rail.locator('button.task-card').filter({hasText:'已完成'})
    await parentRow.waitFor()
    parentTask=await parentRow.getAttribute('data-task-id')
    assert(parentTask)
    await send(childWork)
    const c3=page.locator('.msg-plan-card[data-status="pending"][data-complexity="C3"]')
    await c3.waitFor()
    assert.match(await c3.innerText(),/1 个子会话/)
    await snapshot('上级自有工作与C3待审')
    const c3PlanId=await c3.getAttribute('data-plan-id')
    assert(c3PlanId)
    await c3.getByRole('button',{name:'确认执行'}).click()
    await page.locator('.msg-plan-card[data-plan-id="'+c3PlanId+'"][data-status="confirmed"]').waitFor()
    await tab('overview')
    await rail.getByRole('button',{name:'含 1 个子会话'}).waitFor()
    return {parent,parentTask,c3BeforeConfirmation:'pending',c3AfterConfirmation:'confirmed',c3PlanId}
  })
  await testcase('004-02','C3真实等待一分钟仍未自动执行，用户确认后才创建子会话',async()=>{
    await select('main')
    await buttons('新建会话').first().click()
    const active=rows.and(page.locator('.is-active:not([data-session-id="main"])'))
    await active.waitFor()
    const session=await active.getAttribute('data-session-id')
    await page.locator('aside.inspector[data-session="'+session+'"]').waitFor()
    await send(childWork+' 首次确认必须由用户操作')
    const c3=page.locator('.conversation-scroll .msg-plan-card[data-status="pending"][data-complexity="C3"]')
    await c3.waitFor()
    const planId=await c3.getAttribute('data-plan-id')
    const inspect=()=>{
      const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
      try { return {
        plan:archive.prepare('SELECT status,attempt FROM task_plans WHERE id=?').get(planId),
        parentTasks:archive.prepare('SELECT COUNT(*) count FROM tasks WHERE session_id=?').get(session).count,
        children:archive.prepare('SELECT id FROM sessions WHERE parent_id=?').all(session),
      } } finally { archive.close() }
    }
    const assertEmpty=async()=>{
      const state=inspect()
      assert.equal(state.plan.status,'pending')
      assert.equal(state.plan.attempt,0)
      assert.equal(state.parentTasks,0)
      assert.equal(state.children.length,0)
      const files=await page.request.get(baseURL+'/api/sessions/'+encodeURIComponent(session)+'/files')
      assert.equal(files.status(),200)
      assert.equal((await files.json()).total,0)
    }
    await assertEmpty()
    await tab('overview')
    const before=await rows.evaluateAll(nodes=>nodes.map(n=>n.getAttribute('data-session-id')))
    const actualWaitMs=await observeMinute(page)
    assert(actualWaitMs>=60000)
    await assertEmpty()
    assert.equal(await c3.getByRole('button',{name:'确认执行'}).count(),1)
    assert.equal(await c3.getByRole('button',{name:'拒绝'}).count(),1)
    assert.deepEqual(await rows.evaluateAll(nodes=>nodes.map(n=>n.getAttribute('data-session-id'))),before)
    assert.equal(await rail.locator('.insp-children-toggle').count(),0)
    await snapshot('C3待确认一分钟')
    await c3.getByRole('button',{name:'确认执行'}).click()
    await page.locator('.conversation-scroll .msg-plan-card[data-plan-id="'+planId+'"][data-status="confirmed"]').waitFor()
    const confirmedState=inspect()
    const children=confirmedState.children
    assert.equal(children.length,1)
    assert.equal(confirmedState.parentTasks,0)
    const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    const childTasks=archive.prepare('SELECT COUNT(*) count FROM tasks WHERE session_id=?').get(children[0].id).count
    archive.close()
    assert.equal(childTasks,1)
    await snapshot('确认后出现直接子会话')
    return {actualWaitMs,session,planId,children:children.map(row=>row.id)}
  },'full')
  await testcase('005-02','父级只显示自身任务，从含一个子会话的入口跳转到不同任务',async()=>{
    await select(parent)
    await tab('tasks')
    assert.deepEqual(await rail.locator('button.task-card').evaluateAll(nodes=>nodes.map(n=>n.dataset.taskId)),[parentTask])
    await tab('overview')
    await rail.getByRole('button',{name:'含 1 个子会话'}).click()
    const active=rows.and(page.locator('.is-active'))
    await page.waitForFunction(id=>document.querySelector('.session-row.is-active')?.getAttribute('data-session-id')!==id,parent)
    child=await active.getAttribute('data-session-id')
    assert(child && child!==parent)
    await page.locator('aside.inspector[data-session="'+child+'"]').waitFor()
    await tab('tasks')
    const row=rail.locator('button.task-card').filter({hasText:'已完成'})
    await row.waitFor({timeout:30000})
    childTask=await row.getAttribute('data-task-id')
    childTitle=await row.locator('.task-card-title').innerText()
    assert(childTask && childTask!==parentTask)
    assert.equal(await rail.locator('button.task-card').count(),1)
    const parentTasks=await ownedTasks(parent)
    assert.deepEqual(parentTasks.map(task=>task.id),[parentTask])
    const projection=await read('/api/sessions/'+parent+'/spec-projection')
    const groups=Object.values(projection.tasks)
    const projected=groups.flatMap(group=>group.items.map(item=>item.id))
    assert.deepEqual(projected,[parentTask])
    assert.equal(groups.reduce((total,group)=>total+group.total,0),1)
    await snapshot('子会话只有自身任务')
    return {parent,parentTask,child,childTask}
  },'full')
  await testcase('005-01','实际任务卡、来源标签与进度汇报归属工作子会话',async()=>{
    assert(childTask)
    const {task}=await read('/api/tasks/'+encodeURIComponent(childTask)+'?sessionId='+encodeURIComponent(child))
    assert.equal(task.id,childTask)
    assert.equal(task.sessionId,child)
    const msg=page.locator('.conversation-scroll .msg[data-session-id="'+child+'"][data-task-id="'+childTask+'"]').filter({hasText:'任务结束'})
    await msg.waitFor({timeout:30000})
    await rail.locator('button.task-card[data-task-id="'+childTask+'"]').click()
    const detail=page.locator('[aria-label="任务详情"]')
    await detail.waitFor()
    assert.match(await detail.innerText(),/来源子会话/)
    await snapshot('子会话任务详情及来源')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    return {child,task:task.id,taskSession:task.sessionId}
  },'full')
  await testcase('005-03','回到上级时列表不显示子任务 ID、标题或子任务进度汇报',async()=>{
    assert(childTask && parentTask)
    await select(parent)
    await tab('tasks')
    await rail.locator('button.task-card[data-task-id="'+parentTask+'"]').waitFor()
    assert.equal(await rail.locator('button.task-card[data-task-id="'+childTask+'"]').count(),0)
    assert.equal(await rail.locator('button.task-card').filter({hasText:'下月项目计划'}).count(),0)
    assert.equal(await page.locator('.conversation-scroll .msg[data-task-id="'+childTask+'"]').count(),0)
    for (const endpoint of ['/api/sessions/'+parent+'/files','/api/tasks?sessionId='+parent]) {
      const response=await page.request.get(baseURL+endpoint)
      assert.equal(response.status(),200)
      const raw=await response.text()
      assert.ok(!raw.includes(childTask),'Child task ID leaked at '+endpoint)
      assert.ok(!raw.includes(childTitle),'Child task title leaked at '+endpoint)
    }
    await snapshot('回到上级时的任务隔离')
    return {parent,child,protectedTask:childTask}
  },'full')

  let highest
  await testcase('004-01','通过五次浏览器对话触发 C0–C4，确认后核对每级实际任务和子会话归属',async()=>{
    const examples=[
      ['C0','请写一句欢迎词。',0,0],
      ['C1','请按两步处理：1. 提取标题 2. 汇总标题。',0,0],
      ['C2',sourceWork,1,0],
      ['C3',childWork,0,1],
      ['C4','请跨部门并行完成交付：1. 核对业务 2. 整理预算 3. 调研市场 4. 审核文件 5. 拆解风险 6. 明确进度 7. 评估质量 8. 给出报告。',0,3],
    ]
    const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    const classification=archive.prepare(`SELECT json_extract(payload,'$.complexity') AS tier FROM events
      WHERE type='complexity_classified' AND json_extract(payload,'$.session_id')=? ORDER BY id`)
    const childIDs=archive.prepare('SELECT id FROM sessions WHERE parent_id=? ORDER BY id')
    const observed=[]
    try {
      for (const [level,prompt,own,wanted] of examples) {
        await select('main')
        await buttons('新建会话').first().click()
        const active=rows.and(page.locator('.is-active:not([data-session-id="main"])'))
        await active.waitFor()
        const session=await active.getAttribute('data-session-id')
        await send(prompt)
        if (level==='C0' || level==='C1') {
          await page.locator('.conversation-scroll article.from-agent[data-session-id="'+session+'"] .msg-text').filter({hasText:/\S/}).first().waitFor()
        } else {
          const plan=page.locator('.msg-plan-card[data-complexity="'+level+'"][data-status="pending"]')
          await plan.waitFor()
          assert.deepEqual(await ownedTasks(session),[])
          assert.deepEqual(childIDs.all(session),[])
          await plan.getByRole('button',{name:'确认执行'}).click()
          await page.locator('.msg-plan-card[data-complexity="'+level+'"][data-status="confirmed"]').waitFor()
          await snapshot(level+'实际对话确认后的方案与归属')
        }
        const recorded=classification.all(session).map(row=>row.tier)
        const tasks=await ownedTasks(session)
        assert.equal(tasks.length,own)
        const branches=childIDs.all(session).map(row=>row.id)
        if (level==='C4') assert([3,4].includes(branches.length))
        else assert.equal(branches.length,wanted)
        const branchTasks=await Promise.all(branches.map(ownedTasks))
        assert(branchTasks.every(result=>result.length===1))
        const result={level,recorded,session,ownTasks:tasks.map(item=>item.id),children:branches,branchTasks:branchTasks.flat().map(item=>item.id)}
        observed.push(result)
        if (level==='C4') highest=result
      }
    } finally { archive.close() }
    const mismatch=observed.filter(result=>result.recorded.length!==1 || result.recorded[0]!==result.level)
    if (mismatch.length) throw Object.assign(new Error('Actual chat did not record the expected classification for '+mismatch.map(result=>result.level).join(', ')),{observed})
    return observed
  },'full')

  await testcase('004-04','C4 真实确认只写一行分级记录和一行确认审计',async()=>{
    assert(highest?.session)
    const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    let events
    try {
      events=archive.prepare(`SELECT type, json_extract(payload,'$.plan_id') AS plan FROM events
        WHERE type IN ('complexity_classified','task_confirmed') AND json_extract(payload,'$.session_id')=? ORDER BY id`).all(highest.session)
    } finally { archive.close() }
    assert.deepEqual(events.map(event=>event.type),['complexity_classified','task_confirmed'])
    assert(events[0].plan)
    assert.equal(events[0].plan,events[1].plan)
    await snapshot('C4确认方案与持久化审计对应')
    return {session:highest.session,events}
  },'full')

  await check({id:'TC-P2-E3',scope:'full',title:'375px键盘确认真实任务并核对同ID与跨会话拒绝',run:async()=>{
    await select('main')
    await buttons('新建会话').first().click()
    const active=rows.and(page.locator('.is-active:not([data-session-id="main"])'))
    await active.waitFor()
    const session=await active.getAttribute('data-session-id')
    assert(session)
    await page.locator('aside.inspector[data-session="'+session+'"]').waitFor()
    await page.setViewportSize({width:375,height:812})
    try {
    await send(sourceWork)
    const plan=page.locator('.msg-plan-card[data-status="pending"][data-complexity="C2"]').last()
    await plan.waitFor()
    const planId=await plan.getAttribute('data-plan-id')
    assert(planId)
    assert.deepEqual(await ownedTasks(session),[],'the C2 task must not exist before keyboard confirmation')
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false)

    const confirm=plan.getByRole('button',{name:'确认执行',exact:true})
    let confirmFocused=false
    for(let attempt=0;attempt<160;attempt++){
      if(await confirm.evaluate(node=>document.activeElement===node)){confirmFocused=true;break}
      await page.keyboard.press('Tab')
    }
    assert.equal(confirmFocused,true,'Tab must reach the pending plan confirmation control')
    await page.keyboard.press('Enter')
    await page.locator('.msg-plan-card[data-plan-id="'+planId+'"][data-status="confirmed"]').waitFor()
    await page.locator('.conversation-scroll .msg[data-session-id="'+session+'"]').filter({hasText:'任务结束'}).waitFor({timeout:30000})
    const visibleTasks=await ownedTasks(session)
    assert.equal(visibleTasks.length,1,'the confirmed plan must produce one task in its owning session')
    const taskId=visibleTasks[0].id
    assert(taskId)
    const progress=page.locator('.conversation-scroll .msg.msg-progress[data-session-id="'+session+'"][data-task-id="'+taskId+'"]').last()
    await progress.waitFor()
    const open=progress.locator('.msg-progress-link > button')
    await open.waitFor()
    const scoped=await read('/api/sessions/'+encodeURIComponent(session)+'/tasks/'+encodeURIComponent(taskId))
    assert.equal(scoped.task.id,taskId)
    assert.equal(scoped.task.sessionId,session)
    assert.equal(scoped.task.status,'done')

    let openFocused=false
    for(let attempt=0;attempt<160;attempt++){
      if(await open.evaluate(node=>document.activeElement===node)){openFocused=true;break}
      await page.keyboard.press('Tab')
    }
    assert.equal(openFocused,true,'keyboard navigation must reach the visible same-task progress link')
    await page.keyboard.press('Enter')
    const detail=page.locator('[aria-label="任务详情"]')
    await detail.waitFor()
    assert.match(await detail.innerText(),/月报/)
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false,'the task detail must not create horizontal overflow at 375px')
    const foreign=await page.request.get(baseURL+'/api/sessions/main/tasks/'+encodeURIComponent(taskId))
    assert.equal(foreign.status(),404,'another session must not read the task detail')
    const sameAgain=await read('/api/sessions/'+encodeURIComponent(session)+'/tasks/'+encodeURIComponent(taskId))
    assert.equal(sameAgain.task.id,taskId)
    assert.equal(sameAgain.task.status,'done')
    await snapshot('P2-E3窄屏键盘确认任务并回读详情')
    await page.keyboard.press('Escape')
    await detail.waitFor({state:'hidden'})
    assert.equal(await open.evaluate(node=>document.activeElement===node),true,'closing detail must restore focus to the progress link')
    return {session,planId,taskId,status:sameAgain.task.status,foreignStatus:foreign.status(),keyboard:true}
    } finally {
      await page.setViewportSize({width:1600,height:1000})
    }
  }})

  await testcase('004-02','30分钟提醒与12小时概览只标记，等待方案仍可由用户拒绝',async()=>{
    await page.clock.install({time:new Date()})
    await page.reload({waitUntil:'load'})
    await select('main')
    await buttons('新建会话').first().click()
    const active=rows.and(page.locator('.is-active:not([data-session-id="main"])'))
    await active.waitFor()
    const session=await active.getAttribute('data-session-id')
    await page.locator('aside.inspector[data-session="'+session+'"]').waitFor()
    await send(childWork+' 等待超时只提示')
    const card=page.locator('.conversation-scroll .msg-plan-card[data-complexity="C3"][data-status="pending"]')
    await card.waitFor()
    const planId=await card.getAttribute('data-plan-id')
    const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    const stored=()=>archive.prepare('SELECT status,attempt,created_at FROM task_plans WHERE id=?').get(planId)
    const verifyNoExecution=async()=>{
      const plan=stored()
      assert.equal(plan.status,'pending')
      assert.equal(plan.attempt,0)
      assert.equal((await ownedTasks(session)).length,0)
      assert.equal(archive.prepare('SELECT COUNT(*) count FROM sessions WHERE parent_id=?').get(session).count,0)
      const files=await read('/api/sessions/'+encodeURIComponent(session)+'/files')
      assert.equal(files.total,0)
      return plan
    }
    try {
      const plan=await verifyNoExecution()
      await page.clock.setSystemTime(new Date(plan.created_at))
      await page.clock.fastForward(30*60*1000+1000)
      await card.getByRole('status').filter({hasText:/已等待 30 分钟未确认/}).waitFor()
      assert.equal(await card.getByRole('button',{name:'确认执行'}).count(),1)
      assert.equal(await verifyNoExecution().then(result=>result.status),'pending')
      await snapshot('30分钟真实产品时间门槛只显示提示')
      await page.clock.fastForward(11*60*60*1000+30*60*1000+1000)
      await card.getByRole('status').filter({hasText:/待确认超时（超过 12 小时）/}).waitFor()
      await tab('overview')
      await rail.locator('.insp-spec-status').getByText('待确认超时',{exact:true}).waitFor()
      await verifyNoExecution()
      await snapshot('12小时概览只标记且方案仍待用户决策')
      assert.equal(await rail.locator('button[data-tab="tasks"]').getAttribute('aria-disabled'),'true')
      await card.getByRole('button',{name:'拒绝'}).click()
      await page.locator('.conversation-scroll .msg-plan-card[data-plan-id="'+planId+'"][data-status="rejected"]').waitFor()
      const result=stored()
      assert.equal(result.status,'rejected')
      assert.equal(result.attempt,0)
      assert.equal((await ownedTasks(session)).length,0)
      assert.equal(archive.prepare('SELECT COUNT(*) count FROM sessions WHERE parent_id=?').get(session).count,0)
      assert.equal((await read('/api/sessions/'+encodeURIComponent(session)+'/files')).total,0)
      await snapshot('12小时后手动拒绝仍不创建执行对象')
      return {session,planId,createdAt:plan.created_at,status:result.status,attempt:result.attempt}
    } finally { archive.close() }
  },'full')
}
