import assert from 'node:assert/strict'

// Domain-level P5 A3/A4 check: use the real conversation and memory endpoints,
// operate the memory flow by keyboard, then verify the actual Chrome viewport.
export async function run({ page, check, snapshot }) {
  const stamp = Date.now().toString(36)
  const marker = 'P5-keyboard-' + stamp
  const button = name => page.getByRole('button', { name, exact: true })

  await check({
    id: 'TC-P5-E3',
    scope: 'full',
    method: 'real Chrome keyboard interaction and 375px viewport geometry',
    title: '键盘完成记忆查询并在375px视口内可见、无横向溢出',
    run: async () => {
      await page.locator('aside.inspector[data-session="main"]').waitFor()
      await button('新建会话').first().click()
      const selected = page.locator('.session-row[aria-current="page"]:not([data-session-id="main"])')
      await selected.waitFor()
      const sessionId = await selected.getAttribute('data-session-id')
      assert.ok(sessionId, '新建的会话必须有独立 ID')
      await page.locator(`aside.inspector[data-session="${sessionId}"]`).waitFor()

      const sessionMessages = page.locator(`.conversation-scroll [data-session-id="${sessionId}"]`)
      const userMessages = sessionMessages.and(page.locator('.from-user'))
      const agentMessages = sessionMessages.and(page.locator('.from-agent'))
      const previousReplies = await agentMessages.count()
      const prompt = `记住：${marker} 是本次键盘验收用的项目代号。`
      const accepted = page.waitForResponse(response =>
        response.request().method() === 'POST' &&
        new URL(response.url()).pathname === '/api/chat' &&
        response.request().postDataJSON()?.sessionId === sessionId,
      )
      await page.getByRole('textbox', { name: '消息输入框' }).fill(prompt)
      await page.getByRole('textbox', { name: '消息输入框' }).press('Enter')
      const response = await accepted
      assert.equal(response.status(), 202)
      await userMessages.filter({ hasText: prompt }).waitFor()
      await agentMessages.nth(previousReplies).waitFor()
      await button('停止').waitFor({ state: 'hidden', timeout: 30000 })

      await page.setViewportSize({ width: 375, height: 812 })
      const opener = button('记忆')
      const assertFocusVisible = async locator => {
        const result = await locator.evaluate(element => {
          if (document.activeElement !== element) return { focused: false }
          const style = getComputedStyle(element)
          return { focused: true, outline: style.outlineStyle, outlineWidth: style.outlineWidth, boxShadow: style.boxShadow }
        })
        assert(result.focused && (result.outline !== 'none' && parseFloat(result.outlineWidth) > 0 || result.boxShadow !== 'none'),
          `键盘焦点应有可见样式：${JSON.stringify(result)}`)
      }
      let openerFocused = false
      for (let attempt = 0; attempt < 120; attempt++) {
        if (await opener.evaluate(element => document.activeElement === element)) {
          openerFocused = true
          break
        }
        await page.keyboard.press('Tab')
      }
      assert(openerFocused, 'Tab 键必须能够到达记忆入口')
      await assertFocusVisible(opener)
      await page.keyboard.press('Enter')
      const dialog = page.getByRole('dialog', { name: '记忆' })
      await dialog.waitFor({ state: 'visible' })
      const tabByName = name => dialog.getByRole('button', { name, exact: true })

      const tabTo = async (locator, direction = 'forward') => {
        for (let attempt = 0; attempt < 24; attempt++) {
          if (await locator.evaluate(element => document.activeElement === element)) {
            await assertFocusVisible(locator)
            return
          }
          const beforeTab = await page.evaluate(() => {
            const active = document.activeElement
            return { tag: active?.tagName, label: active?.getAttribute('aria-label'), text: active?.textContent?.trim().slice(0, 40) }
          })
          await page.keyboard.press(direction === 'backward' ? 'Shift+Tab' : 'Tab')
          const focusState = await page.evaluate(() => {
            const active = document.activeElement
            return { tag: active?.tagName, label: active?.getAttribute('aria-label'), text: active?.textContent?.trim().slice(0, 40),
              inDialog: !!active && !!document.querySelector('dialog.memory-panel')?.contains(active) }
          })
          assert.equal(focusState.inDialog, true,
            `按${direction === 'backward' ? 'Shift+Tab' : 'Tab'}后焦点必须留在记忆对话框内；按键前=${JSON.stringify(beforeTab)}，按键后=${JSON.stringify(focusState)}`)
        }
        throw new Error('Tab 键未能聚焦目标记忆控件')
      }

      const entriesTab = tabByName('条目')
      await tabTo(entriesTab)
      await page.keyboard.press('Enter')
      const search = dialog.getByRole('textbox', { name: '记忆关键词' })
      await tabTo(search)
      await page.keyboard.insertText(marker)
      const itemResponse = page.waitForResponse(response =>
        response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/items' &&
        new URL(response.url()).searchParams.get('q') === marker,
      )
      await page.keyboard.press('Enter')
      const result = await itemResponse
      assert.equal(result.status(), 200)
      const item = dialog.getByRole('list', { name: '记忆条目' }).getByRole('listitem').filter({ hasText: marker })
      await item.waitFor()
      const searchFocus = await page.evaluate(() => {
        const active = document.activeElement
        const panel = document.querySelector('dialog.memory-panel')
        return { tag: active?.tagName, label: active?.getAttribute('aria-label'), inDialog: !!active && !!panel?.contains(active) }
      })
      assert.equal(searchFocus.inDialog, true,
        `提交搜索并读取异步结果后，键盘焦点必须留在记忆对话框：${JSON.stringify(searchFocus)}`)
      await snapshot('375px键盘搜索与真实记忆结果')

      const geometry = async primarySelector => page.evaluate(selector => {
        const modal = document.querySelector('dialog.memory-panel[open]')
        if (!modal) throw new Error('记忆面板未打开')
        const rect = modal.getBoundingClientRect()
        const content = modal.querySelector('.memory-content')
        const control = modal.querySelector(selector)?.getBoundingClientRect()
        return {
          viewport: innerWidth,
          document: document.documentElement.scrollWidth,
          dialog: { left: rect.left, right: rect.right, width: rect.width },
          content: content ? { clientWidth: content.clientWidth, scrollWidth: content.scrollWidth } : null,
          primary: control ? { left: control.left, right: control.right, width: control.width } : null,
        }
      }, primarySelector)
      const assertLayout = async (view, primarySelector) => {
        const size = await geometry(primarySelector)
        assert.equal(size.viewport, 375, `${view} must stay at the narrow viewport`)
        assert(size.document <= size.viewport, `${view} must not cause horizontal page overflow`)
        assert(size.dialog.left >= 0 && size.dialog.right <= size.viewport, `${view} dialog must fit the viewport`)
        assert(size.content && size.content.scrollWidth <= size.content.clientWidth, `${view} content must not overflow horizontally`)
        assert(size.primary && size.primary.left >= 0 && size.primary.right <= size.viewport,
          `${view} main control must remain visible and uncut`)
        return size
      }
      await assertLayout('条目', 'button[type="submit"]')

      const selectTab = async (name, direction = 'forward') => {
        const tab = tabByName(name)
        await tabTo(tab, direction)
        await page.keyboard.press('Enter')
        await dialog.locator(`.memory-content[aria-label="${name}"]`).waitFor()
      }
      const assertFocusInside = async label => {
        const state = await page.evaluate(() => {
          const active = document.activeElement
          return { tag: active?.tagName, label: active?.getAttribute('aria-label'), text: active?.textContent?.trim().slice(0, 40),
            inDialog: !!active && !!document.querySelector('dialog.memory-panel')?.contains(active) }
        })
        assert(state.inDialog, `${label} 后焦点离开记忆面板：${JSON.stringify(state)}`)
      }

      // The entity and relationship panel is read only: keyboard navigation
      // must reach its selector and the dependent projections must really load.
      const entitiesResponse = page.waitForResponse(response => response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/entities')
      const graphResponse = page.waitForResponse(response => response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/graph')
      const pyramidResponse = page.waitForResponse(response => response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/pyramid')
      await selectTab('实体与关系')
      const entitySelect = dialog.getByRole('combobox', { name: '记忆实体' })
      await entitySelect.waitFor()
      await entitiesResponse.then(response => assert.equal(response.status(), 200))
      await tabTo(entitySelect)
      await page.keyboard.press('ArrowDown')
      await page.keyboard.press('Enter')
      await assertFocusInside('选择实体')
      const viewSelect = dialog.getByRole('combobox', { name: '摘要视角' })
      await tabTo(viewSelect)
      await page.keyboard.press('ArrowDown')
      await page.keyboard.press('Enter')
      await assertFocusInside('选择摘要视角')
      const levelSelect = dialog.getByRole('combobox', { name: '摘要层级' })
      await tabTo(levelSelect)
      await page.keyboard.press('ArrowDown')
      await page.keyboard.press('Enter')
      await assertFocusInside('选择摘要层级')
      assert.equal((await graphResponse).status(), 200)
      assert.equal((await pyramidResponse).status(), 200)
      await assertLayout('实体与关系', 'select[aria-label="记忆实体"]')
      await snapshot('375px键盘切换实体与摘要视角')

      const conflictsResponse = page.waitForResponse(response => response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/conflicts')
      await selectTab('争议', 'backward')
      const conflictsResult = await conflictsResponse
      assert.equal(conflictsResult.status(), 200)
      await dialog.locator('[aria-label="争议"]').getByText(/暂无争议记录|有争议|已解决/).first().waitFor()
      await assertLayout('争议', '.memory-content')
      await snapshot('375px键盘查看争议记录')

      await selectTab('召回')
      const recallInput = dialog.getByRole('textbox', { name: '召回问题' })
      await tabTo(recallInput)
      await page.keyboard.insertText(marker)
      const recallResponse = page.waitForResponse(response => response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/recall' &&
        new URL(response.url()).searchParams.get('q') === marker)
      await page.keyboard.press('Tab')
      await page.keyboard.press('Enter')
      assert.equal((await recallResponse).status(), 200)
      const recallResults = dialog.getByRole('list', { name: '按分数排序的召回结果' })
      if (await recallResults.count()) await recallResults.waitFor()
      else await dialog.getByText('没有召回匹配记忆。').waitFor()
      await assertLayout('召回', 'button[type="submit"]')
      await snapshot('375px键盘执行记忆召回')

      const consolidationRead = page.waitForResponse(response => response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/consolidation')
      await selectTab('向量与巩固', 'backward')
      const consolidate = button('巩固本会话')
      await consolidate.waitFor()
      assert.equal((await consolidationRead).status(), 200)
      await tabTo(consolidate)
      await assertLayout('向量与巩固', 'button')
      if (await consolidate.isEnabled()) {
        const consolidateResponse = page.waitForResponse(response => response.request().method() === 'POST' &&
          new URL(response.url()).pathname === '/api/maintenance/memory/consolidate')
        await page.keyboard.press('Enter')
        assert([200, 409].includes((await consolidateResponse).status()), 'consolidation should return an explicit result')
        await dialog.getByRole('status').filter({ hasText: /巩固处理结果|本会话没有新消息/ }).waitFor()
      } else {
        assert.match(await dialog.locator('[aria-label="向量与巩固"]').innerText(), /已关闭/,
          'disabled consolidation must report its persisted configuration')
      }
      await snapshot('375px键盘执行会话巩固或读取关闭状态')

      const maintenanceRead = page.waitForResponse(response => response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/api/memory/maintenance')
      await selectTab('迁移与索引', 'backward')
      const rebuild = button('重建记忆索引')
      await rebuild.waitFor()
      assert.equal((await maintenanceRead).status(), 200)
      await tabTo(rebuild)
      await assertLayout('迁移与索引', 'button')
      const rebuildResponse = page.waitForResponse(response => response.request().method() === 'POST' &&
        new URL(response.url()).pathname === '/api/maintenance/memory/rebuild')
      await page.keyboard.press('Enter')
      assert.equal((await rebuildResponse).status(), 200)
      await dialog.getByRole('status').getByText(/已重建索引/).waitFor()
      await snapshot('375px键盘重建并读取记忆索引回执')

      const finalGeometry = await geometry('button')
      await page.keyboard.press('Escape')
      await dialog.waitFor({ state: 'hidden' })
      assert.equal(await opener.evaluate(element => document.activeElement === element), true,
        '关闭记忆面板后焦点应回到打开按钮')
      await snapshot('键盘关闭后返回会话')
      return { sessionId, query: marker, viewport: finalGeometry }
    },
  })
}
