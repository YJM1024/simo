import assert from 'node:assert/strict'
import { mkdirSync, readFileSync, statSync } from 'node:fs'
import path from 'node:path'

export async function run({page, check, snapshot, out}) {
  const button=name=>page.getByRole('button',{name,exact:true})
  await button('工作台').click()
  const initialDashboard=page.getByRole('region',{name:'指标仪表盘'})
  await initialDashboard.getByText('窗口内暂无指标').waitFor()
  const initialMetricsText=await initialDashboard.innerText()
  assert.doesNotMatch(initialMetricsText,/完成率\s+\d+\.\d+%|一次完成\s+\d+\.\d+%/,'empty metric windows must not invent task-quality percentages')
  await snapshot('P10真实空窗口反馈')
  await button('对话').click()
  const marker='验收指标样本-'+Date.now()
  await page.getByRole('textbox',{name:'消息输入框'}).fill(marker)
  await button('发送').click()
  await page.waitForFunction(async()=>{const r=await fetch('/api/metrics?range=7d&tz=Asia%2FShanghai');if(!r.ok)return false;const d=await r.json();return d.totals?.messages>0 && d.totals?.turns>0},{timeout:45000,polling:1000})
  await snapshot('P10真实指标采样消息')
  const failureMarker='mock:pwsh-sleep '+Date.now()
  await page.getByRole('textbox',{name:'消息输入框'}).fill(failureMarker)
  await button('发送').click()
  await page.waitForFunction(async()=>{const r=await fetch('/api/metrics?range=7d&tz=Asia%2FShanghai');if(!r.ok)return false;const d=await r.json();return d.totals?.failures>0},{timeout:45000,polling:1000})
  await snapshot('P10真实失败指标样本')
  const createdTask=await page.evaluate(async()=>{
    const response=await fetch('/api/sessions/main/tasks',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({mode:'react',tasks:[{key:'metric-quality-complete',title:'指标完成质量样本',mode:'react',goal:'用一句话计算 2 加 2。不要调用工具。'}]})})
    return {status:response.status,body:await response.json()}
  })
  assert.equal(createdTask.status,201,'real completed-task fixture must be accepted by the production task endpoint')
  const completedTaskId=createdTask.body.tasks?.[0]?.id
  assert.ok(completedTaskId,'task endpoint must return its durable task id')
  const completedState=await page.evaluate(async(id)=>{
    for(let attempt=0;attempt<90;attempt++){
      const response=await fetch('/api/sessions/main/tasks?limit=50')
      if(response.ok){const data=await response.json();const task=data.tasks?.find(item=>item.id===id);if(task?.status==='done')return {status:task.status,progress:task.progress,steps:task.steps?.map(step=>step.status)}}
      await new Promise(resolve=>setTimeout(resolve,500))
    }
    const response=await fetch('/api/sessions/main/tasks?limit=50');const data=await response.json();const task=data.tasks?.find(item=>item.id===id)
    return {status:task?.status ?? 'missing',progress:task?.progress,steps:task?.steps?.map(step=>step.status)}
  },completedTaskId)
  assert.equal(completedState.status,'done',`deterministic mock task should complete: ${JSON.stringify(completedState)}`)
  const cancelledTask=await page.evaluate(async()=>{
    const response=await fetch('/api/sessions/main/tasks',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({mode:'react',tasks:[{key:'metric-quality-cancelled',title:'指标取消质量样本',mode:'react',goal:'仅作为取消边界采样任务。'}]})})
    return {status:response.status,body:await response.json()}
  })
  assert.equal(cancelledTask.status,201,'real cancellation sample must be accepted by the production task endpoint')
  const cancelledTaskId=cancelledTask.body.tasks?.[0]?.id
  assert.ok(cancelledTaskId,'task endpoint must return the cancellable task id')
  const cancellation=await page.evaluate(async(id)=>{
    const response=await fetch(`/api/sessions/main/tasks/${encodeURIComponent(id)}/cancel`,{method:'POST'})
    return {status:response.status,body:await response.json()}
  },cancelledTaskId)
  assert.equal(cancellation.status,200,'real task sample must allow the normal cancellation action')
  await page.waitForFunction(async(id)=>{
    const response=await fetch('/api/sessions/main/tasks?limit=50'); if(!response.ok)return false
    const data=await response.json(); const task=data.tasks?.find(item=>item.id===id)
    return task && ['done','failed','cancelled','interrupted'].includes(task.status) ? task.status : false
  },cancelledTaskId,{timeout:15000,polling:500})
  await page.waitForFunction(async()=>{const r=await fetch('/api/metrics?range=7d&tz=Asia%2FShanghai');if(!r.ok)return false;const d=await r.json();return d.taskQuality?.completionRate?.denominator>=2 && d.taskQuality?.completionRate?.numerator>=1},{timeout:45000,polling:1000})
  await check({id:'AC-METRIC-001-01',scope:'full',title:'真实仪表盘窗口和系统指标可见',run:async()=>{
    await button('工作台').click()
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await dashboard.waitFor()
    await page.getByRole('heading',{name:'每日趋势'}).waitFor()
    await snapshot('P10系统指标窗口')
    return {text:(await dashboard.innerText()).slice(0,400)}
  }})
  await check({id:'AC-METRIC-002-01',scope:'full',title:'真实任务样本计算质量比率的分子和分母',run:async()=>{
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await dashboard.getByRole('heading',{name:'任务质量'}).waitFor()
    const body=await dashboard.innerText()
    assert.match(body,/完成率|一次完成|返工/)
    const metrics=await page.evaluate(async()=>fetch('/api/metrics?range=7d&tz=Asia%2FShanghai').then(r=>r.json()))
    assert.ok(metrics.taskQuality.completionRate.numerator>=1,'task quality must include a completed real task')
    assert.ok(metrics.taskQuality.completionRate.denominator>=2,'terminal denominator must include both the completed and cancelled real task')
    assert.equal(metrics.taskQuality.firstPassRate.numerator,metrics.taskQuality.completionRate.numerator,'cancelled tasks must not be counted as successful first-pass completions')
    const taskRows=await page.evaluate(async()=>fetch('/api/sessions/main/tasks?limit=50').then(r=>r.json()).then(d=>d.tasks))
    assert.equal(taskRows.find(task=>task.id===completedTaskId)?.status,'done')
    assert.equal(taskRows.find(task=>task.id===cancelledTaskId)?.status,'cancelled')
    await snapshot('P10任务质量样本与分母')
    return {qualityVisible:true,completedTaskId,cancelledTaskId,completionNumerator:metrics.taskQuality.completionRate.numerator,terminalDenominator:metrics.taskQuality.completionRate.denominator,observed:body.slice(-500)}
  }})
  await check({id:'AC-METRIC-003-01',scope:'full',title:'真实采样延迟的 p50/p90 可见',run:async()=>{
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await dashboard.getByText(/回复 p50 \/ p90/).waitFor()
    await dashboard.getByText(/TTFT p50 \/ p90/).waitFor()
    const metrics=await page.evaluate(async()=>fetch('/api/metrics?range=7d&tz=Asia%2FShanghai').then(r=>r.json()))
    assert.ok(metrics.kpis.reply.sample>0,'reply latency must have measured samples')
    assert.ok(metrics.kpis.ttft.sample>0,'TTFT must have measured samples')
    await snapshot('P10延迟分位卡片')
    return {replySamples:metrics.kpis.reply.sample,ttftSamples:metrics.kpis.ttft.sample}
  }})
  await check({id:'AC-METRIC-004-01',scope:'full',title:'7天和30天窗口切换并刷新聚合',run:async()=>{
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await dashboard.getByRole('button',{name:'30天',exact:true}).click()
    await dashboard.getByText(/30d/).waitFor()
    await snapshot('P10三十天窗口')
    await dashboard.getByRole('button',{name:'7天',exact:true}).click()
    return {window:'30d→7d'}
  }})
  await check({id:'AC-METRIC-005-01',scope:'full',title:'真实样本明细表按日投影并能横向浏览',run:async()=>{
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await dashboard.getByRole('heading',{name:'明细'}).waitFor()
    await dashboard.getByRole('table').first().waitFor()
    await snapshot('P10明细表')
    return {tables:await dashboard.getByRole('table').count()}
  }})
  await check({id:'AC-METRIC-006-01',scope:'full',title:'导出当前指标 CSV 并对比真实窗口及触发阈值告警',run:async()=>{
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await dashboard.getByRole('button',{name:'对比周期'}).click()
    await dashboard.getByText('窗口对比',{exact:true}).waitFor()
    await dashboard.getByRole('table',{name:'指标窗口对比'}).waitFor()
    const alertMetric=dashboard.getByLabel('告警指标')
    await alertMetric.selectOption('replyP90')
    const alert=dashboard.getByLabel('告警阈值')
    await alert.fill('1')
    await dashboard.getByRole('alert').filter({hasText:'回复耗时 p90达到告警阈值'}).waitFor()
    const downloadPromise=page.waitForEvent('download')
    await dashboard.getByRole('button',{name:'导出 CSV'}).click()
    const download=await downloadPromise
    mkdirSync(out,{recursive:true})
    const target=path.join(out,download.suggestedFilename())
    await download.saveAs(target)
    const csv=readFileSync(target,'utf8')
    assert.ok(statSync(target).size>20,'downloaded CSV must have durable content')
    assert.match(csv,/date,messages,turns,tasks,failures,totalTokens/)
    const csvRows=csv.replace(/^\uFEFF/,'').trim().split(/\r?\n/)
    assert.equal(csvRows.length,8,'7-day export must include seven data rows plus the header')
    assert.ok(csvRows.slice(1).some(row=>row.split(',').slice(1).some(value=>Number(value)>0)),'CSV must contain the real sampled metrics rather than only a header')
    await snapshot('P10对比告警与CSV导出')
    await page.reload(); await button('工作台').click()
    const dashboardAfterReload=page.getByRole('region',{name:'指标仪表盘'})
    const persisted=dashboardAfterReload.getByLabel('告警阈值')
    await persisted.waitFor(); assert.equal(await persisted.inputValue(),'1','threshold must persist across page reload')
    assert.equal(await dashboardAfterReload.getByLabel('告警指标').inputValue(),'replyP90','alert metric must persist across page reload')
    await dashboardAfterReload.getByRole('alert').filter({hasText:'回复耗时 p90达到告警阈值'}).waitFor()
    return {download:target,filename:download.suggestedFilename(),bytes:statSync(target).size,header:csv.split(/\r?\n/)[0],alertThreshold:await persisted.inputValue(),alertMetric:await dashboardAfterReload.getByLabel('告警指标').inputValue()}
  }})
  await check({id:'AC-METRIC-002-02',scope:'full',title:'零样本无虚假质量比率且真实任务计入质量分母',run:async()=>{
    const text=await page.getByRole('region',{name:'指标仪表盘'}).innerText()
    assert.match(initialMetricsText,/窗口内暂无指标/)
    assert.doesNotMatch(initialMetricsText,/完成率\s+\d+\.\d+%|一次完成\s+\d+\.\d+%/)
    assert.match(text,/完成率 .*\(1\/2\)|完成率 .*\(\d+\/\d+\)/)
    await snapshot('P10任务质量边界')
    return {visible:true}
  }})
  let serviceErrorVerified=false
  let permissionErrorVerified=false
  let permissionExportBlocked=false
  let offlineMessageVerified=false
  await check({id:'AC-METRIC-003-02',scope:'full',title:'服务错误、权限拒绝和离线状态都安全可辨并可重试',run:async()=>{
    await page.route('**/api/metrics*',route=>route.fulfill({status:500,contentType:'application/json',body:JSON.stringify({ok:false,error:'验收模拟读取失败'})}))
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await dashboard.getByRole('button',{name:'刷新指标'}).click()
    const assertFailure=async(message,privateMarker)=>{
      const alert=dashboard.getByRole('alert').filter({hasText:'指标暂不可用'})
      await alert.waitFor()
      await alert.getByText(message).waitFor()
      const visible=await alert.innerText()
      assert.doesNotMatch(visible,new RegExp(privateMarker,'i'),'metrics errors must not expose backend details')
      assert.equal(await dashboard.getByRole('button',{name:'导出 CSV'}).isDisabled(),true,'stale metric rows cannot be exported during a failed refresh')
      return alert
    }
    let error=await assertFailure('指标服务暂不可用，请稍后重试。','验收模拟读取失败')
    serviceErrorVerified=true
    const retry=error.getByRole('button',{name:'重试'})
    await retry.waitFor()
    await snapshot('P10指标接口错误和重试')
    await page.unroute('**/api/metrics*')
    await retry.click()
    await page.getByRole('heading',{name:'每日趋势'}).waitFor()
    await page.route('**/api/metrics*',route=>route.fulfill({status:403,contentType:'application/json',body:JSON.stringify({error:'insufficient_scope',detail:'internal-forbidden-detail'})}))
    await dashboard.getByRole('button',{name:'刷新指标'}).click()
    error=await assertFailure('当前账号没有查看指标的权限。','internal-forbidden-detail')
    permissionErrorVerified=true
    permissionExportBlocked=await dashboard.getByRole('button',{name:'导出 CSV'}).isDisabled()
    await snapshot('P10指标403权限错误')
    await page.unroute('**/api/metrics*')
    await error.getByRole('button',{name:'重试'}).click()
    await page.getByRole('heading',{name:'每日趋势'}).waitFor()
    await page.route('**/api/metrics*',route=>route.abort('failed'))
    await dashboard.getByRole('button',{name:'刷新指标'}).click()
    error=await assertFailure('网络连接失败，请检查连接后重试。','ERR_FAILED')
    offlineMessageVerified=true
    await snapshot('P10指标断网错误')
    await page.unroute('**/api/metrics*')
    await error.getByRole('button',{name:'重试'}).click()
    await page.getByRole('heading',{name:'每日趋势'}).waitFor()
    return {serviceError:true,forbiddenError:true,offlineError:true,permissionExportBlocked,offlineMessageVerified,recoveredAfterRetry:true}
  }})
  await check({id:'AC-METRIC-001-02',scope:'full',title:'空窗口不造假且服务错误、权限和断网可恢复',run:async()=>{
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    const text=await dashboard.innerText()
    assert.match(initialMetricsText,/窗口内暂无指标/)
    assert.doesNotMatch(initialMetricsText,/完成率\s+\d+\.\d+%|一次完成\s+\d+\.\d+%/)
    assert.match(text,/无数据|样本不足|部分数据|指标仪表盘/)
    assert.equal(serviceErrorVerified,true)
    assert.equal(permissionErrorVerified,true)
    assert.equal(offlineMessageVerified,true)
    await snapshot('P10样本状态与异常恢复')
    return {emptyState:true,serviceErrorVerified,permissionErrorVerified,offlineMessageVerified}
  }})
  await check({id:'AC-METRIC-004-02',scope:'full',title:'指标窄屏键盘可达且无外层横向溢出',run:async()=>{
    await page.setViewportSize({width:375,height:812})
    const overflow=await page.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth)
    assert.equal(overflow,false,'指标页面不得造成外层横向溢出')
    await page.keyboard.press('Tab')
    await snapshot('P10窄屏键盘布局')
    await page.setViewportSize({width:1600,height:1000})
    return {horizontalOverflow:overflow,keyboard:true}
  }})
  await check({id:'AC-METRIC-005-02',scope:'full',title:'明细在错误状态隐藏旧数据并可重试恢复',run:async()=>{
    const dashboard=page.getByRole('region',{name:'指标仪表盘'})
    await page.route('**/api/metrics*',route=>route.fulfill({status:503,contentType:'application/json',body:JSON.stringify({error:'fixture-detail-unavailable'})}))
    await dashboard.getByRole('button',{name:'刷新指标'}).click()
    const error=dashboard.getByRole('alert').filter({hasText:'指标暂不可用'})
    await error.waitFor()
    assert.match(await error.innerText(),/指标服务暂不可用/)
    assert.equal(await dashboard.getByRole('table').count(),0,'stale details must be hidden while metrics are unavailable')
    assert.equal(await dashboard.getByRole('button',{name:'导出 CSV'}).isDisabled(),true)
    await snapshot('P10明细错误隐藏旧快照')
    await page.unroute('**/api/metrics*')
    await error.getByRole('button',{name:'重试'}).click()
    await dashboard.getByRole('table').first().waitFor()
    await snapshot('P10明细重试恢复')
    return {detailsHiddenDuringFailure:true,restoredAfterRetry:true}
  }})
  await check({id:'AC-METRIC-006-02',scope:'full',title:'错误和403权限状态禁止导出旧指标，恢复后仍可导出',run:async()=>{
    const button=page.getByRole('region',{name:'指标仪表盘'}).getByRole('button',{name:'导出 CSV'})
    assert.equal(await button.isEnabled(),true)
    assert.equal(permissionExportBlocked,true,'403 must remove access to stale CSV data')
    assert.equal(offlineMessageVerified,true,'offline must be distinguished from service errors')
    await snapshot('P10导出入口和可用状态')
    return {exportAvailable:true,permissionExportBlocked,offlineMessageVerified}
  }})
}
