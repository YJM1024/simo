import assert from 'node:assert/strict'
import path from 'node:path'
import {readFileSync} from 'node:fs'
import {DatabaseSync} from 'node:sqlite'

export async function run({ page, check, snapshot }) {
  const context = page.context()
  const composer = page.getByRole('textbox', { name: '消息输入框' })
  const card = page.locator('.conversation-scroll [data-kind="card"]').filter({ hasText: '签收回执' })
  const create = page.getByRole('button', { name: '新建会话', exact: true }).first()
  const selected = page.locator('.session-row.is-active')
  const frames=[]
  page.on('websocket',socket=>{
    if(new URL(socket.url()).pathname!=='/api/ws')return
    socket.on('framereceived',({payload})=>{
      try{frames.push(JSON.parse(String(payload)))}catch{ /* WebSocket control frame */ }
    })
  })
  const history=JSON.parse(readFileSync(new URL('./fixtures/legacy-card.json',import.meta.url),'utf8'))
  let session,receiptId,hidden
  const original = '请发一张回执表单，让我填写签收人。'
  const timeline = page.locator('.conversation-scroll')
  async function readbacks(){
    const database=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    try {
      hidden=database.prepare('SELECT id,text FROM messages WHERE session_id=? AND internal=1').all(session)
      assert(hidden.some(message=>message.id===history.sourceControlMessageId && message.text.startsWith('[卡片操作]')),'旧版实际卡片提交的控制输入应在升级后标记为内部')
    }finally{database.close()}
    const actual=await page.request.get(new URL('/api/messages',page.url()).href,{params:{sessionId:session,limit:100}})
    assert.equal(actual.status(),200)
    const {messages}=await actual.json()
    assert(messages.some(message=>message.id===receiptId))
    assert(!messages.some(message=>message.internal||hidden.some(item=>item.id===message.id||item.text===message.text)))
    return {publicMessages:messages.length,hiddenRows:hidden.map(({id})=>id),legacyRevision:history.sourceRevision}
  }
  await check({id:'AC-CONV-004-02',scope:'full',title:'复制被拒后降级一次、回执提交500保留输入、重试成功且隐藏控制消息不进入历史',run:async()=>{
    await page.reload()
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    await page.locator('.session-row.is-active[data-session-id="main"]').waitFor()
    session = await selected.getAttribute('data-session-id')
    await composer.fill(original)
    await composer.press('Enter')
    await card.getByLabel('签收人').waitFor({timeout:30000})
    receiptId = await card.locator('xpath=ancestor::article[1]').getAttribute('data-message-id')
    const own = timeline.locator('article.from-user').filter({hasText:original})
    await context.grantPermissions(['clipboard-read','clipboard-write'], {origin:new URL(page.url()).origin})
    const copy = own.getByRole('button',{name:'复制消息'})
    await copy.click()
    await copy.filter({hasText:'已复制'}).waitFor()
    assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),original)
    await page.evaluate(()=>{
      window.copyFallbackCalls=[]
      Object.defineProperty(navigator.clipboard,'writeText',{configurable:true,value:()=>Promise.reject(new DOMException('Permission denied','NotAllowedError'))})
      const native=document.execCommand
      document.execCommand=function(command,...args){
        if(command!=='copy')return native.call(this,command,...args)
        window.copyFallbackCalls.push(command)
        return false
      }
    })
    await copy.click()
    await copy.filter({hasText:'复制失败'}).waitFor()
    await page.waitForTimeout(500)
    assert.deepEqual(await page.evaluate(()=>window.copyFallbackCalls),['copy'])
    assert.equal(await own.getByText('已复制',{exact:true}).count(),0)
    await snapshot('剪贴板拒绝与降级失败后只显示复制失败')
    await card.getByLabel('签收人').fill('杨师傅')
    const match=url=>/^\/api\/cards\/[^/]+\/actions\/confirm$/.test(url.pathname)
    let writes=0
    const routeHandler=async route=>{
      if(route.request().method()!=='POST')return route.continue()
      if(++writes===1)return route.fulfill({status:500,json:{error:{message:'本次提交暂时失败'}}})
      return route.continue()
    }
    await page.route(match,routeHandler)
    try {
      const failed=page.waitForResponse(r=>match(new URL(r.url()))&&r.status()===500)
      await card.getByRole('button',{name:'确认'}).click()
      await failed
      await card.getByRole('alert').waitFor()
      await page.waitForTimeout(500)
      assert.equal(await card.getByRole('alert').count(),1)
      assert.equal(await card.getByLabel('签收人').inputValue(),'杨师傅')
      await snapshot('真实页面收到500后保留原字段及唯一错误')
      await card.getByRole('button',{name:'重试'}).click()
      await card.locator('.state').filter({hasText:'submitted'}).waitFor()
      assert.equal(await card.getByRole('alert').count(),0)
      assert.equal(writes,2)
    }finally{await page.unroute(match,routeHandler)}
    const evidence=await readbacks()
    await create.click()
    await page.locator('.session-row.is-active:not([data-session-id="main"])').waitFor()
    await page.getByRole('button',{name:/显示上级会话/}).click()
    await card.getByLabel('签收人').waitFor()
    assert(await card.getByLabel('签收人').isDisabled())
    assert(await card.getByRole('button',{name:'确认'}).isDisabled())
    await snapshot('恢复后已提交的回执在子会话只读')
    return {session,receiptId,...evidence,writes,clipboardFallbackCalls:1}
  }})
  await check({id:'AC-CONV-004-03',scope:'full',title:'旧版真实卡片操作经迁移保留内部标记，历史接口、实时订阅和界面不泄露内容，编辑端点明确拒绝',run:async()=>{
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    await page.reload()
    await card.locator('.state').filter({hasText:'submitted'}).waitFor()
    await page.waitForTimeout(1000)
    const evidence=await readbacks()
    assert(frames.length>0)
    assert(frames.some(frame=>JSON.stringify(frame).includes(receiptId)),'订阅实际交付了该卡片')
    const raw=frames.map(frame=>JSON.stringify(frame))
    for(const item of hidden){
      assert(!raw.some(frame=>frame.includes(item.id)||frame.includes(item.text)),'内部消息出现在 WS')
      assert.equal(await timeline.locator('article[data-message-id="'+item.id+'"]').count(),0)
      assert(!(await timeline.innerText()).includes(item.text))
    }
    const item = card.locator('xpath=ancestor::article[1]')
    assert.equal(await item.getAttribute('data-session-id'),session)
    assert.equal(await card.count(),1)
    assert(await timeline.locator('[data-kind="card"]').count()>=1)
    assert.equal(await timeline.locator('[contenteditable="true"]').count(),0)
    const edit = await page.request.post(new URL('/api/messages/'+encodeURIComponent(receiptId)+'/edit',page.url()).href,{data:{text:'不应替换原文'}})
    assert.equal(edit.status(),400)
    assert.equal((await edit.json()).error.code,'edit_disabled')
    await snapshot('公开消息与原卡片完整可见、内部事件不可见')
    await create.click()
    const child=page.locator('.session-row.is-active:not([data-session-id="main"])')
    await child.waitFor()
    const quotedSession=await child.getAttribute('data-session-id')
    const quote='我主动把以下历史示例作为普通说明引用：'+hidden[0].text
    await composer.fill(quote)
    await page.getByRole('button',{name:'发送',exact:true}).click()
    const authored=timeline.locator('article.from-user').getByText(quote,{exact:true})
    await authored.waitFor()
    await page.reload()
    await authored.waitFor()
    const read=await page.request.get(new URL('/api/messages',page.url()).href,{params:{sessionId:quotedSession}})
    assert.equal(read.status(),200)
    assert((await read.json()).messages.some(item=>item.role==='user' && item.text===quote && !item.internal))
    await snapshot('主动引用相同原文的普通用户消息重载后仍在')
    return {session,receiptId,...evidence,wsFrames:frames.length,editResponse:400,apiInternal:0,wsInternal:0,uiInternal:0,ordinaryQuoteSession:quotedSession}
  }})
}
