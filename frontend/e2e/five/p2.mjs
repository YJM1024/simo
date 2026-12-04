import assert from 'node:assert/strict'

// UI actions create the subjects. Read-only HTTP responses independently check identity and ownership.
export async function run({page,baseURL,check,snapshot}) {
  async function read(endpoint,timeout) {
    const response = await page.request.get(baseURL + endpoint,{timeout})
    assert.equal(response.status(), 200, endpoint)
    return response.json()
  }
  const tasks = async s => (await read('/api/tasks?sessionId='+s)).tasks
  const messages = async (s,timeout) => (await read('/api/sessions/'+s+'/messages?scope=all',timeout)).messages
  async function children(s) {
    const data = await read('/api/sessions/tree')
    const pending = [...data.tree]
    const result=[]
    while (pending.length) {
      const item=pending.pop()
      if (item.parentId===s) result.push(item.id)
      pending.push(...item.children || [])
    }
    return result
  }
  async function child() {
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    const selected=page.locator('.session-row.is-active:not([data-session-id="main"])')
    await selected.waitFor()
    return selected.getAttribute('data-session-id')
  }
  async function send(text,timeout) {
    const box=page.getByRole('textbox',{name:'消息输入框'})
    await box.fill(text)
    const startedAt=Date.now()
    const [response]=await Promise.all([
      page.waitForResponse(r=>new URL(r.url()).pathname==='/api/chat' && r.request().method()==='POST',{timeout}),
      page.getByRole('button',{name:'发送',exact:true}).click({timeout}),
    ])
    const status=response.status()
    assert(status>=200 && status<300)
    return {startedAt,postMs:Date.now()-startedAt}
  }
  const checkCase=(id,title,scope,run)=>check({id:'AC-TASK-'+id,title,scope,run})
  let parent, subject, emptySession
  await checkCase('003-06','两个轻量请求各获回复，查询各自会话的方案、任务与孩子','full',async()=>{
    const seen=[]
    const s=await child()
    for (const text of ['请写一句欢迎词。','请按两步处理：1. 提取标题 2. 汇总标题。']) {
      const budgetMs=20000
      const {startedAt,postMs}=await send(text,budgetMs)
      const beforeIds=seen.map(entry=>entry.reply)
      const remaining=()=>Math.max(0,startedAt+budgetMs-Date.now())
      let local=[], reply
      while (remaining()>0) {
        local=await messages(s,Math.max(1,remaining()))
        reply=local.find(m=>m.role==='agent' && m.status==='done' && m.text.trim() && !beforeIds.includes(m.id))
        if (reply) break
        await new Promise(resolve=>setTimeout(resolve,Math.min(150,remaining())))
      }
      const terminalMs=Date.now()-startedAt
      assert(reply && terminalMs<=budgetMs,
        '没在20秒内等到新的终态回复；最后的会话消息状态：'+JSON.stringify(local.map(m=>[m.role,m.status,m.category])))
      await page.locator('.from-agent[data-message-id="'+reply.id+'"]').waitFor({timeout:Math.max(1,remaining())})
      const visibleMs=Date.now()-startedAt
      assert(visibleMs<=budgetMs,'页面未在同一个20秒窗口内显示回复')
      assert.equal(local.filter(m=>m.category==='confirmation' || m.taskPlan).length,0)
      assert.equal((await tasks(s)).length,0)
      assert.equal((await children(s)).length,0)
      assert.equal(await page.locator('.msg-plan-card').count(),0)
      seen.push({session:s,reply:reply.id,postMs,terminalMs,visibleMs})
    }
    await snapshot('无需方案的轻量请求')
    return seen
  })
  await checkCase('003-01','用户发送三步请求、检查方案后点击确认，出现原会话的一项任务','full',async()=>{
    parent=await child()
    const {postMs:elapsedMs}=await send('请按三步完成验收台账：1. 汇总输入凭证 2. 核对明细 3. 归纳核对结论。')
    assert(elapsedMs<5000, '聊天 HTTP 响应超过 5 秒')
    const plan=page.locator('.msg-plan-card[data-complexity="C2"][data-status="pending"]')
    await plan.waitFor()
    assert.equal((await tasks(parent)).length,0)
    assert.equal((await messages(parent)).filter(m=>m.category==='confirmation' && m.taskPlan).length,1)
    const confirmed=page.waitForResponse(r=>r.url().endsWith('/confirm') && r.request().method()==='POST')
    await snapshot('C2方案确认前')
    await plan.getByRole('button',{name:'确认执行'}).click()
    const result=await confirmed
    assert.equal(result.status(),200)
    const wire=await result.json()
    assert.equal(wire.tasks.length,1)
    subject=wire.tasks[0]
    assert.equal(subject.sessionId,parent)
    const listed=await tasks(parent)
    assert.equal(listed.length,1)
    assert(['queued','running'].includes(listed[0].status), '实际首轮列表状态 '+listed[0].status)
    assert.deepEqual(await children(parent),[])
    return {elapsedMs,parent,task:subject.id,state:listed[0].status}
  })
  async function terminal() {
    assert(subject?.id,'缺少经 UI 创建的原任务')
    await page.locator('.conversation-scroll .msg').filter({hasText:'任务结束'}).last().waitFor({timeout:30000})
    const m=await messages(parent)
    const t=(await read('/api/tasks/'+subject.id+'?sessionId='+parent)).task
    return {t,m}
  }
  await checkCase('003-02','开始消息关联真实任务，开始与任务卡并存','partial',async()=>{
    const {t,m}=await terminal()
    const start=m.filter(x=>x.taskId===t.id && x.role==='agent' && x.category==='progress' && x.text.includes('任务开始'))
    assert.equal(start.length,1)
    assert(start[0].text.includes(t.title))
    assert.equal(t.reportMessageId,start[0].id)
    assert(await page.locator('.msg-task-card,.msg-task-summary').count()>0)
    return {task:t.id,start:start[0].id}
  })
  await checkCase('003-03','普通任务的开始和结束回执各有一条，刷新后引用与回执一致','partial',async()=>{
    const {t,m}=await terminal()
    assert.equal(t.status,'done')
    const local=m.filter(x=>x.taskId===t.id)
    const start=local.filter(x=>x.category==='progress' && x.text.includes('任务开始'))
    const end=local.filter(x=>x.category==='progress' && x.text.includes('任务结束'))
    assert.equal(start.length,1)
    assert.equal(end.length,1)
    assert.equal(t.reportMessageId,start[0].id)
    assert.equal(t.endMessageId,end[0].id)
    assert.match(end[0].text,/结论/)
    await snapshot('终态消息')
    await page.getByRole('button',{name:'刷新会话'}).click()
    await page.locator('.conversation-scroll .msg[data-message-id="'+end[0].id+'"]').waitFor()
    const after=(await messages(parent)).filter(x=>x.taskId===t.id)
    assert.deepEqual(after.map(x=>x.id),local.map(x=>x.id))
    // Actual file content and its name in the receipt are checked by p2-file.
    return {task:t.id,startId:start[0].id,endId:end[0].id,count:after.length}
  })
  await checkCase('001-02','点击真实任务卡，核对只读详情的标题、状态、进度及尝试次数','full',async()=>{
    const {t}=await terminal()
    await page.locator('.insp-rail button[data-tab="tasks"]').click()
    const card=page.locator('button.task-card[data-task-id="'+t.id+'"]')
    await card.waitFor()
    await card.click()
    const detail=page.getByRole('dialog',{name:'任务详情'}).or(page.locator('[aria-label="任务详情"]')).first()
    await detail.waitFor()
    const text=await detail.innerText()
    for (const value of [t.title, '已完成', t.progress+'%', '尝试 '+t.attempt+' 次']) assert(text.includes(value), '任务详情缺少 '+value)
    assert.equal(await detail.locator('input,textarea,[contenteditable="true"]').count(),0)
    await snapshot('只读任务详情')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    return {task:t.id,progress:t.progress,attempt:t.attempt}
  })
  await checkCase('004-03','拒绝 C4 后原会话不产生任务、下级或交付物','partial',async()=>{
    const s=await child()
    await send('请跨部门并行完成交付：1. 核对业务 2. 整理预算 3. 调研市场 4. 审核文件 5. 拆解风险 6. 明确进度 7. 评估质量 8. 给出报告。')
    const plan=page.locator('.msg-plan-card[data-complexity="C4"][data-status="pending"]')
    await plan.waitFor()
    await plan.getByRole('button',{name:'拒绝'}).click()
    await page.locator('.msg-plan-card[data-complexity="C4"][data-status="rejected"]').waitFor()
    assert.deepEqual(await tasks(s),[])
    assert.deepEqual(await children(s),[])
    const files=await read('/api/sessions/'+s+'/files')
    assert.equal(files.files.length,0)
    await snapshot('C4拒绝')
    emptySession=s
    return {session:s,tasks:0,children:0,files:0}
  })
  async function selectSession(id) {
    await page.locator('.session-row[data-session-id="'+id+'"] .session-title').click()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
  }
  async function overview() {
    const pane=page.locator('aside.inspector')
    if ((await pane.getAttribute('data-tab'))!=='overview' || (await pane.getAttribute('data-collapsed'))==='true') {
      await pane.locator('button[data-tab="overview"]').click()
    }
    return pane
  }
  await checkCase('001-04','空会话的实际投影与空态页面一致，无任务行或进度条','full',async()=>{
    assert(emptySession)
    await selectSession(emptySession)
    const pane=await overview()
    const block=pane.locator('[data-block="tasks"]')
    await block.getByText('本会话还没有任务。',{exact:true}).waitFor()
    assert.equal(await block.locator('.exec-row').count(),0)
    assert.doesNotMatch(await block.innerText(),/0%|0 条任务/)
    const projection=await read('/api/sessions/'+emptySession+'/spec-projection?taskLimit=3')
    for (const key of ['running','pending','done']) {
      assert.deepEqual(projection.tasks[key].items,[])
      assert.equal(projection.tasks[key].total,0)
    }
    await snapshot('空会话真实投影')
    return {session:emptySession,rows:0}
  })
  await checkCase('001-05','首次投影 500，用户重试后第 2 次请求恢复真实任务投影','full',async()=>{
    assert(parent && subject)
    await selectSession(emptySession)
    const needle='/api/sessions/'+parent+'/spec-projection'
    const matcher=url=>url.pathname===needle && url.searchParams.get('taskLimit')==='3'
    const requests=[]
    const socketFrames=[]
    const watchSocket=socket=>{
      const uri=new URL(socket.url())
      if(uri.pathname!=='/api/ws' || uri.searchParams.get('sessionId')!==parent) return
      socket.on('framereceived',frame=>{
        try {
          const message=JSON.parse(String(frame.payload))
          if(message.type==='subscribed' && message.data?.sessionId===parent) socketFrames.push(Date.now())
        } catch { /* other actual events do not affect this assertion */ }
      })
    }
    page.on('websocket',watchSocket)
    let clicked=false
    await page.evaluate(()=>{
      window.simoTaskProjectionRetry=false
      window.addEventListener('click',event=>{
        const button=event.target.closest?.('aside.inspector button')
        if(button?.textContent?.trim()==='重试') window.simoTaskProjectionRetry=true
      },true)
    })
    await page.route(matcher,async route=>{
      clicked=await page.evaluate(()=>window.simoTaskProjectionRetry)
      requests.push({clicked,at:Date.now()})
      if (!clicked) return route.fulfill({status:500,contentType:'application/json',body:JSON.stringify({ok:false,error:{message:'投影读取失败'}})})
      return route.continue()
    })
    try {
      await selectSession(parent)
      const pane=await overview()
      const retry=pane.getByRole('button',{name:'重试',exact:true})
      await retry.waitFor()
      assert.equal(await pane.locator('button.exec-row[data-task-id]').count(),0)
      await snapshot('受控500后的重试入口')
      const retried=page.waitForResponse(response=>matcher(new URL(response.url())) &&
        (response.status()===200 || response.status()===304))
      await retry.click()
      const response=await retried
      const taskBlock=pane.locator('[data-block="tasks"]')
      await taskBlock.locator('button.exec-row[data-task-id="'+subject.id+'"]').waitFor()
      assert.match(await taskBlock.innerText(),/1 已完成/)
      const persisted=await tasks(parent)
      assert.equal(persisted.find(task=>task.id===subject.id)?.status,'done')
      await snapshot('手动重试恢复真实投影及所属任务')
      assert.equal(socketFrames.length,1,'the real session handshake completed')
      assert.deepEqual(requests.map(request=>request.clicked),[false,true])
      return {requests, session:parent, task:subject.id, socketFrames, failureStatus:500, retryStatus:response.status()}
    } catch(error) {
      error.observed={session:parent,task:subject.id,requests,socketFrames}
      throw error
    } finally {
      await page.unroute(matcher)
      page.off('websocket',watchSocket)
    }
  })
}
