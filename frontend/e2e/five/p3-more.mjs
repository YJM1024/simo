import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { verifyDeniedOrigin } from './denied-origin.mjs'
import { tabToWorkbenchControl } from './p3.mjs'

// Fresh SIMO_HOME and the executable's normal mock-model mode. Chrome's network
// settings change latency/availability. Permission checks forward the actual operator-gate response.
export async function run({ page, context, baseURL, check, snapshot }) {
  const nav = page.getByRole('navigation', { name: '页面' })
  const work = () => nav.getByRole('button', {name:'工作台', exact:true}).click()
  const chat = () => nav.getByRole('button', {name:'对话', exact:true}).click()
  const bench = page.getByRole('region', {name:'工作台', exact:true})
  const metrics = bench.getByRole('region', {name:'指标仪表盘'})
  const views = bench.getByRole('region', {name:'自定义视图', exact:true})
  const deliveries = bench.getByRole('region', {name:'工作台交付物'})
  const usage = bench.locator('.card').filter({has:page.getByText('Token',{exact:true})})
  const selected = page.locator('.session-row.is-active')
  const emptyMetrics = metrics.getByText('窗口内暂无指标',{exact:true})
  const emptyTrend = bench.getByText('暂无统计数据',{exact:true})
  const emptyViews = views.getByText('当前会话还没有自定义视图。',{exact:true})
  const emptyDeliveries = deliveries.getByText('暂无交付物',{exact:true})
  const chart = bench.getByRole('img',{name:'每日消息统计'})
  const failedStats = bench.getByText('工作台加载失败',{exact:true}).locator('..')
  const devtools = await context.newCDPSession(page)
  const setDelay = latency => devtools.send('Network.emulateNetworkConditions', {
    offline:false, latency, downloadThroughput:-1, uploadThroughput:-1,
  })
  const rows = async () => selected.getAttribute('data-session-id')
  const snapshotAt = async (element, title) => {
    // A sync refresh can remount the chart between the locator read and the scroll.
    for (let attempt=0; attempt<3; attempt++) {
      try { await element.scrollIntoViewIfNeeded(); break }
      catch (error) {
        if (attempt===2 || !String(error).includes('not attached')) throw error
        await element.waitFor()
      }
    }
    return snapshot(title)
  }
  const cases = [
    { code:'001', pending:bench.getByText('统计加载中…',{exact:true}), empty:emptyTrend,
      failed:failedStats, denied:'/api/stats', title:'返回对话时保持原会话' },
    { code:'002', pending:metrics.getByText('指标加载中…',{exact:true}), empty:emptyMetrics,
      failed:metrics.getByRole('alert').filter({hasText:/指标暂不可用|网络连接失败|没有查看指标的权限/}), denied:'/api/metrics', title:'真实零消息与未加载区分' },
    { code:'003', pending:bench.getByText('统计加载中…',{exact:true}), empty:emptyTrend,
      failed:failedStats, denied:'/api/stats', title:'空库趋势与状态提示互斥' },
    { code:'004', pending:deliveries.getByText('交付物加载中…',{exact:true}), empty:emptyDeliveries,
      failed:deliveries.getByRole('alert'), denied:'/api/deliverables', title:'无交付物时可回对话' },
    { code:'005', pending:views.getByText('视图列表加载中…',{exact:true}), empty:emptyViews,
      failed:views.getByRole('alert'), denied:'/api/views', title:'当前会话视图列表零项' }
  ]
  try {
    for (const item of cases) {
      await check({id:'AC-WORK-'+item.code+'-02', scope:'full',
        title:item.title+'，慢网、离线、拒绝访问与恢复后无重复和错误残留', run:async()=>{
          await chat()
          const initialSession = await rows()
          try {
            await setDelay(3000)
            await work()
            await item.pending.waitFor({timeout:2000})
            assert.equal(await item.empty.count(), 0)
            if (item.code === '003') assert.equal(await chart.count(),0)
            await snapshotAt(item.pending,'加载中-'+item.code)
          } finally { await setDelay(0) }
          await item.empty.waitFor()
          if (item.code==='002') {
            assert.match(await usage.innerText(),/消息 0 条 · 任务 0 个/)
            assert.equal((await usage.locator('.metric').innerText()).trim(),'0')
          }
          if (item.code==='003') assert.equal(await chart.count(),0)
          if (item.code==='004') assert.equal(await deliveries.locator('.file-row').count(),0)
          if (item.code==='005') assert.equal(await views.getByRole('group',{name:'会话视图'}).count(),0)
          const emptyEvidence=await snapshotAt(item.empty,'真实空库-'+item.code)
          await chat()
          let offlineMessage
          try {
            await context.setOffline(true)
            await work()
            await item.failed.waitFor()
            assert.equal(await item.empty.count(),0)
            offlineMessage = await item.failed.innerText()
            assert(offlineMessage.trim())
            await snapshotAt(item.failed,'断网错误-'+item.code)
          } finally { await context.setOffline(false) }
          await item.failed.getByRole('button',{name:/重试/}).click()
          await item.empty.waitFor()
          assert.equal(await item.failed.count(),0)
          assert.equal(await item.empty.count(),1)
          await chat()
          let deniedMessage
          const denial=await verifyDeniedOrigin(page,item.denied,work,async()=>{
            await item.failed.waitFor()
            deniedMessage = await item.failed.innerText()
            assert.equal(await item.empty.count(),0)
            await snapshotAt(item.failed,'权限拒绝-'+item.code)
            assert.notEqual(deniedMessage,offlineMessage,'浏览器必须区分没有权限和没有连接')
            assert.match(deniedMessage,/403|权限|仅允许/)
          })
          await item.failed.getByRole('button',{name:/重试/}).click()
          await item.empty.waitFor()
          assert.equal(await item.failed.count(),0)
          assert.equal(await item.empty.count(),1)
          if (item.code==='004') await deliveries.getByRole('button',{name:'去对话'}).click()
          else await chat()
          await page.getByRole('textbox',{name:'消息输入框'}).waitFor()
          assert.equal(await rows(),initialSession)
          return {session:initialSession,loading:true,empty:emptyEvidence,offlineMessage,deniedMessage,denial,recovered:true}
        }
      })
    }
  } finally { await devtools.detach() }

  const newSession = async () => {
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    const active = page.locator('.session-row.is-active:not([data-session-id="main"])')
    await active.waitFor()
    return active.getAttribute('data-session-id')
  }
  const send = async text => {
    const composer = page.getByRole('textbox',{name:'消息输入框'})
    await composer.fill(text)
    await page.getByRole('button',{name:'发送',exact:true}).click()
    await page.locator('.conversation-scroll .from-user').filter({hasText:text}).waitFor()
  }
  const stamp=Date.now().toString(36)
  const viewTitle = '跟进表单-'+stamp
  let session
  await check({id:'AC-WORK-005-02',scope:'full',title:'自定义视图空库、加载、请求失败与权限拒绝可恢复，普通编辑器校验失败不写入，成功后只有一个版本',run:async()=>{
    await chat()
    session = await newSession()
    await send('为本会话安排跟进 '+stamp)
    const apiList = async () => {
      const response = await page.request.get(baseURL + '/api/views', {params:{sessionId:session}})
      assert.equal(response.status(),200)
      return (await response.json()).views
    }
    const matchList = url => url.pathname === '/api/views' && url.searchParams.get('sessionId') === session
    let release
    const gate = new Promise(resolve=>{release=resolve})
    const held=[]
    const hold = route => {
      const pending=gate.then(()=>route.continue())
      held.push(pending)
      return pending
    }
    await page.route(matchList,hold)
    try {
      await work()
      const pending=views.getByText('视图列表加载中…',{exact:true})
      await pending.waitFor()
      assert.equal(await emptyViews.count(),0)
      await snapshotAt(pending,'载入当前会话的真实视图目录')
    } finally { release(); await Promise.all(held); await page.unroute(matchList,hold) }
    await emptyViews.waitFor()
    assert.deepEqual(await apiList(),[])
    await snapshotAt(emptyViews,'创建前的空库与真实目录一致')
    await chat()
    try {
      await context.setOffline(true)
      await work()
      const error=views.getByRole('alert')
      await error.waitFor()
      assert.equal(await emptyViews.count(),0)
      await snapshotAt(error,'当前会话断网时的目录错误与重试')
    } finally { await context.setOffline(false) }
    await views.getByRole('button',{name:'重试列表'}).click()
    await emptyViews.waitFor()
    await chat()
    const refusal=await verifyDeniedOrigin(page,'/api/views',work,async()=>{
      const denied=views.getByRole('alert')
      await denied.waitFor()
      assert.match(await denied.innerText(),/403|权限|仅允许/)
      assert.equal(await emptyViews.count(),0)
      await snapshotAt(denied,'目录因真实服务的权限边界被拒')
    })
    await views.getByRole('button',{name:'重试列表'}).click()
    await emptyViews.waitFor()
    await views.getByRole('button',{name:'新建视图'}).click()
    const form = views.getByRole('form',{name:'新建自定义视图'})
    await form.getByLabel('视图名称').fill(viewTitle)
    await form.getByRole('checkbox',{name:'选项问题'}).check()
    await form.getByLabel('问题',{exact:true}).fill('是否继续？')
    await form.getByLabel('选项（以逗号分隔）').fill('继续')
    await form.getByRole('button',{name:'保存视图'}).click()
    const failure=form.getByRole('alert')
    await failure.getByText(/选项数量/).waitFor()
    assert.equal(await views.getByRole('button',{name:viewTitle,exact:true}).count(),0)
    assert.deepEqual(await apiList(),[])
    await snapshotAt(failure,'不合法的选项被拒绝且目录仍为空')
    await form.getByLabel('选项（以逗号分隔）').fill('继续,稍后')
    await form.getByRole('button',{name:'保存视图'}).click()
    const detail=views.getByRole('region',{name:'视图内容'})
    const created=detail.getByRole('heading',{name:viewTitle,exact:true})
    const tryAgain=views.getByRole('button',{name:'重试视图',exact:true})
    await created.or(tryAgain).first().waitFor()
    if (await tryAgain.isVisible()) {
      await snapshotAt(tryAgain,'保存后重新读取可见的重试入口')
      await tryAgain.click()
    }
    await created.waitFor({timeout:15000})
    await detail.getByText('版本 1',{exact:true}).waitFor()
    assert.equal(await views.getByRole('button',{name:viewTitle,exact:true}).count(),1)
    await chat()
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    await work()
    await emptyViews.waitFor()
    assert.equal(await views.getByRole('button',{name:viewTitle,exact:true}).count(),0)
    await snapshotAt(emptyViews,'其他会话没有该视图')
    await chat()
    await page.locator('.session-row[data-session-id="'+session+'"] .session-title').click()
    await work()
    const own=views.getByRole('button',{name:viewTitle,exact:true})
    await own.click()
    await detail.getByText('版本 1',{exact:true}).waitFor()
    assert.equal(await own.count(),1)
    const saved=(await apiList()).filter(item=>item.title===viewTitle)
    assert.equal(saved.length,1)
    const versions=await page.request.get(baseURL+'/api/views/'+encodeURIComponent(saved[0].id)+'/versions',{params:{sessionId:session}})
    assert.equal(versions.status(),200)
    const versionNumbers=(await versions.json()).versions.map(item=>item.version)
    assert.deepEqual(versionNumbers,[1])
    await snapshotAt(created,'手动恢复及切换后仍是服务器唯一版本')
    return {session,viewTitle,refusal,versionNumbers,viewId:saved[0].id,isolated:true}
  }})
  const sourceMessages = () => page.locator('.conversation-scroll article.msg[data-session-id="'+session+'"][data-message-id]')
  async function visibleMessageIds() {
    await chat()
    await page.locator('.conversation-scroll article.from-agent[data-session-id="'+session+'"][data-message-id]').first().waitFor()
    const ids=await sourceMessages().evaluateAll(nodes=>nodes.map(node=>node.dataset.messageId))
    assert(ids.length>=2)
    assert.equal(new Set(ids).size,ids.length)
    return ids
  }
  await check({id:'AC-WORK-002-01',scope:'full',title:'人工可见的会话消息、用量卡、7天和30天的消息总数逐项相等',run:async()=>{
    const ids=await visibleMessageIds()
    await work()
    await usage.getByText('消息 '+ids.length+' 条 · 任务 0 个',{exact:true}).waitFor()
    const observed=[]
    for (const days of [30,7]) {
      await metrics.getByRole('button',{name:days+'天',exact:true}).click()
      await metrics.locator('.metrics-head p').filter({hasText:days+'d ·'}).waitFor()
      const total=metrics.locator('.metric-card').filter({has:page.getByText('消息',{exact:true})}).locator('b')
      await total.waitFor()
      assert.equal(Number(await total.innerText()),ids.length)
      assert.equal(await metrics.locator('.metrics-bar').count(),days)
      const bars=await metrics.locator('.metrics-bar span').allInnerTexts()
      assert.equal(new Set(bars).size,days)
      await snapshotAt(total,days+'天窗口核对消息总数')
      observed.push({days,messages:ids.length,firstDay:bars[0],lastDay:bars.at(-1)})
    }
    return {session,messageIds:ids,observed}
  }})
  await check({id:'AC-WORK-003-01',scope:'full',title:'从实际会话消息核对每日数量和空日，凭最近活动返回相同记录',run:async()=>{
    const ids=await visibleMessageIds()
    const title=await selected.locator('.session-title').innerText()
    // An earlier whole-browser offline test may also have interrupted the
    // sidebar's tree read. Recover through its visible control before using
    // recent activity, which depends on that same tree.
    const sessionError=page.getByText('会话加载失败',{exact:true})
    const hadSessionError=await sessionError.isVisible()
    const [tree]=await Promise.all([
      page.waitForResponse(r=>r.request().method()==='GET' && new URL(r.url()).pathname==='/api/sessions/tree'),
      page.getByRole('button',{name:'刷新会话',exact:true}).click(),
    ])
    assert([200,304].includes(tree.status()))
    await sessionError.waitFor({state:'hidden'})
    const persisted=await page.request.get(baseURL+'/api/sessions/tree')
    assert.equal(persisted.status(),200)
    const entry=(await persisted.json()).sessions.find(item=>item.id===session)
    assert.equal(entry.title,title)
    assert.equal(await rows(),session)
    await work()
    const stats=await page.request.get(baseURL+'/api/stats?metric=messages&granularity=day')
    assert.equal(stats.status(),200)
    const expected=(await stats.json()).buckets.slice(-10).map(bucket=>({date:bucket.label,messages:bucket.messages}))
    assert(expected.length>0)
    assert.equal(expected.reduce((total,bucket)=>total+bucket.messages,0),ids.length)
    await chart.locator('.bar').last().waitFor()
    const buckets=await chart.evaluate(element=>[...element.querySelectorAll('.bar')].map(node=>({
      date:node.title.split(' · ')[0], messages:Number(node.title.split(' · ')[1]),
      height:parseFloat(node.querySelector('i').style.height)
    })))
    assert.deepEqual(buckets.map(({date,messages})=>({date,messages})),expected)
    assert.equal(new Set(buckets.map(b=>b.date)).size,buckets.length)
    assert.equal(buckets.reduce((n,b)=>n+b.messages,0),ids.length)
    assert(buckets.some(b=>b.messages===0 && b.height===0))
    assert(buckets.some(b=>b.messages>0 && b.height>0))
    await snapshotAt(chart,'每日趋势与会话消息逐项核对')
    const recent=bench.getByRole('heading',{name:'最近活动'}).locator('../following-sibling::*[1]')
    const latest=recent.getByRole('button').first()
    assert.equal(await latest.locator('.title').innerText(),title)
    const activityTime=await latest.locator('time').getAttribute('datetime')
    assert(!Number.isNaN(Date.parse(activityTime)))
    await latest.click()
    assert.equal(await rows(),session)
    await sourceMessages().nth(ids.length-1).waitFor()
    const reopened = await sourceMessages().evaluateAll(nodes=>nodes.map(node=>node.dataset.messageId))
    assert.deepEqual(reopened,ids)
    return {session,hadSessionError,treeStatus:tree.status(),activityTime,messageIds:ids,buckets}
  }})
  await check({id:'AC-WORK-004-01',scope:'full',title:'审批真实生成文件后，从工作台找到唯一对应卡片、查看真实像素、下载与会话原件逐字节相同',run:async()=>{
    await chat()
    if (!session) session=await newSession()
    const filename='m12-test.png'
    await send('mock:make-image 请生成一张核对图片供工作台下载。')
    await page.getByRole('navigation',{name:'右栏导航'}).getByRole('button',{name:'交付物',exact:true}).click()
    await page.getByRole('tab',{name:'文件',exact:true}).click()
    const files=page.getByRole('region',{name:'会话文件',exact:true})
    const approvals=files.getByRole('button',{name:'文件生成审批'})
    if (await approvals.getAttribute('aria-expanded')!=='true') await approvals.click()
    const approve=files.getByRole('article',{name:'生成 '+filename,exact:true})
    const until=Date.now()+16000
    while (!await approve.isVisible() && Date.now()<until) {
      await files.getByRole('button',{name:'刷新审批'}).click()
      await approve.waitFor({timeout:500}).catch(()=>{})
    }
    await approve.getByRole('button',{name:'允许本次生成'}).click()
    const getFile = async (root) => {
      const link=root.getByRole('link',{name:'下载 '+filename,exact:true})
      await link.waitFor({timeout:20000})
      const event=page.waitForEvent('download')
      await link.click()
      const download=await event
      assert.equal(download.suggestedFilename(),filename)
      return readFile(await download.path())
    }
    const source=await getFile(files)
    await work()
    const file=deliveries.locator('.file-row').filter({has:page.getByText(filename,{exact:true})})
    await file.waitFor()
    assert.equal(await file.count(),1)
    await file.getByRole('button',{name:'预览 '+filename}).click()
    const image=file.getByRole('img',{name:filename,exact:true})
    const width=await image.evaluate(async el=>{await el.decode();return el.naturalWidth})
    assert(width>0)
    await snapshotAt(image,'从工作台打开的真实图片')
    const bytes=await getFile(file)
    assert.deepEqual(source,bytes)
    await file.getByRole('button',{name:'关闭预览'}).click()
    const viewport = page.viewportSize()
    await page.setViewportSize({width:375,height:812})
    try {
      const keyboardPreview = await tabToWorkbenchControl(page, file.getByRole('button',{name:'预览 '+filename,exact:true}))
      await page.keyboard.press('Enter')
      await image.waitFor()
      assert.equal(await image.evaluate(async element=>{await element.decode();return element.naturalWidth}),width)
      await snapshotAt(image,'375px 使用键盘打开同一工作台交付物')
      const keyboardLink = await tabToWorkbenchControl(page, file.getByRole('link',{name:'下载 '+filename,exact:true}))
      const incoming = page.waitForEvent('download')
      await page.keyboard.press('Enter')
      const download = await incoming
      assert.equal(download.suggestedFilename(),filename)
      assert.deepEqual(await readFile(await download.path()),source)
      await snapshot('375px 使用键盘下载并校验同一交付物')
      return {session,filename,width,bytes:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex'),
        keyboardPreview, keyboardLink}
    } finally {
      if (viewport) await page.setViewportSize(viewport)
    }
  }})
}
