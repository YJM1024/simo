import assert from 'node:assert/strict'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { restartIsolatedProduct } from './restart-isolated.mjs'
import { clickEpochMs, installDeadlineSampler, responseEpochMs } from './deadline-sample.mjs'

const composer = tab => tab.getByRole('textbox', { name: '消息输入框' })
const mode = tab => tab.getByRole('button', { name: /^切换发送方式/ })
const row = (tab, id) => tab.locator('.session-row[data-session-id="' + id + '"]')
const active = (tab, id) => tab.locator('.session-row.is-active[data-session-id="' + id + '"]')
const userMessage = (tab, text) => tab.locator('.conversation-scroll .from-user .msg-text').filter({ hasText: text })
// The next turn belongs to the same visible conversation. Providers can word their answers freely.
const reply = (tab, text) => userMessage(tab, text)
  .locator('xpath=ancestor::*[@data-timeline-message][1]/following-sibling::*[@data-timeline-message][1]')
  .locator('article.from-agent')
const status = (tab, label) => tab.locator('.status').filter({ hasText: label })
const unread = (tab, id) => row(tab, id).getByLabel('未读')

async function select(tab, id) {
  await row(tab, id).locator('.session-title').click()
  await active(tab, id).waitFor()
}

async function send(tab, text, key = 'Control+Enter') {
  await composer(tab).fill(text)
  await composer(tab).press(key)
  await userMessage(tab, text).waitFor()
  assert.equal(await userMessage(tab, text).count(), 1)
}

async function finished(tab, text) {
  await reply(tab, text).locator('.msg-text').filter({ hasText: /\S/ }).waitFor({ timeout: 30000 })
  await tab.getByRole('button', { name: '停止', exact: true }).waitFor({ state: 'hidden', timeout: 30000 })
  assert.equal(await reply(tab, text).getByText('失败', {exact:true}).count(), 0)
}

async function newSession(tab, text) {
  await select(tab, 'main')
  await tab.getByRole('button', { name: '新建会话', exact: true }).first().click()
  const child = tab.locator('.session-row.is-active:not([data-session-id="main"])')
  await child.waitFor()
  const id = await child.getAttribute('data-session-id')
  await send(tab, text)
  await finished(tab, text)
  return id
}

async function setMode(tab, useShift) {
  const target = String(useShift)
  if (await mode(tab).getAttribute('aria-pressed') !== target) {
    await tab.locator('.composer-right').hover()
    await mode(tab).click()
  }
  await tab.locator('.composer button[aria-pressed="' + target + '"]').waitFor()
}

export async function run({ page, context, baseURL, check, snapshot }) {
  const stamp = Date.now().toString(36)
  const marker = label => label + ' ' + stamp
  const installUnreadClock = () => {
    const frames = new Map()
    window.unreadAcceptance = { frames }
    const NativeWebSocket = window.WebSocket
    window.WebSocket = class extends NativeWebSocket {
      constructor(...args) {
        super(...args)
        this.addEventListener('message', event => {
          let frame
          try { frame = JSON.parse(event.data) } catch { return }
          const id = frame.data?.sessionId
          if (frame.type === 'session_unread' && typeof id === 'string' && !frames.has(id)) {
            frames.set(id, { frame, at: performance.now() })
          }
        })
      }
    }
  }
  // New session switches open a real socket on this page. Track browser events
  // in the DOM clock too, including after any ordinary reload in this suite.
  await page.addInitScript(installDeadlineSampler)
  await page.evaluate(installDeadlineSampler)
  await page.addInitScript(installUnreadClock)
  await page.evaluate(installUnreadClock)
  const first = await newSession(page, marker('午后问候'))
  const second = await newSession(page, marker('傍晚问候'))
  const peer = await context.newPage()
  await peer.goto(baseURL)
  await row(peer, first).waitFor()

  // A separate browser profile acts as an online participant while this profile is offline.
  const observer = await context.browser().newContext({ locale: 'zh-CN', viewport: { width: 1600, height: 1000 } })
  const other = await observer.newPage()
  peer.setDefaultTimeout(5000)
  other.setDefaultTimeout(5000)

  async function unreadCycle(label,{verifyRestart=false}={}) {
    // A separate source session starts the work. Neither the sender nor either observing tab has visited B.
    // Watching a reply finish after leaving B is insufficient: its assistant row may already be read.
    await select(other, second)
    await select(page, first)
    await select(peer, first)
    await active(page, first).waitFor()
    await unread(page, first).waitFor({ state: 'hidden' })
    const branches = other.locator('.session-row[data-depth="2"]')
    const previous = await branches.evaluateAll(rows => rows.map(node => node.dataset.sessionId))
    const text = '请多轮修改欢迎词草稿，先整理第一版，再依次收集意见和定稿。稿件编号：' + label
    await composer(other).fill(text)
    await other.getByRole('button', { name: '发送', exact: true }).click()
    await userMessage(other, text).waitFor()
    const plan = other.locator('.msg-plan-card[data-complexity="C3"][data-status="pending"]')
    await plan.getByRole('button', { name: '确认执行' }).click()
    await other.waitForFunction(known => Array.from(document.querySelectorAll('.session-row[data-depth="2"]'))
      .some(node => !known.includes(node.dataset.sessionId)), previous)
    const added = (await branches.evaluateAll(rows => rows.map(node => node.dataset.sessionId)))
      .filter(id => !previous.includes(id))
    assert.equal(added.length, 1)
    const background = added[0]
    await unread(page, background).waitFor({ timeout: 5000 })
    assert.equal(await unread(page,background).count(),1)
    for (const tab of [page, peer]) assert.equal(await active(tab, first).count(), 1)
    assert.equal(await active(other, second).count(), 1)
    assert.equal(await unread(page, first).count(), 0, 'The unrelated foreground session should stay read')
    await snapshot('后台工作会话出现未读-' + label)
    let restart, restartTiming, failedRead
    if(verifyRestart){
      restart=await restartIsolatedProduct()
      ;[restartTiming]=await Promise.all([
        page.reload().then(()=>page.evaluate(({first,background})=>{
          const load=performance.getEntriesByType('navigation')[0]?.loadEventStart
          const read=()=>{
            const rows=id=>[...document.querySelectorAll('.session-row')].filter(row=>row.dataset.sessionId===id)
            const foreground=rows(first), unread=rows(background)
            return {foregroundRows:foreground.length,backgroundRows:unread.length,
              foregroundDots:foreground[0]?.querySelectorAll('.session-unread').length,
              backgroundDots:unread[0]?.querySelectorAll('.session-unread').length,
              connected:[...document.querySelectorAll('.status')].some(node=>node.textContent.includes('已连接'))}
          }
          return window.simoDeadlineSample(load,1000,read,s=>s.foregroundRows===1&&s.backgroundRows===1&&s.foregroundDots===0&&s.backgroundDots===1)
        },{first,background})),
        peer.reload(),
      ])
      await status(page,'已连接').waitFor()
      await snapshot('进程重启后一秒原会话已读、后台会话未读')
      const isolated=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
      try {
        const tab=await isolated.newPage()
        await tab.addInitScript(installDeadlineSampler)
        await tab.goto(baseURL)
        await unread(tab,background).waitFor()
        const readPath='/api/sessions/'+background+'/read'
        const match=url=>url.pathname===readPath
        await tab.route(match,route=>route.fulfill({status:500,json:{error:'受控读游标失败'}}))
        const observeFailure=tab.waitForResponse(r=>match(new URL(r.url()))&&r.request().method()==='POST').then(async response=>{
          assert.equal(response.status(),500)
          const epoch=await responseEpochMs(tab,response)
          return tab.evaluate(({epoch,background})=>{
            const read=()=>{
              const rows=[...document.querySelectorAll('.session-row')].filter(row=>row.dataset.sessionId===background)
              const errors=[...document.querySelectorAll('button.toast[role=alert]')]
              return {rows:rows.length,dots:rows[0]?.querySelectorAll('.session-unread').length,
                messages:errors.map(node=>node.innerText)}
            }
            return window.simoDeadlineSample(epoch-performance.timeOrigin,500,read,
              s=>s.rows===1&&s.dots===1&&s.messages.length===1&&s.messages[0].includes('失败'))
          },{epoch,background})
        })
        const [timing]=await Promise.all([observeFailure,select(tab,background)])
        failedRead={status:500,...timing}
        await snapshot('读游标写入失败后原未读点和唯一错误',tab)
      } finally {await isolated.close()}
      assert.equal(await unread(page,background).count(),1)
    }
    await row(peer, background).waitFor()
    const at = Date.now()
    await select(peer, background)
    await active(page, background).waitFor({ timeout: 500 })
    await unread(page, background).waitFor({ state: 'hidden', timeout: 500 })
    const readMs = Date.now() - at
    const workMessage = page.locator('.conversation-scroll .msg[data-session-id="' + background + '"]')
      .filter({ hasText: /任务开始|任务结束/ }).first()
    await workMessage.waitFor()
    const observed = (await workMessage.innerText()).slice(0, 170)
    await page.reload()
    await row(page, background).waitFor()
    assert.equal(await unread(page, background).count(), 0, 'The new child should remain read after reload')
    await snapshot('刷新后未读点仍已清除-'+label)
    return {message:label,foreground:first,source:second,background,readMs,observed,restart,restartTiming,failedRead}
  }

  try {
    await other.goto(baseURL)
    await row(other, second).waitFor()
    await check({ id: 'AC-SYNC-002-01', title: '同源双标签来回切换，选中的会话跟随且只出现一行', scope: 'partial', run: async () => {
      for (const id of [first, second, first]) {
        await select(peer, id)
        await active(page, id).waitFor({ timeout: 500 })
        assert.equal(await page.locator('.session-row.is-active').count(), 1)
      }
      await snapshot('另一标签选择的会话')
      return { followed: [first, second, first] }
    } })

    await check({ id: 'AC-SYNC-001-01', title: '两个客户端订阅同一会话，按同一顺序收到两条消息及回复', scope: 'partial', run: async () => {
      await select(page, first)
      await select(other, first)
      await status(page, '已连接').waitFor()
      await status(other, '已连接').waitFor()
      const markers = [marker('你好，甲'), marker('你好，乙')]
      for (const text of markers) {
        await send(other, text)
        await finished(page, text)
        await finished(other, text)
      }
      const clients = []
      for (const tab of [page, other]) {
        const expected = []
        for (const text of markers) {
          const article = userMessage(tab, text).locator('xpath=ancestor::article[1]')
          expected.push(await article.getAttribute('data-message-id'), await reply(tab, text).getAttribute('data-message-id'))
        }
        assert(expected.every(Boolean))
        assert.equal(new Set(expected).size, 4)
        const visibleIds = await tab.locator('.conversation-scroll .msg').evaluateAll(rows => rows.map(row => row.dataset.messageId))
        assert.deepEqual(visibleIds.filter(id => expected.includes(id)), expected)
        clients.push(expected)
      }
      assert.deepEqual(clients[0], clients[1])
      await snapshot('双客户端看到有序对话')
      return { markers, orderedMessages: clients[0], messagesPerClient: 4 }
    } })

    await check({ id: 'AC-SYNC-003-01', title: '切换发送偏好后 Enter 换行，刷新后相同偏好仍生效', scope: 'partial', run: async () => {
      await setMode(page, false)
      await setMode(page, true)
      const text = marker('未发送的换行')
      await composer(page).fill(text)
      await composer(page).press('Enter')
      assert.equal(await composer(page).inputValue(), text + '\n')
      assert.equal(await userMessage(page, text).count(), 0)
      await page.reload()
      await page.locator('.composer button[aria-pressed="true"]').waitFor()
      await snapshot('刷新后保留发送偏好')
      return { entered: 'newline', pressedAfterReload: await mode(page).getAttribute('aria-pressed') }
    } })

    await check({ id: 'AC-SYNC-003-02', title: '真实双标签只广播一次发送偏好，通道不可用时仍同步、持久且保留草稿', scope: 'full', run: async () => {
      await select(page, first)
      await active(peer, first).waitFor()
      const draft = marker('留在本页的草稿')
      await composer(page).fill(draft)
      const pressed = await mode(page).getAttribute('aria-pressed')
      await peer.locator('.composer button[aria-pressed="' + pressed + '"]').waitFor()
      await peer.evaluate(()=>{
        const send=BroadcastChannel.prototype.postMessage
        window.qaPreferencesBroadcast=[]
        BroadcastChannel.prototype.postMessage=function update(payload) {
          if(this.name==='simo.composer.sendMode.v1') window.qaPreferencesBroadcast.push({payload,at:Date.now()})
          return send.call(this,payload)
        }
      })
      await peer.locator('.composer-right').hover()
      const epoch=await clickEpochMs(mode(peer))
      const expectedMode=pressed==='true'?'false':'true'
      const preferenceObservation=page.evaluate(({epoch,expectedMode,draft})=>{
        const read=()=>({pressed:document.querySelector('.composer button[aria-pressed]')?.getAttribute('aria-pressed'),
          draft:document.querySelector('.composer textarea')?.value})
        return window.simoDeadlineSample(epoch-performance.timeOrigin,500,read,s=>s.pressed===expectedMode && s.draft===draft)
      },{epoch,expectedMode,draft}).then(value=>({value}),error=>({error}))
      await page.locator('.composer button[aria-pressed="' + (pressed === 'true' ? 'false' : 'true') + '"]').waitFor({ timeout: 500 })
      assert.equal(await composer(page).inputValue(), draft)
      const arrived=Date.now()
      const measuredPreference=await preferenceObservation
      if(measuredPreference.error)throw measuredPreference.error
      const preferenceSample=measuredPreference.value
      const broadcast=await peer.evaluate(()=>window.qaPreferencesBroadcast)
      assert.equal(broadcast.length,1)
      assert.equal(broadcast[0].payload,pressed==='true'?'enter':'shift-enter')
      const deliveryMs=arrived-broadcast[0].at
      assert(deliveryMs>=0 && deliveryMs<=500)
      await snapshot('发送偏好同步且草稿仍在')
      await composer(page).fill('')
      const fallback=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
      const errors=[]
      try {
        await fallback.addInitScript(()=>{
          window.qaBlockedChannelAttempts=0
          window.BroadcastChannel=new Proxy(window.BroadcastChannel,{
            construct(target,args,newTarget){
              if(args[0]==='simo.composer.sendMode.v1') {
                window.qaBlockedChannelAttempts++
                throw new Error('isolated preference channel unavailable')
              }
              return Reflect.construct(target,args,newTarget)
            }
          })
        })
        const fallbackA=await fallback.newPage()
        const fallbackB=await fallback.newPage()
        for(const tab of [fallbackA,fallbackB]) {
          tab.on('pageerror',error=>errors.push(error.message))
          await tab.goto(baseURL)
          await tab.locator('.composer button[aria-pressed="false"]').waitFor()
        }
        await setMode(fallbackA,true)
        await fallbackB.locator('.composer button[aria-pressed="true"]').waitFor({timeout:500})
        const unavailable=await fallbackA.evaluate(()=>({failed:window.qaBlockedChannelAttempts,stored:localStorage.getItem('simo.composer.sendMode')}))
        assert(unavailable.failed>=2)
        assert.equal(unavailable.stored,'shift-enter')
        await fallbackB.reload()
        await fallbackB.locator('.composer button[aria-pressed="true"]').waitFor()
        assert.deepEqual(errors,[])
        await snapshot('偏好通道不可用时由真实存储事件同步且刷新保留',fallbackB)
        return {draft, preferenceSample, broadcastCount:broadcast.length, deliveryMs, fallback:unavailable, uncaughtErrors:errors.length}
      } finally { await fallback.close() }
    } })

    await check({ id: 'AC-CONV-006-01', title: '两种发送偏好的八组按键、请求数和刷新持久化', scope: 'full', run: async () => {
      await select(page, first)
      await page.evaluate(() => {
        const probe=[]
        Object.defineProperty(window,'composerKeyRequests',{value:probe,configurable:true})
        document.addEventListener('keydown',event=>{
          if (event.key==='Enter' && event.target?.closest('.composer')) probe.push({kind:'key',ms:performance.now()})
        },true)
        const fetch=window.fetch
        window.fetch=(resource,init)=>{
          const url=new URL(resource instanceof Request ? resource.url : resource,location.href)
          if(url.pathname==='/api/chat' && (init?.method || resource?.method)==='POST') probe.push({kind:'request',ms:performance.now()})
          return fetch.call(window,resource,init)
        }
      })
      const outcomes = []
      for (const shiftMode of [false, true]) {
        await setMode(page, shiftMode)
        assert.equal(await mode(page).getAttribute('aria-pressed'),String(shiftMode))
        assert.equal(await page.evaluate(()=>localStorage.getItem('simo.composer.sendMode')),shiftMode?'shift-enter':'enter')
        for (const key of ['Enter', 'Shift+Enter', 'Control+Enter', 'Meta+Enter']) {
          const text = marker((shiftMode ? '乙' : '甲') + '方问候 ' + key)
          const sends = key === (shiftMode ? 'Shift+Enter' : 'Enter') || ['Control+Enter', 'Meta+Enter'].includes(key)
          if (sends) {
            await send(page, text, key)
            await finished(page, text)
            assert.equal(await composer(page).inputValue(), '')
          } else {
            await composer(page).fill(text)
            await composer(page).press(key)
            assert.equal(await userMessage(page, text).count(), 0)
            assert.equal(await composer(page).inputValue(), text + '\n')
          }
          outcomes.push({ shiftMode, key, sends })
        }
      }
      const events=await page.evaluate(()=>window.composerKeyRequests)
      const keyEvents=events.flatMap((event,index)=>event.kind==='key'?[index]:[])
      assert.equal(keyEvents.length,outcomes.length)
      for (const [index,outcome] of outcomes.entries()) {
        const start=keyEvents[index]
        const requests=events.slice(start+1,keyEvents[index+1]).filter(event=>event.kind==='request')
        assert.equal(requests.length,outcome.sends?1:0,outcome.key)
        if (requests.length) {
          outcome.requestMs=requests[0].ms-events[start].ms
          assert(outcome.requestMs<=100,outcome.key+' did not dispatch within 100 ms')
        }
      }
      await page.reload()
      await page.locator('.composer button[aria-pressed="true"]').waitFor()
      assert.equal(await page.evaluate(()=>localStorage.getItem('simo.composer.sendMode')),'shift-enter')
      await snapshot('两种快捷键验证后刷新保持发送偏好')
      return { outcomes, storedAfterReload:'shift-enter' }
    } })

    await check({ id:'AC-CONV-006-02',title:'组合态按键、HTTP500与手动重发、无选中会话禁发、五千字完整输入',scope:'full',run:async()=>{
      await select(page,first)
      await setMode(page,false)
      const box=composer(page)
      await box.fill('')
      await box.focus()
      const keyboard=await context.newCDPSession(page)
      const posts=[]
      const observe=request=>{if(request.method()==='POST' && new URL(request.url()).pathname==='/api/chat')posts.push(request.postDataJSON())}
      page.on('request',observe)
      const match=url=>url.pathname==='/api/chat'
      const retryText=marker('保持原文后再次发送')
      const accepted=[]
      try {
        await box.evaluate(input=>input.addEventListener('keydown',event=>{
          if(event.key==='Enter')window.lastCompositionEnter=event.isComposing
        },true))
        await keyboard.send('Input.imeSetComposition',{text:'拼音候选',selectionStart:4,selectionEnd:4})
        await box.press('Enter')
        await page.waitForTimeout(100)
        assert.equal(await page.evaluate(()=>window.lastCompositionEnter),true)
        assert.equal(posts.length,0)
        assert((await box.inputValue()).includes('拼音候选'))
        await snapshot('中文候选组合时按回车仍在编辑')
        await keyboard.send('Input.insertText',{text:'拼音候选'})
        await box.fill(retryText)
        const fail=route=>route.fulfill({status:500,json:{error:'受控发送失败'}})
        await page.route(match,fail)
        try {
          const failed=page.waitForResponse(r=>match(new URL(r.url()))&&r.status()===500).then(()=>Date.now())
          await page.getByRole('button',{name:'发送',exact:true}).click()
          const at=await failed
          await page.waitForTimeout(Math.max(0,at+100-Date.now()))
          assert.equal(await page.locator('.composer [role="alert"]').count(),1)
          assert.equal(await box.inputValue(),retryText)
          assert.equal(await userMessage(page,retryText).count(),0)
          await snapshot('响应500后一百毫秒仍只有一条错误且原文未丢')
        } finally {await page.unroute(match,fail)}
        await send(page,retryText)
        await finished(page,retryText)
        assert.equal(posts.length,2)
        assert.equal(posts[0].text,retryText)
        assert.equal(posts[1].text,retryText)
        assert.equal(posts[0].clientMutationId,posts[1].clientMutationId)
        const text='日常近况。'.repeat(1000)
        await box.fill(text)
        const observed=await box.evaluate(input=>({characters:[...input.value].length,scrollHeight:input.scrollHeight,clientHeight:input.clientHeight}))
        assert.equal(observed.characters,5000)
        assert.equal(await box.inputValue(),text)
        assert(observed.scrollHeight>=observed.clientHeight)
        // The 5,000-character requirement is an editor interaction. The API separately limits a sent message to 4,000 characters.
        await snapshot('五千字全文保留于可滚动的输入框')
        await box.fill('')
        accepted.push(posts[1].clientMutationId)
        const empty=await context.browser().newContext({locale:'zh-CN',viewport:{width:1600,height:1000}})
        try {
          const tab=await empty.newPage()
          await tab.route(url=>url.pathname==='/api/sessions/tree',route=>route.fulfill({status:200,json:{sessions:[],tree:[]}}))
          const emptyPosts=[]
          tab.on('request',r=>{if(r.method()==='POST'&&match(new URL(r.url())))emptyPosts.push(r.url())})
          await tab.goto(baseURL)
          await tab.getByText('暂无会话',{exact:true}).first().waitFor()
          await tab.waitForTimeout(100)
          assert.equal(await tab.locator('.session-row.is-active').count(),0)
          assert(await composer(tab).isDisabled())
          assert(await tab.getByRole('button',{name:'发送',exact:true}).isDisabled())
          assert.deepEqual(emptyPosts,[])
          await snapshot('未选择会话时输入框与发送均禁用',tab)
        } finally {await empty.close()}
        return {isComposing:true,compositionSends:0,failedStatus:500,retryMutationIds:accepted,observed,disabled:true}
      } finally {await keyboard.detach();page.off('request',observe)}
    } })

    await check({ id: 'AC-CONV-005-01', title: '一次发送只产生一个气泡，增量显示期间能停止并重新输入', scope: 'partial', run: async () => {
      await select(page, first)
      const text = marker('你好，读到这里停一下。' + '晚安。'.repeat(45))
      await send(page, text)
      const stream = page.locator('.conversation-scroll .from-agent:has(.stream-caret)').last()
      await stream.waitFor()
      const streamId = await stream.getAttribute('data-message-id')
      await page.getByRole('button', { name: '停止', exact: true }).click()
      await page.getByRole('button', { name: '停止', exact: true }).waitFor({ state: 'hidden' })
      assert.equal(await composer(page).inputValue(), '')
      await composer(page).fill(marker('可以继续输入'))
      await page.getByRole('button', { name: '发送', exact: true }).and(page.locator('button:enabled')).waitFor()
      assert(await page.getByRole('button', { name: '发送', exact: true }).isEnabled())
      await snapshot('停止后可继续输入')
      await composer(page).fill('')
      return { streamId, userMessages: await userMessage(page, text).count() }
    } })

    await check({ id: 'AC-SYNC-001-02', title: '离线切会话出现重连态，联网后收到另一客户端在断网期间发来的消息', scope: 'partial', run: async () => {
      await select(page, first)
      await select(other, second)
      await status(page, '已连接').waitFor()
      const gap = marker('断网期间的问候')
      await context.setOffline(true)
      try {
        await select(page, second)
        await status(page, '重连中').waitFor({ timeout: 5000 })
        await send(other, gap)
        await finished(other, gap)
        assert.equal(await userMessage(page, gap).count(), 0)
        await snapshot('离线期间重连状态')
      } finally {
        await context.setOffline(false)
      }
      await status(page, '已连接').waitFor({ timeout: 5000 })
      await userMessage(page, gap).waitFor()
      await finished(page, gap)
      await snapshot('恢复后收到断线期间的消息')
      return { recoveredMessage: gap, copies: await userMessage(page, gap).count() }
    } })

    await check({ id: 'AC-SYNC-004-01', title: '后台会话的实际 WebSocket 帧触发未读，进入后清除且刷新仍已读', scope: 'full', run: async()=>{
      for (const tab of [page,peer,other]) await select(tab,first)
      await unread(page,second).waitFor({state:'hidden'})
      await page.evaluate(id=>{
        const observation=window.unreadAcceptance
        observation.frames.delete(id)
        observation.markedAt=undefined
        const watch=new MutationObserver(()=>{
          if (document.querySelector('.session-row[data-session-id="'+id+'"] .session-unread')) {
            observation.markedAt=performance.now()
            watch.disconnect()
          }
        })
        watch.observe(document.body,{childList:true,subtree:true,attributes:true})
      },second)
      // A legitimate chat request leaves every visible participant in the foreground session.
      const response=await page.request.post(baseURL+'/api/chat',{data:{sessionId:second,text:marker('后台会话收到问候')}})
      assert(response.ok())
      await unread(page,second).waitFor({timeout:5000})
      assert.equal(await unread(page,second).count(),1)
      assert.equal(await unread(page,first).count(),0)
      const timeline=await page.evaluate(id=>{
        const observation=window.unreadAcceptance
        return { frame:observation.frames.get(id),markedAt:observation.markedAt }
      },second)
      assert(Number.isFinite(timeline.markedAt)&&Number.isFinite(timeline.frame?.at),'Recorded unread marker and its live WebSocket frame must both exist')
      const markedMs=timeline.markedAt-timeline.frame.at
      assert(markedMs>=0&&markedMs<=500,'Unread marker appeared '+markedMs+' ms after the live frame')
      await snapshot('后台会话实际收到未读帧')
      const start=Date.now()
      await select(page,second)
      await unread(page,second).waitFor({state:'hidden',timeout:500})
      const clearMs=Date.now()-start
      assert(clearMs<=500)
      await page.reload()
      await row(page,second).waitFor()
      assert.equal(await unread(page,second).count(),0)
      await snapshot('进入和刷新均保持同一会话已读')
      return {second,first,markedMs,clearMs,timeline}
    } })
    await check({ id: 'AC-SYNC-004-02', title:'实际重启保留已读和未读；写游标500时保留点与唯一错误，另一标签阅读后刷新仍清除',scope:'full',run:()=>unreadCycle(marker('后台未读消息二'),{verifyRestart:true}) })
    await check({ id: 'AC-SYNC-004-03', title: '进入后台会话标读同一条持久消息，刷新保持已读并显示随后到达的新消息', scope: 'full', run: async () => {
      const background = await newSession(page, marker('你好，准备未读游标验收。'))
      for (const tab of [page,peer,other]) await select(tab,first)
      await row(page,background).waitFor()
      assert.equal(await unread(page,background).count(),0)

      async function visibleReply(text) {
        const response=await page.request.post(baseURL+'/api/chat',{data:{sessionId:background,text}})
        assert.equal(response.status(),202)
        const {messageId}=await response.json()
        assert(messageId,'The real chat request should return a durable user message ID')
        const deadline=Date.now()+30000
        while(Date.now()<deadline) {
          const result=await page.request.get(baseURL+'/api/messages',{params:{sessionId:background,limit:50},timeout:Math.max(1,deadline-Date.now())})
          assert.equal(result.status(),200)
          const {messages}=await result.json()
          const sent=messages.find(message=>message.id===messageId)
          const agent=sent && messages.find(message=>message.role==='agent' && message.status==='done' &&
            message.sessionId===background && message.sequence>sent.sequence && message.text.trim())
          if(agent) return {userId:messageId,id:agent.id,at:agent.at}
          await new Promise(resolve=>setTimeout(resolve,Math.min(100,Math.max(0,deadline-Date.now()))))
        }
        throw new Error('The real background reply must finish under the exact session and after its accepted user message: '+messageId)
      }

      function readState(target) {
        const database=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
        try {
          const message=database.prepare('SELECT id,at,rowid AS position FROM messages WHERE session_id=? AND id=? AND role=? AND internal=0').get(background,target.id,'agent')
          const cursor=database.prepare(`SELECT last_read_message_id AS id,last_read_at AS at,updated_at AS committedAt,
            (SELECT rowid FROM messages WHERE id=last_read_message_id) AS position FROM session_read_cursors WHERE session_id=?`).get(background)
          assert.equal(message?.at,target.at,'The exact public history message must match its persisted creation time')
          return {message,cursor}
        } finally { database.close() }
      }
      async function treeUnread() {
        const response=await page.request.get(baseURL+'/api/sessions/tree')
        assert.equal(response.status(),200)
        const {sessions}=await response.json()
        const exact=sessions.find(session=>session.id===background)
        assert(exact,'The real session tree should include the exact session')
        return {hasUnread:exact.hasUnread===true,observedAt:Date.now()}
      }
      const covers=(cursor,message)=>Boolean(cursor?.id) &&
        (cursor.at>message.at || (cursor.at===message.at && cursor.position>=message.position))
      const target=await visibleReply(marker('你好，请给后台会话留一句已读验收用的问候。'))
      await unread(page,background).waitFor({timeout:5000})
      assert.equal(await unread(page,background).count(),1)
      assert.equal(await active(page,first).count(),1)
      const before={...readState(target),tree:await treeUnread()}
      assert.equal(before.tree.hasUnread,true)
      assert(!covers(before.cursor,before.message),'The durable cursor must still precede the exact unread target')
      await snapshot('读游标验收：进入前的真实未读点')

      const readResponse=page.waitForResponse(response=>response.request().method()==='POST' &&
        new URL(response.url()).pathname==='/api/sessions/'+background+'/read',{timeout:5000})
      await page.evaluate(id=>{
        const target=document.querySelector('.session-row[data-session-id="'+id+'"]')
        const dots=()=>target.parentElement.querySelectorAll('.session-row[data-session-id="'+id+'"] .session-unread').length
        const trace={clickedAt:null,marks:[]}
        window.cursorAcceptance=trace
        const observer=new MutationObserver(()=>{
          const value=dots()
          if(trace.clickedAt!==null && trace.marks.at(-1)?.dots!==value) trace.marks.push({at:Date.now(),dots:value})
        })
        document.addEventListener('click',function onRead(event){
          if(!event.isTrusted || event.target.closest('.session-row')?.dataset.sessionId!==id) return
          document.removeEventListener('click',onRead,true)
          trace.clickedAt=Date.now()
          trace.marks.push({at:trace.clickedAt,dots:dots()})
          setTimeout(()=>observer.disconnect(),500)
        },true)
        observer.observe(document.body,{childList:true,subtree:true,attributes:true})
      },background)
      const [response]=await Promise.all([readResponse,select(page,background)])
      const readResponseAt=Date.now()
      assert.equal(response.status(),200)
      const receipt=await response.json()
      assert.deepEqual({ok:receipt.ok,sessionId:receipt.sessionId,hasUnread:receipt.hasUnread},{ok:true,sessionId:background,hasUnread:false})
      if(receipt.position) assert.deepEqual(receipt.position,{at:before.message.at,order:before.message.position})
      await page.waitForFunction(()=>window.cursorAcceptance.clickedAt!==null && Date.now()>=window.cursorAcceptance.clickedAt+500)
      const readWindow=await page.evaluate(()=>{
        const {clickedAt,marks}=window.cursorAcceptance
        return {clickedAt,marks,sampledAt:Date.now(),dotsAtDeadline:marks.filter(mark=>mark.at<=clickedAt+500).at(-1)?.dots}
      })
      assert.equal(readWindow.marks[0]?.dots,1,'There must be one marker at the trusted activation')
      assert.equal(readWindow.dotsAtDeadline,0,'There must be zero markers 500 ms after the trusted activation')
      const clearMs=readWindow.marks.find(mark=>mark.dots===0).at-readWindow.clickedAt
      assert(clearMs>=0 && clearMs<=500)
      const after={...readState(target),tree:await treeUnread()}
      assert.equal(after.tree.hasUnread,false)
      assert(covers(after.cursor,after.message),'The durable cursor must cover the same message identified before clicking')
      assert.equal(after.cursor.id,target.id,'A completed single reply is the last visible message at the first explicit read')
      await page.locator('.conversation-scroll .from-agent[data-message-id="'+target.id+'"]').waitFor()
      assert.equal(await unread(page,background).count(),0)
      await page.reload()
      await row(page,background).waitFor()
      assert.equal(await unread(page,background).count(),0)
      const reloaded={...readState(target),tree:await treeUnread()}
      assert.equal(reloaded.tree.hasUnread,false)
      assert.equal(reloaded.cursor.id,target.id)
      assert.equal(reloaded.cursor.at,target.at)
      await snapshot('同一回复标读后刷新仍为零个未读点')

      for (const tab of [page,peer,other]) await select(tab,first)
      const later=await visibleReply(marker('你好，这是已读后另外到达的一句问候。'))
      assert.notEqual(later.id,target.id)
      const newUnread={...readState(later),tree:await treeUnread()}
      assert.equal(newUnread.tree.hasUnread,true)
      assert.equal(newUnread.cursor.id,target.id)
      assert(!covers(newUnread.cursor,newUnread.message),'A distinct newer message must remain beyond the existing read cursor')
      await unread(page,background).waitFor({timeout:5000})
      assert.equal(await unread(page,background).count(),1)
      await snapshot('同一会话收到独立新消息，保留一个未读点')
      return {background,target,before,after,reloaded,later,newUnread,clearMs,readWindow,
        readRequestAt:response.request().timing().startTime,readResponseAt,readStatus:response.status(),readPosition:receipt.position}
    } })

    await check({ id: 'AC-CONV-007-01', title: '从实际派生的会话加载上级历史，另一标签同步显示同一条来源消息且没有重复', scope: 'partial', run: async () => {
      await select(page, first)
      const branchRows = page.locator('.session-row[data-depth="2"]')
      const previous = new Set(await branchRows.evaluateAll(rows => rows.map(row => row.dataset.sessionId)))
      const work = marker('请多轮修改欢迎词草稿，先整理第一版，再依次收集意见和定稿。')
      await send(page, work)
      const plan = page.locator('.msg-plan-card[data-complexity="C3"][data-status="pending"]')
      await plan.getByRole('button', { name: '确认执行' }).click()
      await page.locator('.msg-plan-card[data-complexity="C3"][data-status="confirmed"]').waitFor()
      const next = branchRows.filter({ visible: true })
      await page.waitForFunction(known => Array.from(document.querySelectorAll('.session-row[data-depth="2"]')).some(el => !known.includes(el.dataset.sessionId)), [...previous])
      const children = (await next.evaluateAll(rows => rows.map(row => row.dataset.sessionId))).filter(id => !previous.has(id))
      assert.equal(children.length, 1)
      const child = children[0]
      await select(page, child)
      // The peer subscribes to the new branch through its own ordinary session-list read.
      await peer.reload()
      await select(peer, child)
      await active(page, child).waitFor()
      assert.equal(await userMessage(peer, work).count(), 0)
      assert.equal(await userMessage(page, work).count(), 0)
      await peer.getByRole('button', { name: /^显示上级会话/ }).click()
      for (const tab of [peer, page]) {
        await userMessage(tab, work).waitFor()
        const article = tab.locator('.conversation-scroll .from-user').filter({ hasText: work })
        assert.equal(await article.count(), 1)
        assert.equal(await article.getAttribute('data-session-id'), first)
        assert.equal(await active(tab, child).count(), 1)
      }
      await snapshot('同源标签加载上级历史')
      return { parent: first, child, source: work, copiesPerTab: 1 }
    } })
  } finally {
    await observer.close()
    await peer.close()
  }
}
