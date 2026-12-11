import assert from 'node:assert/strict'

const row = (tab, id) => tab.locator('.session-row[data-session-id="' + id + '"]')
const input = tab => tab.getByRole('textbox', { name: '搜索会话' })
const composer = tab => tab.getByRole('textbox', { name: '消息输入框' })

async function select(tab, id) {
  await row(tab, id).locator('.session-title').click()
  await tab.locator('.session-row.is-active[data-session-id="' + id + '"]').waitFor()
}

async function createNamed(tab, name, text) {
  await select(tab, 'main')
  await tab.getByRole('button', { name: '新建会话', exact: true }).first().click()
  const child = tab.locator('.session-row.is-active:not([data-session-id="main"])')
  await child.waitFor()
  const id = await child.getAttribute('data-session-id')
  await composer(tab).fill(text)
  await tab.getByRole('button', { name: '发送', exact: true }).click()
  await tab.locator('.conversation-scroll .from-user').getByText(text, { exact: true }).waitFor()
  await tab.locator('.conversation-scroll .from-agent .msg-text').filter({ hasText: /\S/ }).first().waitFor()
  await child.locator('.session-title').dblclick()
  const edit = tab.getByRole('textbox', {name: '重命名会话'})
  await edit.fill(name)
  await edit.press('Enter')
  await child.getByText(name, {exact: true}).waitFor()
  return id
}

async function results(tab, ids) {
  await tab.waitForFunction(expected => {
    const rows = Array.from(document.querySelectorAll('.session-row'), node => node.dataset.sessionId)
    return rows.length === expected.length && expected.every(id => rows.includes(id))
  }, ids)
}

async function sampleUnreadAfterReload(tab, id) {
  const startedAt = Date.now()
  const requests = []
  const relevant = request => {
    const {pathname} = new URL(request.url())
    return pathname === '/api/sessions/tree' || pathname === '/api/sessions' ||
      pathname === '/api/sessions/' + id + '/read'
  }
  const record = (request, stage, detail) => {
    if (!relevant(request)) return
    const {pathname, search} = new URL(request.url())
    requests.push({elapsedMs: Date.now() - startedAt, method: request.method(),
      url: pathname + search, stage, ...detail})
  }
  const sent = request => record(request, 'request')
  const failed = request => record(request, 'requestfailed', {error: request.failure()?.errorText})
  const received = response => record(response.request(), 'response', {status: response.status()})
  tab.on('request', sent)
  tab.on('requestfailed', failed)
  tab.on('response', received)
  try {
    const navigation = await tab.reload({waitUntil:'domcontentloaded'})
    const browser = await tab.evaluate(async sessionId => {
      const navigationTiming = performance.getEntriesByType('navigation')[0]
      const readDot = () => {
        const node = document.querySelector('.session-row[data-session-id="' + CSS.escape(sessionId) + '"]')
        return {timeMs: performance.now(), dot: node ? node.querySelectorAll('[data-unread]').length : null}
      }
      let lastChange = readDot()
      let firstRow = lastChange.dot === null ? null : lastChange
      const observe = () => {
        const sample = readDot()
        if (sample.dot !== lastChange.dot) lastChange = sample
        if (!firstRow && sample.dot !== null) firstRow = sample
        return sample
      }
      const observer = new MutationObserver(observe)
      observer.observe(document, {subtree:true, childList:true, attributes:true, attributeFilter:['data-unread']})
      try {
        if (!navigationTiming.loadEventStart) {
          await new Promise(resolve => window.addEventListener('load', resolve, {once:true}))
        }
        const loadMs = navigationTiming.loadEventStart
        const targetMs = loadMs + 1000
        const delayMs = targetMs - performance.now()
        if (delayMs <= 0) return {loadMs, targetMs, firstRow, missedDeadline:true}
        const atDeadline = await new Promise(resolve => setTimeout(() => resolve(observe()), Math.ceil(delayMs)))
        return {loadMs, targetMs, firstRow, lastChange, atDeadline, timingErrorMs:atDeadline.timeMs-targetMs}
      } finally {
        observer.disconnect()
      }
    }, id)
    const observed = {sessionId:id, navigationStatus:navigation?.status(), ...browser, requests}
    assert.equal(observed.atDeadline?.dot, 0, JSON.stringify(observed))
    assert(observed.timingErrorMs >= 0 && observed.lastChange.timeMs <= observed.targetMs, JSON.stringify(observed))
    return observed
  } finally {
    tab.off('request', sent)
    tab.off('requestfailed', failed)
    tab.off('response', received)
  }
}

export async function run({page, context, baseURL, check, snapshot}) {
  const key = Date.now().toString(36)
  const title = '海棠采购' + key
  const archiveTitle = '雨夜档案' + key
  const bodyOnly = '午后图书' + key
  const subject = await createNamed(page, title, '你好，请回复收到。')
  const archive = await createNamed(page, archiveTitle, '你好，两个编号为 ' + title + ' 和 ' + bodyOnly)
  const search = input(page)
  const noMatch = page.getByText('没有匹配的会话', {exact:true})
  const showArchived = page.getByRole('button', {name:'显示归档',exact:true})
  const clear = async () => { await search.fill(''); await row(page, 'main').waitFor() }

  async function createUnreadChild(keyPart) {
    const previous = await page.locator('.session-row[data-depth="2"]').evaluateAll(rows => rows.map(item => item.dataset.sessionId))
    const writer = await context.browser().newContext({locale:'zh-CN', viewport:{width:1600,height:1000}})
    try {
      const tab = await writer.newPage()
      await tab.goto(baseURL)
      await select(tab, subject)
      const request = '请多轮修改欢迎词草稿，先整理第一版，再依次收集意见和定稿。稿件编号：' + keyPart
      await composer(tab).fill(request)
      await tab.getByRole('button',{name:'发送',exact:true}).click()
      await tab.locator('.msg-plan-card[data-complexity="C3"][data-status="pending"]')
        .getByRole('button',{name:'确认执行'}).click()
      await page.waitForFunction(known => Array.from(document.querySelectorAll('.session-row[data-depth="2"]'))
        .some(item => !known.includes(item.dataset.sessionId) && item.querySelector('[data-unread]')),previous)
      const ids = await page.locator('.session-row[data-depth="2"]').evaluateAll(rows => rows.map(item => item.dataset.sessionId))
      const added = ids.filter(id => !previous.includes(id))
      assert.equal(added.length,1)
      const id=added[0]
      return {id, name:await row(page,id).locator('.session-title').innerText()}
    } finally { await writer.close() }
  }

  await check({id:'AC-CONV-003-01', title:'标题命中仅显示该子会话，其他会话相同正文不命中，清空恢复树', scope:'partial', run:async () => {
    await search.fill(title)
    await results(page, [subject])
    await snapshot('关键词只命中有对应标题的子会话')
    await search.fill(bodyOnly)
    await noMatch.waitFor()
    assert.equal(await page.locator('.session-row').count(), 0)
    await snapshot('只在消息正文出现时显示无匹配')
    await clear()
    for (const id of [subject, archive]) await row(page, id).waitFor()
    return {uniqueTitle:title, bodyOnly, matched:subject, restored:[subject,archive]}
  }})

  await check({id:'AC-CONV-003-03', title:'归档显示开关决定归档会话的可见范围，结果仍可打开只读', scope:'partial', run:async () => {
    await clear()
    if (await showArchived.getAttribute('aria-pressed') === 'true') await showArchived.click()
    await row(page, archive).getByRole('button',{name:'会话操作'}).click()
    await row(page, archive).getByRole('button',{name:'归档',exact:true}).click()
    await row(page, archive).waitFor({state:'hidden'})
    await search.fill(archiveTitle)
    await noMatch.waitFor()
    await showArchived.click()
    await results(page,[archive])
    await select(page, archive)
    assert.equal(await composer(page).isDisabled(),true)
    assert.equal(await row(page,archive).getAttribute('data-archived'),'1')
    await snapshot('显示归档后可以按标题打开原只读会话')
    await clear()
    return {archived:archive, query:archiveTitle}
  }})

  await check({id:'AC-CONV-003-02', title:'搜索断网后显示一个错误及零行，重试恢复；后台子会话在搜索中显示未读，阅读后刷新仍已读', scope:'partial', run:async () => {
    await clear()
    await select(page, subject)
    const failure = page.getByText('搜索失败，请重试',{exact:true})
    try {
      await context.setOffline(true)
      await search.fill(title)
      await failure.waitFor()
      assert.equal(await failure.count(),1)
      assert.equal(await page.locator('.session-row').count(),0)
      assert.equal(await noMatch.count(),0)
      await snapshot('断网搜索明确报错且列表为空')
    } finally { await context.setOffline(false) }
    await page.locator('.sidebar-scroll').getByRole('button',{name:'重试'}).click()
    await results(page,[subject])
    assert.equal(await search.inputValue(),title)
    await clear()
    const {id:childId, name:childTitle} = await createUnreadChild(key)
    await search.fill(childTitle)
    await results(page,[childId])
    await row(page,childId).getByLabel('未读').waitFor()
    await snapshot('标题命中的后台子会话保留未读点')
    await select(page,childId)
    await row(page,childId).getByLabel('未读').waitFor({state:'hidden'})
    await page.locator('.conversation-scroll .msg[data-session-id="'+childId+'"]')
      .filter({hasText:/任务结束/}).first().waitFor({timeout:30000})
    const reload = await sampleUnreadAfterReload(page, childId)
    await snapshot('刷新后读过的搜索结果保持已读')
    return {retriedQuery:title, background:childId, childTitle, reload}
  }})

  await check({id:'AC-CONV-003-02', title:'指定标题查询首次返回 500，重试恢复；跨标签读掉真实后台会话后刷新保留',scope:'full',method:'页面、受控 HTTP 故障与真实服务',run:async () => {
    await clear()
    await select(page,subject)
    const match = url => url.pathname === '/api/sessions' && url.searchParams.get('q') === title
    let attempts=0
    await page.route(match, async route => {
      attempts++
      if (attempts===1) await route.fulfill({status:500,contentType:'application/json',body:JSON.stringify({ok:false,error:{message:'搜索暂不可用'}})})
      else await route.continue()
    })
    try {
      const failed=page.waitForResponse(response => match(new URL(response.url())) && response.status()===500)
      await search.fill(title)
      await failed
      const failure=page.getByText('搜索失败，请重试',{exact:true})
      await failure.waitFor({timeout:1000})
      assert.equal(await failure.count(),1)
      assert.equal(await page.locator('.session-row').count(),0)
      assert.equal(await noMatch.count(),0)
      await snapshot('指定搜索请求返回500且没有伪空态')
      const retried=page.waitForResponse(response => match(new URL(response.url())) && response.ok())
      await page.locator('.sidebar-scroll').getByRole('button',{name:'重试'}).click()
      await retried
      await results(page,[subject])
      assert.equal(attempts,2)
    } finally { await page.unroute(match) }
    await clear()
    const peer=await context.newPage()
    try {
      await peer.goto(baseURL)
      await select(peer,subject)
      const {id:childId,name:childTitle}=await createUnreadChild('双页'+key)
      const dot=tab=>row(tab,childId).getByLabel('未读')
      for(const tab of [page,peer]) {
        await dot(tab).waitFor()
        assert.equal(await dot(tab).count(),1)
        assert.equal((await dot(tab).innerText()).trim(),'')
      }
      await search.fill(childTitle)
      await results(page,[childId])
      await select(peer,childId)
      await dot(page).waitFor({state:'hidden',timeout:1000})
      await dot(peer).waitFor({state:'hidden',timeout:1000})
      const reload = await sampleUnreadAfterReload(page, childId)
      await snapshot('另一标签阅读后台会话后刷新未读点为零')
      return {failedStatus:500,retryStatus:'2xx',attempts,markedRead:childId,reload}
    } finally { await peer.close() }
  }})

}
