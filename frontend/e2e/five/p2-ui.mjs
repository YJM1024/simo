import assert from 'node:assert/strict'

// Run the public site using only user-facing controls, rendered text, and DOM item identities.
export async function run({page,check,snapshot}) {
  const rail=page.locator('aside.inspector')
  const rows=page.locator('.session-row')
  const sourceWork='请按三步完成月报：1. 收集反馈 2. 比较各项数据 3. 汇总本月情况。'
  const childWork='请多轮迭代完成下月项目计划：1. 整理计划要求 2. 复核各项关键目标 3. 交付工作安排。'
  let parent, child, parentTask, childTask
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
  const testcase=(n,title,run)=>check({id:'AC-TASK-'+n,title,scope:'partial',run})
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
    await tab('tasks')
    const parentRow=rail.locator('button.task-card').filter({hasText:'已完成'})
    await parentRow.waitFor()
    parentTask=await parentRow.getAttribute('data-task-id')
    assert(parentTask)
    await send(childWork)
    const c3=page.locator('.msg-plan-card[data-status="pending"][data-complexity="C3"]')
    await c3.waitFor()
    assert.match(await c3.innerText(),/1 个子会话/)
    await snapshot('上级自有工作与C3待审')
    return {parent,parentTask,c3:'pending'}
  })
  await testcase('004-02','C3 待确认一分钟，确认前后对比上级子会话入口',async()=>{
    assert(parentTask)
    const c3=page.locator('.msg-plan-card[data-status="pending"][data-complexity="C3"]')
    await tab('overview')
    const before=await rows.evaluateAll(nodes=>nodes.map(n=>n.getAttribute('data-session-id')))
    const start=Date.now()
    await new Promise(resolve=>setTimeout(resolve,60000))
    await c3.waitFor()
    assert.equal(await c3.getByRole('button',{name:'确认执行'}).count(),1)
    assert.equal(await c3.getByRole('button',{name:'拒绝'}).count(),1)
    assert.deepEqual(await rows.evaluateAll(nodes=>nodes.map(n=>n.getAttribute('data-session-id'))),before)
    assert.equal(await rail.locator('.insp-children-toggle').count(),0)
    await snapshot('C3待确认一分钟')
    await c3.getByRole('button',{name:'确认执行'}).click()
    const entry=rail.getByRole('button',{name:'含 1 个子会话'})
    await entry.waitFor({timeout:15000})
    await snapshot('确认后出现直接子会话')
    return {elapsedMs:Date.now()-start,before:0,after:1}
  })
  await testcase('005-02','父级只显示自身任务，从含一个子会话的入口跳转到不同任务',async()=>{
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
    assert(childTask && childTask!==parentTask)
    assert.equal(await rail.locator('button.task-card').count(),1)
    await snapshot('子会话只有自身任务')
    return {parent,parentTask,child,childTask}
  })
  await testcase('005-01','实际任务卡、来源标签与进度汇报归属工作子会话',async()=>{
    assert(childTask)
    const msg=page.locator('.conversation-scroll .msg[data-session-id="'+child+'"][data-task-id="'+childTask+'"]').filter({hasText:'任务结束'})
    await msg.waitFor()
    await rail.locator('button.task-card[data-task-id="'+childTask+'"]').click()
    const detail=page.locator('[aria-label="任务详情"]')
    await detail.waitFor()
    assert.match(await detail.innerText(),/来源子会话/)
    await snapshot('子会话任务详情及来源')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
  })
  await testcase('005-03','回到上级时列表不显示子任务 ID、标题或子任务进度汇报',async()=>{
    assert(childTask && parentTask)
    await select(parent)
    await tab('tasks')
    await rail.locator('button.task-card[data-task-id="'+parentTask+'"]').waitFor()
    assert.equal(await rail.locator('button.task-card[data-task-id="'+childTask+'"]').count(),0)
    assert.equal(await rail.locator('button.task-card').filter({hasText:'下月项目计划'}).count(),0)
    assert.equal(await page.locator('.conversation-scroll .msg[data-task-id="'+childTask+'"]').count(),0)
    await snapshot('回到上级时的任务隔离')
  })
}
