import assert from 'node:assert/strict'
import {installDeadlineSampler,responseEpochMs} from './deadline-sample.mjs'

export async function run({page,context,baseURL,check,snapshot}) {
  await page.evaluate(installDeadlineSampler)
  const projection=uri=>uri.pathname==='/api/sessions/main/spec-projection' && uri.searchParams.get('taskLimit')==='3'
  const panel=tab=>tab.locator('aside.inspector')
  const initial=(tab,mode)=>tab.evaluate(async mode=>{
    const navigation=performance.getEntriesByType('navigation')[0]
    if(!navigation.loadEventStart) await new Promise(resolve=>window.addEventListener('load',resolve,{once:true}))
    return window.simoDeadlineSample(navigation.loadEventStart,1000,()=>{
      const panel=document.querySelector('aside.inspector')
      const texts=[...(panel?.querySelectorAll('#insp-panel *')??[])].filter(node=>node.children.length===0).map(node=>node.textContent.trim())
      const statuses=['右栏加载中…','右栏加载失败','暂无会话投影','未选择会话']
      const dimensions=selector=>{
        const element=document.querySelector(selector)
        const r=element?.getBoundingClientRect()
        return {display:element?getComputedStyle(element).display:undefined,width:r?.width,height:r?.height}
      }
      const composer=document.querySelector('textarea[aria-label="消息输入框"]')
      const rect=composer?.getBoundingClientRect()
      const visible=rect&&rect.width>0&&rect.height>0
        ? Math.max(0,Math.min(rect.right,innerWidth)-Math.max(rect.left,0))*
          Math.max(0,Math.min(rect.bottom,innerHeight)-Math.max(rect.top,0))/(rect.width*rect.height)
        : 0
      return {states:statuses.map(label=>texts.filter(text=>text===label).length),
        digits:/\d/.test(panel?.querySelector('#insp-panel')?.textContent??''),documentWidth:document.documentElement.scrollWidth,
        composerVisible:visible,composerDisabled:composer?.disabled,sidebar:dimensions('aside.sidebar'),inspector:dimensions('aside.inspector')}
    },state=>{
      if(mode==='mobile') return Math.abs(state.documentWidth-375)<=1&&state.composerVisible===1&&!state.composerDisabled&&
        [state.sidebar,state.inspector].every(region=>region.width===0&&region.height===0&&region.display==='none')
      return state.states.every((count,index)=>count===Number(index===mode))&&
        (mode!==2||!state.digits)&&(mode!==3||state.composerDisabled)
    })
  },mode)
  const fresh=async(fn,viewport={width:1600,height:1000})=>{
    const separate=await context.browser().newContext({viewport,locale:'zh-CN'})
    const tab=await separate.newPage()
    await tab.addInitScript(installDeadlineSampler)
    try { return await fn(tab) }
    finally {
      try {
        // An assertion can fail while a projection route is still waiting for
        // the response to be released. Drain it before closing the page.
        await tab.unrouteAll({behavior:'wait'})
      } finally { await separate.close() }
    }
  }
  await check({id:'AC-CONV-008-01',scope:'full',title:'右栏目标、输入、任务各一组，修订与待确认数和真实投影一致；无投影时没有伪数字',run:async()=>{
    const creation=page.waitForResponse(r=>r.request().method()==='POST' &&
      new URL(r.url()).pathname==='/api/sessions' && r.ok())
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    const {session:{id}}=await (await creation).json()
    const row=page.locator('.session-row[data-session-id="'+id+'"]')
    await row.and(page.locator('.is-active')).waitFor()
    const composer=page.getByRole('textbox',{name:'消息输入框'})
    await composer.fill('请发一张回执表单，让我填写签收人。')
    await composer.press('Enter')
    await page.locator('.conversation-scroll [data-kind="card"]').filter({hasText:'签收回执'}).getByLabel('签收人').waitFor()
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    const readProjection=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/sessions/'+id+'/spec-projection' && (r.ok() || r.status()===304))
    await row.locator('.session-title').click()
    const natural=await readProjection
    const response=natural.status()===304 ? await page.request.get(baseURL+'/api/sessions/'+id+'/spec-projection?taskLimit=3') : natural
    assert.equal(response.status(),200)
    const original=await response.json()
    const confirmed=original.projection??original
    const loaded=await responseEpochMs(page,natural)
    const projectionSample=await page.evaluate(({epoch,id,revision,pending})=>window.simoDeadlineSample(epoch-performance.timeOrigin,1000,()=>{
      const inspector=document.querySelector('aside.inspector[data-session="'+CSS.escape(id)+'"]')
      const leaves=[...(inspector?.querySelectorAll('*')??[])].filter(node=>node.children.length===0).map(node=>node.textContent.trim())
      return {sections:['goal','input','tasks'].map(name=>inspector?.querySelectorAll('[data-block="'+name+'"]').length),
        revision:leaves.filter(value=>value==='rev '+revision).length,
        pending:leaves.filter(value=>value==='待确认 '+pending).length}
    },state=>state.sections.every(count=>count===1)&&state.revision===1&&state.pending===1),
    {epoch:loaded,id,revision:confirmed.revision,pending:confirmed.pendingConfirmations.total})
    assert(Number.isInteger(confirmed.revision),'response has an actual specification revision')
    assert.equal(confirmed.pendingConfirmations.total,1,'the active returnable card is counted')
    const [pendingCard]=confirmed.pendingConfirmations.items
    assert(pendingCard.cardId)
    assert.equal(pendingCard.title,'签收回执')
    const model=panel(page).and(page.locator('[data-session="'+id+'"]'))
    const revision=model.getByText('rev '+confirmed.revision,{exact:true})
    await revision.waitFor({timeout:1000})
    assert.equal(await revision.count(),1)
    const pending=model.getByText('待确认 '+confirmed.pendingConfirmations.total,{exact:true})
    await pending.waitFor({timeout:1000})
    assert.equal(await pending.count(),1)
    for(const name of ['goal','input','tasks']) assert.equal(await model.locator('[data-block="'+name+'"]').count(),1)
    await snapshot('实际独立会话的目标、输入、任务和待确认计数')
    const emptySample=await fresh(async tab=>{
      await tab.route(projection,route=>route.fulfill({status:304}))
      await tab.goto(baseURL,{waitUntil:'domcontentloaded'})
      const sample=await initial(tab,2)
      const empty=panel(tab).getByText('暂无会话投影',{exact:true})
      await empty.waitFor()
      assert.equal(await empty.count(),1)
      assert.equal(await panel(tab).locator('.insp-spec-status, .insp-block [data-task-id]').count(),0)
      assert.doesNotMatch(await panel(tab).locator('#insp-panel').innerText(),/\d/)
      await snapshot('无投影时只读到空态且不显示零任务假数值',tab)
      return sample
    })
    return {session:id,revision:confirmed.revision,pending:confirmed.pendingConfirmations.total,cardId:pendingCard.cardId,emptyHasNumber:false,
      deadlineSamples:{projection:projectionSample,empty:emptySample}}
  }})
  await check({id:'AC-CONV-008-03',scope:'full',title:'右栏加载、错误重试、无投影和未选会话各有一个状态，375px 下两个侧栏都收起',run:async()=>{
    const evidence={}
    await fresh(async tab=>{
      let release
      const hold=new Promise(resolve=>{release=resolve})
      await tab.addInitScript(()=>{
        window.addEventListener('click',event=>{
          const button=event.target.closest?.('aside.inspector button')
          if(button?.textContent?.trim()==='重试') window.simoProjectionRetryClicked=true
        },true)
      })
      const attempts=[]
      await tab.route(projection,async route=>{
        await hold
        const clicked=await tab.evaluate(()=>window.simoProjectionRetryClicked===true)
        attempts.push({clicked,at:Date.now()})
        if(clicked) await route.continue()
        else await route.fulfill({status:500,json:{error:'投影暂不可用'}})
      })
      try {
        await tab.goto(baseURL,{waitUntil:'domcontentloaded'})
        evidence.loadingSample=await initial(tab,0)
        const loading=panel(tab).getByText('右栏加载中…',{exact:true})
        await loading.waitFor({timeout:1000})
        assert.equal(await loading.count(),1)
        evidence.loading=await loading.innerText()
        await snapshot('真实浏览器等待受控投影响应时的加载状态',tab)
      } finally { release() }
      const failed=panel(tab).getByText('右栏加载失败',{exact:true})
      await failed.waitFor({timeout:1000})
      assert.equal(await failed.count(),1)
      evidence.error=await failed.innerText()
      await snapshot('同一投影返回错误后可从右栏重试',tab)
      const [retried]=await Promise.all([
        tab.waitForResponse(response=>projection(new URL(response.url())) && response.status()===200),
        panel(tab).getByRole('button',{name:'重试',exact:true}).click(),
      ])
      const result=await retried.json()
      const recovered=result.projection??result
      assert(attempts.some(attempt=>!attempt.clicked),'failure was requested before the user retried')
      assert(attempts.some(attempt=>attempt.clicked),'a real click released the intercepted fault')
      evidence.requests=attempts
      evidence.recoveredRevision=recovered.revision
      const mainOverview=panel(tab).and(tab.locator('[data-session="main"]'))
      await mainOverview.getByText('rev '+recovered.revision,{exact:true}).waitFor({timeout:1000})
      await snapshot('手动重试读到主会话真实投影',tab)
    })
    await fresh(async tab=>{
      await tab.route(projection,route=>route.fulfill({status:500,json:{error:'投影暂不可用'}}))
      await tab.goto(baseURL,{waitUntil:'domcontentloaded'})
      evidence.errorSample=await initial(tab,1)
    })
    await fresh(async tab=>{
      await tab.route(projection,route=>route.fulfill({status:304}))
      await tab.goto(baseURL,{waitUntil:'domcontentloaded'})
      evidence.emptySample=await initial(tab,2)
      const empty=panel(tab).getByText('暂无会话投影',{exact:true})
      await empty.waitFor({timeout:1000})
      assert.equal(await empty.count(),1)
      evidence.empty=await empty.innerText()
      await snapshot('正常会话暂时没有投影时显示独立空态',tab)
    })
    await fresh(async tab=>{
      await tab.route(url=>url.pathname==='/api/sessions/tree',route=>route.fulfill({status:200,json:{sessions:[],tree:[]}}))
      await tab.goto(baseURL,{waitUntil:'domcontentloaded'})
      evidence.noSessionSample=await initial(tab,3)
      const noSession=panel(tab).getByText('未选择会话',{exact:true})
      await noSession.waitFor({timeout:1000})
      assert.equal(await noSession.count(),1)
      assert.equal(await tab.getByRole('textbox',{name:'消息输入框'}).isDisabled(),true)
      evidence.noSession=await noSession.innerText()
      await snapshot('没有会话时投影和输入都有正确禁用反馈',tab)
    })
    await fresh(async tab=>{
      await tab.goto(baseURL,{waitUntil:'domcontentloaded'})
      evidence.mobileSample=await initial(tab,'mobile')
      const composer=tab.getByRole('textbox',{name:'消息输入框'})
      await composer.waitFor({timeout:1000})
      const mobile=await tab.evaluate(()=>{
        const dimensions=selector=>{
          const item=document.querySelector(selector)
          const {width,height}=item.getBoundingClientRect()
          return {display:getComputedStyle(item).display,width,height}
        }
        return {sidebar:dimensions('aside.sidebar'),inspector:dimensions('aside.inspector'),
          documentWidth:document.documentElement.scrollWidth}
      })
      for(const region of [mobile.sidebar,mobile.inspector]) assert.deepEqual(region,{display:'none',width:0,height:0})
      assert(Math.abs(mobile.documentWidth-375)<=1)
      assert(await composer.isVisible())
      assert.equal(await composer.isEnabled(),true)
      evidence.mobile=mobile
      await snapshot('375px 页面无溢出且输入框仍可用',tab)
    },{width:375,height:812})
    return evidence
  }})
}
