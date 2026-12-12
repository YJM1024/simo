import assert from 'node:assert/strict'
import {readFile} from 'node:fs/promises'
import {verifyDeniedOrigin} from './denied-origin.mjs'

const endpoint=url=>url.pathname==='/api/metrics'
export async function run({page,baseURL,check,snapshot}){
  const dashboard=page.getByRole('region',{name:'指标仪表盘'})
  const nav=page.getByRole('navigation',{name:'页面'})
  const work=()=>nav.getByRole('button',{name:'工作台',exact:true}).click()
  const exportButton=dashboard.getByRole('button',{name:'导出 CSV'})
  const reload=dashboard.getByRole('button',{name:'刷新指标'})
  const tables=dashboard.locator('table')
  const empty=dashboard.getByText('窗口内暂无指标',{exact:true})
  const busy=dashboard.getByText('指标加载中…',{exact:true})
  const retry=dashboard.getByRole('button',{name:'重试',exact:true})
  async function raw(range='7d'){
    const response=await page.request.get(baseURL+'/api/metrics',{params:{range,tz:'Asia/Shanghai'}})
    assert.equal(response.status(),200)
    return response.json()
  }
  async function gate(load){
    let release
    const pending=new Promise(resolve=>{release=resolve})
    const requests=[]
    const hold=route=>{
      const completion=pending.then(()=>route.continue())
      requests.push(completion)
      return completion
    }
    await page.route(endpoint,hold)
    try{
      await load()
      await busy.waitFor()
      assert.equal(await busy.count(),1)
      assert.equal(await empty.count(),0)
      assert.equal(await tables.count(),0)
      assert(await exportButton.isDisabled())
      await snapshot('指标数据待取时没有空表、假零或旧导出')
    }finally{
      release()
      await Promise.all(requests)
      await page.unroute(endpoint,hold)
    }
  }

  await check({id:'TC-P10-E1',title:'真实空库和已有记录分开采样，加载中不显示空态、比例或旧明细',scope:'full',run:async()=>{
    await gate(work)
    await empty.waitFor()
    assert.equal(await busy.count(),0)
    const orig=await raw()
    assert.equal(orig.totals.messages,0)
    assert.equal(orig.totals.tasks,0)
    assert.doesNotMatch(await dashboard.innerText(),/完成率\s*0(?:\.0)?%|一次完成\s*0(?:\.0)?%/)
    await snapshot('真实空指标窗没有无样本比例')
    await nav.getByRole('button',{name:'对话',exact:true}).click()
    const text='请记录一次指标边界核对，不需要创建任务。'
    await page.getByRole('textbox',{name:'消息输入框'}).fill(text)
    await page.getByRole('button',{name:'发送',exact:true}).click()
    await page.locator('.conversation-scroll .from-agent .msg-text').first().waitFor()
    await page.waitForFunction(async()=>{
      const response=await fetch('/api/metrics?range=7d')
      if(!response.ok)return false
      const metrics=await response.json()
      return metrics.totals.messages>0 && metrics.totals.turns>0
    })
    await gate(work)
    await dashboard.getByRole('heading',{name:'明细'}).waitFor()
    const measured=await raw()
    assert(measured.totals.messages>0)
    assert.equal(measured.totals.tasks,0)
    assert.doesNotMatch(await dashboard.innerText(),/完成率\s*0(?:\.0)?%|一次完成\s*0(?:\.0)?%/)
    assert.equal(await busy.count(),0)
    assert.equal(await empty.count(),0)
    await snapshot('有实际消息、无任务样本时数据分别显示')
    return {empty:orig.totals,populated:measured.totals}
  }})
  await check({id:'TC-P10-SYSTEM-METRICS',title:'同一真实窗口由指标页、GET两个入口和本机动作报告一致的统计与错误',scope:'full',run:async()=>{
    async function values(args){
      const browserRequest=async(input)=>{
        const observations=[]
        for(const path of ['/api/metrics','/api/metrics/dashboard','/api/actions/system.metrics']){
          const action=path.startsWith('/api/actions/')
          const response=await fetch(action?path:path+'?'+new URLSearchParams(input),action?{
            method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(input),
          }:{})
          const body=await response.json()
          observations.push({path,status:response.status,body:response.ok && action?body.data:body})
        }
        return observations
      }
      return page.evaluate(browserRequest,args)
    }
    function normalized(body){
      const result=structuredClone(body)
      assert.equal(result.generatedAt,result.to)
      assert.equal(result.series.at(-1).end,result.to)
      assert(Math.abs(Date.parse(result.window.to)-result.to)<1000)
      delete result.generatedAt
      delete result.to
      delete result.window.to
      delete result.series.at(-1).end
      return result
    }
    const comparison=[]
    for(const [args,days] of [[{range:'7d',tz:'Asia/Shanghai'},7],[{window:'30d',timezone:'UTC'},30]]){
      const responses=await values(args)
      for(const item of responses)assert.equal(item.status,200,item.path)
      const expected=normalized(responses[0].body)
      assert.equal(expected.series.length,days)
      assert(expected.totals.messages>0)
      for(const actual of responses.slice(1))assert.deepEqual(normalized(actual.body),expected,actual.path)
      comparison.push({args,days,totals:expected.totals,from:expected.from,paths:responses.map(x=>x.path)})
    }
    for(const [args,code] of [[{range:'yesterday'},'invalid_range'],[{window:'7d',timezone:'Unavailable/City'},'invalid_timezone']]){
      const responses=await values(args)
      for(const item of responses){
        assert.equal(item.status,400,item.path)
        assert.equal(item.body?.error?.code,code,item.path)
      }
    }
    const inventory=await page.request.get(baseURL+'/api/debug/routes')
    assert.equal(inventory.status(),200)
    const routes=(await inventory.json()).routes
    for(const path of ['/api/metrics','/api/metrics/dashboard'])assert.equal(routes.filter(r=>r.method==='GET'&&r.pattern===path).length,1,path)
    await reload.click()
    await dashboard.getByRole('heading',{name:'明细'}).waitFor()
    await snapshot('指标页显示与两个读取路径及本机动作一致的数据')
    return {windows:comparison,errorCodes:['invalid_range','invalid_timezone'],declaredGetRoutes:routes.filter(r=>['/api/metrics','/api/metrics/dashboard'].includes(r.pattern))}
  }})

  await check({id:'TC-P10-E2',title:'真实浏览器网络超时和服务权限拒绝可见，手动重试原始窗口恢复',scope:'full',run:async()=>{
    const abort=route=>route.abort('timedout')
    await page.route(endpoint,abort)
    let failure
    try{
      const failed=page.waitForEvent('requestfailed',{predicate:r=>endpoint(new URL(r.url()))})
      await reload.click()
      failure=(await failed).failure()?.errorText
      assert.match(failure,/TIMED_OUT/)
      await retry.waitFor()
      assert(await exportButton.isDisabled())
      assert.equal(await tables.count(),0)
      await snapshot('浏览器记录请求超时且没有旧明细可导出')
    }finally{await page.unroute(endpoint,abort)}
    await retry.click()
    await dashboard.getByRole('heading',{name:'明细'}).waitFor()
    const denial=await verifyDeniedOrigin(page,'/api/metrics',()=>reload.click(),async()=>{
      await retry.waitFor()
      assert.match(await dashboard.innerText(),/权限/)
      assert.equal(await tables.count(),0)
      assert(await exportButton.isDisabled())
      await snapshot('实际权限拒绝与网络超时分别有反馈')
    })
    const real=page.waitForResponse(r=>endpoint(new URL(r.url()))&&r.status()===200)
    await retry.click()
    const result=await(await real).json()
    await dashboard.getByRole('heading',{name:'明细'}).waitFor()
    assert(result.totals.messages>0)
    assert.equal(await retry.count(),0)
    assert(await exportButton.isEnabled())
    await snapshot('权限恢复后同一真实窗口重新可用')
    return {browserFailure:failure,denial,restored:result.totals}
  }})
  await check({id:'TC-P10-E3',title:'375px 实际键盘导航切换时间窗、打开对比并导出本窗口数据，权限关闭后禁导出',scope:'full',run:async()=>{
    await page.setViewportSize({width:375,height:812})
    async function tabTo(element){
      for(let i=0;i<150;i++){
        if(await element.evaluate(el=>el===document.activeElement))return i
        await page.keyboard.press('Tab')
      }
      throw Error('键盘无法到达目标控件 '+await element.innerText())
    }
    const change=dashboard.getByRole('button',{name:'30天',exact:true})
    const order=[await tabTo(change)]
    const real=page.waitForResponse(r=>{const u=new URL(r.url());return endpoint(u)&&u.searchParams.get('range')==='30d'&&r.status()===200})
    await page.keyboard.press('Enter')
    const result=await(await real).json()
    await dashboard.getByText(/30d ·/).waitFor()
    const compare=dashboard.getByRole('button',{name:'对比周期'})
    order.push(await tabTo(compare))
    await page.keyboard.press('Space')
    await dashboard.getByRole('table',{name:'指标窗口对比'}).waitFor()
    order.push(await tabTo(exportButton))
    const file=page.waitForEvent('download')
    await page.keyboard.press('Enter')
    const download=await file
    const csv=(await readFile(await download.path(),'utf8')).replace(/^\uFEFF/,'').trim().split(/\r?\n/)
    assert.equal(csv.length-1,30)
    const overflow=await page.evaluate(()=>({width:innerWidth,document:document.documentElement.scrollWidth}))
    assert.equal(overflow.width,375)
    assert(overflow.document<=overflow.width)
    const denial=await verifyDeniedOrigin(page,'/api/metrics',async()=>{await tabTo(reload);await page.keyboard.press('Enter')},async()=>{
      await retry.waitFor()
      assert(await exportButton.isDisabled())
      await snapshot('375px权限拒绝后仍可键盘到达重试')
    })
    await tabTo(retry)
    await page.keyboard.press('Enter')
    await dashboard.getByRole('heading',{name:'明细'}).waitFor()
    assert(await exportButton.isEnabled())
    await snapshot('375px同一窗口键盘完成切换、恢复与导出')
    return {viewport:overflow,tabCounts:order,range:result.range,download:download.suggestedFilename(),rows:csv.length-1,denial}
  }})
}
