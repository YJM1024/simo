import assert from 'node:assert/strict'
import path from 'node:path'
import {readFileSync} from 'node:fs'
import {DatabaseSync} from 'node:sqlite'
import {installDeadlineSampler, responseEpochMs} from './deadline-sample.mjs'

export async function run({ page, check, snapshot }) {
  const context = page.context()
  await page.addInitScript(installDeadlineSampler)
  const composer = page.getByRole('textbox', { name: '消息输入框' })
  const card = page.locator('.conversation-scroll [data-kind="card"]').filter({ hasText: '签收回执' })
  const create = page.getByRole('button', { name: '新建会话', exact: true }).first()
  const selected = page.locator('.session-row.is-active')
  await page.addInitScript(()=>{
    window.cardAcceptanceFrames=[]
    const NativeWebSocket=window.WebSocket
    window.WebSocket=class extends NativeWebSocket {
      constructor(...args) {
        super(...args)
        if(new URL(this.url).pathname!=='/api/ws')return
        this.addEventListener('message',event=>{
          try { window.cardAcceptanceFrames.push({epochMs:performance.timeOrigin+performance.now(),frame:JSON.parse(event.data)}) }
          catch { /* websocket control frame */ }
        })
      }
    }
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
      Object.defineProperty(navigator.clipboard,'writeText',{configurable:true,value:()=>{window.copyDeniedAt=performance.now();return Promise.reject(new DOMException('Permission denied','NotAllowedError'))}})
      const native=document.execCommand
      document.execCommand=function(command,...args){
        if(command!=='copy')return native.call(this,command,...args)
        window.copyFallbackCalls.push({command,at:performance.now()})
        return false
      }
    })
    await copy.click()
    const copyTiming=await own.evaluate(article=>{
      const read=()=>({label:article.querySelector('.msg-copy')?.textContent,
        fallback:window.copyFallbackCalls.map(call=>call.command),fallbackAfterMs:window.copyFallbackCalls[0]?.at-window.copyDeniedAt})
      return window.simoDeadlineSample(window.copyDeniedAt,500,read,
        value=>value.label==='复制失败'&&value.fallback.length===1&&value.fallback[0]==='copy'&&value.fallbackAfterMs>=0&&value.fallbackAfterMs<=500)
    })
    await snapshot('剪贴板拒绝与降级失败后只显示复制失败')
    await card.getByLabel('签收人').fill('杨师傅')
    const match=url=>/^\/api\/cards\/[^/]+\/actions\/confirm$/.test(url.pathname)
    let writes=0, cardTiming
    const routeHandler=async route=>{
      if(route.request().method()!=='POST')return route.continue()
      if(++writes===1)return route.fulfill({status:500,json:{error:{message:'本次提交暂时失败'}}})
      return route.continue()
    }
    await page.route(match,routeHandler)
    try {
      const failed=page.waitForResponse(r=>match(new URL(r.url()))&&r.status()===500)
      await card.getByRole('button',{name:'确认'}).click()
      const origin=await responseEpochMs(page,await failed)
      cardTiming=await card.evaluate((node,epoch)=>{
        const read=()=>({alerts:node.querySelectorAll('[role=alert]').length,
          input:node.querySelector('input')?.value,error:node.querySelector('[role=alert]')?.textContent})
        return window.simoDeadlineSample(epoch-performance.timeOrigin,500,read,
          value=>value.alerts===1 && value.input==='杨师傅' && Boolean(value.error))
      },origin)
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
    return {session,receiptId,...evidence,writes,copyTiming,cardTiming}
  }})
  await check({id:'AC-CONV-004-03',scope:'full',title:'旧版真实卡片操作经迁移保留内部标记，历史接口、实时订阅和界面不泄露内容，编辑端点明确拒绝',run:async()=>{
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    const framesBeforeReload=await page.evaluate(()=>window.cardAcceptanceFrames)
    await page.reload()
    const loadSample=await page.evaluate(async ({session,receiptId,hidden})=>{
      const load=performance.getEntriesByType('navigation')[0]?.loadEventStart
      const ledger={}
      function readHistory(key,url) {
        return fetch(url).then(async response=>{
          const body=await response.json()
          const rows=body.messages
          ledger[key]={status:response.status,afterMs:performance.now()-load,count:rows.length,
            card:rows.some(row=>row.id===receiptId),unexpectedRoles:rows.filter(row=>!['user','agent','assistant'].includes(row.role)).length,
            hidden:rows.filter(row=>row.internal||hidden.some(h=>h.id===row.id||h.text===row.text)).length}
        })
      }
      const id=encodeURIComponent(session)
      const requests=Promise.all([
        readHistory('messages','/api/messages?sessionId='+id+'&limit=100'),
        readHistory('sessionMessages','/api/sessions/'+id+'/messages/all'),
        fetch('/api/messages/'+encodeURIComponent(receiptId)+'/edit',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text:'不应替换原文'})})
          .then(async response=>{const body=await response.json();ledger.edit={status:response.status,code:body.error?.code,afterMs:performance.now()-load}})
      ]).catch(error=>{ledger.failure=String(error)})
      const sample=await window.simoDeadlineSample(load,1000,()=>{
        const timeline=document.querySelector('.conversation-scroll')
        const article=[...(timeline?.querySelectorAll('article')||[])].find(row=>row.dataset.messageId===receiptId)
        const cards=article?.querySelectorAll('[data-kind=card]')
        return {session:article?.dataset.sessionId,cards:cards?.length||0,state:cards?.[0]?.querySelector('.state')?.textContent,
          hidden:timeline ? hidden.filter(h=>[...timeline.querySelectorAll('article')].some(row=>row.dataset.messageId===h.id)||timeline.innerText.includes(h.text)).length : null,
          editors:timeline?.querySelectorAll('[contenteditable=true]').length,
          editButtons:timeline?[...timeline.querySelectorAll('button')].filter(b=>/编辑消息/.test(b.getAttribute('aria-label')||b.textContent)).length:null}
      },s=>s.session===session&&s.cards===1&&s.state?.includes('submitted')&&s.hidden===0&&s.editors===0&&s.editButtons===0)
      const atDeadline=structuredClone(ledger)
      const frameCutoff=performance.timeOrigin+load+1000
      const liveFrames=window.cardAcceptanceFrames.filter(record=>record.epochMs<=frameCutoff)
      await requests
      return {...sample,http:atDeadline,liveFrames}
    },{session,receiptId,hidden})
    for(const key of ['messages','sessionMessages']) {
      const item=loadSample.http[key]
      assert(item?.status===200&&item.card&&item.hidden===0&&item.unexpectedRoles===0&&item.afterMs<=1000,JSON.stringify(loadSample))
    }
    const edit=loadSample.http.edit
    assert(edit?.status===400&&edit.code==='edit_disabled'&&edit.afterMs<=1000,JSON.stringify(loadSample))
    const cutoff=loadSample.triggerEpochMs+1000
    const sampledFrames=[...framesBeforeReload,...loadSample.liveFrames].filter(record=>record.epochMs<=cutoff)
    delete loadSample.liveFrames
    const raw=sampledFrames.map(({frame})=>JSON.stringify(frame))
    assert(raw.some(frame=>frame.includes(receiptId)),'截止load+1秒的真实订阅应包括本次卡片')
    for(const item of hidden) assert(!raw.some(frame=>frame.includes(item.id)||frame.includes(item.text)),'内部消息出现在 WS')
    const evidence=await readbacks()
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
    return {session,receiptId,...evidence,loadSample,wsFrames:sampledFrames.length,wsFramesAfterLoad:sampledFrames.filter(r=>r.epochMs>=loadSample.triggerEpochMs).length,editResponse:400,apiInternal:0,wsInternal:0,uiInternal:0,ordinaryQuoteSession:quotedSession}
  }})
}
