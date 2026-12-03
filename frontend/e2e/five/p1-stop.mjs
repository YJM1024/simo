import assert from 'node:assert/strict'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { setTimeout as wait } from 'node:timers/promises'

const box=page=>page.getByRole('textbox',{name:'消息输入框'})
const stop=page=>page.getByRole('button',{name:'停止',exact:true})

function watchSocket(page) {
  const wire=[]
  page.on('websocket',socket=>{
    for(const [event,direction] of [['framesent','sent'],['framereceived','received']]) {
      socket.on(event,({payload})=>{
        try { wire.push({...JSON.parse(String(payload)),direction,at:Date.now()}) }
        catch { /* Transport control frames are not JSON. */ }
      })
    }
  })
  return wire
}

async function until(read, description) {
  const expires=Date.now()+10000
  while(Date.now()<expires) {
    const value=await read()
    if(value) return value
    await wait(20)
  }
  throw new Error(description)
}

export async function run({page,context,baseURL,check,snapshot}) {
  const fixture=new URL(process.env.SIMO_BASE_URL)
  assert.equal(fixture.hostname,'127.0.0.1')
  const streams=async()=>{
    const result=await fetch(new URL('/acceptance/streams',fixture),{signal:AbortSignal.timeout(2000)})
    assert.equal(result.status,200)
    return result.json()
  }
  const rootWire=watchSocket(page)
  const network=await context.newCDPSession(page)
  let chromeWallOffset, nativeStop
  network.on('Network.requestWillBeSent',event=>{
    if (new URL(event.request.url).origin===baseURL) chromeWallOffset=event.wallTime-event.timestamp
  })
  network.on('Network.webSocketFrameSent',event=>{
    if(!chromeWallOffset) return
    try {
      const frame=JSON.parse(event.response.payloadData)
      if(frame.type==='correct') nativeStop={messageId:frame.data.messageId,at:(event.timestamp+chromeWallOffset)*1000}
    } catch { /* Transport control frames are not JSON. */ }
  })
  await network.send('Network.enable')
  await page.reload()
  await page.locator('aside.inspector[data-session="main"]').waitFor()
  const separate=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
  const other=await separate.newPage()
  const otherWire=watchSocket(other)
  const user=(tab,label)=>tab.locator('.conversation-scroll .from-user').filter({hasText:label})
  const streaming=tab=>tab.locator('.conversation-scroll .from-agent').filter({hasText:'已开始本次流式查看。'})
  const start=async(tab,label)=>{
    await box(tab).fill(label)
    const isChat=request=>new URL(request.url()).pathname==='/api/chat' && request.method()==='POST'
    const posted=tab.waitForResponse(res=>isChat(res.request()))
    let sentAt
    const record=request=>{ if(isChat(request)) sentAt=Date.now() }
    tab.on('request',record)
    try {
      await tab.getByRole('button',{name:'发送',exact:true}).click()
      await user(tab,label).waitFor({timeout:500})
      const visibleAt=Date.now()
      const response=await posted
      assert.equal(response.status(),202)
      assert(sentAt)
      return {messageId:(await response.json()).messageId,firstBubbleMs:visibleAt-sentAt}
    } finally { tab.off('request',record) }
  }
  let stopFrame, ended, idle, target, persisted
  try {
    await check({id:'AC-CONV-005-01',scope:'full', title:'真实发送只产生一条消息，按消息停止该流并让另一会话独立流完成',run:async()=>{
      await other.goto(baseURL)
      await other.getByRole('button',{name:'新建会话',exact:true}).first().click()
      const chosen=other.locator('.session-row.is-active:not([data-session-id="main"])')
      await chosen.waitFor()
      const child=await chosen.getAttribute('data-session-id')
      await other.locator('aside.inspector[data-session="'+child+'"]').waitFor()
      const survivorText='你好，并行查看 QA-STOP-SURVIVOR'
      const survivor=await start(other,survivorText)
      await streaming(other).waitFor()
      survivor.replyId=await streaming(other).getAttribute('data-message-id')
      const prompt='你好，待停止查看 QA-STOP-TARGET'
      target=await start(page,prompt)
      await streaming(page).waitFor()
      target.replyId=await streaming(page).getAttribute('data-message-id')
      assert(target.messageId && target.replyId && survivor.replyId && target.replyId!==survivor.replyId)
      assert(target.firstBubbleMs<=500 && survivor.firstBubbleMs<=500)
      assert.equal(await user(page,prompt).count(),1)
      const before=await streams()
      assert(before.TARGET?.openedAt && before.SURVIVOR?.openedAt)
      assert.equal(before.TARGET.disconnectedAt,null)
      assert.equal(before.SURVIVOR.disconnectedAt,null)
      await snapshot('原会话两个流均已开始')
      await snapshot('并行会话正在接收真实流',other)
      const cursor=rootWire.length
      await stop(page).click()
      stopFrame=await until(()=>rootWire.slice(cursor).find(item=>item.type==='correct'&&item.direction==='sent'),'Chrome did not send correct')
      assert.equal(stopFrame.data.sessionId,'main')
      assert.equal(stopFrame.data.messageId,target.replyId)
      ended=await until(()=>rootWire.slice(cursor).find(item=>item.type==='reply.retracted'&&item.data?.id===target.replyId),'No real retracted event')
      target.upstreamClosedAt=await until(async()=> (await streams()).TARGET?.disconnectedAt,'Target upstream connection stayed open')
      assert.equal((await streams()).SURVIVOR.disconnectedAt,null)
      const released=await fetch(new URL('/acceptance/release-survivor',fixture),{method:'POST',signal:AbortSignal.timeout(2000)})
      assert.equal(released.status,204)
      await other.locator('.conversation-scroll .from-agent').filter({hasText:'并行查看继续完成。'}).waitFor()
      await stop(other).waitFor({state:'hidden'})
      assert.equal(await box(other).inputValue(),'')
      assert.equal(await user(other,survivorText).count(),1)
      const otherDelta=otherWire.filter(item=>item.direction==='received' && item.at>=stopFrame.at && item.type==='reply.delta' && item.data?.id===survivor.replyId)
      assert(otherDelta.some(item=>item.data.delta.includes('并行查看继续完成。')))
      const otherDone=otherWire.find(item=>item.type==='reply.done'&&item.data?.id===survivor.replyId)
      assert.equal(otherDone?.data?.status,'done')
      await stop(page).waitFor({state:'hidden'})
      assert.equal(await box(page).inputValue(),'')
      assert.equal(await user(page,prompt).count(),1)
      const targetDelta=rootWire.slice(rootWire.indexOf(stopFrame)+1).filter(item=>
        ['reply.delta','message.delta'].includes(item.type) && (item.data?.id===target.replyId || item.data?.messageId===target.replyId))
      assert.equal(targetDelta.length,0)
      await snapshot('原会话已停止且输入为空')
      await snapshot('独立会话在停止事件后完成',other)
      return {target,survivor,otherDeltasAfterStop:otherDelta.length,targetDeltasAfterStop:targetDelta.length}
    }})
    await check({id:'AC-CONV-005-02',scope:'full',title:'确认上游流及时关闭、两类增量归零、落库无回复正文以及撤回先于 idle',run:async()=>{
      assert(stopFrame && ended && target?.upstreamClosedAt)
      idle=await until(()=>rootWire.slice(rootWire.indexOf(stopFrame)+1).find(item=>item.type==='status'&&item.data?.state==='idle'),'No idle event after Chrome stop')
      assert(rootWire.indexOf(ended)<rootWire.indexOf(idle),'The retraction must be published before idle')
      await wait(Math.max(0,stopFrame.at+2000-Date.now()))
      const late=rootWire.slice(rootWire.indexOf(stopFrame)+1).filter(item=>['reply.delta','message.delta'].includes(item.type)
        && (item.data?.id===target.replyId || item.data?.messageId===target.replyId))
      assert.deepEqual(late,[])
      const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
      try {
        persisted=archive.prepare('SELECT id,session_id,status,text FROM messages WHERE id=?').get(target.replyId)
      } finally { archive.close() }
      assert.equal(persisted?.status,'retracted')
      assert.equal(persisted.session_id,'main')
      assert.equal(persisted.text,'','Reply text must not survive in SQLite')
      await box(page).fill('停止后继续输入')
      assert(await page.getByRole('button',{name:'发送',exact:true}).isEnabled())
      await snapshot('撤回后的原会话已空闲且可输入')
      assert.equal(nativeStop?.messageId,target.replyId,'Chrome DevTools did not record the target stop frame')
      const upstreamCloseMs=target.upstreamClosedAt-nativeStop.at
      const observed={stopFrame,nativeStop,ended,idle,lateDeltas:late.length,persisted,observationMs:Date.now()-stopFrame.at,
        upstreamCloseMs,clock:'Chrome DevTools WebSocket 发送时间与本机 SSE 连接关闭时间使用统一墙钟'}
      if(upstreamCloseMs<0 || upstreamCloseMs>10) {
        const error=new Error('实际停止帧到上游连接关闭未落在 0–10ms：'+upstreamCloseMs.toFixed(3)+'ms')
        error.observed=observed
        throw error
      }
      return observed
    }})
  } finally {
    await network.detach()
    await separate.close()
  }
}
