import assert from 'node:assert/strict'
import {installDeadlineSampler} from './deadline-sample.mjs'

const selected = page => page.locator('.session-row.is-active')
const row = (page,id) => page.locator('.session-row[data-session-id="'+id+'"]')
const select = async (page,id) => {
  await row(page,id).locator('.session-title').click()
  await row(page,id).and(selected(page)).waitFor()
}
// Control only transport ordering. Each envelope comes from the application's actual click handler.
function delayOutgoingSelections() {
  const original = BroadcastChannel.prototype.postMessage
  const selections=[]
  window.selectionTransport={
    selections,
    release: index => {
      const {channel,payload}=selections[index]
      const epoch=performance.timeOrigin+performance.now()
      original.call(channel,payload)
      return epoch
    },
  }
  BroadcastChannel.prototype.postMessage=function(payload) {
    if(this.name==='simo.tab-sync.v1' && payload?.type==='active_session_changed'){
      selections.push({channel:this,payload})
      return
    }
    return original.call(this,payload)
  }
}

async function populatedSession(page,text) {
  await select(page,'main')
  await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
  const draft=page.locator('.session-row.is-active:not([data-session-id="main"])')
  await draft.waitFor()
  const id=await draft.getAttribute('data-session-id')
  await page.getByRole('textbox',{name:'消息输入框'}).fill(text)
  await page.getByRole('button',{name:'发送',exact:true}).click()
  await page.locator('.conversation-scroll .from-user').getByText(text,{exact:true}).waitFor()
  await draft.getByRole('button',{name:'会话操作'}).waitFor()
  assert.equal(await draft.getAttribute('data-session-id'),id)
  return id
}

async function createUnreadComparison(page) {
  const children=page.locator('.session-row[data-depth="2"]')
  const previous=await children.evaluateAll(rows=>rows.map(row=>row.dataset.sessionId))
  const prompt='请多轮修改欢迎词草稿，先整理第一版，再依次收集意见和定稿。稿件编号：同刻选择的未读对照'
  await page.getByRole('textbox',{name:'消息输入框'}).fill(prompt)
  await page.getByRole('button',{name:'发送',exact:true}).click()
  await page.locator('.msg-plan-card[data-complexity="C3"][data-status="pending"]').getByRole('button',{name:'确认执行'}).click()
  await page.waitForFunction(ids=>[...document.querySelectorAll('.session-row[data-depth="2"]')].some(node=>
    !ids.includes(node.dataset.sessionId)&&node.querySelector('[aria-label="未读"]')),previous)
  const unread=await children.evaluateAll((nodes,ids)=>nodes.filter(node=>!ids.includes(node.dataset.sessionId)&&node.querySelector('[aria-label="未读"]')).map(node=>node.dataset.sessionId),previous)
  assert.equal(unread.length,1)
  return unread[0]
}

export async function run({page,context,baseURL,check,snapshot}){
  await check({id:'AC-SYNC-002-02',scope:'full',title:'两次真实选择同一时间戳按两种顺序送达，重放保持读点，无通道可重挂并切换',run:async()=>{
    const first=await populatedSession(page,'第一项同步记录')
    const second=await populatedSession(page,'第二项同步记录')
    // Before reconciliation the active local draft intentionally renders at depth 0.
    // Do not refresh between the sends: a stale tree must not change the second parent.
    assert.notEqual(first,second)
    const response=await page.request.get(baseURL+'/api/sessions/tree')
    assert.equal(response.status(),200)
    const main=(await response.json()).tree.find(node=>node.id==='main')
    const siblings=[first,second].map(id=>{
      const rows=main.children.filter(node=>node.id===id)
      assert.equal(rows.length,1,'新会话应是主会话的唯一直接子项：'+id)
      assert.equal(rows[0].parentId,'main')
      return {id,parentId:rows[0].parentId}
    })
    await page.getByRole('button',{name:'刷新会话',exact:true}).click()
    for(const {id} of siblings){
      await row(page,id).and(page.locator('.session-row[data-depth="1"]')).waitFor()
      assert.equal(await row(page,id).count(),1)
    }
    assert.equal(await selected(page).getAttribute('data-session-id'),second)
    await snapshot('会话树回读后两个真实会话同级且第二项保持选中')
    const unopened=await createUnreadComparison(page)
    const sources=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
    let unavailable
    try {
      const stamp=Date.now()+60000
      const senders=[]
      for(const id of [first,second]){
        const tab=await sources.newPage()
        await tab.addInitScript(delayOutgoingSelections)
        await tab.goto(baseURL)
        await row(tab,'main').waitFor()
        await select(tab,'main')
        const before=await tab.evaluate(()=>window.selectionTransport.selections.length)
        await tab.clock.setFixedTime(new Date(stamp))
        await select(tab,id)
        await tab.waitForFunction(({id,before})=>window.selectionTransport.selections.slice(before).some(item=>item.payload.sessionId===id),{id,before})
        const {payload,index}=await tab.evaluate(({id,before})=>{
          const index=window.selectionTransport.selections.findIndex((entry,i)=>i>=before&&entry.payload.sessionId===id)
          return {payload:window.selectionTransport.selections[index].payload,index}
        },{id,before})
        assert.equal(payload.at,stamp)
        assert.equal(payload.sessionId,id)
        senders.push({tab,payload,index})
      }
      // Playwright's clock is shared by all pages in a context. Place the observer's baseline choice
      // strictly before the two captured operations, so it cannot be a third equal-time contender.
      await senders[0].tab.clock.setFixedTime(new Date(stamp-1000))
      const ordered=senders.sort((a,b)=>a.payload.tabId<b.payload.tabId?-1:1)
      assert.notEqual(ordered[0].payload.tabId,ordered[1].payload.tabId)
      const expected=ordered[1].payload.sessionId
      const outcomes=[]
      for(const [index,order] of [ordered,[...ordered].reverse()].entries()){
        const observer=await sources.newPage()
        await observer.goto(baseURL)
        await select(observer,'main')
        // Observe reception on a separate native channel. The product remains the sole owner of selection and read state.
        await observer.evaluate(()=>{
          const channel=new BroadcastChannel('simo.tab-sync.v1')
          window.selectionDeliveries=[]
          channel.onmessage=event=>{
            if(event.data?.type==='active_session_changed')window.selectionDeliveries.push(event.data)
          }
          window.selectionObserver=channel
        })
        await observer.evaluate(installDeadlineSampler)
        const deliver=sender=>sender.tab.evaluate(i=>window.selectionTransport.release(i),sender.index)
        const sampleAt=epoch=>observer.evaluate(({epoch,expected,unopened})=>{
          const read=()=>({active:document.querySelector('.session-row.is-active')?.dataset.sessionId,
            unread:[...document.querySelectorAll('.session-row:has([aria-label="未读"])')].map(node=>node.dataset.sessionId).sort()})
          return window.simoDeadlineSample(epoch-performance.timeOrigin,500,read,s=>s.active===expected && s.unread.includes(unopened))
        },{epoch,expected,unopened})
        let lastEpoch
        for(const [i,sender] of order.entries()){
          lastEpoch=await deliver(sender)
          await observer.waitForFunction(n=>window.selectionDeliveries.length===n,i+1)
        }
        const broadcastSample=await sampleAt(lastEpoch)
        const once=broadcastSample.state
        assert(once.unread.includes(unopened),'未打开的实际工作会话在重放前必须保留未读点')
        assert.equal(once.active,expected,JSON.stringify({order:order.map(s=>s.payload),once,expected,received:await observer.evaluate(()=>window.selectionDeliveries)}))
        const received=await observer.evaluate(()=>window.selectionDeliveries)
        assert.deepEqual(received,order.map(sender=>sender.payload))
        for(const sender of order)lastEpoch=await deliver(sender)
        await observer.waitForFunction(()=>window.selectionDeliveries.length===4)
        const replaySample=await sampleAt(lastEpoch)
        const repeated=replaySample.state
        assert.deepEqual(repeated,once)
        await snapshot('双标签同刻操作送达顺序'+(index+1)+'及重复后的未读标记',observer)
        outcomes.push({order:received.map(frame=>frame.tabId),once,repeated,broadcastSample,replaySample})
        await observer.close()
      }
      unavailable=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
      const errors=[]
      await unavailable.addInitScript(()=>Object.defineProperty(window,'BroadcastChannel',{value:undefined,configurable:true}))
      const tab=await unavailable.newPage()
      tab.on('pageerror',error=>errors.push(error.message))
      await tab.goto(baseURL)
      await select(tab,first)
      await tab.reload()
      await row(tab,first).and(selected(tab)).waitFor()
      await select(tab,second)
      await tab.waitForTimeout(500)
      assert.equal(await tab.evaluate(()=>typeof BroadcastChannel),'undefined')
      assert.deepEqual(errors,[])
      await snapshot('无广播通道重挂后仍可切换会话',tab)
      return {first,second,siblings,unopened,expected,at:stamp,outcomes,errors}
    } finally {
      if(unavailable)await unavailable.close()
      await sources.close()
    }
  }})
}
