import assert from 'node:assert/strict'
import { restartIsolatedProduct } from './restart-isolated.mjs'
import {installDeadlineSampler, responseEpochMs} from './deadline-sample.mjs'

export async function run({page,context,baseURL,check,snapshot}) {
  await page.addInitScript(installDeadlineSampler)
  await page.evaluate(installDeadlineSampler)
  const normal='浏览器操作与页面观察'
  const controlled='页面、受控 HTTP 故障与真实服务'
  const rows=page.locator('.session-row')
  const box=page.getByRole('textbox',{name:'消息输入框'})
  const button=(name)=>page.getByRole('button',{name,exact:true})
  const side=page.locator('.sidebar-scroll')
  const state=page.locator('aside.inspector')
  let id, retained
  const test=(id,title,scope,method,run)=>check({id,title,scope,method,run})
  async function send(text) {
    await box.fill(text)
    await button('发送').click({timeout:20000})
    await page.locator('.conversation-scroll .from-user').getByText(text,{exact:true}).waitFor()
  }
  const row=id=>rows.and(page.locator('[data-session-id="'+id+'"]'))
  const current=()=>row(id)
  await test('AC-CONV-002-02','正常新建、改名、归档和恢复分别遇到一次受控 500，用户再次操作后成功且行数不重复','full',controlled,async()=>{
    const expectedErrors=[]
    async function failOnce(path,verb,action,retry,inspectFailure,inspectSuccess) {
      const match=u=>u.pathname===path
      const marker='验收阶段 '+verb+' '+path
      let calls=0
      const payloads=[]
      const routeHandler=async route=>{
        if(route.request().method()!==verb) return route.continue()
        calls++
        payloads.push(route.request().postDataJSON())
        if(calls===1) return route.fulfill({status:500,json:{ok:false,error:{message:marker}}})
        return route.continue()
      }
      await page.route(match,routeHandler)
      try {
        const before=await rows.evaluateAll(items=>items.map(item=>[item.dataset.sessionId,item.dataset.archived]).sort())
        const inputBefore=await box.inputValue()
        const failed=page.waitForResponse(r=>match(new URL(r.url()))&&r.status()===500&&r.request().method()===verb)
        await action()
        const response=await failed
        const responseEpoch=await responseEpochMs(page,response)
        const deadlineSample=await page.evaluate(({epoch,expectedRows,expectedInput})=>window.simoDeadlineSample(
          epoch-performance.timeOrigin,500,()=>({
            toastCount:document.querySelectorAll('button.toast[role="alert"]').length,
            toastText:[...document.querySelectorAll('button.toast[role="alert"]')].map(node=>node.innerText).join('\n'),
            rows:[...document.querySelectorAll('.session-row')].map(node=>[node.dataset.sessionId,node.dataset.archived]).sort(),
            input:document.querySelector('[aria-label="消息输入框"]')?.value??''
          }),state=>state.toastCount===1&&state.toastText.includes('请求失败（500）')&&
            JSON.stringify(state.rows)===JSON.stringify(expectedRows)&&state.input===expectedInput
        ),{epoch:responseEpoch,expectedRows:before,expectedInput:inputBefore})
        assert.equal(deadlineSample.state.toastCount,1)
        assert.match(deadlineSample.state.toastText,/请求失败（500）/)
        assert.deepEqual(deadlineSample.state.rows,before)
        assert.equal(deadlineSample.state.input,inputBefore)
        const toast=page.locator('button.toast[role=alert]').filter({hasText:'请求失败（500）'})
        await toast.waitFor()
        assert.equal(await toast.count(),1)
        assert.deepEqual(await rows.evaluateAll(items=>items.map(item=>[item.dataset.sessionId,item.dataset.archived]).sort()),before)
        await inspectFailure()
        await snapshot('请求失败保留原状态-'+path.split('/').at(-1))
        await retry()
        await inspectSuccess()
        assert.equal(calls,2)
        assert.deepEqual(payloads[0],payloads[1])
        if(path==='/api/sessions')assert.deepEqual(payloads[0],{parentId:'main',title:'新会话'})
        expectedErrors.push({path,verb,calls,payload:payloads[0],responseEpoch,deadlineSample})
      } finally {await page.unroute(match,routeHandler)}
    }
    const newSession=()=>button('新建会话').first().click()
    const draftText='保留这条尚未发送的文字'
    await box.fill(draftText)
    await failOnce('/api/sessions','POST',newSession,newSession,async()=>{
      assert.equal(await rows.count(),1)
      assert.equal(await box.inputValue(),draftText)
      assert.equal(await page.locator('.session-row.is-active').getAttribute('data-session-id'),'main')
    },async()=>{
      const active=page.locator('.session-row.is-active:not([data-session-id="main"])')
      await active.waitFor()
      id=await active.getAttribute('data-session-id')
      assert.equal(await rows.count(),2)
    })
    assert(id)
    await send('你好，请回复收到。')
    await current().getByRole('button',{name:'会话操作'}).waitFor()
    const title='四项重试留档'
    const edit=page.getByRole('textbox',{name:'重命名会话'})
    await current().locator('.session-title').dblclick()
    await edit.fill(title)
    await failOnce('/api/sessions/'+id,'PATCH',()=>edit.press('Enter'),()=>edit.press('Enter'),async()=>{
      assert.equal(await edit.inputValue(),title)
    },async()=>{await current().getByText(title,{exact:true}).waitFor()})
    const show=button('显示归档')
    if(await show.getAttribute('aria-pressed')!=='true') await show.click()
    for(const [name,endpoint,from,to] of [['归档','archive','0','1'],['恢复','unarchive','1','0']]) {
      const act=async()=>{
        await current().getByRole('button',{name:'会话操作'}).click()
        await current().getByRole('button',{name,exact:true}).click()
      }
      await failOnce('/api/sessions/'+id+'/'+endpoint,'POST',act,act,async()=>{
        assert.equal(await current().getAttribute('data-archived'),from)
      },async()=>{await page.locator('.session-row[data-session-id="'+id+'"][data-archived="'+to+'"]').waitFor()})
    }
    await snapshot('四项错误恢复后同一工作会话')
    return {cases:expectedErrors,visibleRows:await rows.count(),session:id,createForm:'新建按钮直接创建默认草稿，没有单独的标题输入框'}
  })
  await test('AC-CONV-005-02','用户在流式回复中点击停止，页面回到可发送状态，此回复在两秒观察窗内停止增长','partial',normal,async()=>{
    assert(id)
    await current().locator('.session-title').click()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
    const stop=button('停止')
    const mine=page.locator('.conversation-scroll .from-agent[data-session-id="'+id+'"]')
    const before=await mine.count()
    const text='请逐句复述下列排期：'+('本周要检查一份排期，核对负责人，登记两项材料。'.repeat(12))
    await send(text)
    await stop.waitFor()
    await mine.nth(before).locator('.msg-text').filter({hasText:/./}).waitFor()
    const user=page.locator('.conversation-scroll .from-user').getByText(text,{exact:true})
    await user.waitFor()
    await stop.click()
    await stop.waitFor({state:'hidden'})
    await box.fill('继续讨论')
    await button('发送').waitFor()
    assert.equal(await button('发送').isEnabled(),true)
    await page.waitForTimeout(200)
    const after=await mine.allInnerTexts()
    await page.waitForTimeout(2000)
    assert(after.length>before)
    assert.deepEqual(await mine.allInnerTexts(),after)
    await snapshot('停止回复后输入框恢复且内容不再增加')
    return {session:id,windowMs:2000,agentRows:after.length,inputEnabled:true}
  })
  await test('AC-CONV-008-01','本会话概览的目标、输入及任务和当前修订真实可见，与该会话正式投影的版本一致','partial','页面与同实例只读接口对照',async()=>{
    assert(id)
    await current().locator('.session-title').click()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
    if(await state.getAttribute('data-tab')!=='overview') await state.locator('button[data-tab="overview"]').click()
    const endpoint='/api/sessions/'+id+'/spec-projection?taskLimit=3'
    const response=await page.request.get(baseURL+endpoint)
    assert.equal(response.status(),200)
    const payload=await response.json()
    const projection=payload.projection || payload
    const rev=projection.revision ?? projection.rev
    assert(Number.isInteger(rev),'投影响应缺少修订号')
    const initial=await state.locator('.insp-spec-status').innerText()
    retained={initial,rev}
    if (!initial.includes('rev '+rev)) await snapshot('重新进入前的右栏版本')
    // Opening the selected work item reloads its projection. Compare the original
    // retained view separately from a new visit to the same item.
    await row('main').locator('.session-title').click()
    const request=page.waitForResponse(r=>r.url()===baseURL+endpoint)
    await current().locator('.session-title').click()
    const visit=await request
    assert([200,304].includes(visit.status()))
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
    for(const block of ['goal','input','tasks']) assert.equal(await state.locator('[data-block="'+block+'"]').count(),1)
    await state.getByText('rev '+rev,{exact:true}).waitFor()
    await snapshot('本会话三组和权威修订号')
    return {session:id,revision:rev,beforeReopen:initial,reopenStatus:visit.status(),blocks:['goal','input','tasks']}
  })
  await test('AC-CONV-008-01','同会话中止回复后，未切走前的右栏与这次正式读取的当前修订相同','partial','页面与同实例只读接口对照',async()=>{
    assert(retained)
    assert(retained.initial.split('\n').includes('rev '+retained.rev),JSON.stringify(retained))
    return {session:id,...retained}
  })
  await test('AC-CONV-008-04','真实投影的参数、缺失会话与协商缓存各按契约返回，同会话再次打开命中304时无加载闪烁','full','正常页面、真实响应与正式只读接口',async()=>{
    assert(id)
    const endpoint='/api/sessions/'+id+'/spec-projection'
    const get=(limit,headers)=>page.request.get(baseURL+endpoint+'?taskLimit='+limit,{headers})
    const invalid=[]
    for (const limit of [0,51]) {
      const res=await get(limit)
      assert.equal(res.status(),400)
      const payload=await res.json()
      assert.equal(payload.error.code,'invalid_task_limit')
      invalid.push({limit,code:payload.error.code,status:res.status()})
    }
    const absent=await page.request.get(baseURL+'/api/sessions/session-no-such-fixture/spec-projection?taskLimit=3')
    assert.equal(absent.status(),404)
    const initial=await get(3)
    assert.equal(initial.status(),200)
    const revision=(await initial.json()).revision
    const tag=initial.headers().etag
    assert(tag)
    const cached=await get(3,{'If-None-Match':tag})
    assert.equal(cached.status(),304)
    assert.equal(cached.headers().etag,tag)
    assert.equal((await cached.body()).length,0)
    assert.equal((await get(3,{'If-None-Match':'"not-this-fixture-revision"'})).status(),200)
    await row('main').locator('.session-title').click()
    await page.locator('aside.inspector[data-session="main"] .insp-spec-status').waitFor()
    const watch=await state.evaluateHandle(element=>{
      const readings={loadingFrames:0}
      const frame=()=>{
        if(element.querySelector('.state-loading')) readings.loadingFrames++
      }
      const observer=new MutationObserver(frame)
      observer.observe(element,{childList:true,subtree:true})
      return {readings,observer}
    })
    try {
      const returned=page.waitForResponse(res=>res.url()===baseURL+endpoint+'?taskLimit=3')
      await current().locator('.session-title').click()
      const res=await returned
      assert.equal(res.status(),304)
      await state.getByText('rev '+revision,{exact:true}).waitFor()
      await page.waitForTimeout(900)
      const observed=await watch.evaluate(obj=>obj.readings.loadingFrames)
      assert.equal(observed,0)
      await snapshot('原会话条件读取304保留修订与内容')
      return {session:id,invalid,absentStatus:absent.status(),revision,etag:tag,cachedBytes:0,reopenedStatus:res.status(),loadingFrames:observed}
    } finally {await watch.evaluate(obj=>obj.observer.disconnect());await watch.dispose()}
  })
  await test('AC-CONV-001-02','首屏四态、取消更名、重启后草稿清理及三级父链守卫','full',controlled,async()=>{
    const tree=url=>url.pathname==='/api/sessions/tree'
    const stats=url=>url.pathname==='/api/stats'
    const observations=[]
    for(const kind of ['loading','empty','error','stats-null']){
      const profile=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
      let release
      const gate=new Promise(resolve=>{release=resolve})
      const start=await profile.newPage()
      await start.addInitScript(installDeadlineSampler)
      await start.addInitScript(({expected})=>{
        const begin=()=>{
          if(typeof window.simoDeadlineSample!=='function') { requestAnimationFrame(begin); return }
          const read=()=>{
            const area=document.querySelector('.sidebar-scroll')
            const text=area?.innerText??''
            const quota=document.querySelector('.quota-note')?.innerText??''
            return {loading:(text.match(/会话加载中…/g)||[]).length,
              empty:(text.match(/暂无会话/g)||[]).length,
              error:(text.match(/会话加载失败/g)||[]).length,
              mainRows:area?.querySelectorAll('.session-row[data-session-id="main"]').length??0,
              quotaNotes:document.querySelectorAll('.quota-note').length,
              quotaText:quota,zeroValues:/\b0\s*(条消息|tokens?)/i.test(quota)}
          }
          const accepts=state=>expected==='loading'?state.loading===1&&state.empty===0&&state.error===0&&state.mainRows===0:
            expected==='empty'?state.empty===1&&state.loading===0&&state.error===0&&state.mainRows===0:
            expected==='error'?state.error===1&&state.loading===0&&state.empty===0&&state.mainRows===0:
            state.mainRows===1&&state.quotaNotes===1&&!state.zeroValues&&/统计加载失败|暂无统计数据|— 条消息/.test(state.quotaText)
          const arm=paint=>{
            if(window.simoP1InitialSample)return
            window.simoP1InitialSample=window.simoDeadlineSample(paint.startTime,1000,read,accepts)
              .then(result=>({result}),error=>({error:String(error)}))
          }
          const existing=performance.getEntriesByType('paint').find(entry=>entry.name==='first-contentful-paint')
          if(existing)arm(existing)
          else {
            const observer=new PerformanceObserver(list=>{
              const paint=list.getEntries().find(entry=>entry.name==='first-contentful-paint')
              if(paint){observer.disconnect();arm(paint)}
            })
            observer.observe({type:'paint',buffered:true})
          }
        }
        begin()
      },{expected:kind})
      try{
        const routeInput=async route=>{
          if(kind==='loading'){await gate;return route.continue().catch(()=>{})}
          if(kind==='empty')return route.fulfill({status:200,json:{sessions:[]}})
          if(kind==='error')return route.fulfill({status:500,json:{error:'受控的会话树读取失败'}})
          return route.fulfill({status:200,json:{buckets:[],totals:null}})
        }
        const endpoint=kind==='stats-null'?stats:tree
        await start.route(endpoint,routeInput)
        const seenInput=start.waitForRequest(req=>endpoint(new URL(req.url())))
        await start.goto(baseURL,{waitUntil:'domcontentloaded'})
        await seenInput
        const area=start.locator('.sidebar-scroll')
        const placeholder=kind==='loading'?area.getByText('会话加载中…',{exact:true}):
          kind==='empty'?area.getByText('暂无会话',{exact:true}):
          kind==='error'?area.getByText('会话加载失败',{exact:true}):
          start.locator('.quota-note')
        if(kind==='stats-null')await start.locator('.session-row[data-session-id="main"]').waitFor()
        await placeholder.waitFor()
        // DOMContentLoaded and a visible placeholder can precede the paint
        // observer callback. Wait for its promise to be armed, then await that
        // promise below; the sample remains anchored to the real FCP timestamp.
        await start.waitForFunction(()=>Boolean(window.simoP1InitialSample))
        const deadline=await start.evaluate(()=>window.simoP1InitialSample)
        assert.equal(deadline?.error,undefined,deadline?.error||'first-paint deadline sampler failed')
        assert(deadline?.result,'first-paint+1s state sample is missing')
        const sample=async()=>{
          assert.equal(await placeholder.count(),1)
          const value=(await placeholder.innerText()).trim()
          assert(!/\b0\s*(条消息|tokens?)/i.test(value),'未知统计不能渲染为实测零')
          if(kind!=='stats-null'){
            assert.equal(await area.locator('.session-row').count(),0)
            for(const text of ['会话加载中…','暂无会话','会话加载失败'])assert.equal(await area.getByText(text,{exact:true}).count(),text===value?1:0)
          }else{
            assert.match(value,/统计加载失败|暂无统计数据|— 条消息/)
            assert.equal(await start.locator('.quota-note').count(),1)
          }
          return value
        }
        const first=await sample()
        await start.waitForTimeout(1000)
        const second=await sample()
        await snapshot('会话树四态-'+kind,start)
        release()
        await start.unroute(endpoint,routeInput)
        if(kind==='error'){
          await area.getByRole('button',{name:/重试/}).click()
          await start.locator('.session-row[data-session-id="main"]').waitFor()
        }
        observations.push({kind,first,afterOneSecond:second,firstPaintPlusOneSecond:deadline.result})
      }finally{release();await profile.close()}
    }
    const drafts=page.locator('.session-row.is-active:not([data-session-id="main"])')
    await row('main').locator('.session-title').click()
    await button('新建会话').first().click()
    await drafts.waitFor()
    const discarded=await drafts.getAttribute('data-session-id')
    const restart=await restartIsolatedProduct()
    await page.reload()
    await row('main').waitFor()
    await page.waitForTimeout(1000)
    assert.equal(await row(discarded).count(),0)
    const createMember=async(parentId,title)=>{
      const response=await page.request.post(baseURL+'/api/sessions',{data:{parentId,title,draft:false}})
      assert.equal(response.status(),201)
      return (await response.json()).session.id
    }
    const father=await createMember('main','供核对的父会话')
    const leaf=await createMember(father,'供核对的叶会话')
    await button('刷新会话').first().click()
    await row(leaf).waitFor()
    const renamed=[]
    const endpoint='/api/sessions/'+leaf
    const observe=req=>{if(new URL(req.url()).pathname===endpoint&&['PUT','PATCH'].includes(req.method()))renamed.push(req.method())}
    page.on('request',observe)
    try{
      await row(leaf).locator('.session-title').dblclick()
      const edit=page.getByRole('textbox',{name:'重命名会话'})
      await edit.fill('放弃的名称')
      await edit.press('Escape')
      await page.waitForTimeout(500)
      assert.deepEqual(renamed,[])
      assert.equal(await row(leaf).locator('.session-title').innerText(),'供核对的叶会话')
    }finally{page.off('request',observe)}
    const pathToLeaf=async()=>{
      const res=await page.request.get(baseURL+'/api/sessions/tree')
      assert.equal(res.status(),200)
      const payload=await res.json()
      function walk(list,path){
        for(const node of list){
          const ids=[...path,node.id]
          if(node.id===leaf)return ids
          const nested=walk(node.children||[],ids)
          if(nested)return nested
        }
      }
      return walk(payload.tree||payload.sessions,[])
    }
    const expected=['main',father,leaf]
    assert.deepEqual(await pathToLeaf(),expected)
    const rejected=await page.request.patch(baseURL+'/api/sessions/'+father,{data:{title:'供核对的父会话',parentId:leaf}})
    assert(rejected.status()>=400 && rejected.status()<500,'父链成环请求必须被明确拒绝')
    assert.deepEqual(await pathToLeaf(),expected)
    await row(leaf).locator('.session-title').click()
    await snapshot('三级父链保持、放弃改名后未写入')
    return {observations,restart,discarded,expected,unchanged:true,renameRequests:renamed,cycleStatus:rejected.status()}
  })
}
