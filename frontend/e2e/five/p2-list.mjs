import assert from 'node:assert/strict'

// All observations are taken from visible controls and DOM item identities.
export async function run({page,context,baseURL,check,snapshot}) {
  const pane=page.locator('aside.inspector')
  const rows=page.locator('.session-row')
  const cardRows=pane.locator('button.task-card')
  const input=page.getByRole('textbox',{name:'消息输入框'})
  const overviewTasks=pane.locator('[data-block="tasks"]')
  let first, second, task, title, slowObservation
  const transport=[]
  const now=()=>Date.now()
  page.on('request',request=>{
    const url=new URL(request.url())
    if (request.method()==='GET' && url.pathname.startsWith('/api/')) transport.push({url,request,start:now()})
  })
  page.on('response',response=>{
    const item=transport.find(item=>item.request===response.request())
    if(item) {item.status=response.status();item.end=now()}
  })
  const observedStates=new Map()
  const test=(id,title,run,scope='partial')=>check({id:'AC-TASK-'+id,title,scope,run})
  async function select(id) {
    await rows.and(page.locator('[data-session-id="'+id+'"]')).locator('.session-title').click()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
  }
  async function tab(name) {
    if (await pane.getAttribute('data-tab')!==name || await pane.getAttribute('data-collapsed')==='true') {
      await pane.locator('button[data-tab="'+name+'"]').click()
    }
    await page.locator('aside.inspector[data-tab="'+name+'"][data-collapsed="false"]').waitFor()
  }
  async function newWork() {
    await select('main')
    const seen=await rows.evaluateAll(nodes=>nodes.map(n=>n.dataset.sessionId))
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    await page.waitForFunction(known=>{
      const id=document.querySelector('.session-row.is-active')?.dataset.sessionId
      return id && !known.includes(id) && document.querySelector('aside.inspector')?.dataset.session===id
    },seen)
    return rows.and(page.locator('.is-active')).getAttribute('data-session-id')
  }
  const messages=id=>page.locator('.conversation-scroll article.msg[data-session-id="'+id+'"]')
  async function send(id,text) {
    await input.fill(text)
    await page.getByRole('button',{name:'发送',exact:true}).click({timeout:30000})
    await messages(id).and(page.locator('.from-user')).filter({hasText:text}).waitFor()
  }
  async function observeCard(row) {
    const state=row.locator('.task-status')
    const key=await state.getAttribute('data-status')
    const label=await state.innerText()
    observedStates.set(key,label)
    return {key,label}
  }
  await test('001-04','新会话先完成普通对话，打开概览看到空态和零行任务',async()=>{
    first=await newWork()
    await send(first,'你好。请用一句话问候。')
    await messages(first).and(page.locator('.from-agent')).locator('.msg-text').filter({hasText:/./}).last().waitFor()
    await tab('overview')
    await overviewTasks.getByText('本会话还没有任务。',{exact:true}).waitFor()
    assert.equal(await overviewTasks.locator('.exec-row').count(),0)
    assert.doesNotMatch(await overviewTasks.innerText(),/0%|0 条任务/)
    await snapshot('本会话空任务组')
    return {session:first,taskRows:0,visibleMessage:'本会话还没有任务。'}
  })
  await test('001-01','确认三步方案，通过右栏找到本会话任务的标题、状态和同步的任务卡',async()=>{
    assert(first)
    await send(first,'请按三步完成夏季库存清单：1. 收集记录 2. 核对原始数量 3. 汇总库存结果。')
    const plan=page.locator('.msg-plan-card[data-complexity="C2"][data-status="pending"]')
    await plan.getByRole('button',{name:'确认执行'}).click()
    await tab('tasks')
    const row=cardRows.first()
    await row.waitFor()
    task=await row.getAttribute('data-task-id')
    title=await row.locator('.task-card-title').innerText()
    assert(task && title.includes('库存'))
    const initial=await observeCard(row)
    assert.equal(await cardRows.count(),1)
    await page.locator('.conversation-scroll .msg-task-card[data-task-id="'+task+'"]').waitFor()
    await snapshot('从方案创建的本会话任务')
    return {session:first,task,title,visibleRows:1,initial}
  })
  await test('001-02','从任务卡打开详情，核对卡片与详情的身份、标题、状态、进度及尝试次数',async()=>{
    assert(task)
    const row=cardRows.and(page.locator('[data-task-id="'+task+'"]'))
    await row.locator('.task-status[data-status="done"]').waitFor({timeout:30000})
    const state=await observeCard(row)
    const progress=await row.locator('[data-task-progress]').innerText()
    assert.equal(progress,'100%')
    const attempt=(await row.locator('.task-card-attempt').innerText()).match(/尝试\s*(\d+)/)?.[1]
    assert(attempt)
    await row.click()
    const detail=page.getByRole('dialog',{name:'任务详情'})
    await detail.locator('.task-detail-meta').waitFor()
    assert.equal(await detail.getAttribute('data-task-id'),task)
    assert.equal(await detail.locator('.task-detail-title').innerText(),title)
    assert.equal(await detail.locator('.task-detail-title-row .task-status').innerText(),state.label)
    const meta=await detail.locator('.task-detail-meta').innerText()
    assert(meta.includes('进度 '+progress) && meta.includes('尝试 '+attempt+' 次'),meta)
    assert.equal(await detail.locator('input,textarea,[contenteditable="true"]').count(),0)
    await snapshot('真实任务卡与只读详情字段')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    return {task,title,state,progress,attempt,meta}
  })
  await test('001-03','检查真实任务从刚创建到完成的状态文案以及任务卡终态',async()=>{
    assert(task)
    const row=cardRows.and(page.locator('[data-task-id="'+task+'"]'))
    await row.locator('.task-status[data-status="done"]').waitFor()
    const final=await observeCard(row)
    assert.equal(final.label,'已完成')
    assert([...observedStates.values()].every(label=>label.trim()))
    await snapshot('任务状态及对应可见文案')
    return {task,states:Object.fromEntries(observedStates),requiredByContract:8}
  })
  await test('001-06','切换到独立会话时，只显示本会话信息，原任务不会出现在新列表或详情',async()=>{
    assert(task)
    second=await newWork()
    await send(second,'你好，请回答收到。')
    await messages(second).and(page.locator('.from-agent')).locator('.msg-text').filter({hasText:/./}).last().waitFor()
    await tab('tasks')
    await pane.getByText('本会话还没有任务',{exact:false}).first().waitFor()
    assert.equal(await cardRows.count(),0)
    assert.equal(await pane.getByText(title,{exact:true}).count(),0)
    assert.equal(await page.getByRole('dialog',{name:'任务详情'}).count(),0)
    await snapshot('切换会话后的空列表')
    const foreignDetail='/api/sessions/'+second+'/tasks/'+task
    const headers={Accept:'application/vnd.simo.task-detail+json, application/json;q=0.5'}
    const checked=[]
    for(const route of ['/api/tasks/'+task+'?sessionId='+second,foreignDetail]) {
      const response=await page.request.get(baseURL+route,{headers})
      assert.equal(response.status(),404)
      const result=await response.json()
      assert.equal(result.error.message,'任务不存在')
      assert.equal(result.error.code,'task_not_found')
      checked.push({route,status:response.status(),error:result.error})
    }
    await select(first)
    await tab('tasks')
    const original=cardRows.and(page.locator('[data-task-id="'+task+'"]'))
    await original.waitFor()
    const url=address=>address.pathname==='/api/sessions/'+first+'/tasks/'+task
    async function missing(route) {
      const backend=await route.fetch({url:baseURL+foreignDetail,headers:{...route.request().headers(),...headers}})
      assert.equal(backend.status(),404)
      await route.fulfill({response:backend})
    }
    await page.route(url,missing)
    try {
      await original.click()
      const dialog=page.getByRole('dialog',{name:'任务详情'})
      await dialog.getByText('任务不存在',{exact:true}).waitFor()
      assert.equal(await dialog.getByText(title,{exact:true}).count(),0)
      await snapshot('打开已不可读的任务只显示真实404反馈')
      await dialog.getByRole('button',{name:'关闭任务详情'}).click()
    } finally { await page.unroute(url,missing) }
    return {first,second,task,cardsInSecond:0,checked}
  },'full')
  await test('001-05','真实浏览器断网，错误态不残留旧任务，点重试后恢复本会话原来的计数',async()=>{
    assert(second && task)
    await select(second)
    await tab('overview')
    await overviewTasks.getByText('本会话还没有任务。',{exact:true}).waitFor()
    try {
      await context.setOffline(true)
      await select(first)
      const retry=pane.getByRole('button',{name:'重试',exact:true}).first()
      await retry.waitFor()
      assert.equal(await overviewTasks.locator('.exec-row').count(),0)
      await snapshot('断网后显示任务组重试')
      await context.setOffline(false)
      await retry.click()
      await overviewTasks.locator('.insp-task-counts').filter({hasText:'1 已完成'}).waitFor()
      await tab('tasks')
      await cardRows.and(page.locator('[data-task-id="'+task+'"]')).waitFor()
      assert.equal(await cardRows.locator('.task-card-title').innerText(),title)
      await snapshot('重试后的同会话同一任务')
      return {session:first,task,retryClicks:1,restoredTitle:title}
    } finally { await context.setOffline(false) }
  })
  await test('002-04','浏览器网络延迟两秒期间只显示加载提示，返回后再显示同一会话的任务',async()=>{
    assert(first && second && task)
    await select(second)
    await tab('overview')
    await overviewTasks.getByText('本会话还没有任务。',{exact:true}).waitFor()
    // A warm projection remains visible during a conditional refresh. A fresh page
    // has never loaded the first session, so the check observes the initial load.
    await page.reload({waitUntil:'domcontentloaded'})
    await select(second)
    await tab('overview')
    await overviewTasks.getByText('本会话还没有任务。',{exact:true}).waitFor()
    const cdp=await context.newCDPSession(page)
    const network=latency=>cdp.send('Network.emulateNetworkConditions',{offline:false,latency,downloadThroughput:-1,uploadThroughput:-1})
    await cdp.send('Network.enable')
    try {
      await network(2200)
      const start=Date.now()
      const beganAt=transport.length
      await select(first)
      await pane.getByText('右栏加载中…',{exact:true}).waitFor()
      assert.doesNotMatch(await pane.innerText(),/\d+%/)
      const observedAt=Date.now()
      const interim=await snapshot('真实慢网期间没有任务百分比')
      await overviewTasks.locator('.insp-task-counts').filter({hasText:'1 已完成'}).waitFor({timeout:20000})
      assert(Date.now()-start>=2000)
      assert.equal(await pane.getByText('右栏加载中…',{exact:true}).count(),0)
      await snapshot('慢网返回后恢复任务计数')
      slowObservation={start,beganAt,observedAt,interim}
      return {task,latencyMs:2200,elapsedMs:Date.now()-start,interim}
    } finally { await network(0); await cdp.detach() }
  })
  await check({id:'AC-TASK-002-04',scope:'full',method:'网站正常操作，并对照该页面真实响应',
    title:'慢网实际任务列表读取延迟两秒，渲染加载时请求仍在途，响应后呈现刚才的任务',run:async()=>{
      assert(slowObservation)
      const {observedAt,beganAt}=slowObservation
      const list=transport.slice(beganAt).find(record=>record.url.pathname==='/api/sessions/'+first+'/tasks' ||
        record.url.pathname==='/api/tasks' && record.url.searchParams.get('sessionId')===first)
      assert(list,'实际页面没有发出这个会话的任务列表读取')
      assert.equal(list.status,200)
      assert(list.start<=observedAt && list.end>observedAt && list.end-list.start>=2000)
      await snapshot('同一次在途的真实任务列表响应已渲染')
      return {session:first,task,list:list.url.pathname,status:list.status,started:list.start,visibleLoadingAt:observedAt,
        headersAt:list.end,delayMs:list.end-list.start,loadingShot:slowObservation.interim}
    }})
}
