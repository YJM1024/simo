import assert from 'node:assert/strict'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { readFile, writeFile } from 'node:fs/promises'
import { setTimeout as wait } from 'node:timers/promises'
import {installDeadlineSampler, responseEpochMs} from './deadline-sample.mjs'

const connected=page=>page.locator('.topbar .status').filter({hasText:'已连接'})
const reconnecting=page=>page.locator('.topbar .status').filter({hasText:'重连中'})
const body=page=>page.locator('.conversation-scroll')
const row=(page,id)=>page.locator('.session-row[data-session-id="'+id+'"]')
const active=(page,id)=>row(page,id).and(page.locator('.is-active'))

function installWireSampler() {
  const handles=[]
  const frames=[]
  Object.defineProperty(window,'qaSimoSockets',{value:handles})
  Object.defineProperty(window,'qaSimoSocketFrames',{value:frames})
  window.qaSimoSubscriptionSample=null
  window.WebSocket=new Proxy(window.WebSocket,{
    construct(target,args,newTarget){
      const socket=Reflect.construct(target,args,newTarget)
      if(new URL(socket.url).pathname!=='/api/ws')return socket
      const socketIndex=handles.push(socket)-1
      const record=(direction,payload)=>{
        try {
          const frame=JSON.parse(String(payload))
          const at=performance.now()
          frames.push({direction,at,socketIndex,frame})
          if(direction==='sent'&&frame.type==='subscribe'&&frame.data?.sessionId==='main'&&!window.qaSimoSubscriptionSample){
            const sample=()=>{
              const connected=()=>document.querySelectorAll('.topbar .status').length===1&&
                document.querySelector('.topbar .status')?.textContent.includes('已连接')
              const read=()=>{
                const ids=frames.filter(item=>item.socketIndex===socketIndex&&item.direction==='received'&&
                  Number.isInteger(item.frame.id)&&item.frame.id>0&&item.at<=performance.now()).map(item=>item.frame.id)
                return {socketIndex,visibility:document.visibilityState,focused:document.hasFocus(),connected:connected()?1:0,subscribeCount:frames.filter(item=>item.socketIndex===socketIndex&&
                  item.direction==='sent'&&item.frame.type==='subscribe'&&item.frame.data?.sessionId==='main').length,
                  ids,uniqueCount:new Set(ids).size,strictlyIncreasing:ids.every((id,index)=>index===0||ids[index-1]<id)}
              }
              return window.simoDeadlineSample(at,2000,read,state=>state.connected===1&&state.subscribeCount===1&&
                state.uniqueCount===state.ids.length&&state.strictlyIncreasing,window.qaSimoWakeHost)
            }
            const arm=()=>{
              if(typeof window.simoDeadlineSample!=='function'){requestAnimationFrame(arm);return}
              window.qaSimoSubscriptionSample=sample().then(result=>({result}),error=>({error:String(error)}))
            }
            arm()
          }
        } catch { /* Ignore non-JSON transport frames. */ }
      }
      const send=socket.send.bind(socket)
      socket.send=payload=>{record('sent',payload);return send(payload)}
      socket.addEventListener('message',event=>record('received',event.data))
      return socket
    }
  })
}

function observe(page) {
  const sockets=[]
  page.on('websocket',socket=>{
    if(new URL(socket.url()).pathname!=='/api/ws') return
    const connection={url:socket.url(),received:[],sent:[],closed:false}
    sockets.push(connection)
    for(const [kind,key] of [['framesent','sent'],['framereceived','received']]) {
      socket.on(kind,({payload})=>{
        try { connection[key].push(JSON.parse(String(payload))) }
        catch { /* Discard transport frames. */ }
      })
    }
    socket.on('close',()=>{connection.closed=true})
  })
  return sockets
}

async function until(check,description,timeout=2000) {
  const expires=Date.now()+timeout
  while(Date.now()<expires) {
    const value=check()
    if(value) return value
    await wait(10)
  }
  throw Error(description)
}

function orderedIDs(frames) {
  const ids=frames.filter(frame=>Number.isInteger(frame.id) && frame.id>0).map(frame=>frame.id)
  assert(ids.every((value,index)=>index===0 || ids[index-1]<value),'持久事件 ID 严格递增，重复数必须为 0')
  return ids
}

async function send(page,text) {
  const composer=page.getByRole('textbox',{name:'消息输入框'})
  await composer.fill(text)
  await page.getByRole('button',{name:'发送',exact:true}).click()
  const prompt=body(page).locator('.from-user').filter({hasText:text})
  await prompt.waitFor()
  assert.equal(await prompt.count(),1)
  await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden',timeout:20000})
}

export async function run({page,context,baseURL,check,snapshot,out}) {
  if(process.env.SIMO_TEST_RESTART==='1') {
    await check({id:'AC-SYNC-001-02',scope:'full',title:'实际断线重连、归档拒绝及真实进程崩溃后恢复流式记录',run:async()=>{
      const earlier=path.join(out,'..','p1-wire')
      const before=JSON.parse(await readFile(path.join(earlier,'restart-fixture.json'),'utf8'))
      const crash=JSON.parse(await readFile(path.join(earlier,'crash-observed.json'),'utf8'))
      assert.equal(crash.replyId,before.replyId)
      assert.equal(crash.persistedStatus,'streaming')
      assert.notEqual(String(crash.processId),process.env.SIMO_TEST_SERVER_PID)
      assert(before.reconnectedMs<=5000 && before.reconnectingNodes===1)
      assert.equal(before.archivedErrors,1)
      assert.equal(before.archivedReplyDelta,0)
      const recovered=body(page).locator('.msg[data-message-id="'+before.replyId+'"]')
      const reload=Date.now()
      await page.reload({waitUntil:'commit'})
      await recovered.getByText(/服务重启时检测到未完成的回复/).waitFor({timeout:1000})
      const recoveredMs=Date.now()-reload
      assert(recoveredMs<=1000)
      const response=await page.request.get(baseURL+'/api/sessions/main/messages?scope=all')
      assert.equal(response.status(),200)
      const saved=(await response.json()).messages.find(message=>message.id===before.replyId)
      assert.equal(saved?.status,'failed')
      await snapshot('原生进程中断后的失败回执仍属于原会话')
      return {before,crash,recoveredMs,storedStatus:saved.status,processId:Number(process.env.SIMO_TEST_SERVER_PID)}
    }})
    return
  }
  const online=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
  const other=await online.newPage()
  // Retain native WebSocket references so this acceptance case can close one live
  // connection while leaving the application-owned reconnect and traffic intact.
  // A headless document can coalesce both its timer and animation frame.
  // Prompt each client independently without driving its clock or UI.
  for(const tab of [page,other]) {
    await tab.exposeFunction('qaSimoWakeHost',epoch=>wait(Math.max(0,Math.min(2100,Math.ceil(epoch-Date.now())+1))))
  }
  await page.addInitScript(installDeadlineSampler)
  await page.addInitScript(installWireSampler)
  const a=observe(page)
  const b=observe(other)
  let reconnection,childSession
  try {
    await check({id:'AC-SYNC-001-01',scope:'full',title:'双 Chrome 客户端的持久事件顺序一致，真实断开后 since 完整补发',run:async()=>{
      await page.reload()
      await other.addInitScript(installDeadlineSampler)
      await other.addInitScript(installWireSampler)
      await other.goto(baseURL)
      for(const tab of [page,other]) {
        await connected(tab).waitFor()
        assert.equal(await connected(tab).count(),1)
      }
      const firstA=await until(()=>a.find(socket=>socket.sent.some(frame=>frame.type==='subscribe')),'A did not subscribe')
      const firstB=await until(()=>b.find(socket=>socket.sent.some(frame=>frame.type==='subscribe')),'B did not subscribe')
      const [sampleA,sampleB]=await Promise.all([
        page.evaluate(()=>window.qaSimoSubscriptionSample),
        other.evaluate(()=>window.qaSimoSubscriptionSample)
      ])
      const initial='你好，实时同步验收开始。'
      await send(other,initial)
      await body(page).locator('.from-user').filter({hasText:initial}).waitFor()
      const terminal=await until(()=>firstB.received.find(frame=>frame.type==='reply.done'),'没有收到实时完成事件')
      await until(()=>firstA.received.some(frame=>frame.id===terminal.id),'A did not receive B’s completion')
      const liveA=orderedIDs(firstA.received.filter(frame=>frame.id<=terminal.id))
      const liveB=orderedIDs(firstB.received.filter(frame=>frame.id<=terminal.id))
      assert.deepEqual(liveA,liveB)
      assert(liveA.includes(terminal.id))
      await context.setOffline(true)
      const gap='你好，我在另一端断网时留言。'
      let cursor, tail
      try {
        await page.evaluate(()=>window.qaSimoSockets.find(socket=>socket.readyState===WebSocket.OPEN).close(1000,'isolated acceptance gap'))
        await reconnecting(page).waitFor({timeout:5000})
        assert.equal(await reconnecting(page).count(),1)
        await until(()=>firstA.closed,'A did not actually close its live WebSocket')
        cursor=orderedIDs(firstA.received).at(-1)
        await send(other,gap)
        tail=await until(()=>firstB.received.find(frame=>frame.id>cursor && frame.type==='reply.done'),'B never finished the gap turn')
        assert.equal(await body(page).locator('.from-user').filter({hasText:gap}).count(),0)
        await snapshot('断网客户端仍在重连且无离线期间消息')
      } finally { await context.setOffline(false) }
      const onlineAt=Date.now()
      await connected(page).waitFor({timeout:5000})
      assert.equal(await connected(page).count(),1)
      reconnection={reconnectedMs:Date.now()-onlineAt,reconnectingNodes:1}
      const reopened=await until(()=>a.find(socket=>socket!==firstA && socket.sent.some(frame=>frame.type==='subscribe')),'A did not resubscribe')
      const request=reopened.sent.find(frame=>frame.type==='subscribe')
      assert.equal(request.data.sessionId,'main')
      assert.equal(request.data.since,cursor)
      await until(()=>reopened.received.some(frame=>frame.id===tail.id),'since replay did not deliver the terminal event')
      const period=frames=>frames.filter(frame=>frame.id>cursor && frame.id<=tail.id)
      const emitted=orderedIDs(period(firstB.received))
      const replayed=orderedIDs(period(reopened.received))
      assert(emitted.length>0)
      assert.deepEqual(replayed,emitted)
      const visible=body(page).locator('.from-user').filter({hasText:gap})
      await visible.waitFor()
      assert.equal(await visible.count(),1)
      await snapshot('恢复连接后的唯一消息及已连接状态')
      await snapshot('在线客户端的相同消息顺序',other)
      // Keep the original samples. Establish the real message history and
      // reconnection before reporting any timing failure, so the next checks
      // have their own prerequisites and can still produce valid evidence.
      try {
        assert.equal(sampleA?.error,undefined,sampleA?.error||'A subscribe+2s sample failed')
        assert.equal(sampleB?.error,undefined,sampleB?.error||'B subscribe+2s sample failed')
        for(const sample of [sampleA?.result,sampleB?.result]) {
          assert(sample,'subscribe+2s sample is missing')
          assert(sample.lagMs>=0&&sample.lagMs<=25,'subscription sample exceeded 2s tolerance: '+JSON.stringify(sample))
          assert.equal(sample.state.connected,1)
          assert.equal(sample.state.subscribeCount,1)
          assert.equal(sample.state.uniqueCount,sample.state.ids.length)
          assert.equal(sample.state.strictlyIncreasing,true)
        }
      } catch(error) {
        error.observed={subscriptionSamples:{A:sampleA,B:sampleB},observedLiveIDs:liveA,
          subscribedSince:request.data.since,disconnectedEventIDs:emitted,replayedEventIDs:replayed}
        throw error
      }
      return {session:'main',subscriptionSamples:{A:sampleA.result,B:sampleB.result},observedLiveIDs:liveA,
        subscribedSince:request.data.since,disconnectedEventIDs:emitted,replayedEventIDs:replayed,duplicateCount:0}
    }})
    await check({id:'AC-SYNC-002-01',scope:'full',title:'同源标签跟随当前会话、去重上级历史并持久清除后台消息未读',run:async()=>{
      const peer=await context.newPage()
      try {
        await peer.addInitScript(installDeadlineSampler)
        await other.getByRole('button',{name:'新建会话',exact:true}).first().click()
        const selected=other.locator('.session-row.is-active:not([data-session-id="main"])')
        await selected.waitFor()
        const child=await selected.getAttribute('data-session-id')
        childSession=child
        await send(other,'你好，准备同步工作会话。')
        await row(other,'main').locator('.session-title').click()
        await active(other,'main').waitFor()
        await peer.goto(baseURL)
        for(const tab of [page,peer]) {
          await active(tab,'main').waitFor()
          await row(tab,child).waitFor()
          await connected(tab).waitFor()
        }
        await page.evaluate(()=>{
          const active=()=>document.querySelector('.session-row.is-active')?.dataset.sessionId
          const history=[active()]
          new MutationObserver(()=>{ const current=active();if(current && current!==history.at(-1)) history.push(current) })
            .observe(document.querySelector('.sidebar-scroll'),{childList:true,attributes:true,subtree:true})
          window.qaActiveSequence=history
        })
        const text='你好，后台消息同步标记。'
        const background=await other.request.post(baseURL+'/api/chat',{data:{sessionId:child,text}})
        assert.equal(background.status(),202)
        const {messageId}=await background.json()
        assert(messageId)
        const unread=tab=>row(tab,child).getByLabel('未读')
        for(const tab of [peer,page]) await unread(tab).waitFor()
        await snapshot('切换之前两标签均显示同一未读会话')
        const written=peer.waitForResponse(response=>response.request().method()==='POST' &&
          new URL(response.url()).pathname==='/api/sessions/'+child+'/read')
        const selectedTitle=row(peer,child).locator('.session-title')
        await selectedTitle.evaluate(element=>element.addEventListener('pointerup',()=>{window.qaSelectionAt=Date.now()},{once:true}))
        const uiSync=Promise.all([
          active(page,child).waitFor({timeout:500}),
          unread(page).waitFor({state:'hidden',timeout:500})
        ]).then(async()=>({elapsed:Date.now()-await peer.evaluate(()=>window.qaSelectionAt)}),error=>({error:String(error)}))
        await selectedTitle.click()
        const readResponse=await written
        assert.equal(readResponse.status(),200)
        const readEpoch=await responseEpochMs(peer,readResponse)
        const readRequestMs=readEpoch-await peer.evaluate(()=>window.qaSelectionAt)
        const sampleAt500=tab=>tab.evaluate(({epoch,child,messageId,requireSequence})=>{
          const read=()=>{
            const ancestorSelector='.msg[data-session-id="main"]'
            const childSelector='.msg[data-session-id="'+CSS.escape(child)+'"][data-message-id="'+CSS.escape(messageId)+'"]'
            const unreadSelector='.session-row[data-session-id="'+CSS.escape(child)+'"] [aria-label="未读"]'
            return {active:document.querySelector('.session-row.is-active')?.dataset.sessionId,
              ancestorCount:[...document.querySelectorAll(ancestorSelector)].filter(node=>node.textContent.includes('实时同步验收开始。')).length,
              childMessageCount:document.querySelectorAll(childSelector).length,
              unreadCount:document.querySelectorAll(unreadSelector).length,
              activeSequence:requireSequence?(window.qaActiveSequence||[]):undefined}
          }
          const accepts=state=>state.active===child&&state.ancestorCount===1&&state.childMessageCount===1&&
            state.unreadCount===0&&(!requireSequence||JSON.stringify(state.activeSequence)===JSON.stringify(['main',child]))
          return window.simoDeadlineSample(epoch-performance.timeOrigin,500,read,accepts)
        },{epoch:readEpoch,child,messageId,requireSequence:tab===page})
        const pageSamplePromise=sampleAt500(page)
        const peerSamplePromise=sampleAt500(peer)
        await peer.getByRole('button',{name:/显示上级会话/}).click()
        const [pageSample,peerSample]=await Promise.all([pageSamplePromise,peerSamplePromise])
        assert(pageSample.lagMs>=0&&peerSample.lagMs>=0,'500ms sample must be taken at its actual deadline')
        assert.equal(pageSample.state.active,child)
        assert.equal(peerSample.state.active,child)
        assert.equal(pageSample.state.unreadCount,0)
        assert.equal(peerSample.state.unreadCount,0)
        const uiSyncResult=await uiSync
        assert.equal(uiSyncResult.error,undefined,uiSyncResult.error||'active/unread sync failed')
        const syncedMs=uiSyncResult.elapsed
        assert(syncedMs>=0&&syncedMs<=500,'active-session and unread UI did not synchronize within 500ms: '+syncedMs)
        const allIDs=[]
        for(const tab of [peer,page]) {
          const ancestor=body(tab).locator('.msg[data-session-id="main"]').filter({hasText:'你好，实时同步验收开始。'})
          const foreground=body(tab).locator('.msg[data-session-id="'+child+'"]').filter({hasText:text})
          await ancestor.waitFor()
          await foreground.waitFor()
          assert.equal(await ancestor.count(),1)
          assert.equal(await foreground.count(),1)
          assert.equal(await unread(tab).count(),0)
          const ids=await body(tab).locator('article.msg[data-message-id][data-session-id="main"]').evaluateAll(nodes=>nodes.map(node=>node.dataset.messageId))
          assert(ids.length>0 && ids.length===new Set(ids).size)
          allIDs.push(ids)
        }
        assert.deepEqual(allIDs[0],allIDs[1])
        assert.deepEqual(await page.evaluate(()=>window.qaActiveSequence),['main',child])
        const store=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
        let cursor
        try {
          cursor=store.prepare(`SELECT c.last_read_message_id AS cursorID,c.last_read_at AS readAt,m.at AS messageAt
            FROM session_read_cursors c JOIN messages m ON m.session_id=c.session_id WHERE c.session_id=? AND m.id=?`).get(child,messageId)
        } finally { store.close() }
        assert(cursor?.cursorID && cursor.readAt>=cursor.messageAt)
        await snapshot('共享标签只显示一份上级来源与本会话消息')
        await snapshot('源标签已读且指向同一会话',peer)
        return {child,syncedMs,ancestorMessageIDs:allIDs[0],messageId,cursor,activeTransitions:['main',child],
          readRequestMs,readResponseEpochMs:readEpoch,at500ms:{page:pageSample,peer:peerSample}}
      } finally { await peer.close() }
    }})
    await check({id:'AC-SYNC-001-02',scope:'partial',title:'归档会话在真实 WebSocket 返回一次拒绝，并留下原生进程待恢复的流式消息',run:async()=>{
      assert(reconnection && childSession)
      await active(page,childSession).waitFor()
      const show=page.getByRole('button',{name:'显示归档',exact:true})
      if(await show.getAttribute('aria-pressed')==='false') await show.click()
      const subject=row(page,childSession)
      await subject.getByRole('button',{name:'会话操作'}).click()
      await subject.getByRole('button',{name:'归档',exact:true}).click()
      await subject.and(page.locator('[data-archived="1"]')).waitFor()
      await subject.locator('.session-title').click()
      await active(page,childSession).waitFor()
      await connected(page).waitFor()
      const archived=await until(()=>a.findLast(socket=>!socket.closed && new URL(socket.url).searchParams.get('sessionId')===childSession &&
        socket.sent.some(frame=>frame.type==='subscribe')),'No actual subscription for the archived session')
      const at=archived.received.length
      const rejected='归档会话不应接受此消息。'
      const count=await body(page).locator('.from-agent').count()
      await page.evaluate(({id,text})=>{
        const socket=window.qaSimoSockets.findLast(value=>value.readyState===WebSocket.OPEN && new URL(value.url).searchParams.get('sessionId')===id)
        socket.send(JSON.stringify({type:'chat',data:{text}}))
      },{id:childSession,text:rejected})
      await until(()=>archived.received.slice(at).some(frame=>frame.type==='error'&&frame.data?.text===rejected),'No actual archived refusal')
      const blocked=archived.received.slice(at).filter(frame=>frame.type==='error' && frame.data?.text===rejected)
      assert.equal(blocked.length,1)
      assert.equal(blocked[0].data.code,'session_archived')
      assert.equal(await body(page).locator('.from-agent').count(),count)
      assert.equal(await body(page).locator('.from-user').filter({hasText:rejected}).count(),0)
      await snapshot('归档会话拒绝真正的 WebSocket 发送')

      await row(page,'main').locator('.session-title').click()
      await active(page,'main').waitFor()
      const composer=page.getByRole('textbox',{name:'消息输入框'})
      await composer.fill('你好，重启后恢复此真实流 QA-STOP-TARGET')
      await page.getByRole('button',{name:'发送',exact:true}).click()
      const partial=body(page).locator('.from-agent').filter({hasText:'已开始本次流式查看。'})
      await partial.waitFor()
      const replyId=await partial.getAttribute('data-message-id')
      const store=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
      try {
        assert.equal(store.prepare('SELECT status FROM messages WHERE id=? AND session_id=?').get(replyId,'main')?.status,'streaming')
      } finally { store.close() }
      assert.equal(archived.received.slice(at).filter(frame=>frame.type==='error'&&frame.data?.text===rejected).length,1)
      const archivedReplyDelta=archived.received.slice(at).filter(frame=>frame.type==='reply.created' || frame.type==='reply.done').length
      assert.equal(archivedReplyDelta,0)
      await snapshot('服务被中断前实际收到流式正文')
      const evidence={...reconnection,archivedErrors:1,archivedReplyDelta,archiveSession:childSession,replyId}
      await writeFile(path.join(out,'restart-fixture.json'),JSON.stringify(evidence,null,2)+'\n',{flag:'wx'})
      return evidence
    }})
  } finally {
    await context.setOffline(false)
    await online.close()
  }
}
