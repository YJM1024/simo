import assert from 'node:assert/strict'

export async function run({page,context,baseURL,check,snapshot}) {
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
  await test('AC-CONV-001-02','冷启动在真实慢网时显示会话加载，完成后实际根行出现且加载提示消失','partial',normal,async()=>{
    const cdp=await context.newCDPSession(page)
    const speed=latency=>cdp.send('Network.emulateNetworkConditions',{offline:false,latency,downloadThroughput:-1,uploadThroughput:-1})
    try {
      await cdp.send('Network.enable')
      await speed(1100)
      const reload=page.reload({waitUntil:'commit'})
      await reload
      const busy=side.getByText('会话加载中…',{exact:true})
      await busy.waitFor({timeout:18000})
      assert.equal(await busy.count(),1)
      assert.equal(await rows.count(),0)
      await snapshot('首次真实慢网等待会话树')
      await row('main').waitFor({timeout:15000})
      assert.equal(await busy.count(),0)
      await snapshot('真实会话树载入')
      return {during:0,after:await rows.count()}
    } finally { await speed(0);await cdp.detach() }
  })
  await test('AC-CONV-002-02','正常新建、改名、归档和恢复分别遇到一次受控 500，用户再次操作后成功且行数不重复','partial',controlled,async()=>{
    const expectedErrors=[]
    async function failOnce(path,verb,action,retry,inspectFailure,inspectSuccess) {
      const match=u=>u.pathname===path
      const marker='验收阶段 '+verb+' '+path
      let calls=0
      const routeHandler=async route=>{
        if(route.request().method()!==verb) return route.continue()
        calls++
        if(calls===1) return route.fulfill({status:500,json:{ok:false,error:{message:marker}}})
        return route.continue()
      }
      await page.route(match,routeHandler)
      try {
        const count=await rows.count()
        await action()
        const toast=page.locator('button.toast[role=alert]').filter({hasText:'请求失败（500）'})
        await toast.waitFor()
        await page.waitForTimeout(500)
        assert.equal(await toast.count(),1)
        assert.equal(await rows.count(),count)
        await inspectFailure()
        await snapshot('请求失败保留原状态-'+path.split('/').at(-1))
        await retry()
        await inspectSuccess()
        assert.equal(calls,2)
        expectedErrors.push({path,verb,calls})
      } finally {await page.unroute(match,routeHandler)}
    }
    const newSession=()=>button('新建会话').first().click()
    await failOnce('/api/sessions','POST',newSession,newSession,async()=>{
      assert.equal(await rows.count(),1)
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
}
