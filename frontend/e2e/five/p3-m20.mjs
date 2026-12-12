import assert from 'node:assert/strict'
import { execFile } from 'node:child_process'
import { readFile } from 'node:fs/promises'
import { promisify } from 'node:util'

const execute = promisify(execFile)

// Supplemental M20 check using the same executable that serves the browser.
export async function run({ page, baseURL, check, snapshot }) {
  await check({
    id: 'M20-UI-STATE', scope: 'probe',
    title: '真实 CLI 切换指定会话的主题、布局、面板和页面，冷刷新只恢复主题与布局',
    run: async () => {
      const buildArg = process.argv.indexOf('--build')
      assert(buildArg >= 0, 'M20 check requires the frozen build manifest')
      const build = JSON.parse(await readFile(process.argv[buildArg + 1], 'utf8'))
      const binary = build.binary || build.executable
      assert(binary)
      const observed = []
      const subscriptions = new Set()
      const frames = []
      page.on('websocket', socket => socket.on('framereceived', ({ payload }) => {
        const frame = JSON.parse(String(payload))
        if (frame.type === 'subscribed') subscriptions.add(frame.data.sessionId)
        if (frame.type === 'ui.state.changed') frames.push(frame.data)
      }))
      const state = async sessionId => {
        const response = await page.request.get(baseURL + '/api/ui/state', { params: { sessionId } })
        assert.equal(response.status(), 200)
        return response.json()
      }
      const command = async (args, sessionId) => {
        const scope = sessionId ? ['--session', sessionId] : []
        const { stdout } = await execute(binary, ['ui', ...args, ...scope, '--base-url', baseURL, '--json'], { timeout: 8000 })
        const receipt = JSON.parse(stdout)
        assert.equal(receipt.ok, true)
        observed.push(receipt)
      }
      const row = id => page.locator(`.session-row[data-session-id="${id}"]`)
      const ready = id => row(id).and(page.locator('[aria-current="page"]')).waitFor()
      const theme = value => page.locator(`html[data-theme="${value}"]`).waitFor({ state: 'attached' })
      const inspector = page.locator('aside.inspector')
      const conversation = page.getByRole('region', { name: '当前会话消息' })
      const nav = page.getByRole('navigation', { name: '页面' })
      const chat = nav.getByRole('button', { name: '对话', exact: true })
      const waitForSubscribed = async id => {
        await ready(id)
        await page.waitForFunction(() => typeof document.documentElement.dataset.theme === 'string')
        const deadline = performance.now() + 8000
        while (!subscriptions.has(id) && performance.now() < deadline) {
          await new Promise(resolve => setTimeout(resolve, 10))
        }
        assert(subscriptions.delete(id), `Missing real subscription acknowledgement for ${id}`)
      }

      await page.emulateMedia({ colorScheme: 'light' })
      const creation = await page.request.post(baseURL + '/api/sessions', {
        data: { parentId: 'main', title: 'M20 界面动作验收', draft: false },
      })
      assert.equal(creation.status(), 201)
      const { session: { id } } = await creation.json()
      await page.reload({ waitUntil: 'domcontentloaded' })
      await waitForSubscribed('main')
      await theme('light')
      await row(id).click()
      await waitForSubscribed(id)

      await command(['theme', 'set', 'dark'], id)
      await theme('dark')
      await command(['layout', 'set', '--layout', 'compact'], id)
      await conversation.and(page.locator('.is-compact')).waitFor()
      await command(['panel', 'toggle', '--panel', 'deliverables'], id)
      await inspector.and(page.locator('[data-tab="deliverables"][data-collapsed="false"]')).waitFor()
      await snapshot('选中会话接受主题布局与面板动作')
      await command(['panel', 'toggle', '--panel', 'deliverables'], id)
      await inspector.and(page.locator('[data-tab="deliverables"][data-collapsed="true"]')).waitFor()
      await command(['open', '--page', 'workbench'], id)
      await page.getByRole('heading', { name: '工作台', exact: true }).waitFor()
      await ready(id)
      await snapshot('命令打开工作台且会话相同')

      assert.deepEqual(await state('main'), { sessionId: 'main', revision: 0 })
      await row('main').click()
      await waitForSubscribed('main')
      await theme('light')
      await chat.click()
      await conversation.and(page.locator(':not(.is-compact)')).waitFor()
      await command(['theme', 'set', 'dark'])
      await theme('dark')
      await command(['theme', 'set', 'light'])
      await theme('light')
      assert.equal((await state('main')).theme, 'light')
      const openTab = await inspector.getAttribute('data-tab')
      await row(id).click()
      await waitForSubscribed(id)
      await theme('dark')
      await conversation.and(page.locator('.is-compact')).waitFor()
      assert.equal(await inspector.getAttribute('data-tab'), openTab)

      const before = await state(id)
      assert.equal(before.theme, 'dark')
      assert.equal(before.layout, 'compact')
      for (const key of ['changed', 'panel', 'page']) assert(!Object.hasOwn(before, key))
      assert.deepEqual(frames.filter(frame => frame.sessionId === id).map(frame => frame.changed),
        ['theme', 'layout', 'panel', 'panel', 'page'])

      await page.reload({ waitUntil: 'domcontentloaded' })
      await row(id).waitFor()
      if (await row(id).getAttribute('aria-current') !== 'page') await row(id).click()
      await ready(id)
      await theme('dark')
      await conversation.and(page.locator('.is-compact')).waitFor()
      assert.equal(await inspector.getAttribute('data-tab'), 'overview')
      assert.equal(await page.getByRole('heading', { name: '工作台', exact: true }).count(), 0)
      assert.deepEqual(await state(id), before)
      await snapshot('冷刷新仅恢复指定会话主题和布局')
      return { sessionId: id, receipts: observed, frames, restored: before }
    },
  })
}
