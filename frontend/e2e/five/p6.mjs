import assert from 'node:assert/strict'

export async function run({ page, context, check, snapshot }) {
  const button = name => page.getByRole('button', { name, exact: true })
  await check({ id: 'AC-TEAM-001-01', scope: 'partial', title: '从团队入口读取智能体 roster 与模型状态', run: async () => {
    await button('团队与智能体').click()
    await page.getByRole('heading', { name: '智能体 roster 与模型' }).waitFor()
    const roster = page.locator('.team-agent-list')
    await roster.waitFor()
    const observed = await roster.innerText()
    assert.ok(observed.trim().length > 0, 'roster 需要来自实际运行时数据')
    await snapshot('团队与智能体 roster')
    return { observed }
  } })

  await check({ id: 'AC-TEAM-001-02', scope: 'partial', title: 'roster 加载失败可见并可重试', run: async () => {
    await page.route('**/api/agents', route => route.abort())
    await button('刷新').click()
    await page.getByRole('alert').waitFor()
    await snapshot('智能体 roster 加载错误')
    await page.unroute('**/api/agents')
    await button('重试').click()
    await page.getByRole('heading', { name: '智能体 roster 与模型' }).waitFor()
    await page.getByRole('region', { name: '智能体 roster 与模型' }).getByText('研究员', { exact: true }).waitFor()
    await snapshot('智能体 roster 重试恢复')
  } })

  await check({ id: 'AC-TEAM-005-01', scope: 'partial', title: '团队状态明确显示内部消息边界', run: async () => {
    const section = page.getByRole('region', { name: '成员与隔离' })
    await section.getByText(/团队会话边界|当前会话还没有团队/).waitFor()
    await snapshot('团队隔离状态')
  } })

  await check({ id: 'AC-TEAM-003-01', scope: 'partial', title: '模板和触发器相关能力在当前视图中明确呈现', run: async () => {
    await page.getByRole('heading', { name: '团队只读投影与任务板' }).waitFor()
    const observed = await page.getByRole('region', { name: '团队只读投影与任务板' }).innerText()
    assert.match(observed, /只读投影|未创建/)
    await snapshot('团队模板与投影能力状态')
    return { observed }
  } })

  await check({ id: 'AC-TEAM-004-01', scope: 'partial', title: '团队只读投影显示真实已保存状态', run: async () => {
    await button('刷新').click()
    await page.getByRole('heading', { name: '团队只读投影与任务板' }).waitFor()
    await snapshot('团队只读投影和任务板状态')
    await button('对话').click()
    await button('新建会话').first().click()
    const selected = page.locator('.session-row[aria-current="page"]:not([data-session-id="main"])')
    await selected.waitFor()
    const chatSession = await selected.getAttribute('data-session-id')
    await page.locator('aside.inspector[data-session="' + chatSession + '"]').waitFor()
    await page.getByRole('textbox', { name: '消息输入框' }).fill('mock:team')
    await button('发送').click()
    await page.getByText(/已创建演示团队并路由内部消息/).waitFor()
    await button('团队与智能体').click()
    const projection = page.getByRole('region', { name: '成员与隔离' })
    await projection.getByText('演示团队', { exact: true }).waitFor()
    assert.equal(await projection.locator('.team-member-list li').count(), 2)
    await snapshot('从对话创建并读取只读团队投影')
  } })

  await check({ id: 'AC-TEAM-003-02', scope: 'partial', title: '角色触发器失败时提示原因并允许恢复', run: async () => {
    const members = page.getByRole('region', { name: '成员与隔离' })
    await members.getByText('演示团队', { exact: true }).waitFor()
    await page.route('**/api/actions/team.trigger.create', route => route.abort())
    await button('创建角色触发器').click()
    await page.getByRole('alert').waitFor()
    await snapshot('团队角色触发器创建错误')
    await page.unroute('**/api/actions/team.trigger.create')
    await button('创建角色触发器').click()
    await members.getByText('deliverable_ready · active').waitFor()
    await snapshot('团队角色触发器恢复')
    await page.route('**/api/actions/team.trigger.fire', route => route.abort())
    await button('启动角色交接').click()
    await page.getByRole('alert').waitFor()
    await snapshot('团队角色触发器投递错误')
    await page.unroute('**/api/actions/team.trigger.fire')
    await button('启动角色交接').click()
    await members.getByText('deliverable_ready · fired').waitFor()
    await snapshot('团队角色触发器真实投递')
  } })

  await check({ id: 'AC-TEAM-006-02', scope: 'partial', title: '未创建团队时任务板不展示虚构团队任务', run: async () => {
    await button('对话').click()
    await button('新建会话').first().click()
    await button('团队与智能体').click()
    const empty = page.getByRole('region', { name: '团队只读投影与任务板' })
    await empty.getByText('创建团队后，此处显示已保存的成员投影。未创建时不会显示虚构任务。').waitFor()
    assert.equal(await empty.locator('.team-board-list').count(), 0)
    await snapshot('空团队只读任务板')
  } })

  await check({ id: 'AC-TEAM-002-01', scope: 'partial', title: '在独立会话创建职责模板团队并完成内部协作', run: async () => {
    await button('对话').click()
    await button('新建会话').first().click()
    const selected = page.locator('.session-row[aria-current="page"]:not([data-session-id="main"])')
    await selected.waitFor()
    const sessionId = await selected.getAttribute('data-session-id')
    assert.ok(sessionId && sessionId !== 'main', 'create the team under an independent non-main session')
    await button('团队与智能体').click()
    await page.getByLabel('团队名称').fill('P6 Acceptance Team')
    await page.getByLabel('研究员 使用的智能体').selectOption({ index: 3 })
    await page.getByLabel('工程师 使用的智能体').selectOption({ index: 2 })
    await button('保存角色模板').click()
    await page.getByRole('status').filter({ hasText: '角色模板已保存' }).waitFor()
    await button('使用已保存模板创建团队').click()
    const members = page.getByRole('region', { name: '成员与隔离' })
    await members.getByText('P6 Acceptance Team', { exact: true }).waitFor()
    await members.getByText('研究员', { exact: true }).waitFor()
    await members.getByText('agent:auditor', { exact: true }).waitFor()
    await members.getByText('agent:engineer', { exact: true }).waitFor()
    const childSessions = await members.locator('code').allTextContents()
    assert.equal(childSessions.length, 2, 'both roles must have independent persisted child sessions')
    assert.equal(new Set(childSessions).size, 2, 'parallel roles need distinct session identities')
    await snapshot('保存角色模板并创建团队成员')
    const projection = await page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      return { status: response.status, body: await response.json() }
    }, sessionId)
    const unauthorized = await page.evaluate(async ({ lead, teamId, target }) => {
      const response = await fetch('/api/actions/team.message.send', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ sessionId: lead, teamId, fromSessionId: lead, toSessionId: target, content: 'outsider attempt', idempotencyKey: 'p6-browser-outsider-' + Date.now() }) })
      return { status: response.status, body: await response.json() }
    }, { lead: sessionId, teamId: projection.body.team.id, target: childSessions[0] })
    assert.ok(unauthorized.status >= 400, 'a lead session without a member record cannot send as a team member')
    await snapshot('非成员内部消息被拒绝')
    await members.getByLabel('发送团队内部消息').fill('P6 browser team message')
    await members.getByRole('button', { name: '发送' }).click()
    await page.getByRole('status').filter({ hasText: '内部消息已投递' }).waitFor()
    await page.route('**/api/actions/team.trigger.create', route => route.abort())
    await button('创建角色触发器').click()
    await page.getByRole('alert').waitFor()
    await snapshot('角色触发器存储错误')
    await page.unroute('**/api/actions/team.trigger.create')
    await button('创建角色触发器').click()
    await members.getByText('deliverable_ready · active').waitFor()
    await snapshot('团队内部消息与角色触发器')
    await page.reload()
    await page.locator('.session-row[data-session-id="' + sessionId + '"]').waitFor()
    await button('团队与智能体').click()
    await page.getByRole('region', { name: '成员与隔离' }).getByText('P6 Acceptance Team', { exact: true }).waitFor()
    await page.getByText('deliverable_ready · active').waitFor()
    await page.getByRole('region', { name: '成员与隔离' }).getByText('研究员', { exact: true }).waitFor()
    await page.getByRole('region', { name: '成员与隔离' }).getByText('agent:auditor', { exact: true }).waitFor()
    await page.getByRole('region', { name: '成员与隔离' }).getByText('agent:engineer', { exact: true }).waitFor()
    await snapshot('刷新后从持久化团队投影恢复')
    return { sessionId, team: await members.innerText() }
  } })

  await check({ id: 'AC-TEAM-006-01', scope: 'full', title: '真实分派成员子任务并在任务板核验状态和完成结果', run: async () => {
    const members = page.getByRole('region', { name: '成员与隔离' })
    const board = page.getByRole('region', { name: '团队只读投影与任务板' })
    await members.getByLabel('团队任务目标').fill('核对验收材料并提交简短结论')
    await members.getByRole('button', { name: '并行分派给团队成员' }).click()
    await page.getByRole('status').filter({ hasText: '并行分派' }).waitFor()
    await board.getByText(/核对验收材料并提交简短结论/).first().waitFor()
    await page.waitForFunction(() => {
      const rows = [...document.querySelectorAll('.team-board-list li')]
      return rows.filter(row => row.innerText.includes('核对验收材料并提交简短结论')).length >= 2
    })
    await snapshot('真实并行子任务进入任务板')
    await page.waitForFunction(() => {
      const rows = [...document.querySelectorAll('.team-board-list li')].filter(row => row.innerText.includes('核对验收材料并提交简短结论'))
      return rows.length >= 2 && rows.every(row => /done|failed|cancelled/.test(row.innerText))
    }, undefined, { timeout: 15000 })
    const rows = board.locator('.team-board-list li').filter({ hasText: '核对验收材料并提交简短结论' })
    const observed = await rows.allTextContents()
    assert.equal(observed.length, 2, 'each persisted member session needs one task projection')
    assert.ok(observed.every(text => /done|failed|cancelled/.test(text)), 'terminal task state must be visible')
    await snapshot('并行子任务完成状态')
    return { observed }
  } })

  await check({ id: 'AC-TEAM-005-02', scope: 'partial', title: '内部消息记录在刷新后保持一致且无重复投递', run: async () => {
    await button('刷新').click()
    const records = page.locator('.team-message-list li')
    await records.filter({ hasText: 'P6 browser team message' }).waitFor()
    assert.equal(await records.filter({ hasText: 'P6 browser team message' }).count(), 1)
    const persisted = await page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      return response.json()
    }, await page.locator('.session-row[aria-current="page"]').getAttribute('data-session-id'))
    const child = persisted.members[0].sessionId
    const denied = await page.evaluate(async ({ sessionId, teamId, childSessionId }) => {
      const response = await fetch('/api/actions/team.message.send', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ sessionId, teamId, fromSessionId: sessionId, toSessionId: childSessionId, content: 'must not enter team thread', idempotencyKey: 'p6- outsider-' + Date.now() }) })
      return { status: response.status, body: await response.json() }
    }, { sessionId: persisted.team.leadSessionId, teamId: persisted.team.id, childSessionId: child })
    assert.ok(denied.status >= 400, 'non-member message is rejected by the server')
    const privateThread = await page.evaluate(async teamId => {
      const response = await fetch('/api/teams/' + encodeURIComponent(teamId) + '/messages?sessionId=main')
      return { status: response.status, body: await response.json() }
    }, persisted.team.id)
    assert.equal(privateThread.status, 403, 'non-members cannot read internal message history')
    await button('刷新').click()
    assert.equal(await records.filter({ hasText: 'must not enter team thread' }).count(), 0)
    await snapshot('刷新后的团队内部消息记录')
  } })

  await check({ id: 'AC-TEAM-002-02', scope: 'partial', title: '其他会话不会读取已创建团队的成员或角色', run: async () => {
    const outsider = await page.evaluate(async () => {
      const response = await fetch('/api/sessions/main/team')
      return { status: response.status, body: await response.json() }
    })
    assert.equal(outsider.status, 200)
    assert.equal(outsider.body.team, null)
    assert.deepEqual(outsider.body.members, [])
    await snapshot('其他会话的空团队隔离投影')
    return outsider.body
  } })

  await check({ id: 'AC-TEAM-004-02', scope: 'partial', title: '投影离线反馈可重试并适配窄屏键盘导航', run: async () => {
    await context.setOffline(true)
    try {
      await button('刷新').click()
      await page.getByRole('alert').waitFor()
      await snapshot('团队投影离线错误态')
    } finally { await context.setOffline(false) }
    await button('重试').click()
    await page.getByRole('heading', { name: '团队只读投影与任务板' }).waitFor()
    await snapshot('团队投影重试恢复')
    await page.setViewportSize({ width: 375, height: 812 })
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
    assert.equal(overflow, false, 'the team view must fit the 375px viewport')
    await button('刷新').focus()
    await page.keyboard.press('Tab')
    assert.ok(await page.evaluate(() => document.activeElement instanceof HTMLElement && document.activeElement.getBoundingClientRect().width > 0))
    await snapshot('团队视图窄屏和键盘焦点')
  } })
}
