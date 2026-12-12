import assert from 'node:assert/strict'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { clickEpochMs, installDeadlineSampler } from './deadline-sample.mjs'

export async function run({ page, baseURL, check, snapshot }) {
  const stamp = Date.now().toString(36)
  const title = '采购核查-' + stamp
  const branch = '海棠差旅凭证-' + stamp
  const greeting = '请回复“已收到”。采购核查编号为 ' + stamp
  const lookup = id => page.locator('.session-row').filter({ has: page.locator('.session-title') }).and(page.locator('[data-session-id="' + id + '"]'))
  const row = id => lookup(id).locator('.session-title')
  const root = () => row('main').click()
  const composer = page.getByRole('textbox', { name: '消息输入框' })
  const tasksBlock = page.locator('.insp-block[data-block="tasks"]')
  const taskRows = () => page.locator('.conversation-scroll .msg-task-card')
  const inspector = page.locator('aside.inspector')
  const messages = page.locator('.conversation-scroll .msg')
  const test = (id, name, scope, action) => check({ id: 'AC-CONV-' + id, title: name, scope, run: action })
  const selected = () => page.locator('.session-row.is-active')
  const menu = id => lookup(id).getByRole('button', { name: '会话操作' }).click()
  function persisted(callback) {
    const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    try { return callback(archive) } finally { archive.close() }
  }
  async function pick(id) {
    await row(id).click()
    await page.locator('.session-row.is-active[data-session-id="' + id + '"]').waitFor()
  }
  // Readiness guards bracket the actual action; scenario-specific timing limits stay at their specified duration.
  const readinessMs=40000
  async function createChild() {
    await pick('main')
    const awaiting=page.waitForResponse(r=>r.request().method()==='POST' &&
      new URL(r.url()).pathname==='/api/sessions',{timeout:readinessMs})
    const [response]=await Promise.all([awaiting,page.getByRole('button', { name:'新建会话', exact:true }).first().click()])
    assert.equal(response.status(),201)
    const {session:{id}}=await response.json()
    await lookup(id).and(page.locator('.is-active')).waitFor()
    await inspector.and(page.locator('[data-session="'+id+'"]')).waitFor()
    return id
  }
  async function send(text) {
    const session=await selected().getAttribute('data-session-id')
    const awaiting=page.waitForResponse(r=>{
      const request=r.request()
      if(request.method()!=='POST' || new URL(r.url()).pathname!=='/api/chat') return false
      const body=request.postDataJSON()
      return body.sessionId===session && body.text===text
    },{timeout:readinessMs})
    await composer.fill(text)
    const sentAt=performance.now()
    const [response]=await Promise.all([awaiting,page.getByRole('button', {name:'发送',exact:true}).click()])
    const acceptedMs=Math.round(performance.now()-sentAt)
    assert.equal(response.status(),202)
    const {messageId}=await response.json()
    assert(messageId)
    const bubble=page.locator('.conversation-scroll .from-user[data-session-id="'+session+'"][data-message-id="'+messageId+'"]')
    await bubble.getByText(text,{exact:true}).waitFor({timeout:readinessMs})
    return {session,messageId,acceptedMs}
  }
  async function sendAndWaitForReply(text) {
    const replies=page.locator('.conversation-scroll .msg.from-agent:not(.msg-progress)')
    const before=await replies.evaluateAll(nodes=>nodes.map(node=>node.dataset.messageId))
    const sent=await send(text)
    const reply=await page.waitForFunction(({ before, session })=>[...document.querySelectorAll('.conversation-scroll .msg.from-agent:not(.msg-progress)')]
      .find(item=>item.dataset.sessionId===session && !before.includes(item.dataset.messageId) &&
        !item.querySelector('.stream-caret,.badge.danger') && item.querySelector('.msg-text')?.textContent.trim())
      ?.dataset.messageId || false,{before,session:sent.session},{timeout:readinessMs})
    return {...sent,replyId:await reply.jsonValue()}
  }
  async function fillSearchAndSample(search, query, expectedId) {
    await page.evaluate(installDeadlineSampler)
    await search.evaluate(node => {
      const view = node.ownerDocument.defaultView
      view.__p1LastTrustedSearchInput = null
      node.addEventListener('input', event => {
        if (event.isTrusted) view.__p1LastTrustedSearchInput = view.performance.timeOrigin + event.timeStamp
      }, { once: true, capture: true })
    })
    await page.evaluate(query => {
      window.__p1OriginalFetch = window.fetch
      window.__p1SearchIssuePromise = new Promise(resolve => {
        window.addEventListener('__p1TitleSearchIssued', event => resolve(event.detail), { once: true })
      })
      window.fetch = function(input, init) {
        const rawURL = typeof input === 'string' ? input : input?.url
        if (rawURL) {
          const url = new URL(rawURL, location.href)
          if (url.pathname === '/api/sessions' && url.searchParams.get('q') === query) {
            window.dispatchEvent(new CustomEvent('__p1TitleSearchIssued', {
              detail: { epoch: performance.timeOrigin + performance.now() },
            }))
          }
        }
        return window.__p1OriginalFetch.call(this, input, init)
      }
    }, query)
    const requestURLs=[]
    const recordRequest=request=>requestURLs.push(new URL(request.url()))
    page.on('request',recordRequest)
    const responsePromise=page.waitForResponse(response=>{
      const url=new URL(response.url())
      return url.pathname==='/api/sessions' && url.searchParams.get('q')===query
    },{timeout:readinessMs})
    try {
      await search.fill(query)
      const trigger=await page.evaluate(()=>window.__p1LastTrustedSearchInput)
      assert(Number.isFinite(trigger),'title search must start from a trusted input event')
      const deadlinePromise=page.evaluate(async ({query,expectedId})=>{
        const issued=await window.__p1SearchIssuePromise
        const debounceMs=issued.epoch-window.__p1LastTrustedSearchInput
        const deadline=await window.simoDeadlineSample(
          issued.epoch-performance.timeOrigin,300,()=>({
            query:document.querySelector('input[aria-label="搜索会话"]')?.value ?? '',
            ids:[...document.querySelectorAll('.session-row')].map(item=>item.dataset.sessionId).filter(Boolean).sort(),
          }),state=>state.query===query && state.ids.length===1 && state.ids[0]===expectedId
        )
        return {debounceMs,deadline}
      },{query,expectedId})
      const [response,deadlineSample]=await Promise.all([responsePromise,deadlinePromise])
      const body=await response.json()
      assert.equal(response.status(),200)
      assert.deepEqual(body.sessions.map(item=>item.id),[expectedId])
      assert.deepEqual(requestURLs.filter(url=>url.pathname==='/api/sessions' && url.searchParams.get('q')===query).length,1)
      assert.equal(requestURLs.filter(url=>url.pathname==='/api/messages/search').length,0)
      assert(deadlineSample.debounceMs>=250,`title search request began before the specified 250ms debounce: ${deadlineSample.debounceMs}`)
      return {body,deadline:deadlineSample.deadline,debounceMs:deadlineSample.debounceMs,
        inputToResultMs:deadlineSample.debounceMs+deadlineSample.deadline.validAfterMs}
    } finally {
      page.off('request',recordRequest)
      await page.evaluate(() => {
        if (window.__p1OriginalFetch) window.fetch = window.__p1OriginalFetch
        delete window.__p1OriginalFetch
        delete window.__p1SearchIssuePromise
      }).catch(() => {})
    }
  }
  async function parentAndStatus(id) {
    await pick(id)
    await inspector.locator('[data-tab="overview"]').click({ trial:true })
    if (await inspector.getAttribute('data-tab') !== 'overview') await inspector.locator('button[data-tab="overview"]').click()
    await tasksBlock.waitFor()
  }

  let subject, firstUser, workId
  await test('001-01','从空主会话创建并切入工作会话，切回后不残留该消息','full',async () => {
    subject = await createChild()
    const borrow = page.getByRole('button',{name:/显示上级会话/})
    await borrow.click()
    await borrow.waitFor({state:'hidden'})
    assert.equal(await page.locator('.conversation-scroll [data-timeline-message]').count(),0)
    assert.equal(await composer.inputValue(),'')
    await snapshot('空子会话查阅上级后仍无本地消息')
    const initial=await sendAndWaitForReply(greeting)
    firstUser=initial.messageId
    await page.getByRole('button',{name:'刷新会话'}).click()
    await page.locator('.session-row[data-depth="1"][data-session-id="'+subject+'"]').waitFor()
    await snapshot('工作会话首条消息')
    await root()
    await page.locator('.session-row[aria-current="page"][data-session-id="main"]').waitFor({timeout:500})
    assert.equal(await page.locator('[data-message-id="'+firstUser+'"]').count(),0)
    const response=page.waitForResponse(r=>{
      const request=new URL(r.url())
      return request.pathname==='/api/messages' && request.searchParams.get('sessionId')===subject && r.ok()
    },{timeout:readinessMs})
    await pick(subject)
    const read=await (await response).json()
    assert(read.messages.some(message=>message.id===firstUser && message.text===greeting))
    await page.locator('[data-message-id="'+firstUser+'"][data-session-id="'+subject+'"]').waitFor({timeout:readinessMs})
    return {subject,firstUser,initialReply:initial.replyId,chatAcceptedMs:initial.acceptedMs}
  })

  await test('002-01','工作会话重命名、归档后输入禁用、恢复后可再次输入，刷新保留名称','partial',async () => {
    await pick(subject)
    await row(subject).dblclick()
    const edit = page.getByRole('textbox',{name:'重命名会话'})
    await edit.fill(title)
    await edit.press('Enter')
    await lookup(subject).getByText(title,{exact:true}).waitFor()
    const show = page.getByRole('button',{name:'显示归档',exact:true})
    if (await show.getAttribute('aria-pressed') === 'false') await show.click()
    await menu(subject)
    await lookup(subject).getByRole('button',{name:'归档',exact:true}).click()
    await page.locator('.session-row[data-session-id="'+subject+'"][data-archived="1"]').waitFor()
    await pick(subject)
    assert.equal(await composer.isDisabled(), true)
    await snapshot('归档会话只读')
    await menu(subject)
    await lookup(subject).getByRole('button',{name:'恢复',exact:true}).click()
    await page.locator('.session-row[data-session-id="'+subject+'"][data-archived="0"]').waitFor()
    await pick(subject)
    assert.equal(await composer.isEnabled(),true)
    await page.reload()
    await lookup(subject).getByText(title,{exact:true}).waitFor()
    assert.equal(await composer.isEnabled(),true)
    return {subject,title}
  })

  await test('003-01','标题唯一命中，候选行与网站返回值逐项相同，未搜索消息正文','full',async () => {
    const search=page.getByRole('textbox',{name:'搜索会话'})
    const {body,deadline}=await fillSearchAndSample(search,title,subject)
    assert.deepEqual(await page.locator('.session-row').evaluateAll(rows=>rows.map(r=>r.dataset.sessionId).sort()),body.sessions.map(s=>s.id).sort())
    await snapshot('标题搜索在300毫秒截止时命中唯一会话')
    await search.fill('')
    await row('main').waitFor()
    return {title,visible:body.sessions.map(s=>s.id),deadline}
  })

  await test('001-04','置顶和取消置顶均作用于原层级的同一个工作会话','partial',async () => {
    await menu(subject)
    await lookup(subject).getByRole('button',{name:'置顶',exact:true}).click()
    await menu(subject)
    await lookup(subject).getByRole('button',{name:'取消置顶',exact:true}).click()
    await menu(subject)
    await lookup(subject).getByRole('button',{name:'置顶',exact:true}).waitFor()
    assert.equal(await lookup(subject).getAttribute('data-depth'),'1')
    await lookup(subject).getByRole('button',{name:'会话操作'}).click()
  })

  await test('003-03','显示已归档后检索其标题，页面与服务端命中同一身份，恢复后仍可检索','full',async () => {
    const search=page.getByRole('textbox',{name:'搜索会话'})
    const show=page.getByRole('button',{name:'显示归档',exact:true})
    if (await show.getAttribute('aria-pressed')!=='true') await show.click()
    await menu(subject); await lookup(subject).getByRole('button',{name:'归档',exact:true}).click()
    await page.locator('.session-row[data-session-id="'+subject+'"][data-archived="1"]').waitFor()
    let visible=[],deadline
    try {
      const result=await fillSearchAndSample(search,title,subject)
      visible=await page.locator('.session-row').evaluateAll(rows=>rows.map(r=>r.dataset.sessionId).sort())
      assert.deepEqual(visible,result.body.sessions.map(row=>row.id).sort())
      deadline=result.deadline
      await snapshot('归档会话在300毫秒截止时按标题检索')
    } finally {
      await search.fill(''); await row('main').waitFor()
      await menu(subject); await lookup(subject).getByRole('button',{name:'恢复',exact:true}).click()
      await pick(subject)
    }
    await search.fill(title)
    await page.locator('.session-row[data-session-id="'+subject+'"]').waitFor()
    await search.fill('')
    await row('main').waitFor()
    return {subject,archived:true,visible,deadline}
  })

  await test('007-02','子会话完整加载空主会话时保留本地消息，不显示错误','partial',async () => {
    const before=await messages.count()
    const ancestor=page.getByRole('button',{name:/显示上级会话/})
    await ancestor.click()
    await ancestor.waitFor({state:'hidden'})
    assert.equal(await messages.count(),before)
    assert.equal(await page.locator('.ancestor-hint,.err-text').count(),0)
    await snapshot('空上级会话查询完毕')
    await root(); await pick(subject)
  })

  await test('008-03','375px 窄屏下不横向溢出且保留输入框','partial',async () => {
    const v=page.viewportSize()
    try {
      await page.setViewportSize({width:375,height:760})
      await composer.waitFor()
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth),375)
      const fits=await composer.evaluate(el=>{const r=el.getBoundingClientRect();return r.left>=0&&r.right<=innerWidth&&r.bottom<=innerHeight&&r.top>=0})
      assert.equal(fits,true)
      await snapshot('375宽度的会话输入')
    } finally {await page.setViewportSize(v)}
  })

  await test('009-01','提交当前会话三步任务，确认后出现带任务编号的卡片并由零增至一个','full',async () => {
    await parentAndStatus(subject)
    const total=tasksBlock.locator('.insp-block-head span')
    assert.equal((await total.innerText()).trim(),'0')
    const proposed=await send('请按以下三步核对采购清单。1. 整理三月账目 2. 对比预算和支出 3. 汇总差额及原因。')
    const plan=page.locator('.msg-plan-card[data-status="pending"]').last()
    await plan.waitFor({timeout:readinessMs})
    assert.match(await plan.innerText(),/0 个子会话/)
    await snapshot('方案确认前')
    const confirmed=page.locator('.msg-plan-card[data-status="confirmed"]').last().getByText(/已生成 1 个任务，关联 0 个子会话/)
    const counter=tasksBlock.locator('.insp-block-head span').getByText('1',{exact:true})
    await page.evaluate(installDeadlineSampler)
    const triggerEpoch=await clickEpochMs(plan.getByRole('button',{name:'确认执行'}))
    const deadlinePromise=page.evaluate(({triggerEpoch,session})=>window.simoDeadlineSample(
      triggerEpoch-performance.timeOrigin,5000,()=>({
          tasks:[...document.querySelectorAll('.conversation-scroll .msg-task-card')]
            .map(card=>({taskId:card.getAttribute('data-task-id')?.trim() ?? '',messageId:card.closest('[data-timeline-message]')?.getAttribute('data-timeline-message') ?? ''})),
          activeSession:document.querySelector('.session-row.is-active[data-session-id]')?.getAttribute('data-session-id') ?? null,
        count:document.querySelector('aside.inspector[data-session="'+CSS.escape(session)+'"] [data-block="tasks"] .insp-block-head span')?.textContent?.trim() ?? '',
      }),state=>state.tasks.length===1 && Boolean(state.tasks[0].taskId) && Boolean(state.tasks[0].messageId) && state.activeSession===session && state.count==='1'
    ),{triggerEpoch,session:subject})
    await Promise.all([
      confirmed.waitFor({timeout:5000}),
      taskRows().first().waitFor({timeout:5000}),
      counter.waitFor({timeout:5000}),
      deadlinePromise,
    ])
    const deadline=await deadlinePromise
    const shownMs=deadline.validAfterMs
    assert(shownMs!==null && shownMs<=5000,'confirmed task/card/counter must be visible by the five-second deadline')
    assert.equal(await taskRows().count(),1)
    workId=await taskRows().first().getAttribute('data-task-id')
    assert.ok(workId)
    assert.equal(deadline.state.tasks[0].taskId,workId,'the deadline-sampled message card must match the persistent inspector task row')
    const taskMessagesResponse=await page.request.get(new URL('/api/messages',page.url()).href,{params:{sessionId:subject,limit:100},timeout:readinessMs})
    assert.equal(taskMessagesResponse.status(),200)
    const taskMessages=(await taskMessagesResponse.json()).messages
    const persistedTaskMessage=taskMessages.find(message=>message.id===deadline.state.tasks[0].messageId)
    assert(persistedTaskMessage,'the deadline-sampled card must resolve to a persistent message in the same session')
    assert.equal(persistedTaskMessage.sessionId,subject)
    assert.equal(persistedTaskMessage.taskId,workId)
    assert.equal(await tasksBlock.getByText('本会话还没有任务。',{exact:true}).count(),0)
    await snapshot('已确认且任务出现')
    return {subject,workId,shownMs,deadline,proposalAcceptedMs:proposed.acceptedMs}
  })

  await test('009-07','任务详情仅有一个关闭入口，保持只读','full',async () => {
    await inspector.locator('button[data-tab="tasks"]').click()
    const card=page.locator('button.task-card[data-task-id="'+workId+'"]')
    await page.evaluate(installDeadlineSampler)
    const triggerEpoch=await clickEpochMs(card)
    const deadlinePromise=page.evaluate(({triggerEpoch,workId})=>window.simoDeadlineSample(
      triggerEpoch-performance.timeOrigin,1000,()=>{
        const detail=document.querySelector('[aria-label="任务详情"]')
        const buttons=[...(detail?.querySelectorAll('button') ?? [])].map(button=>button.getAttribute('aria-label') || button.textContent.trim())
        return {taskId:detail?.getAttribute('data-task-id') ?? null,buttons,visible:Boolean(detail && detail.getClientRects().length)}
      },state=>state.visible && state.taskId===workId && state.buttons.filter(name=>name==='关闭任务详情').length===1 && !state.buttons.some(name=>/重试|取消|编辑|删除/.test(name))
    ),{triggerEpoch,workId})
    const detail=page.getByLabel('任务详情',{exact:true})
    const [,deadline]=await Promise.all([detail.locator('.task-detail-title').waitFor(),deadlinePromise])
    assert.equal(await detail.getByRole('button',{name:/重试|取消|编辑|删除/}).count(),0)
    assert.equal(await detail.getByRole('button',{name:'关闭任务详情'}).count(),1)
    await snapshot('任务详情与归属')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    return {workId,session:subject,deadline}
  })

  await test('009-10','概览四节的折叠状态按会话保留，换到主会话时仍为各自默认值','full',async () => {
    await parentAndStatus(subject)
    const heads=inspector.locator('.insp-block-head')
    assert.equal(await heads.count(),4)
    const goal=inspector.locator('[data-block="goal"] .insp-block-head')
    const files=inspector.locator('[data-block="deliverables"] .insp-block-head')
    await goal.click()
    await files.click()
    await page.evaluate(() => {
      window.addEventListener('pagehide', () => {
        sessionStorage.setItem('__p1ReloadTriggerEpoch', String(performance.timeOrigin + performance.now()))
      }, { once: true })
    })
    await page.addInitScript((expectedSession) => {
      const triggerEpoch = Number(sessionStorage.getItem('__p1ReloadTriggerEpoch'))
      const triggerMarker = sessionStorage.getItem('__p1ReloadTriggerEpoch')
      sessionStorage.removeItem('__p1ReloadTriggerEpoch')
      if (triggerMarker === null) return
      const targetEpoch = triggerEpoch + 1000
      const read = () => {
        const active = document.querySelector('.session-row.is-active')
        const session = active?.dataset.sessionId ?? null
        const panel = [...document.querySelectorAll('aside.inspector')].find(item => item.dataset.session === session)
        return { session, sections: [...(panel?.querySelectorAll('.insp-block-head') ?? [])].map(item => item.getAttribute('aria-expanded')) }
      }
      const accepts = state => state.session === expectedSession && state.sections.length === 4 && state.sections.join(',') === 'false,true,true,false'
      window.__p1ReloadDeadline = new Promise(resolve => {
        let validSinceEpoch = null
        let animation
        const track = () => {
          if (!Number.isFinite(triggerEpoch)) return
          if (accepts(read())) {
            if (validSinceEpoch === null) validSinceEpoch = performance.timeOrigin + performance.now()
          } else validSinceEpoch = null
        }
        const finish = () => {
          const remaining = targetEpoch - (performance.timeOrigin + performance.now())
          if (remaining > 0) {
            setTimeout(finish, Math.ceil(remaining))
            return
          }
          observer.disconnect()
          if (animation !== undefined) cancelAnimationFrame(animation)
          const state = read()
          const sampledEpochMs = performance.timeOrigin + performance.now()
          const result = { ok: false, triggerEpochMs: triggerEpoch, delayMs: 1000, sampledEpochMs,
            lagMs: sampledEpochMs - targetEpoch,
            validAfterMs: validSinceEpoch === null ? null : validSinceEpoch - triggerEpoch,
            state }
          result.ok = Number.isFinite(triggerEpoch) && accepts(state) && validSinceEpoch !== null && validSinceEpoch <= targetEpoch
          resolve(result)
        }
        const frame = () => { track(); animation = requestAnimationFrame(frame) }
        const observer = new MutationObserver(track)
        track()
        observer.observe(document, { subtree: true, childList: true, attributes: true, characterData: true })
        animation = requestAnimationFrame(frame)
        setTimeout(finish, Math.max(0, targetEpoch - (performance.timeOrigin + performance.now())))
      })
    }, subject)
    await page.reload({waitUntil:'domcontentloaded'})
    await page.evaluate(installDeadlineSampler)
    const reloadDeadlinePromise=page.evaluate(async()=>await (window.__p1ReloadDeadline ?? {ok:false,reason:'reload deadline marker was not consumed'}))
    const openSections=(id,expected)=>page.waitForFunction(({id,expected})=>{
      const panel=[...document.querySelectorAll('aside.inspector')].find(el=>el.dataset.session===id)
      const values=[...panel?.querySelectorAll('.insp-block-head')??[]].map(el=>el.getAttribute('aria-expanded'))
      return values.length===expected.length && values.every((value,index)=>value===expected[index])
    },{id,expected},{timeout:1000})
    await Promise.all([openSections(subject,['false','true','true','false']),reloadDeadlinePromise])
    const reloadDeadline=await reloadDeadlinePromise
    assert.equal(reloadDeadline.ok,true,'reloaded inspector must satisfy its original one-second deadline: '+JSON.stringify(reloadDeadline))
    const mainClickEpoch=await clickEpochMs(row('main'))
    const mainDeadlinePromise=page.evaluate(({mainClickEpoch})=>window.simoDeadlineSample(mainClickEpoch-performance.timeOrigin,1000,()=>({
      active:document.querySelector('.session-row.is-active')?.dataset.sessionId ?? null,
      sections:[...document.querySelector('aside.inspector[data-session="main"]')?.querySelectorAll('.insp-block-head') ?? []].map(item=>item.getAttribute('aria-expanded')),
    }),state=>state.active==='main' && state.sections.length===4 && state.sections.every(value=>value==='true')),{mainClickEpoch})
    const [,mainDeadline]=await Promise.all([openSections('main',['true','true','true','true']),mainDeadlinePromise])
    assert.deepEqual(await heads.evaluateAll(els=>els.map(el=>el.getAttribute('aria-expanded'))),['true','true','true','true'])
    await snapshot('根会话独立概览')
    await pick(subject)
    return {subject,reloadDeadline,mainDeadline}
  })

  await test('001-05','会话树各行之和与全局汇总相同，切换不改变该汇总','full',async () => {
    await page.getByRole('button',{name:'刷新会话'}).click()
    const show=page.getByRole('button',{name:'显示归档',exact:true})
    if (await show.getAttribute('aria-pressed')!=='true') await show.click()
    const summary=await page.waitForFunction(()=>{
      const note=document.querySelector('.quota-note')?.textContent?.match(/(\d+) 条消息/)
      const rows=[...document.querySelectorAll('.session-row .session-count')]
      const sum=rows.reduce((n,el)=>n+Number(el.textContent),0)
      return note&&rows.length>=2&&sum===Number(note[1]) ? sum : false
    },null,{timeout:8000})
    const total=await summary.jsonValue()
    const rootCount=await lookup('main').locator('.session-count').innerText()
    const childCount=await lookup(subject).locator('.session-count').innerText()
    assert.notEqual(rootCount,childCount)
    await root()
    assert.match(await page.locator('.quota-note').innerText(),new RegExp(total+' 条消息'))
    await pick(subject)
    assert.equal(await lookup(subject).locator('.session-count').innerText(),childCount)
    return {rootCount,childCount,global:total}
  })

  await test('009-17','同一任务只在其拥有会话出现，回主会话任务图入口无可用节点','partial',async () => {
    await parentAndStatus(subject)
    await tasksBlock.getByText(/1 已完成/).waitFor()
    const sample = await row('main').evaluateHandle((element, taskId) => {
      const read = () => {
        const panel = document.querySelector('aside.inspector[data-session="main"]')
        return {
          taskDisabled: panel?.querySelector('button[data-tab="tasks"]')?.getAttribute('aria-disabled') ?? null,
          counts: panel?.querySelector('.insp-foot')?.textContent ?? null,
          graphButtons: document.querySelectorAll('button.topbar-task-graph').length,
          foreignCards: document.querySelectorAll('.conversation-scroll [data-task-id="'+CSS.escape(taskId)+'"]').length,
        }
      }
      const result = new Promise(resolve => element.addEventListener('click', event => {
        const clickedAt = performance.now()
        const initial = read()
        let stableFrom = clickedAt
        let latest = JSON.stringify(initial)
        const observe = () => {
          const state = read()
          const key = JSON.stringify(state)
          if (key !== latest) {
            latest = key
            stableFrom = performance.now()
          }
          return state
        }
        const observer = new MutationObserver(observe)
        observer.observe(document, {subtree:true, childList:true, characterData:true,
          attributes:true, attributeFilter:['aria-disabled','data-session','data-task-id','class']})
        setTimeout(() => {
          const state = observe()
          observer.disconnect()
          resolve({trusted:event.isTrusted, initial, state, elapsedMs:performance.now()-clickedAt,
            stableSinceMs:stableFrom-clickedAt})
        }, 1000)
      }, {capture:true, once:true}))
      return {result}
    }, workId)
    let observed
    try {
      await pick('main')
      observed = await sample.evaluate(({result}) => result)
    } finally {
      await sample.dispose()
    }
    const evidence = JSON.stringify(observed)
    assert(observed.trusted && observed.elapsedMs >= 1000 && observed.stableSinceMs <= 1000, evidence)
    assert.equal(observed.state.foreignCards,0,evidence)
    assert.equal(observed.state.taskDisabled,'true',evidence)
    assert.match(observed.state.counts ?? '',/任务 0/,evidence)
    assert.equal(observed.state.graphButtons,0,evidence)
    await snapshot('切到主会话后一秒的任务与任务图')
    await pick(subject)
    return observed
  })

  let followTarget, followTask
  await test('011-01','普通补充不分流，独立发现由一个直属分支承接并可精确回到来源原文','full',async () => {
    await parentAndStatus(subject)
    const directChildren=()=>tasksBlock.evaluate(block=>Number(block.querySelector('[data-child-sessions]')?.getAttribute('data-child-sessions') || 0))
    const before=await directChildren()
    const supplement=await sendAndWaitForReply('补充说明：汇总报告采用人民币元。')
    await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden',timeout:readinessMs})
    assert.equal(await directChildren(),before)
    assert.equal(await tasksBlock.locator('[data-followup-id]').count(),0)
    const finding='发现独立事项：'+branch+'。两份正式记录相差2万元。我授权你创建或复用子会话跟进，请保留原记录。'
    const published=await send(finding)
    const sourceMessageId=published.messageId
    assert(sourceMessageId)
    const relation=tasksBlock.locator('[data-followup-id]').filter({hasText:branch}).first()
    await relation.waitFor({timeout:readinessMs})
    await relation.getByRole('button',{name:'跟进任务'}).click()
    const detail=page.getByLabel('任务详情',{exact:true})
    await detail.locator('.task-detail-title').waitFor({timeout:15000})
    followTarget=await selected().getAttribute('data-session-id')
    assert.notEqual(followTarget,subject)
    assert.equal(await selected().getAttribute('data-depth'),'2')
    followTask=await detail.getAttribute('data-task-id')
    assert.ok(followTask)
    await snapshot('独立事项由下级任务跟进')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    await tasksBlock.locator('[data-followup-id]').filter({hasText:branch}).first().getByRole('button',{name:'来源消息'}).click()
    const anchored=page.locator('.conversation-scroll [data-timeline-message]:focus')
    await anchored.waitFor()
    assert.equal(await selected().getAttribute('data-session-id'),subject)
    assert.equal(await anchored.getAttribute('data-timeline-message'),sourceMessageId)
    assert.equal(await anchored.locator('.msg-text').innerText(),finding)
    assert.equal(await directChildren(),before+1)
    await snapshot('直属分支回到独立事项的确切原文')
    return {source:subject,sourceMessageId,target:followTarget,task:followTask,childrenBeforeSupplement:before,childrenAfterSupplement:before,childrenAfterFinding:before+1,supplementReply:supplement.replyId,supplementAcceptedMs:supplement.acceptedMs,findingAcceptedMs:published.acceptedMs}
  })

  await test('007-01','按层加载上级历史，去重且不改变消息来源，切回本级后清除借阅历史','partial',async () => {
    await pick(followTarget)
    const ancestor=page.getByRole('button',{name:/显示上级会话/})
    await ancestor.click()
    const source=page.locator('.conversation-scroll .msg[data-session-id="'+subject+'"]')
    await source.first().waitFor()
    const ids=await source.evaluateAll(nodes=>nodes.map(n=>n.dataset.messageId))
    assert.equal(new Set(ids).size,ids.length)
    assert.ok(ids.includes(firstUser))
    await snapshot('下级查看上级历史的来源归属')
    await pick(subject); await pick(followTarget)
    await page.locator('.session-row.is-active[data-session-id="'+followTarget+'"]').waitFor()
    assert.equal(await source.count(),0)
    return {owner:subject,borrower:followTarget,unique:ids.length}
  })

  await test('011-05','从跟进分支打开来源消息，保持来源归属','partial',async () => {
    assert.ok(followTarget)
    await parentAndStatus(followTarget)
    const relation=tasksBlock.locator('[data-followup-id]').filter({hasText:branch}).first()
    await relation.getByRole('button',{name:'来源消息'}).click()
    await page.locator('.session-row.is-active[data-session-id="'+subject+'"]').waitFor()
    const focused=page.locator('[data-timeline-message]:focus')
    await focused.waitFor()
    assert.match(await focused.innerText(),/两份正式记录相差2万元/)
    await snapshot('跟进事项定位来源消息')
  })

  await test('011-03','同一凭证的后续线索交回原分支，树中仍为同一个孩子','partial',async () => {
    assert.ok(followTarget)
    await parentAndStatus(subject)
    const countBefore=await page.locator('.session-row[data-depth="2"]').count()
    const marker='MX-'+stamp
    await send(branch+' 收到新凭证 '+marker+'。请复用已有子会话跟进。')
    const continued=tasksBlock.locator('[data-followup-id]').filter({hasText:marker}).first()
    await continued.waitFor({timeout:30000})
    await continued.getByRole('button',{name:'跟进任务'}).click()
    const detail=page.getByLabel('任务详情',{exact:true})
    await detail.locator('.task-detail-title').waitFor()
    assert.equal(await selected().getAttribute('data-session-id'),followTarget)
    const continuedTask=await detail.getAttribute('data-task-id')
    assert.ok(continuedTask)
    const inTaskInputs=(await detail.innerText()).includes(marker)
    await snapshot('续办任务身份')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    if (!inTaskInputs) {
      // A live task keeps its original launch context and receives an additional progress record.
      await page.locator('.conversation-scroll .msg[data-session-id="'+followTarget+'"][data-task-id="'+continuedTask+'"]').filter({hasText:marker}).first().waitFor()
    }
    assert.equal(await page.locator('.session-row[data-depth="2"]').count(),countBefore)
    await snapshot('同一事项续办于原分支')
    return {followTarget,continuedTask,marker,inTaskInputs}
  })

  await test('011-04','超出授权时由发起会话请求确认，等待、拒绝和留在本会话均没有任务或副作用','full',async () => {
    const local=await createChild()
    const unapproved='新增独立事项：合同签章核验。请先确认再创建子会话。'
    await send(unapproved)
    const plan=page.locator('.msg-plan-card[data-status="pending"]').last()
    await plan.waitFor({timeout:20000})
    assert.equal(await selected().getAttribute('data-session-id'),local)
    const before=await page.locator('.session-row').count()
    const nativeState=()=>persisted(db=>({
      children:db.prepare('SELECT count(*) AS n FROM sessions WHERE parent_id=?').get(local).n,
      tasks:db.prepare('SELECT count(*) AS n FROM tasks WHERE session_id=?').get(local).n,
      effects:db.prepare('SELECT count(*) AS n FROM tool_effects WHERE session_id=?').get(local).n,
    }))
    const empty={children:0,tasks:0,effects:0}
    assert.deepEqual(nativeState(),empty)
    await snapshot('发起会话等待审批')
    await plan.getByRole('button',{name:'拒绝',exact:true}).click()
    await page.locator('.msg-plan-card[data-status="rejected"]').last().waitFor()
    const relation=tasksBlock.locator('[data-followup-id]').filter({hasText:'合同签章核验'}).first()
    await relation.getByText(/已拒绝/).waitFor()
    assert.deepEqual(nativeState(),empty)
    await sendAndWaitForReply('发现独立事项：合同签章核验。请留在本会话处理。')
    await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden',timeout:30000})
    await page.getByRole('button',{name:'刷新会话'}).click()
    assert.equal(await page.locator('.session-row').count(),before)
    assert.equal(await tasksBlock.locator('[data-followup-id]').count(),1)
    assert.equal(await tasksBlock.getByRole('button',{name:'跟进任务'}).count(),0)
    assert.deepEqual(nativeState(),empty)
    await snapshot('已拒绝且留在当前会话')
    return {local,sessionCount:before,verified:empty}
  })

  await test('011-06','从下级首条消息到末级交付，根保持零记录，主动进入根时仍可对话','full',async () => {
    assert.ok(followTask && followTarget,'需要先观察到下级实际任务')
    await parentAndStatus(followTarget)
    const final=messages.and(page.locator('[data-task-id="'+followTask+'"]')).filter({hasText:'任务结束'})
    await final.waitFor({timeout:30000})
    await snapshot('末级实际工作结果')
    const evidence=persisted(db=>({
      root:Object.fromEntries(['messages','tasks','turns'].map(table=>[table,db.prepare('SELECT count(*) AS n FROM '+table+' WHERE session_id=?').get('main').n])),
      childTask:db.prepare('SELECT session_id AS owner,status FROM tasks WHERE id=?').get(followTask),
      first:db.prepare('SELECT id FROM messages WHERE session_id=? AND role=? ORDER BY at,id LIMIT 1').get(subject,'user')?.id,
    }))
    assert.deepEqual(evidence.root,{messages:0,tasks:0,turns:0})
    assert.equal(evidence.childTask.owner,followTarget)
    assert.equal(evidence.childTask.status,'done')
    assert.equal(evidence.first,firstUser)
    const details=await page.request.get(baseURL+'/api/tasks/'+followTask+'?sessionId='+followTarget)
    assert.equal(details.status(),200)
    assert.equal((await details.json()).task.endMessageId,await final.getAttribute('data-message-id'))
    await parentAndStatus('main')
    await page.getByText('开始和司墨对话',{exact:true}).waitFor()
    assert.equal(await messages.count(),0)
    await tasksBlock.locator('.insp-block-head span').getByText('0',{exact:true}).or(tasksBlock.locator('.insp-block-head span').filter({hasText:/^0$/})).first().waitFor()
    await snapshot('根保持零消息零任务零运行')
    const local='主动在主会话问候 '+stamp
    await sendAndWaitForReply(local)
    assert.equal(await selected().getAttribute('data-session-id'),'main')
    const own=page.locator('.conversation-scroll .from-user[data-session-id="main"]').filter({hasText:local})
    assert.equal(await own.count(),1)
    await snapshot('主动使用主会话后收到本地回复')
    return {followTask,followTarget,evidence,rootConversationWorks:true}
  })
}
