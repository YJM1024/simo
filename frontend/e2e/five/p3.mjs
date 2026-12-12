import assert from 'node:assert/strict'
import {readFile} from 'node:fs/promises'
import {verifyDeniedOrigin} from './denied-origin.mjs'

export async function tabToWorkbenchControl(page, control, key = 'Tab') {
  await control.waitFor()
  for (let index = 0; index < 150; index++) {
    const geometry = await control.evaluate(element => {
      if (element !== document.activeElement) return null
      const bounds = element.getBoundingClientRect()
      const style = getComputedStyle(element)
      const foreground = document.elementFromPoint(bounds.left + bounds.width / 2, bounds.top + bounds.height / 2)
      return {
        viewport: innerWidth,
        documentWidth: document.documentElement.scrollWidth,
        left: bounds.left,
        right: bounds.right,
        focusVisible: element.matches(':focus-visible') &&
          (style.outlineStyle !== 'none' && parseFloat(style.outlineWidth) > 0 || style.boxShadow !== 'none'),
        unobscured: element.contains(foreground),
      }
    })
    if (geometry) {
      assert.equal(geometry.viewport, 375)
      assert(geometry.documentWidth <= geometry.viewport + 1, JSON.stringify(geometry))
      assert(geometry.left >= -1 && geometry.right <= geometry.viewport + 1, JSON.stringify(geometry))
      assert(geometry.focusVisible && geometry.unobscured, JSON.stringify(geometry))
      return { ...geometry, tabs: index }
    }
    await page.keyboard.press(key)
  }
  assert.fail('键盘无法到达工作台控件：' + (await control.getAttribute('aria-label') || await control.innerText()))
}

export async function run({ page, context, baseURL, check, snapshot }) {
  const nav = page.getByRole('navigation', { name: '页面' })
  const button = (name) => page.getByRole('button', { name, exact: true })
  const work = () => nav.getByRole('button', { name: '工作台' }).click()
  const chat = () => nav.getByRole('button', { name: '对话' }).click()
  const stamp = Date.now().toString(36)
  const name = '会话进度 ' + stamp,
    marker = '工作台核对 ' + stamp
  const receipt = '凭证-' + stamp + '.png'
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jf1sAAAAASUVORK5CYII=', 'base64')
  let id
  await check({
    id: 'AC-WORK-001-01',
    scope: 'full',
    title: '从新会话进入工作台再返回原会话',
    run: async () => {
      const created=page.waitForResponse(response=>response.request().method()==='POST' &&
        new URL(response.url()).pathname==='/api/sessions')
      await button('新建会话').first().click()
      const session=await created
      assert.equal(session.status(),201)
      id=(await session.json()).session.id
      const selected = page.locator('.session-row.is-active[data-session-id="'+id+'"]')
      await selected.waitFor()
      await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
      const composer = page.getByRole('textbox', { name: '消息输入框' })
      const sent=page.waitForResponse(response=>response.request().method()==='POST' &&
        new URL(response.url()).pathname==='/api/chat' &&
        response.request().postDataJSON().sessionId===id,{timeout:30000})
      await composer.fill(marker)
      await button('发送').click()
      const response=await sent
      assert.equal(response.status(),202)
      await page.locator('.conversation-scroll .from-user').filter({ hasText: marker }).waitFor()
      await selected.getByRole('button',{name:'会话操作'}).waitFor({timeout:30000})
      await selected.locator('.session-title').dblclick()
      const rename = page.getByRole('textbox', { name: '重命名会话' })
      const renamed=page.waitForResponse(response=>response.request().method()==='PATCH' &&
        new URL(response.url()).pathname==='/api/sessions/'+id)
      await rename.fill('工作台核验-' + stamp)
      await rename.press('Enter')
      assert.equal((await renamed).status(),200)
      await selected.getByText('工作台核验-' + stamp, { exact: true }).waitFor()
      await work()
      await page.getByRole('heading', { name: '工作台', exact: true }).waitFor()
      await snapshot('工作台首页')
      await chat()
      await page.locator('.conversation-scroll .from-user').filter({ hasText: marker }).waitFor()
      assert.equal(await selected.getAttribute('data-session-id'), id)
      await snapshot('返回发起会话')
      return { session: id, message: marker }
    },
  })
  await work()
  await check({
    id: 'AC-WORK-002-01',
    scope: 'full',
    title: '真实用量卡显示已发消息，切换统计窗口并读出结果',
    run: async () => {
      const card = page
        .locator('.page-workbench .card')
        .filter({ has: page.getByText('Token', { exact: true }) })
        .first()
      await card.getByText(/消息 [1-9]\d* 条/).waitFor()
      const metrics = page.getByRole('region', { name: '指标仪表盘' })
      await metrics.getByRole('button', { name: '30天' }).click()
      await metrics.getByText(/30d ·/).waitFor()
      await snapshot('三十天指标与真实用量')
      await metrics.getByRole('button', { name: '7天' }).click()
      await metrics.getByText(/7d ·/).waitFor()
      return { usage: await card.innerText(), window: await metrics.locator('.metrics-head p').innerText() }
    },
  })
  await check({
    id: 'AC-WORK-003-01',
    scope: 'full',
    title: '日期桶保留零消息日，按最近活动返回同一会话',
    run: async () => {
      const chart = page.getByRole('img', { name: '每日消息统计' })
      await chart.waitFor()
      const days = await chart
        .locator('.bar')
        .evaluateAll((bars) =>
          bars.map((bar) => ({ day: bar.title, height: parseFloat(bar.querySelector('i').style.height) }))
        )
      assert(days.some((b) => b.height > 0))
      assert(days.every((b) => typeof b.day === 'string' && b.day.length > 5))
      await snapshot('每日消息与最近活动')
      const recent = page.getByRole('heading', { name: '最近活动' }).locator('../following-sibling::*[1]')
      const ownTitle = await page.locator('.session-row.is-active .session-title').innerText()
      await recent
        .getByRole('button')
        .filter({ has: page.getByText(ownTitle, { exact: true }) })
        .first()
        .click()
      await page.locator('.conversation-scroll .from-user').filter({ hasText: marker }).waitFor()
      return { days, session: id }
    },
  })
  await work()
  await check({
    id: 'AC-WORK-004-01',
    scope: 'partial',
    title: '工作台用户交付物入口显示可操作记录或明确空态',
    run: async () => {
      const panel = page.getByRole('region', { name: '工作台交付物' })
      await panel.locator('.file-row, .state.empty').first().waitFor()
      const rows = await panel.locator('.file-row').count()
      if (!rows) {
        await panel.getByRole('button', { name: '去对话' }).click()
        await page.getByRole('textbox', { name: '消息输入框' }).waitFor()
        await work()
        await panel.getByText('暂无交付物').waitFor()
      } else assert((await panel.getByRole('link', { name: /下载/ }).count()) > 0)
      await panel.scrollIntoViewIfNeeded()
      await snapshot('工作台交付物状态')
      return { visibleRows: rows, state: await panel.innerText() }
    },
  })
  await check({
    id: 'AC-WORK-005-01',
    scope: 'full',
    title: '创建13类块、绑定真实消息、执行反馈并验证版本恢复与持久化',
    run: async () => {
      await chat()
      await page.locator('input[type=file][aria-label="添加附件"]').setInputFiles({
        name: receipt,
        mimeType: 'image/png',
        buffer: png,
      })
      await page.getByRole('button', { name: '移除 ' + receipt, exact: true }).waitFor()
      const task = '请分三步核对这张凭证。1. 检查附件 2. 核对日期 3. 汇总核对结果。'
      await page.getByRole('textbox', { name: '消息输入框' }).fill(task)
      const accepted = page.waitForResponse(response => response.request().method() === 'POST' &&
        new URL(response.url()).pathname === '/api/chat', {timeout:30000})
      await button('发送').click()
      assert.equal((await accepted).status(), 202, '附件和任务请求必须先由服务端接收')
      const plan = page.locator('.msg-plan-card[data-complexity="C2"][data-status="pending"]')
      await plan.getByRole('button', {name:'确认执行', exact:true}).click({timeout:30000})
      await page.locator('button[data-tab="tasks"]').click()
      await page
        .locator('button.task-card .task-status[data-status="done"]')
        .first()
        .waitFor({ timeout: 30000 })
      await work()
      await button('新建视图').click()
      const form = page.getByRole('form', { name: '新建自定义视图' })
      await form.getByLabel('视图名称').fill(name)
      for (const option of await form.getByRole('checkbox').all()) await option.check()
      await form.getByLabel('会话图片').selectOption({ label: receipt })
      await form.getByLabel('正文').fill('预算 **核对** ' + stamp)
      await form.getByLabel('问题', { exact: true }).fill('是否复核凭证？')
      await form.getByRole('button', { name: '保存视图' }).click()
      const detail = page.getByRole('region', { name: '视图内容' })
      await detail.getByRole('heading', { name, exact: true }).waitFor()
      const blockKinds = await detail
        .locator('[data-block-type]')
        .evaluateAll((bs) => bs.map((b) => b.dataset.blockType))
      assert.equal(new Set(blockKinds).size, 13)
      await detail.locator('[data-block-type="chat"]').getByText(new RegExp(marker)).first().waitFor()
      await detail.locator('[data-block-type="markdown"] strong').getByText('核对').waitFor()
      const image = detail.locator('[data-block-type="image"] img')
      await image.waitFor()
      await page.waitForFunction(() => {
        const img = document.querySelector('[data-block-type="image"] img')
        return img?.complete && img.naturalWidth > 0
      })
      await detail.getByRole('progressbar').waitFor()
      assert.equal(await detail.getByRole('progressbar').getAttribute('value'), '100')
      const files = detail.locator('[data-block-type="deliverable"]')
      await files.getByText(receipt, { exact: false }).first().waitFor()
      await files.getByRole('button', { name: '预览', exact: true }).first().click()
      await detail.getByRole('link', { name: '打开文件预览' }).waitFor()
      await files.getByRole('button',{name:'下载',exact:true}).first().click()
      const download=page.waitForEvent('download')
      await detail.getByRole('link',{name:'下载文件'}).click()
      const downloaded=await download
      assert.equal(downloaded.suggestedFilename(),receipt)
      assert.deepEqual(await readFile(await downloaded.path()),png)

      await detail.locator('[data-block-type="chat"]').scrollIntoViewIfNeeded()
      await snapshot('自定义视图十三类块')
      await detail.getByRole('button', { name: '更名' }).click()
      await detail.getByLabel('新名称').fill(name + '修订')
      await detail.getByRole('button', { name: '保存更名' }).click()
      await detail.getByRole('heading', { name: name + '修订', exact: true }).waitFor()
      await detail.getByLabel('历史版本').selectOption('1')
      await detail.getByRole('button', { name: '恢复版本' }).click()
      await detail.getByText('版本 3', { exact: true }).waitFor()
      await snapshot('从历史版本恢复')
      await chat()
      await work()
      await button(name).click()
      await detail.getByText('版本 3', { exact: true }).waitFor()
      const action = detail.locator('[data-block-type="action"]')
      await action.getByRole('button', { name: '查看会话详情' }).click()
      await detail.locator('output').filter({ hasText: id }).waitFor()
      const peer=await context.newPage()
      try {
        await peer.goto(baseURL)
        const row=peer.locator('.session-row[data-session-id="'+id+'"] .session-title')
        await row.click()
        await peer.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'对话',exact:true}).click()
        const update='跨页面进展 '+stamp
        await peer.getByRole('textbox',{name:'消息输入框'}).fill(update)
        await peer.getByRole('button',{name:'发送',exact:true}).click()
        await peer.locator('.conversation-scroll .from-user').filter({hasText:update}).first().waitFor()
        await detail.locator('[data-block-type="chat"]').getByText(new RegExp(update)).first().waitFor({timeout:15000})
        await snapshot('来自其他标签页的会话更新')
      } finally { await peer.close() }
      const listed = await page.request.get(baseURL + '/api/views', { params: { sessionId: id } })
      assert.equal(listed.status(), 200)
      const currentView = (await listed.json()).views.find(view => view.title === name)
      assert(currentView?.id, '需用已经持久化的当前视图验证窄屏键盘操作')
      const renderPath = '/api/views/' + encodeURIComponent(currentView.id) + '/render-state'
      let narrowDownload, narrowRender, narrowDenied
      await page.setViewportSize({width:375,height:812})
      try {
        const tabTo = async (control, key = 'Tab') => {
          for (let n = 0; n < 32; n++) {
            await page.keyboard.press(key)
            if (await control.evaluate(element => document.activeElement === element)) return
          }
          assert.fail('键盘遍历未到达控件: ' + await control.innerText())
        }
        const viewport = await page.evaluate(() => ({ width: window.innerWidth, scrollWidth: document.documentElement.scrollWidth }))
        assert.equal(viewport.width, 375)
        assert(viewport.scrollWidth <= viewport.width, '工作台内容在 375px 不应撑宽整个页面')
        await button(name).focus()
        const refresh = detail.getByRole('button', {name:'刷新视图', exact:true})
        await tabTo(refresh)
        const rerender = page.waitForResponse(response => response.request().method() === 'GET' &&
          new URL(response.url()).pathname === renderPath && new URL(response.url()).searchParams.get('sessionId') === id)
        await page.keyboard.press('Enter')
        narrowRender = (await rerender).status()
        assert([200, 304].includes(narrowRender))
        await detail.getByText('版本 3', { exact: true }).waitFor()

        const downloadFile = files.getByRole('button', { name: '下载', exact: true }).first()
        await tabTo(downloadFile)
        const accepted = page.waitForResponse(response => response.request().method() === 'POST' &&
          new URL(response.url()).pathname === '/api/actions/file.download')
        await page.keyboard.press('Enter')
        assert.equal((await accepted).status(), 200)
        const link = detail.getByRole('link', { name: '下载文件' })
        await link.waitFor()
        await tabTo(link, 'Shift+Tab')
        const incoming = page.waitForEvent('download')
        await page.keyboard.press('Enter')
        const keyboardDownload = await incoming
        narrowDownload = keyboardDownload.suggestedFilename()
        assert.equal(narrowDownload, receipt)
        assert.deepEqual(await readFile(await keyboardDownload.path()), png)
        await snapshot('窄屏自定义视图')

        await button(name).focus()
        await tabTo(refresh)
        const denied = page.getByRole('alert').filter({hasText: /403|权限|仅允许/})
        narrowDenied = await verifyDeniedOrigin(page, renderPath, () => page.keyboard.press('Enter'), async () => {
          await denied.waitFor()
          assert.equal(await detail.count(), 0, '被拒绝的视图不能继续显示旧数据')
          await snapshot('窄屏键盘操作收到真实权限拒绝')
        })
        await button(name).focus()
        await tabTo(denied.getByRole('button', {name:'重试视图', exact:true}))
        await page.keyboard.press('Enter')
        await detail.getByText('版本 3', { exact: true }).waitFor()
        assert.equal(await denied.count(), 0)
      } finally { await page.setViewportSize({width:1600,height:1000}) }
      return {types:blockKinds, version:3, session:id, view:currentView.id, downloaded:downloaded.suggestedFilename(), narrowDownload, narrowRender, narrowDenied, otherTabUpdated:true}
    },
  })
  for (const [ac, title] of [
    ['001', '导航离线后仍可返回'],
    ['002', '统计加载失败和在线恢复'],
    ['003', '趋势读取失败期间无假空图，恢复后显示真实日期'],
    ['004', '交付物失败、重试和恢复'],
    ['005', '自定义视图列表失败、重试和恢复'],
  ]) {
    await check({
      id: 'AC-WORK-' + ac + '-02',
      scope: 'partial',
      title,
      run: async () => {
        await chat()
        try {
          await context.setOffline(true)
          await work()
          await page.getByText('工作台加载失败', { exact: true }).waitFor()
          if (ac === '003') assert.equal(await page.getByText('暂无统计数据', { exact: true }).count(), 0)
          if (ac === '004')
            await page.getByRole('region', { name: '工作台交付物' }).getByRole('alert').waitFor()
          if (ac === '005') await button('重试列表').waitFor()
          await snapshot('离线反馈-' + ac)
        } finally {
          await context.setOffline(false)
        }
        if (ac === '005') {
          await button('重试列表').click()
          await button(name).waitFor()
        } else if (ac === '004') {
          const panel = page.getByRole('region', { name: '工作台交付物' })
          await panel.getByRole('button', { name: '重试' }).click()
          await panel.locator('.file-row, .state.empty').first().waitFor()
        } else {
          await page
            .getByText('工作台加载失败', { exact: true })
            .locator('..')
            .getByRole('button', { name: '重试' })
            .click()
          await page.getByRole('img', { name: '每日消息统计' }).waitFor()
        }
        return { recovered: true, scope: '断网与恢复实测，权限独立验证' }
      },
    })
  }
  await check({
    id: 'TC-P3-E3',
    scope: 'partial',
    title: '375px 用真实键盘切换对话与工作台、读取实际统计窗口并从最近活动回到原会话',
    run: async () => {
      const viewport = page.viewportSize()
      await page.setViewportSize({width:375,height:812})
      try {
        const saved = page.locator('.conversation-scroll .from-user').filter({hasText:marker})
        const chatTab = nav.getByRole('button', {name:'对话', exact:true})
        const workTab = nav.getByRole('button', {name:'工作台', exact:true})
        const fromWorkbench = await tabToWorkbenchControl(page, chatTab)
        await snapshot('375px 键盘焦点在对话入口')
        await page.keyboard.press('Enter')
        await saved.waitFor()

        const fromChat = await tabToWorkbenchControl(page, workTab)
        await page.keyboard.press('Enter')
        await page.getByRole('heading', {name:'工作台', exact:true}).waitFor()
        const metrics = page.getByRole('region', {name:'指标仪表盘'})
        const changeRange = async (label, range) => {
          const tab = await tabToWorkbenchControl(page, metrics.getByRole('button', {name:label, exact:true}))
          const received = page.waitForResponse(response => {
            const url = new URL(response.url())
            return response.request().method() === 'GET' && url.pathname === '/api/metrics' && url.searchParams.get('range') === range
          })
          await page.keyboard.press('Enter')
          const response = await received
          assert.equal(response.status(), 200)
          const data = await response.json()
          assert.equal(data.range, range)
          assert(data.totals.messages > 0)
          await metrics.getByText(new RegExp(range + ' ·')).waitFor()
          return {tab, range, messages:data.totals.messages}
        }
        const thirty = await changeRange('30天','30d')
        await snapshot('375px 键盘切换后读取真实三十天用量')
        const seven = await changeRange('7天','7d')
        assert(thirty.messages >= seven.messages)

        const chart = page.getByRole('img', {name:'每日消息统计'})
        await chart.waitFor()
        assert(await chart.locator('.bar').count() > 0)
        const recent = page.getByRole('heading', {name:'最近活动'}).locator('../following-sibling::*[1]')
        const selected = recent.getByRole('button').filter({hasText:'工作台核验-' + stamp})
        const recentActivity = await tabToWorkbenchControl(page, selected)
        await snapshot('375px 最近活动可用键盘聚焦')
        await page.keyboard.press('Enter')
        await saved.waitFor()
        assert.equal(await page.locator('.session-row.is-active').getAttribute('data-session-id'), id)
        await snapshot('375px 最近活动返回同一会话与原消息')
        return {fromWorkbench, fromChat, thirty, seven, recentActivity, session:id}
      } finally {
        if (viewport) await page.setViewportSize(viewport)
      }
    },
  })
}
