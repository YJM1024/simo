import assert from 'node:assert/strict'

export async function run({page,baseURL,check,snapshot}) {
  const active=id=>page.locator('.session-row.is-active[data-session-id="'+id+'"]')
  const rows=page.locator('.conversation-scroll article.msg[data-message-id]')
  const ticks=page.getByRole('navigation',{name:'消息时间轴'}).locator('.tl-bar')
  const timeline=page.getByRole('navigation',{name:'消息时间轴'})
  const scroll=page.locator('.conversation-scroll')
  const textbox=page.getByRole('textbox',{name:'消息输入框'})
  const history=id=>'/api/sessions/'+id+'/messages?scope=all'
  const read=async id=>{
    const response=await page.request.get(baseURL+history(id))
    assert.equal(response.status(),200)
    return (await response.json()).messages
  }
  const waitCount=async(selector,count)=>{
    try {
      await page.waitForFunction(({selector,count})=>document.querySelectorAll(selector).length===count,{selector,count})
    } catch(error) {
      error.observed={expected:count,actual:await page.locator(selector).count(),selector}
      throw error
    }
  }
  const switchTo=async id=>{
    await page.locator('.session-row[data-session-id="'+id+'"] .session-title').click()
    await active(id).waitFor()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
  }
  const create=async(parentId,title)=>{
    const response=await page.request.post(baseURL+'/api/sessions',{data:{parentId,title}})
    assert.equal(response.status(),201)
    const {session}=await response.json()
    assert.equal(session.parentId,parentId)
    return session.id
  }
  const send=async(id,index,label)=>{
    const text=label+'第'+index+'轮问候。'+'今天阳光很好，我们在笔记里写下这段普通的问候。'.repeat(10)
    const response=page.waitForResponse(async result=>{
      if (result.request().method()!=='POST' || new URL(result.url()).pathname!=='/api/chat') return false
      return result.request().postDataJSON().sessionId===id
    })
    await textbox.fill(text)
    await page.getByRole('button',{name:'发送',exact:true}).click()
    assert.equal((await response).status(),202)
    await page.locator('.conversation-scroll article.msg.from-agent[data-session-id="'+id+'"]').nth(index-1)
      .locator('.msg-text').filter({hasText:/\S/}).waitFor({timeout:20000})
    await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden'})
  }
  const firstTurn=async(id,text)=>{
    const response=await page.request.post(baseURL+'/api/chat',{data:{sessionId:id,text}})
    assert.equal(response.status(),202)
    await page.getByRole('button',{name:'刷新会话',exact:true}).click()
    await switchTo(id)
    await page.locator('.conversation-scroll article.msg.from-agent[data-session-id="'+id+'"]')
      .locator('.msg-text').filter({hasText:/\S/}).waitFor({timeout:20000})
    await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden'})
  }
  let prepared
  await check({id:'AC-CONV-007-01',scope:'full',title:'两级十二条真实祖先消息有序且不重复，逐条生成时间轴，键盘定位、切换清链及滚动恢复',run:async()=>{
    await active('main').waitFor()
    for (let index=1;index<=3;index++) await send('main',index,'根会话')
    const parent=await create('main','验收上级')
    await firstTurn(parent,'你好，验收上级第一轮。')
    for (let index=2;index<=3;index++) await send(parent,index,'上级会话')
    const leaf=await create(parent,'验收子会话')
    await firstTurn(leaf,'你好，验收子会话本地记录。')
    prepared={parent,leaf}
    assert.equal(await active(leaf).getAttribute('data-depth'),'2')
    const local=await read(leaf)
    assert.equal(local.length,2)
    const loaded=[]
    for(const id of [parent,'main']) {
      const response=page.waitForResponse(result=>result.status()===200 &&
        result.url()===baseURL+history(id) && result.request().method()==='GET')
      await page.getByRole('button',{name:/^显示上级会话/}).click()
      const messages=(await (await response).json()).messages
      assert.equal(messages.length,6)
      assert(messages.every(message=>message.sessionId===id))
      loaded.unshift(...messages)
      await waitCount('.conversation-scroll article.msg[data-message-id]',local.length+loaded.length)
    }
    const all=[...loaded,...local]
    const ids=all.map(message=>message.id)
    assert.equal(new Set(ids).size,14)
    const inversions=loaded.filter((message,index)=>index>0 && loaded[index-1].at>message.at)
    assert.deepEqual(inversions,[])
    assert.deepEqual(await rows.evaluateAll(nodes=>nodes.map(node=>node.dataset.messageId)),ids)
    assert.equal(await ticks.count(),ids.length)
    assert.equal(await page.locator('.is-ancestor-session .tl-bar').count(),12)
    await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))))
    await ticks.last().focus()
    await page.keyboard.press('Home')
    assert.equal(await ticks.first().evaluate(node=>document.activeElement===node),true)
    await page.keyboard.press('ArrowRight')
    assert.equal(await ticks.nth(1).evaluate(node=>document.activeElement===node),true)
    await page.keyboard.press('Enter')
    await ticks.nth(1).and(page.locator('[aria-current="true"]')).waitFor()
    await page.waitForFunction(id=>{
      const message=document.querySelector('[data-timeline-message="'+id+'"]')
      const frame=document.querySelector('.conversation-scroll')
      const bounds=message.getBoundingClientRect()
      const viewport=frame.getBoundingClientRect()
      return bounds.bottom>viewport.top && bounds.top<viewport.bottom
    },ids[1]).catch(async error=>{
      error.observed={keyboardMessage:ids[1],target:await page.locator('[data-timeline-message="'+ids[1]+'"]').boundingBox(),
        frame:await scroll.boundingBox(),scrollTop:await scroll.evaluate(node=>node.scrollTop)}
      throw error
    })
    await snapshot('两级祖先时间轴和键盘定位的来源消息')
    await switchTo('main')
    await waitCount('.conversation-scroll article.msg[data-message-id]',6)
    assert.equal(await page.locator('.is-ancestor-session .tl-bar').count(),0)
    assert.deepEqual(await rows.evaluateAll(nodes=>nodes.map(node=>node.dataset.sessionId)),Array(6).fill('main'))
    const bounds=await scroll.boundingBox()
    assert(bounds)
    await page.mouse.move(bounds.x+bounds.width/2,bounds.y+bounds.height/2)
    await page.mouse.wheel(0,-160)
    await page.waitForFunction(()=>{
      const node=document.querySelector('.conversation-scroll')
      return node.scrollTop>0 && node.scrollHeight-node.clientHeight-node.scrollTop>64
    })
    const scrollTarget=await scroll.evaluate(node=>node.scrollTop)
    await snapshot('根会话滚动到中部')
    await switchTo(leaf)
    await waitCount('.conversation-scroll article.msg[data-message-id]',2)
    assert.equal(await page.locator('.is-ancestor-session .tl-bar').count(),0)
    await snapshot('切回子会话只保留本会话消息')
    await switchTo('main')
    await waitCount('.conversation-scroll article.msg[data-message-id]',6)
    await page.waitForFunction(position=>Math.abs(document.querySelector('.conversation-scroll')?.scrollTop-position)<=2,scrollTarget)
      .catch(async error=>{
        error.observed={scrollTarget,restored:await scroll.evaluate(node=>node.scrollTop),
          range:await scroll.evaluate(node=>node.scrollHeight-node.clientHeight),
          currentSession:'main',ancestorCount:await page.locator('.is-ancestor-session .tl-bar').count()}
        throw error
      })
    const restored=await scroll.evaluate(node=>node.scrollTop)
    await snapshot('返回根会话恢复真实滚动位置')
    return {sessions:['main',parent,leaf],ancestorMessageIds:ids.slice(0,12),displayedMessages:ids.length,keyboardMessage:ids[1],scrollTarget,restored}
  }})
  await check({id:'AC-CONV-007-02',scope:'full',title:'上级历史的三类反馈均不串会话，实际时间轴整列的 18 个点、19 次扫描及列外点均准确',run:async()=>{
    assert(prepared,'应先准备真实父子会话')
    const {parent,leaf}=prepared
    const url=baseURL+history(parent)
    const open=page.getByRole('button',{name:/^显示上级会话/})
    const error=page.locator('.conversation-scroll [role="alert"]').filter({hasText:'消息过多，暂不能完整加载'})
    const hint=page.locator('.conversation-scroll [role="status"]').filter({hasText:'无权读取该上级会话'})
    const timed=async(locator,act)=>{
      const started=performance.now()
      await act()
      await locator.waitFor({timeout:900})
      const delay=performance.now()-started
      assert(delay<=900,'上级反馈超出 900ms：'+delay)
      return Math.round(delay)
    }
    const reply=(status,error)=>route=>route.fulfill({status,json:{error}})
    const oversized=reply(413,'message limit')
    await switchTo('main')
    await switchTo(leaf)
    const localCount=(await read(leaf)).length
    await waitCount('.conversation-scroll article.msg[data-message-id]',localCount)
    await page.route(url,oversized)
    const tooManyMs=await timed(error,()=>open.click())
    assert.equal(await error.count(),1)
    assert.equal(await rows.count(),localCount)
    await snapshot('上级 413 保留当前对话并展示再次加载入口')
    await page.unroute(url,oversized)
    const recovered=page.waitForResponse(response=>response.url()===url && response.status()===200)
    await open.click()
    const parentRows=(await (await recovered).json()).messages
    await waitCount('.conversation-scroll article.msg[data-message-id]',localCount+parentRows.length)
    assert.equal(await error.count(),0)
    await snapshot('同一个上级入口重试读取真实父会话历史')

    const geometry=await timeline.evaluate(node=>{
      const {x,y,width,height}=node.getBoundingClientRect()
      const centres=[...node.querySelectorAll('.tl-bar')].map(tick=>{
        const rect=tick.getBoundingClientRect()
        return rect.y+rect.height/2
      })
      return {x,y,width,height,centres}
    })
    assert.equal(Math.round(geometry.width),44)
    const {x,width,centres}=geometry
    const ids=await rows.evaluateAll(nodes=>nodes.map(node=>node.dataset.messageId))
    assert.equal(ids.length,centres.length)
    const hit=async(horizontal,vertical,index)=>{
      const started=performance.now()
      await page.mouse.click(horizontal,vertical)
      await ticks.nth(index).and(page.locator('[aria-current="true"]')).waitFor({timeout:900})
      await page.waitForFunction(id=>{
        const item=document.querySelector('[data-timeline-message="'+id+'"]').getBoundingClientRect()
        const frame=document.querySelector('.conversation-scroll').getBoundingClientRect()
        return item.bottom>frame.top && item.top<frame.bottom
      },ids[index],{timeout:900})
      const delay=Math.round(performance.now()-started)
      assert(delay<=900,'时间轴定位超出 900ms：'+delay)
      return {x:horizontal,y:vertical,index,delay}
    }
    const matrix=[]
    for(const offset of [1,Math.floor(width/2),width-2]) {
      for(let i=0;i<6;i++) matrix.push(await hit(x+offset,centres[i],i))
    }
    const scan=[]
    const first=centres[0]-6,last=centres.at(-1)+6
    for(let i=0;i<19;i++) {
      const y=Math.round(first+i*(last-first)/18)
      const nearest=centres.reduce((best,point,index)=>Math.abs(point-y)<Math.abs(centres[best]-y)?index:best,0)
      scan.push(await hit(x+2,y,nearest))
    }
    const current=await ticks.evaluateAll(nodes=>nodes.findIndex(node=>node.getAttribute('aria-current')==='true'))
    await page.mouse.click(x+width+1,centres[0])
    assert.equal(await ticks.evaluateAll(nodes=>nodes.findIndex(node=>node.getAttribute('aria-current')==='true')),current)
    await snapshot('时间轴两侧和刻度间隙的真实定位结果')

    await switchTo('main')
    await switchTo(leaf)
    const forbidden=reply(403,'access denied')
    await page.route(url,forbidden)
    const deniedMs=await timed(hint,()=>open.click())
    assert.equal(await hint.count(),1)
    assert.doesNotMatch(await hint.innerText(),/失败|错误/)
    await send(leaf,2,'读取父会话受限后的当前会话')
    await snapshot('一次非阻断中性提示与当前会话正常发送')
    await switchTo('main')
    assert.equal(await hint.count(),0)
    await switchTo(leaf)
    await timed(hint,()=>open.click())
    assert.equal(await hint.count(),1)
    await page.unroute(url,forbidden)

    await switchTo('main')
    await switchTo(leaf)
    const empty=route=>route.fulfill({status:200,json:{messages:[]}})
    await page.route(url,empty)
    const received=page.waitForResponse(response=>response.url()===url && response.status()===200)
    await open.click()
    assert.deepEqual((await (await received).json()).messages,[])
    await page.getByRole('button',{name:/^显示上级会话：主会话/}).waitFor({timeout:900})
    assert.equal(await hint.count(),0)
    assert.equal(await error.count(),0)
    assert.equal(await rows.count(),localCount+2)
    await page.unroute(url,empty)
    await snapshot('空上级静默并可继续获取下一级真实祖先')
    return {parent,leaf,tooManyMs,deniedMs,geometry,matrix,scan,outsideKeepsIndex:current}
  }})
}
