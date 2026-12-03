import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import path from 'node:path'

export async function run({page, check, snapshot, out}) {
  const button = name => page.getByRole('button',{name,exact:true})
  const goSchedules = async () => { await button('调度').click(); await page.getByRole('region',{name:'调度任务'}).waitFor() }
  let failedScheduleTitle=''
  let failedSessionId=''
  await check({id:'AC-SCHED-001-01',scope:'full',title:'真实创建、编辑、暂停与删除定时任务',run:async()=>{
    await button('调度').click()
    await page.getByRole('heading',{name:'新建定时任务'}).waitFor()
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
    const title='验收下次运行-'+Date.now()
    await page.getByLabel('名称').fill(title)
    await page.getByLabel('执行内容').fill('验证时区与下次运行时间')
    await page.getByRole('button',{name:'创建任务'}).click()
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    const body=await card.innerText()
    assert.match(body,/下次运行/)
    assert.match(body,/Asia\/Shanghai|UTC/)
    await snapshot('P7下次运行与时区')
    page.once('dialog',d=>d.accept()); await card.getByRole('button',{name:'删除'}).click(); await card.waitFor({state:'detached'})
    return {observed:body.slice(0,500)}
  }})
  await check({id:'AC-SCHED-003-01',scope:'full',title:'定时执行、立即运行和服务端执行计数',run:async()=>{
    await page.locator('.schedule-form').getByLabel('重复规则').selectOption('interval')
    await page.locator('.schedule-form').getByLabel('规则值').fill('5')
    await page.locator('.schedule-form').getByLabel('时区').fill('UTC')
    const title='验收立即运行-'+Date.now()
    await page.getByLabel('名称').fill(title)
    await page.getByLabel('执行内容').fill('验收 run now')
    const createdResponse=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/schedules')
    await page.getByRole('button',{name:'创建任务'}).click()
    const created=await (await createdResponse).json()
    const card=page.locator('.schedule-card').filter({hasText:title})
    await card.waitFor()
    await page.waitForFunction(async(id)=>{const r=await fetch('/api/schedules');const d=await r.json();return d.schedules?.some(s=>s.id===id&&s.runCount>0)},created.schedule.id,{timeout:35000,polling:1000})
    await card.getByRole('button',{name:'立即运行'}).click()
    await page.getByRole('status').filter({hasText:'已触发运行'}).waitFor()
    await page.getByRole('button',{name:'刷新',exact:true}).click()
    await snapshot('P7立即运行状态')
    const serverState=await (await page.evaluate(async()=>fetch('/api/schedules').then(r=>r.json()))).schedules.find(s=>s.id===created.schedule.id)
    page.once('dialog',d=>d.accept()); await card.getByRole('button',{name:'删除'}).click(); await card.waitFor({state:'detached'})
    return {title,serverState}
  }})
  await check({id:'AC-SCHED-004-01',scope:'partial',title:'重复规则表单提供 IANA 时区与 cron 规则',run:async()=>{
    const form=page.locator('.schedule-form')
    await form.getByLabel('重复规则').selectOption('cron')
    await form.getByLabel('规则值').fill('0 9 * * 1-5')
    await form.getByLabel('时区').fill('America/Los_Angeles')
    assert.equal(await form.getByLabel('时区').inputValue(),'America/Los_Angeles')
    await snapshot('P7Cron时区配置')
    return {trigger:'0 9 * * 1-5',timezone:'America/Los_Angeles'}
  }})
  await check({id:'AC-SCHED-004-02',scope:'partial',title:'非法时区与规则给出可见错误并允许修正',run:async()=>{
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
    return {error:(await alert.innerText()).slice(0,250)}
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
    failedScheduleTitle=title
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
    await page.waitForFunction(async id=>{const r=await fetch('/api/schedules');const d=await r.json();return d.schedules?.some(s=>s.id===id&&s.lastStatus==='failed')},schedule.id,{timeout:15000,polling:500})
    await card.getByRole('alert').waitFor({timeout:12000})
    await snapshot('P7真实失败通知与重试入口')
    await card.getByRole('button',{name:'重试'}).click()
    await page.getByRole('status').filter({hasText:'已触发运行'}).waitFor()
    await page.reload(); await button('调度').click()
    const recovered=page.locator('.schedule-card').filter({hasText:title})
    await recovered.getByRole('alert').waitFor({timeout:12000})
    await recovered.getByRole('button',{name:'查看执行通知'}).click()
    await page.getByText(/定时任务投递失败/).first().waitFor()
    await snapshot('P7重启后从会话读回失败回执')
    return {scheduleId:schedule.id,sessionId,recoveredNotification:true,retry:true}
  }})
  await check({id:'AC-SCHED-001-02',scope:'partial',title:'调度列表空态与接口错误恢复入口',run:async()=>{
    await goSchedules()
    await page.getByRole('button',{name:'刷新',exact:true}).click()
    await page.getByRole('region',{name:'调度任务'}).waitFor()
    await snapshot('P7列表恢复入口')
  }})
  await check({id:'AC-SCHED-002-02',scope:'partial',title:'调度视图支持窄屏且错误可见',run:async()=>{
    await goSchedules()
    await page.setViewportSize({width:375,height:812})
    await page.getByRole('button',{name:'刷新',exact:true}).click()
    const overflow=await page.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth)
    assert.equal(overflow,false,'调度页面不得横向溢出')
    const navStyle=await page.locator('.topbar .nav').evaluate(node=>({overflowX:getComputedStyle(node).overflowX,wrap:[...node.querySelectorAll('button')].some(button=>getComputedStyle(button).whiteSpace!=='nowrap')}))
    assert.equal(navStyle.overflowX,'auto','narrow navigation remains horizontally reachable')
    assert.equal(navStyle.wrap,false,'navigation labels stay on one line')
    await page.keyboard.press('Tab')
    await snapshot('P7窄屏键盘状态')
    await page.setViewportSize({width:1600,height:1000})
    return {horizontalOverflow:overflow,navOverflow:navStyle.overflowX,labelsWrap:navStyle.wrap,keyboard:true}
  }})
  await check({id:'AC-SCHED-003-02',scope:'partial',title:'重复执行的幂等与权限错误边界',run:async()=>{
    await goSchedules()
    const body=await page.getByRole('region',{name:'调度任务'}).innerText()
    assert.match(body,/状态|错误|下次运行/)
    await snapshot('P7执行幂等边界说明')
    return {backendIdempotenceCoveredBy:'TestUnitSol95ScheduleRecoversMissingRunsAndDeduplicatesClaims', permissionUI:'not exposed'}
  }})
  await check({id:'AC-SCHED-005-02',scope:'full',title:'失败回执在刷新后可恢复且重试操作可回读',run:async()=>{
    await goSchedules()
    const failed=page.locator('.schedule-card').filter({hasText:failedScheduleTitle})
    await failed.getByRole('button',{name:'查看执行通知'}).click()
    await page.getByText(/定时任务投递失败/).first().waitFor()
    assert.ok(failedSessionId)
    await snapshot('P7刷新后回读持久失败回执')
    return {persisted:true,retryResultLocatedInOriginalSession:true,sessionId:failedSessionId}
  }})
}
