import assert from 'node:assert/strict'
import {clickEpochMs, installDeadlineSampler} from './deadline-sample.mjs'

export async function run({page,baseURL,check,snapshot}) {
  const inspector=page.locator('aside.inspector')
  const tasks=inspector.locator('[data-block="tasks"]')
  const list=inspector.locator('#task-list')
  const tabs=inspector.locator('.insp-rail')
  const input=page.getByRole('textbox',{name:'消息输入框'})
  const taskRows=list.locator('.task-card')
  const grouped=inspector.getByRole('region',{name:'按执行状态分组'})
  let session, ids
  async function confirmStockTask(number) {
    const startedAt=Date.now()
    const text='请按这三步完成第'+number+'份库存记录：1. 整理库存数字 2. 对比本期差异 3. 汇总结果。'
    await input.fill(text)
    await page.getByRole('button',{name:'发送',exact:true}).click()
    const plan=page.locator('.msg-plan-card[data-complexity="C2"][data-status="pending"]')
    const id=await plan.getAttribute('data-plan-id')
    assert.ok(id)
    const confirmPath='/api/sessions/'+session+'/task-plans/'+id+'/confirm'
    const confirmation=page.waitForResponse(response=>new URL(response.url()).pathname===confirmPath &&
      response.request().method()==='POST')
    await plan.getByRole('button',{name:'确认执行'}).click()
    const response=await confirmation
    assert.equal(response.status(),200)
    const data=await response.json()
    const [task]=data.tasks
    assert.equal(data.tasks.length,1)
    assert(task.id)
    await page.locator('.msg-plan-card[data-plan-id="'+id+'"][data-status="confirmed"]').waitFor()
    const receipt=page.locator('article.msg[data-session-id="'+session+'"][data-task-id="'+task.id+'"]')
      .filter({hasText:'任务结束'})
    await receipt.waitFor({timeout:30000})
    assert.equal(await receipt.count(),1)
    const persisted=await page.request.get(baseURL+'/api/tasks/'+task.id+'?sessionId='+session)
    assert.equal(persisted.status(),200)
    const current=(await persisted.json()).task
    assert.equal(current.id,task.id)
    assert.equal(current.sessionId,session)
    assert.equal(current.status,'done')
    const receiptId=await receipt.getAttribute('data-message-id')
    assert(receiptId)
    assert.equal(current.endMessageId,receiptId)
    await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden'})
    return {number,taskId:task.id,receiptId,elapsedMs:Date.now()-startedAt}
  }
  let projection
  page.on('response', async response => {
    const url=new URL(response.url())
    if(!session || url.pathname !== '/api/sessions/'+session+'/spec-projection' || Number(url.searchParams.get('taskLimit')) < 3 || response.status()!==200) return
    const data=await response.json().catch(()=>null)
    if(data?.tasks) projection=data
  })
  await check({id:'AC-CONV-009-11',scope:'full',method:'网页点击、DOM 实测坐标及焦点，与页面自然加载的公开投影响应核对目标 ID',title:'从概览两条与还有9个进入11个实际完成任务，首个隐藏任务对齐滚动口',run:async()=>{
    const created=page.waitForResponse(response=>new URL(response.url()).pathname==='/api/sessions' &&
      response.request().method()==='POST' && response.status()===201)
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    session=(await (await created).json()).session.id
    await page.locator('.session-row.is-active[data-session-id="'+session+'"]').waitFor()
    const setup=[]
    for(let number=1;number<=11;number++){
      try { setup.push(await confirmStockTask(number)) }
      catch(error) { error.observed={session,number,completedSetup:setup}; throw error }
    }
    assert.equal(new Set(setup.map(entry=>entry.taskId)).size,11)
    await tasks.getByRole('button',{name:'还有 9 个'}).waitFor({timeout:20000})
    await tasks.locator('.insp-task-counts').filter({hasText:'11 已完成'}).waitFor({timeout:30000})
    const projected=[...projection.tasks.running.items,...projection.tasks.pending.items,...projection.tasks.done.items]
    const visible=await tasks.locator('.exec-row').evaluateAll(els=>els.map(el=>el.dataset.taskId))
    assert.equal(visible.length,2)
    await snapshot('概览十一项只显示两项')
    await page.evaluate(installDeadlineSampler)
    const epoch=await clickEpochMs(tasks.getByRole('button',{name:'还有 9 个'}))
    const timedGeometry=page.evaluate(({epoch,id})=>{
      const read=()=>{
        const panel=document.querySelector('#insp-panel'),focus=document.activeElement
        return {target:focus?.dataset.taskId,offset:panel&&focus?focus.getBoundingClientRect().top-panel.getBoundingClientRect().top:null,
          tab:document.querySelector('aside.inspector')?.dataset.tab,filter:panel?.querySelector('.task-panel')?.dataset.filter,
          highlighted:document.querySelectorAll('#task-list .task-card.is-jump-target').length}
      }
      return window.simoDeadlineSample(epoch-performance.timeOrigin,500,read,
        s=>s.target===id && s.tab==='tasks' && s.offset>=0 && s.offset<=8 && s.highlighted===1)
    },{epoch,id:projected[2].id}).then(value=>({value}),error=>({error}))
    const focused = list.locator('.task-card:focus')
    await focused.waitFor()
    const target=await focused.getAttribute('data-task-id')
    assert.equal(target,projected[2].id)
    assert.ok(!visible.includes(target))
    const y=()=>focused.evaluate(node=>node.getBoundingClientRect().top-document.getElementById('insp-panel').getBoundingClientRect().top)
    const geometry = () => page.evaluate(() => {
      const scroller = document.getElementById('insp-panel')
      const filter = scroller.querySelector('.task-filter')
      const rows = [...scroller.querySelectorAll('#task-list .task-card')]
      const focus = document.activeElement
      const top = scroller.getBoundingClientRect().top
      const focusedTop = focus.getBoundingClientRect().top
      return {focusId:focus.dataset.taskId,focusedTop,scrollportTop:top,filterBottom:filter.getBoundingClientRect().bottom,
        offsetFromPort:focusedTop-top,offsetFromFilter:focusedTop-filter.getBoundingClientRect().bottom,
        scrollTop:scroller.scrollTop,maxScrollTop:scroller.scrollHeight-scroller.clientHeight,
        scrollHeight:scroller.scrollHeight,clientHeight:scroller.clientHeight,
        rows:rows.map(r=>({id:r.dataset.taskId,top:r.getBoundingClientRect().top,height:r.getBoundingClientRect().height}))}
    })
    try {
      await page.waitForFunction(()=>{const n=document.querySelector('#task-list .task-card:focus');if(!n)return false;const d=n.getBoundingClientRect().top-document.getElementById('insp-panel').getBoundingClientRect().top;return d>=0 && d<=8})
    } catch (err) {
      err.observed={session,visible,target,expected:projected[2].id,...await geometry()}
      throw err
    }
    const first=await y()
    const sampledGeometry=await timedGeometry
    if(sampledGeometry.error)throw sampledGeometry.error
    const focusAt500=sampledGeometry.value
    const settled=focusAt500.state.offset
    assert(settled>=0 && settled<=8)
    assert(Math.abs(settled-first)<=1)
    ids=await taskRows.evaluateAll(els=>els.map(el=>el.dataset.taskId))
    assert.equal(new Set(ids).size,11)
    await snapshot('任务标签首个隐藏项获得焦点')
    return {session,setup,overview:visible,taskIds:ids,target,first,settled,focusAt500}
  }})
  await check({id:'AC-CONV-008-05',scope:'partial',title:'11个真实任务分组先3/11，浏览器断网补取不丢行，联网原组重试到11/11',run:async()=>{
    assert(session)
    await taskRows.first().waitFor()
    await page.waitForFunction(()=>document.querySelectorAll('#task-list .task-card .task-status[data-status="done"]').length===11)
    await inspector.getByRole('button',{name:'按执行状态分组'}).click()
    const done=grouped.locator('.exec-group').filter({has:page.locator('.exec-name',{hasText:'已完成'})})
    await done.locator('.exec-count').filter({hasText:'3/11'}).waitFor()
    const prior=await done.locator('.exec-title').allTextContents()
    assert.equal(prior.length,3)
    await page.context().setOffline(true)
    try {
      await done.locator('.exec-head').click()
      await done.getByRole('alert').waitFor()
      assert.deepEqual(await done.locator('.exec-title').allTextContents(),prior)
      assert.equal(await done.locator('.exec-count').innerText(),'3/11')
      await snapshot('分组离线保留三条')
    } finally {await page.context().setOffline(false)}
    await done.getByRole('button',{name:'重试'}).click()
    await done.locator('.exec-count').filter({hasText:'11/11'}).waitFor()
    assert.equal(await done.locator('.exec-title').count(),11)
    assert.equal(await done.getByRole('alert').count(),0)
    await snapshot('恢复网络在原组补齐十一项')
    return {session,pageSize:3,total:11,failure:'浏览器离线'}
  }})
  await check({id:'AC-CONV-008-02',scope:'full',method:'网页点击并核对 DOM 焦点与同一页面加载的公开投影 messageId',title:'三态分组的任务行定位到相关会话消息，仅允许读取',run:async()=>{
    assert.equal(await grouped.locator('.exec-group').count(),3)
    assert.equal(await grouped.getByRole('button',{name:/^提交$|^重试$|^取消$/}).count(),0)
    const done=grouped.locator('.exec-group').filter({has:page.locator('.exec-name',{hasText:'已完成'})})
    const entry=done.locator('.task-row').last()
    const expected=projection.tasks.done.items.at(-1)
    await page.evaluate(installDeadlineSampler)
    const epoch=await clickEpochMs(entry)
    const focusTiming=await page.evaluate(({epoch,expected})=>{
      const read=()=>{
        const nodes=[...document.querySelectorAll('.conversation-scroll [data-timeline-message]:focus')]
        return {focused:nodes.map(node=>node.dataset.timelineMessage),
          inViewport:nodes.some(node=>{const rect=node.getBoundingClientRect(),scroller=node.closest('.conversation-scroll').getBoundingClientRect();return rect.bottom>scroller.top&&rect.top<scroller.bottom})}
      }
      return window.simoDeadlineSample(epoch-performance.timeOrigin,500,read,s=>s.focused.length===1&&s.focused[0]===expected&&s.inViewport)
    },{epoch,expected:expected.messageId})
    const selected=focusTiming.state.focused[0]
    await snapshot('从执行状态组定位实际消息')
    return {session,selected,focusTiming,title:await entry.locator('.exec-title').innerText()}
  }})
  await check({id:'AC-CONV-009-12',scope:'partial',title:'四枚任务筛选在真实列表切换，符合状态的11行与两种零结果都可读',run:async()=>{
    await inspector.getByRole('button',{name:'返回任务列表'}).click()
    for(const [label,count] of [['全部',11],['进行中',0],['失败',0],['已完成',11]]) {
      const chip=inspector.getByRole('group',{name:'任务筛选'}).getByRole('button',{name:new RegExp(label)})
      await chip.click()
      assert.equal(await chip.getAttribute('aria-pressed'),'true')
      if(count) await taskRows.nth(count-1).waitFor()
      else await inspector.getByText('没有符合条件的任务',{exact:true}).waitFor()
      assert.equal(await taskRows.count(),count)
    }
    assert.equal(await tabs.locator('button[aria-current="page"]').getAttribute('data-tab'),'tasks')
    await snapshot('完成筛选十一行')
    return {session,counts:[11,0,0,11]}
  }})
  // The additional page endpoint was introduced after the third frozen release.
  if (process.env.SIMO_TEST_GROUP_PAGING !== '1') return
  await check({id:'AC-CONV-008-05',scope:'partial',title:'51项独立真实任务可按页浏览，保持会话和消息归属',run:async()=>{
    assert(session)
    await tabs.locator('button[data-tab="overview"]').click()
    for(let i=12;i<=51;i++) await confirmStockTask(i)
    await tasks.getByText('51 已完成',{exact:false}).waitFor({timeout:30000})
    await tabs.locator('button[data-tab="tasks"]').click()
    await inspector.getByRole('button',{name:'按执行状态分组'}).click()
    const group=grouped.locator('.exec-group').filter({has:page.locator('.exec-name',{hasText:'已完成'})})
    await group.locator('.exec-count').filter({hasText:'3/51'}).waitFor()
    await group.locator('.exec-head').click()
    await group.locator('.exec-count').filter({hasText:'50/51'}).waitFor()
    assert.equal(await group.locator('.task-row').count(),50)
    const response=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/sessions/'+session+'/spec-projection/tasks/done' && r.status()===200)
    const [next]=await Promise.all([response,group.getByRole('button',{name:'下一页',exact:true}).click()])
    const wire=await next.json()
    assert.equal(wire.items.length,1)
    assert.equal(wire.nextAfter,'')
    await group.locator('.exec-count').getByText('1/51',{exact:true}).waitFor()
    assert.equal(await group.locator('.task-row').count(),1)
    assert.equal(await group.locator('.exec-title').last().innerText(),wire.items[0].title)
    await group.locator('.task-row').last().click()
    const source=await page.locator('.conversation-scroll [data-timeline-message]:focus').getAttribute('data-timeline-message')
    assert.equal(source,wire.items[0].messageId)
    await snapshot('超过五十项的分组与末项原文')
    return {session,pages:[50,1],last:wire.items[0].id,message:source}
  }})

}
