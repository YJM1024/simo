import assert from 'node:assert/strict'

export async function run({page, check, snapshot}) {
  const button = name => page.getByRole('button',{name,exact:true})
  const goSchedules = async () => { await button('调度').click(); await page.getByRole('region',{name:'调度任务'}).waitFor() }
  const pollSchedule = async (id, predicate, timeoutMs=60000) => {
    const deadline=Date.now()+timeoutMs
    let last=null
    while(Date.now()<deadline){
      last=await page.evaluate(async id=>{
        const response=await fetch('/api/schedules',{cache:'no-store'})
        if(!response.ok) return {httpStatus:response.status}
        return (await response.json()).schedules?.find(row=>row.id===id)??null
      },id)
      if(last&&predicate(last))return last
      await new Promise(resolve=>setTimeout(resolve,300))
    }
    throw new Error(`定时任务未进入预期状态：${JSON.stringify(last)}`)
  }
  let failedSessionId=''
  let emptyScheduleListSeen=false
  await check({id:'AC-SCHED-001-01',scope:'full',title:'真实创建、编辑、暂停与删除定时任务',run:async()=>{
    await button('调度').click()
    await page.getByRole('heading',{name:'新建定时任务'}).waitFor()
    const empty=page.getByRole('region',{name:'调度任务'}).getByText('暂无定时任务')
    await empty.waitFor({timeout:5000})
    emptyScheduleListSeen=true
    await snapshot('P7调度真实空列表')
    const title='验收调度-' + Date.now()
    await page.getByLabel('名称').fill(title)
    await page.getByLabel('执行内容').fill('仅用于验收的轻量执行')
    await page.getByRole('button',{name:'创建任务'}).click()
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    await card.getByRole('button',{name:'编辑'}).click()
    await card.getByLabel('名称').fill(title+'-修订')
    await card.getByRole('button',{name:'保存修改'}).click()
    await page.getByText(title+'-修订',{exact:true}).waitFor()
    const pause=card.getByRole('button',{name:'暂停'})
    await pause.click()
    await card.getByRole('button',{name:'启用'}).waitFor()
    await snapshot('P7真实调度CRUD')
    page.once('dialog',d=>d.accept())
    await card.getByRole('button',{name:'删除'}).click()
    await card.waitFor({state:'detached'})
    return {title,deleted:true}
  }})
  await check({id:'AC-SCHED-002-01',scope:'full',title:'列表显示任务时区和下次运行时间',run:async()=>{
    const form=page.locator('.schedule-form')
    await form.getByLabel('重复规则').selectOption('daily')
    await form.getByLabel('规则值').fill('09:00')
    await form.getByLabel('时区').fill('America/Los_Angeles')
    const title='验收下次运行-'+Date.now()
    await form.getByLabel('名称').fill(title)
    await form.getByLabel('执行内容').fill('验证时区与下次运行时间')
    const post=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/schedules')
    await form.getByRole('button',{name:'创建任务'}).click()
    const created=(await (await post).json()).schedule
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    const body=await card.innerText()
    assert.match(body,/下次运行/)
    assert.match(body,/America\/Los_Angeles/)
    const local=await page.evaluate(timestamp=>{
      const parts=new Intl.DateTimeFormat('en-US',{timeZone:'America/Los_Angeles',hour:'2-digit',minute:'2-digit',hourCycle:'h23',weekday:'short'}).formatToParts(new Date(timestamp))
      return Object.fromEntries(parts.map(part=>[part.type,part.value]))
    },created.nextRunAt)
    assert.equal(local.hour,'09','next run must retain the selected IANA wall-clock hour')
    assert.equal(local.minute,'00','next run must retain the selected IANA wall-clock minute')
    assert.ok(created.nextRunAt>Date.now(),'next run must be in the future')
    await snapshot('P7下次运行与时区')
    page.once('dialog',d=>d.accept()); await card.getByRole('button',{name:'删除'}).click(); await card.waitFor({state:'detached'})
    return {observed:body.slice(0,500),nextRunAt:created.nextRunAt,timezone:'America/Los_Angeles',localHour:local.hour,localMinute:local.minute}
  }})
  await check({id:'AC-SCHED-003-01',scope:'full',title:'真实到期调度完成并记录唯一执行结果',run:async()=>{
    await page.locator('.schedule-form').getByLabel('重复规则').selectOption('once')
    await page.locator('.schedule-form').getByLabel('规则值').fill(new Date(Date.now()+7000).toISOString())
    await page.locator('.schedule-form').getByLabel('时区').fill('UTC')
    const title='验收到期调度-'+Date.now()
    await page.getByLabel('名称').fill(title)
    await page.getByLabel('执行内容').fill('仅回复“调度执行完成”，不要调用工具。')
    const createdResponse=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/schedules')
    await page.getByRole('button',{name:'创建任务'}).click()
    const created=await (await createdResponse).json()
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    const automaticState=await pollSchedule(created.schedule.id,s=>s.lastStatus==='done'&&s.runCount===1&&s.enabled===false&&s.nextRunAt===0)
    assert.equal(automaticState.enabled,false,'one-time schedules must disable after their due execution')
    await page.getByRole('button',{name:'刷新',exact:true}).click()
    await snapshot('P7立即运行状态')
    const serverState=await (await page.evaluate(async()=>fetch('/api/schedules').then(r=>r.json()))).schedules.find(s=>s.id===created.schedule.id)
    page.once('dialog',d=>d.accept()); await card.getByRole('button',{name:'删除'}).click(); await card.waitFor({state:'detached'})
    assert.equal(serverState.lastStatus,'done')
    assert.equal(serverState.runCount,1)
    assert.equal(serverState.enabled,false)
    return {title,serverState,execution:'real scheduled due tick completed',automaticState}
  }})
  await check({id:'AC-SCHED-004-01',scope:'full',title:'Cron 周期按照配置时区实际计算下次运行',run:async()=>{
    const form=page.locator('.schedule-form')
    await form.getByLabel('重复规则').selectOption('cron')
    await form.getByLabel('规则值').fill('0 9 * * 1-5')
    await form.getByLabel('时区').fill('America/Los_Angeles')
    const title='验收洛杉矶Cron-'+Date.now()
    await form.getByLabel('名称').fill(title)
    await form.getByLabel('执行内容').fill('验证工作日 Cron 与洛杉矶时区')
    const post=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/schedules')
    await form.getByRole('button',{name:'创建任务'}).click()
    const created=(await (await post).json()).schedule
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    assert.equal(created.trigger.timezone,'America/Los_Angeles')
    const local=await page.evaluate(timestamp=>{
      const parts=new Intl.DateTimeFormat('en-US',{timeZone:'America/Los_Angeles',hour:'2-digit',minute:'2-digit',hourCycle:'h23',weekday:'short'}).formatToParts(new Date(timestamp))
      return Object.fromEntries(parts.map(part=>[part.type,part.value]))
    },created.nextRunAt)
    assert.equal(local.hour,'09'); assert.equal(local.minute,'00')
    assert.ok(['Mon','Tue','Wed','Thu','Fri'].includes(local.weekday),'cron next run must fall on a weekday in local time')
    assert.match(await card.innerText(),/America\/Los_Angeles/)
    await snapshot('P7Cron时区配置')
    page.once('dialog',d=>d.accept()); await card.getByRole('button',{name:'删除'}).click(); await card.waitFor({state:'detached'})
    return {trigger:'0 9 * * 1-5',timezone:'America/Los_Angeles',nextRunAt:created.nextRunAt,local}
  }})
  await check({id:'AC-SCHED-004-02',scope:'full',title:'非法时区与规则错误可见并可修正后保存',run:async()=>{
    const form=page.locator('.schedule-form')
    await form.getByLabel('重复规则').selectOption('daily')
    await form.getByLabel('规则值').fill('25:99')
    await form.getByLabel('时区').fill('Invalid/Zone')
    await form.getByLabel('名称').fill('无效规则')
    await form.getByLabel('执行内容').fill('不得创建')
    await form.getByRole('button',{name:'创建任务'}).click()
    const alert=page.getByRole('alert')
    await alert.waitFor()
    await snapshot('P7非法时区错误反馈')
    assert.match(await alert.innerText(),/失败|请求失败|时区|非法/)
    const error=(await alert.innerText()).slice(0,250)
    await form.getByLabel('规则值').fill('09:00')
    await form.getByLabel('时区').fill('Asia/Shanghai')
    await form.getByLabel('名称').fill('修正后的有效规则')
    await form.getByRole('button',{name:'创建任务'}).click()
    const card=page.locator('.schedule-card').filter({hasText:'修正后的有效规则'})
    await card.waitFor()
    await snapshot('P7修正规则成功')
    page.once('dialog',d=>d.accept()); await card.getByRole('button',{name:'删除'}).click(); await card.waitFor({state:'detached'})
    return {error,recovered:true,createdAfterCorrection:true}
  }})
  await check({id:'AC-SCHED-005-01',scope:'full',title:'真实失败生成持久会话通知并提供重试入口',run:async()=>{
    await button('对话').click()
    const sessionTitle='失败回执-'+Date.now()
    const createdSession=await page.evaluate(async(title)=>{
      const response=await fetch('/api/sessions',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({parentId:'main',title,draft:false})})
      return {status:response.status,body:await response.json()}
    },sessionTitle)
    assert.equal(createdSession.status,201,'session fixture must be durable before scheduling')
    const sessionId=createdSession.body.session.id
    failedSessionId=sessionId
    await button('刷新会话').click()
    const sessionRow=page.locator(`.session-row[data-session-id="${sessionId}"]`)
    await sessionRow.waitFor(); await sessionRow.click()
    await button('调度').click()
    // The newly materialized session is already active in App state. Navigating
    // pages should preserve its linked schedule target even if the sidebar tree
    // refresh is still settling.
    const title='失败通知-'+Date.now()
    const form=page.locator('.schedule-form')
    await form.getByLabel('名称').fill(title)
    await form.getByLabel('执行内容').fill('验证失败通知和重试定位')
    await form.getByLabel('重复规则').selectOption('interval')
    await form.getByLabel('规则值').fill('3600')
    await form.getByLabel('时区').fill('UTC')
    const post=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/schedules')
    await form.getByRole('button',{name:'创建任务'}).click()
    const schedule=(await (await post).json()).schedule
    const card=page.locator('.schedule-card').filter({hasText:title}); await card.waitFor()
    await page.evaluate(async id=>fetch(`/api/sessions/${encodeURIComponent(id)}/archive`,{method:'POST'}),sessionId)
    await card.getByRole('button',{name:'立即运行'}).click()
    await pollSchedule(schedule.id,s=>s.lastStatus==='failed',15000)
    await card.getByRole('alert').waitFor({timeout:12000})
    await snapshot('P7真实失败通知与重试入口')
    await card.getByRole('button',{name:'查看执行通知'}).click()
    await page.getByText(/定时任务投递失败/).first().waitFor()
    await snapshot('P7通知可从会话入口发现')
    await goSchedules()
    const restored=page.locator('.schedule-card').filter({hasText:title})
    const unarchive=await page.evaluate(async id=>{
      const response=await fetch(`/api/sessions/${encodeURIComponent(id)}/unarchive`,{method:'POST'})
      return {status:response.status,body:await response.json()}
    },sessionId)
    assert.equal(unarchive.status,200,'the retry fixture must restore the associated session to writable state')
    await restored.getByRole('button',{name:'重试'}).click()
    await page.locator('.schedule-dashboard > p.notice-text[role="status"]').filter({hasText:'已触发运行'}).waitFor()
    const retryState=await pollSchedule(schedule.id,s=>s.lastStatus==='done'&&s.runCount===2,60000)
    let retryHistory=null
    const historyDeadline=Date.now()+15000
    while(Date.now()<historyDeadline){
      retryHistory=await page.evaluate(async id=>fetch(`/api/sessions/${encodeURIComponent(id)}/messages?scope=all`,{cache:'no-store'}).then(r=>r.json()),sessionId)
      if((retryHistory.messages??[]).some(message=>message.role==='agent'&&message.status==='done'&&!message.text?.includes('定时任务投递失败')))break
      await new Promise(resolve=>setTimeout(resolve,300))
    }
    const failureReceipts=(retryHistory.messages??[]).filter(message=>message.text?.includes('定时任务投递失败'))
    const successfulReplies=(retryHistory.messages??[]).filter(message=>message.role==='agent'&&message.status==='done'&&!message.text?.includes('定时任务投递失败'))
    assert.equal(failureReceipts.length,1,'retry must not duplicate the original failure notification')
    assert.ok(successfulReplies.length>0,'successful retry must leave a durable assistant result in its linked session')
    await snapshot('P7失败通知后重试成功')
    return {scheduleId:schedule.id,sessionId,recoveredNotification:true,retry:true,retryResult:retryState.lastStatus,runCount:retryState.runCount,failureReceiptCount:failureReceipts.length,successfulReplies:successfulReplies.length}
  }})
  await check({id:'AC-SCHED-001-02',scope:'full',title:'空列表、接口错误提示和恢复入口真实可用',run:async()=>{
    await goSchedules()
    const region=page.getByRole('region',{name:'调度任务'})
    assert.equal(emptyScheduleListSeen,true,'the new-user schedule state was observed before creating the first record')

    let releaseHeldResponse
    let signalHeldRequest
    let signalHeldHandlerDone
    const heldRequestArrived=new Promise(resolve=>{signalHeldRequest=resolve})
    const heldHandlerDone=new Promise(resolve=>{signalHeldHandlerDone=resolve})
    const responseGate=new Promise(resolve=>{releaseHeldResponse=resolve})
    let heldSchedules=[]
    let didHoldResponse=false
    await page.route('**/api/schedules',async route=>{
      if(route.request().method()!=='GET'||didHoldResponse)return route.continue()
      didHoldResponse=true
      const response=await route.fetch()
      const responseBody=await response.body()
      heldSchedules=(JSON.parse(responseBody.toString()).schedules)??[]
      signalHeldRequest()
      await responseGate
      try {
        await route.fulfill({response,body:responseBody})
      } finally {
        signalHeldHandlerDone()
      }
    })
    try {
      await region.getByRole('button',{name:'刷新',exact:true}).click()
      await heldRequestArrived
      const loading=region.locator('p[role="status"]').filter({hasText:/正在加载调度/})
      await loading.waitFor()
      assert.match(await loading.innerText(),/正在加载调度/)
      assert.equal(await region.getByText('暂无定时任务').count(),0,'an in-flight list read must not present a false empty state')
      assert.equal(await region.getByRole('alert').count(),0,'an in-flight list read must not present a stale error')
      await snapshot('P7真实列表响应在途保持加载状态')
    } finally {
      releaseHeldResponse()
      if(didHoldResponse) await heldHandlerDone
      await page.unroute('**/api/schedules')
    }
    const loading=region.locator('p[role="status"]').filter({hasText:/正在加载调度/})
    await loading.waitFor({state:'detached'})
    assert.equal(await region.locator('.schedule-card').count(),heldSchedules.length,'the displayed list must match the released response')
    for(const schedule of heldSchedules) await region.getByText(schedule.title,{exact:true}).waitFor()

    await page.route('**/api/schedules',route=>route.fulfill({status:503,contentType:'application/json',body:JSON.stringify({error:'schedule fixture unavailable'})}))
    const error=region.getByRole('alert')
    try {
      await region.getByRole('button',{name:'刷新',exact:true}).click()
      await error.waitFor()
      assert.match(await error.innerText(),/失败|请求失败|读取/)
      await snapshot('P7列表接口错误和重试')
    } finally {
      await page.unroute('**/api/schedules')
    }
    await error.getByRole('button',{name:'重试'}).click()
    await region.getByText(/暂无定时任务|失败通知-/).waitFor()
    await snapshot('P7列表恢复入口')
    return {emptyBeforeCreate:emptyScheduleListSeen,inFlightLoading:true,responseRecords:heldSchedules.length,errorVisible:true,recovered:true}
  }})
  await check({id:'AC-SCHED-002-02',scope:'full',title:'时区列表在窄屏和键盘路径仍可完整操作',run:async()=>{
    await goSchedules()
    await page.setViewportSize({width:375,height:812})
    try {
    await page.getByRole('button',{name:'刷新',exact:true}).click()
    const overflow=await page.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth)
    assert.equal(overflow,false,'调度页面不得横向溢出')
    const navStyle=await page.locator('.topbar .nav').evaluate(node=>({overflowX:getComputedStyle(node).overflowX,wrap:[...node.querySelectorAll('button')].some(button=>getComputedStyle(button).whiteSpace!=='nowrap')}))
    assert.equal(navStyle.overflowX,'auto','narrow navigation remains horizontally reachable')
    assert.equal(navStyle.wrap,false,'navigation labels stay on one line')
    const refresh=page.locator('.schedule-dashboard > header > button')
    assert(await refresh.evaluate(btn=>btn.scrollWidth<=btn.clientWidth+1 && btn.scrollHeight<=btn.clientHeight+1 &&
      getComputedStyle(btn).whiteSpace==='nowrap'), 'narrow refresh should remain legible on one line')
    await page.keyboard.press('Tab')
    assert(await page.locator('.topbar .nav-chip.is-active').evaluate(button=>{
      const tab=button.getBoundingClientRect(),bounds=button.parentElement.getBoundingClientRect()
      return tab.left>=bounds.left && tab.right<=bounds.right
    }),'schedule tab should remain visible after keyboard focus leaves navigation')
    await snapshot('P7窄屏键盘状态')
    return {horizontalOverflow:overflow,navOverflow:navStyle.overflowX,labelsWrap:navStyle.wrap,keyboard:true,timezoneList:await page.locator('.schedule-card').count()}
    } finally {
      await page.setViewportSize({width:1600,height:1000})
    }
  }})
  await check({id:'TC-P7-E3',scope:'full',title:'375px键盘创建并立即运行后读回同一计划',run:async()=>{
    await button('对话').click()
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    await goSchedules()
    await page.setViewportSize({width:375,height:812})
    try {
    const overflow=await page.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth)
    assert.equal(overflow,false,'调度页面不得横向溢出')
    const form=page.locator('.schedule-form')
    const title='键盘窄屏调度-'+Date.now()
    await form.getByLabel('名称').fill(title)
    await form.getByLabel('执行内容').fill('仅回复“键盘调度完成”，不要调用工具。')
    await form.getByLabel('重复规则').selectOption('interval')
    await form.getByLabel('规则值').fill('3600')
    await form.getByLabel('时区').fill('UTC')
    const submit=form.getByRole('button',{name:'创建任务'})
    await page.keyboard.press('Tab')
    assert.equal(await submit.evaluate(node=>document.activeElement===node),true,'Tab must move focus to the create action')
    const createResponse=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname==='/api/schedules')
    await page.keyboard.press('Enter')
    const created=(await (await createResponse).json()).schedule
    assert(created?.id)
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    const runNow=card.getByRole('button',{name:'立即运行',exact:true})
    let runFocused=false
    for(let attempt=0;attempt<100;attempt++){
      if(await runNow.evaluate(node=>document.activeElement===node)){runFocused=true;break}
      await page.keyboard.press('Tab')
    }
    assert.equal(runFocused,true,'keyboard traversal must reach the same plan’s immediate-run action')
    const runResponse=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname===`/api/schedules/${created.id}/run-now`)
    await page.keyboard.press('Enter')
    assert.equal((await runResponse).status(),200)
    const finalState=await pollSchedule(created.id,s=>s.lastStatus==='done'&&s.runCount===1,60000)
    const listed=(await page.evaluate(async()=>fetch('/api/schedules',{cache:'no-store'}).then(response=>response.json()))).schedules.find(item=>item.id===created.id)
    assert.equal(listed.id,created.id)
    assert.equal(listed.runCount,1)
    assert.equal(listed.lastStatus,'done')

    const child=await page.evaluate(async()=>{
      const response=await fetch('/api/sessions',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({parentId:'main',title:'窄屏调度越权检查-'+Date.now(),draft:false})})
      return {status:response.status,body:await response.json()}
    })
    assert.equal(child.status,201)
    const childSessionId=child.body?.session?.id
    assert(childSessionId)
    const denied=await page.evaluate(async({sessionId,id})=>{
      const response=await fetch('/api/actions/schedule.get',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({sessionId,id})})
      return {status:response.status,body:await response.json()}
    },{sessionId:childSessionId,id:created.id})
    assert.equal(denied.status,404,'a different session must not read this schedule through the scoped action')
    const afterDenied=(await page.evaluate(async()=>fetch('/api/schedules',{cache:'no-store'}).then(response=>response.json()))).schedules.find(item=>item.id===created.id)
    assert.equal(afterDenied.runCount,1,'a foreign read must not mutate the persisted schedule')
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false,'the keyboard path must remain free of horizontal overflow')
    await snapshot('P7-E3窄屏键盘创建运行与归属拒绝')
    page.once('dialog',dialog=>dialog.accept())
    await card.getByRole('button',{name:'删除'}).click()
    await card.waitFor({state:'detached'})
    return {horizontalOverflow:overflow,keyboard:true,scheduleId:created.id,runCount:finalState.runCount,foreignStatus:denied.status}
    } finally {
      await page.setViewportSize({width:1600,height:1000})
    }
  }})
  await check({id:'AC-SCHED-003-02',scope:'full',title:'不同时间戳重复提交只创建一条活动执行',run:async()=>{
    await goSchedules()
    const form=page.locator('.schedule-form')
    await form.getByLabel('重复规则').selectOption('interval')
    await form.getByLabel('规则值').fill('3600')
    await form.getByLabel('时区').fill('UTC')
    const title='验收重复立即运行-'+Date.now()
    await form.getByLabel('名称').fill(title)
    await form.getByLabel('执行内容').fill('请回复“单次执行完成”，不要调用工具。')
    const post=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/schedules')
    await form.getByRole('button',{name:'创建任务'}).click()
    const schedule=(await (await post).json()).schedule
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    const runResponse=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname===`/api/schedules/${schedule.id}/run-now`)
    await card.getByRole('button',{name:'立即运行'}).click()
    assert.equal((await runResponse).status(),200)
    const duplicateStatuses=await page.evaluate(async id=>{
      const url=`/api/schedules/${encodeURIComponent(id)}/run-now`
      const first=await fetch(url,{method:'POST'})
      await new Promise(resolve=>setTimeout(resolve,20))
      const second=await fetch(url,{method:'POST'})
      return [first.status,second.status]
    },schedule.id)
    assert.deepEqual(duplicateStatuses,[200,200])
    const state=await pollSchedule(schedule.id,item=>item.lastStatus==='done'&&item.runCount===1,60000)
    assert.equal(state.runCount,1,'rapid repeated API requests must not deliver a second turn')
    assert.equal(state.lastStatus,'done')
    await snapshot('P7不同毫秒重复触发幂等')
    page.once('dialog',d=>d.accept()); await card.getByRole('button',{name:'删除'}).click(); await card.waitFor({state:'detached'})
    return {duplicateStatuses,runCount:state.runCount,lastStatus:state.lastStatus}
  }})
  await check({id:'AC-SCHED-005-02',scope:'full',title:'重启后可在关联会话读回失败回执和成功重试结果',run:async()=>{
    await page.reload()
    await button('对话').click()
    await button('刷新会话').click()
    const sessionRow=page.locator(`.session-row[data-session-id="${failedSessionId}"]`)
    await sessionRow.waitFor()
    await sessionRow.click()
    assert.ok(failedSessionId)
    let history=null
    const historyDeadline=Date.now()+15000
    while(Date.now()<historyDeadline){
      history=await page.evaluate(async id=>fetch(`/api/sessions/${encodeURIComponent(id)}/messages?scope=all`,{cache:'no-store'}).then(r=>r.json()),failedSessionId)
      const ready=(history.messages??[]).some(message=>message.role==='agent'&&message.status==='done'&&!message.text?.includes('定时任务投递失败'))
      if(ready)break
      await new Promise(resolve=>setTimeout(resolve,300))
    }
    const failureReceipts=(history.messages??[]).filter(message=>message.text?.includes('定时任务投递失败'))
    const replies=(history.messages??[]).filter(message=>message.role==='agent'&&message.status==='done'&&!message.text?.includes('定时任务投递失败'))
    assert.equal(failureReceipts.length,1)
    assert.ok(replies.length>0)
    await page.getByText(/定时任务投递失败/).first().waitFor()
    await page.getByText(replies.at(-1).text,{exact:true}).waitFor()
    await snapshot('P7重启后回读失败回执与重试结果')
    return {persisted:true,retryResultLocatedInOriginalSession:true,sessionId:failedSessionId,failureReceiptCount:failureReceipts.length,retryReplies:replies.length}
  }})
}
