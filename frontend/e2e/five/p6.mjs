import assert from 'node:assert/strict'

export async function run({ page, context, check, snapshot }) {
  const button = name => page.getByRole('button', { name, exact: true })
  const createIndependentSession = async () => {
    const main = page.locator('.session-row[data-session-id="main"]')
    await main.locator('.session-title').click()
    await main.and(page.locator('[aria-current="page"]')).waitFor()
    const createdResponse = page.waitForResponse(response => {
      const url = new URL(response.url())
      return url.pathname === '/api/sessions' && response.request().method() === 'POST'
    })
    const [response] = await Promise.all([createdResponse, button('新建会话').first().click()])
    assert.equal(response.status(), 201, 'main must create a fresh independent session')
    const created = await response.json()
    const id = created.session?.id
    assert.ok(typeof id === 'string' && id && id !== 'main', 'session creation must return its new session ID')
    const row = page.locator(`.session-row[data-session-id="${id}"]`)
    await row.waitFor()
    await page.waitForFunction(expected => {
      const active = document.querySelector('.session-row[aria-current="page"]')
      return active instanceof HTMLElement && active.dataset.sessionId === expected
    }, id)
    const inspector = page.locator(`aside.inspector[data-session="${id}"]`)
    await inspector.waitFor({ state: 'visible' })
    return { id, inspector }
  }
  await check({ id: 'AC-TEAM-001-01', scope: 'full', title: '从团队入口读取智能体 roster 与模型状态', run: async () => {
    await button('团队与智能体').click()
    await page.getByRole('heading', { name: '智能体 roster 与模型' }).waitFor()
    const roster = page.locator('.team-agent-list')
    await roster.waitFor()
    const observed = await roster.innerText()
    assert.ok(observed.trim().length > 0, 'roster 需要来自实际运行时数据')
    await snapshot('团队与智能体 roster')
    return { observed }
  } })

  await check({ id: 'AC-TEAM-001-02', scope: 'full', title: 'roster 加载失败可见并可重试', run: async () => {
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

  await check({ id: 'AC-TEAM-003-01', scope: 'full', title: '保存并应用有明确成员智能体的团队角色模板', run: async () => {
    await button('对话').click()
    const { id: sessionId } = await createIndependentSession()
    await button('团队与智能体').click()
    await page.getByLabel('团队名称').fill('P6 Template Application')
    const researcherAgent = page.getByLabel('研究员 使用的智能体')
    const engineerAgent = page.getByLabel('工程师 使用的智能体')
    await researcherAgent.selectOption('reviewer')
    await engineerAgent.selectOption('builder')
    assert.equal(await researcherAgent.inputValue(), 'reviewer')
    assert.equal(await engineerAgent.inputValue(), 'builder')
    const savedTemplate = page.waitForResponse(response =>
      new URL(response.url()).pathname === '/api/actions/team.template.upsert' && response.request().method() === 'POST')
    const [savedResponse] = await Promise.all([savedTemplate, button('保存角色模板').click()])
    assert.equal(savedResponse.status(), 200)
    const { data: template } = await savedResponse.json()
    assert.ok(template?.id && template.roles?.length === 2)
    await page.getByRole('status').filter({ hasText: '角色模板已保存' }).waitFor()
    // The public template action configures a generated role in the template
    // selected by the user. Team creation still happens through the visible UI.
    const dynamic = { roleKey: 'audit-instance', roleType: 'template', title: '模板动态审阅员' }
    const updated = await page.evaluate(async value => {
      const response = await fetch('/api/actions/team.template.upsert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(value),
      })
      return { status: response.status, body: await response.json() }
    }, { sessionId, templateId: template.id, name: template.name, roles: [...template.roles, dynamic] })
    assert.equal(updated.status, 200)
    assert.equal(updated.body.data.id, template.id)
    await button('使用已保存模板创建团队').click()
    const members = page.getByRole('region', { name: '成员与隔离' })
    await members.getByText('P6 Template Application', { exact: true }).waitFor()
    await members.getByText('agent:reviewer', { exact: true }).waitFor()
    await members.getByText('agent:builder', { exact: true }).waitFor()
    await members.getByText(dynamic.title, { exact: true }).waitFor()
    const readBindings = () => page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      const body = await response.json()
      const roles = await Promise.all((body.members ?? []).map(async member => {
        const owner = await fetch('/api/sessions/' + encodeURIComponent(member.sessionId) + '/owner')
        return {
          roleKey: member.roleKey, roleType: member.roleType, agentId: member.agentId,
          sessionId: member.sessionId, ownerStatus: owner.status, owner: await owner.json(),
        }
      }))
      roles.sort((left, right) => left.roleKey.localeCompare(right.roleKey))
      return { status: response.status, team: body.team, roles }
    }, sessionId)
    const saved = await readBindings()
    assert.equal(saved.status, 200)
    assert.equal(saved.team.leadSessionId, sessionId)
    assert.equal(saved.roles.length, 3)
    const expected = {
      'member-1': 'agent:reviewer',
      'member-2': 'agent:builder',
      [dynamic.roleKey]: 'agent:' + dynamic.roleKey + '-' + saved.team.id.replace(/^team-/, ''),
    }
    assert.deepEqual(Object.fromEntries(saved.roles.map(role => [role.roleKey, role.agentId])), expected)
    assert.equal(saved.roles.find(role => role.roleKey === dynamic.roleKey).roleType, 'template')
    assert.equal(new Set(saved.roles.map(role => role.sessionId)).size, 3)
    for (const role of saved.roles) {
      assert.equal(role.ownerStatus, 200)
      assert.equal(role.owner.sessionId, role.sessionId)
      const ownerId = role.owner.ownerAgentId
      assert.ok(typeof ownerId === 'string' && ownerId)
      const ownerIdentity = role.roleType === 'template' || ownerId.startsWith('agent:') ? ownerId : 'agent:' + ownerId
      assert.equal(ownerIdentity, role.agentId, 'member owner must follow the assigned template identity')
    }
    await members.scrollIntoViewIfNeeded()
    await snapshot('角色模板保存并应用到持久化成员')
    await page.reload()
    await page.locator('.session-row[data-session-id="' + sessionId + '"]').waitFor()
    await button('团队与智能体').click()
    const reloaded = page.getByRole('region', { name: '成员与隔离' })
    await reloaded.getByText('agent:reviewer', { exact: true }).waitFor()
    await reloaded.getByText('agent:builder', { exact: true }).waitFor()
    await reloaded.getByText(dynamic.title, { exact: true }).waitFor()
    assert.deepEqual(await readBindings(), saved, 'reloading must preserve each role, session owner, and team identity')
    await reloaded.scrollIntoViewIfNeeded()
    await snapshot('重新加载后保留模板角色智能体')
    return { sessionId, templateId: template.id, teamId: saved.team.id, roles: saved.roles }
  } })

  await check({ id: 'AC-TEAM-004-01', scope: 'full', title: '从对话创建团队并读取真实只读投影', run: async () => {
    await button('刷新').click()
    await page.getByRole('heading', { name: '团队只读投影与任务板' }).waitFor()
    await snapshot('团队只读投影和任务板状态')
    await button('对话').click()
    const { id: chatSession } = await createIndependentSession()
    const inspector = page.locator('aside.inspector[data-session="' + chatSession + '"]')
    const composer = page.getByRole('textbox', { name: '消息输入框' })
    await composer.waitFor({ state: 'visible' })
    await page.waitForFunction(() => {
      const input = document.querySelector('textarea[aria-label="消息输入框"]')
      return input instanceof HTMLTextAreaElement && !input.disabled
    })
    await composer.fill('mock:team')
    await page.waitForFunction(() => {
      const input = document.querySelector('textarea[aria-label="消息输入框"]')
      const send = [...document.querySelectorAll('button.send')].find(button => button.textContent?.trim() === '发送')
      return input instanceof HTMLTextAreaElement && input.value === 'mock:team' && send instanceof HTMLButtonElement && !send.disabled
    })
    const chatResponse = page.waitForResponse(response => {
      const url = new URL(response.url())
      return url.pathname === '/api/chat' && response.request().method() === 'POST' && response.status() === 202
    })
    await composer.press('Enter')
    const accepted = await chatResponse
    const chatBody = accepted.request().postDataJSON()
    assert.equal(chatBody.sessionId, chatSession, 'chat request must target the exact newly created session')
    await page.locator(`.conversation-scroll article.msg.from-agent[data-session-id="${chatSession}"]`).filter({ hasText: '已创建演示团队并路由内部消息' }).waitFor()
    await button('团队与智能体').click()
    const projection = page.getByRole('region', { name: '成员与隔离' })
    await projection.getByText('演示团队', { exact: true }).waitFor()
    assert.equal(await projection.locator('.team-member-list li').count(), 2)
    const persisted = await page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      return { status: response.status, body: await response.json() }
    }, chatSession)
    assert.equal(persisted.status, 200)
    assert.equal(persisted.body.team.name, '演示团队')
    assert.equal(persisted.body.members.length, 2)
    await projection.scrollIntoViewIfNeeded()
    await snapshot('从对话创建并读取只读团队投影')
  } })

  await check({ id: 'AC-TEAM-003-02', scope: 'full', title: '创建角色触发器并验证失败恢复和真实执行', run: async () => {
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
    await members.scrollIntoViewIfNeeded()
    await snapshot('团队角色触发器投递错误')
    await page.unroute('**/api/actions/team.trigger.fire')
    await button('启动角色交接').click()
    await members.getByText('deliverable_ready · fired').waitFor()
    await members.scrollIntoViewIfNeeded()
    await snapshot('团队角色触发器真实投递')
  } })

  await check({ id: 'AC-TEAM-006-02', scope: 'full', title: '空任务板、权限拒绝与真实取消恢复', run: async () => {
    await button('对话').click()
    const {id: emptySession} = await createIndependentSession()
    const projectionRead = page.waitForResponse(response =>
      new URL(response.url()).pathname === '/api/sessions/' + emptySession + '/team' &&
      response.request().method() === 'GET')
    const [fresh] = await Promise.all([projectionRead, button('团队与智能体').click()])
    assert.equal(fresh.status(), 200)
    const initial = await fresh.json()
    assert(!initial.team)
    assert.equal((initial.members ?? []).length, 0)
    const empty = page.getByRole('region', { name: '团队只读投影与任务板' })
    await empty.getByText('创建团队后，此处显示已保存的成员投影。未创建时不会显示虚构任务。').waitFor()
    assert.equal(await empty.locator('.team-board-list').count(), 0)
    await empty.scrollIntoViewIfNeeded()
    await snapshot('空团队不显示虚构任务')
    await page.route('**/api/team?*', route => route.abort())
    await button('刷新').click()
    await page.getByRole('alert').waitFor()
    await snapshot('团队任务板加载失败提示')
    await page.unroute('**/api/team?*')
    await button('重试').click()
    await page.getByRole('heading', { name: '团队只读投影与任务板' }).waitFor()
    assert.equal(await empty.locator('.team-board-list').count(), 0)
    const members = page.getByRole('region', { name: '成员与隔离' })
    await members.getByLabel('团队名称').fill('P6 Cancellation Team')
    await button('创建团队与子会话').click()
    await page.getByRole('status').filter({ hasText: '团队已创建并保存' }).waitFor()
    await members.getByText('P6 Cancellation Team', { exact: true }).waitFor()
    const sessionId = await page.locator('.session-row[aria-current="page"]').getAttribute('data-session-id')
    assert.equal(sessionId, emptySession, 'cancel check must stay in the team just created from the empty scope')
    const projection = await page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      return response.json()
    }, sessionId)
    const goal = 'P6-CANCEL-REAL-1847 cancellation recovery check'
    await members.getByLabel('团队任务目标').fill(goal)
    await members.getByRole('button', { name: '并行分派给团队成员' }).click()
    await page.getByRole('status').filter({ hasText: '并行分派' }).waitFor()
    const board = page.getByRole('region', { name: '团队只读投影与任务板' })
    await board.locator('.team-board-list li').filter({ hasText: goal }).first().waitFor()
    const tasks = await page.evaluate(async ({ members }) => {
      const rows = await Promise.all(members.map(async member => {
        const response = await fetch('/api/team?sessionId=' + encodeURIComponent(member.sessionId))
        const body = await response.json()
        return body.members.filter(row => row.taskId && row.name.includes('P6-CANCEL-REAL-1847'))
      }))
      return rows.flat()
    }, { members: projection.members })
    assert.equal(tasks.length, 2, 'two durable member tasks were created')
    const firstTask = tasks[0]
    const row = board.locator('.team-board-list li').filter({ hasText: firstTask.name })
    await row.getByRole('button', { name: '取消任务' }).waitFor({ timeout: 2500 })
    await page.route(`**/api/tasks/${firstTask.taskId}/cancel?*`, route => route.fulfill({ status: 403, contentType: 'application/json', body: JSON.stringify({ error: '拒绝取消' }) }))
    await row.getByRole('button', { name: '取消任务' }).click()
    await page.getByRole('alert').waitFor()
    await board.scrollIntoViewIfNeeded()
    await snapshot('任务板显示权限拒绝并保留任务')
    await page.unroute(`**/api/tasks/${firstTask.taskId}/cancel?*`)
    await row.getByRole('button', { name: '取消任务' }).click()
    await row.getByText(/cancelled · \d+%/).waitFor({ timeout: 5000 })
    const unauthorized = await page.evaluate(async taskId => {
      const response = await fetch('/api/tasks/' + encodeURIComponent(taskId) + '/cancel?sessionId=main', { method: 'POST' })
      return response.status
    }, firstTask.taskId)
    assert.equal(unauthorized, 404, 'a non-member session cannot cancel the persisted task')
    await board.scrollIntoViewIfNeeded()
    await snapshot('任务真实取消并在团队任务板持久显示')
  } })

  await check({ id: 'AC-TEAM-002-01', scope: 'full', title: '在独立会话创建团队成员子会话并完成内部协作', run: async () => {
    await button('对话').click()
    const { id: sessionId } = await createIndependentSession()
    assert.ok(sessionId && sessionId !== 'main', 'create the team under an independent non-main session')
    await button('团队与智能体').click()
    await page.getByLabel('团队名称').fill('P6 Acceptance Team')
    const researcherAgent = page.getByLabel('研究员 使用的智能体')
    const engineerAgent = page.getByLabel('工程师 使用的智能体')
    await researcherAgent.selectOption('reviewer')
    await engineerAgent.selectOption('builder')
    assert.equal(await researcherAgent.inputValue(), 'reviewer')
    assert.equal(await engineerAgent.inputValue(), 'builder')
    await button('保存角色模板').click()
    await page.getByRole('status').filter({ hasText: '角色模板已保存' }).waitFor()
    await button('使用已保存模板创建团队').click()
    const members = page.getByRole('region', { name: '成员与隔离' })
    await members.getByText('P6 Acceptance Team', { exact: true }).waitFor()
    await members.getByText('研究员', { exact: true }).waitFor()
    await members.getByText('agent:reviewer', { exact: true }).waitFor()
    await members.getByText('agent:builder', { exact: true }).waitFor()
    const childSessions = await members.locator('code').allTextContents()
    assert.equal(childSessions.length, 2, 'both roles must have independent persisted child sessions')
    assert.equal(new Set(childSessions).size, 2, 'parallel roles need distinct session identities')
    await members.scrollIntoViewIfNeeded()
    await snapshot('保存角色模板并创建非主会话团队成员')
    const projection = await page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      return { status: response.status, body: await response.json() }
    }, sessionId)
    assert.equal(projection.status, 200)
    assert.equal(projection.body.team.leadSessionId, sessionId)
    assert.deepEqual(projection.body.members.map(member => member.agentId), ['agent:reviewer', 'agent:builder'])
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
    await page.getByRole('region', { name: '成员与隔离' }).getByText('agent:reviewer', { exact: true }).waitFor()
    await page.getByRole('region', { name: '成员与隔离' }).getByText('agent:builder', { exact: true }).waitFor()
    await snapshot('刷新后从持久化团队投影恢复')
    return { sessionId, team: await members.innerText() }
  } })

  await check({ id: 'AC-TEAM-005-01', scope: 'full', title: '团队成员可读取内部消息，外部会话不可读取', run: async () => {
    const currentSessionId = await page.locator('.session-row[aria-current="page"]').getAttribute('data-session-id')
    const projection = await page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      return response.json()
    }, currentSessionId)
    const memberSessionId = projection.members[0].sessionId
    const memberRead = await page.evaluate(async ({ teamId, sessionId }) => {
      const response = await fetch('/api/teams/' + encodeURIComponent(teamId) + '/messages?sessionId=' + encodeURIComponent(sessionId))
      return { status: response.status, body: await response.json() }
    }, { teamId: projection.team.id, sessionId: memberSessionId })
    assert.equal(memberRead.status, 200)
    assert.ok(memberRead.body.messages.some(message => message.payload?.content === 'P6 browser team message' && message.status === 'delivered'))
    const outsiderRead = await page.evaluate(async teamId => {
      const response = await fetch('/api/teams/' + encodeURIComponent(teamId) + '/messages?sessionId=main')
      return response.status
    }, projection.team.id)
    assert.equal(outsiderRead, 403)
    const section = page.getByRole('region', { name: '成员与隔离' })
    await section.getByText('P6 browser team message').waitFor()
    await section.scrollIntoViewIfNeeded()
    await snapshot('内部消息成员可读及外部拒绝')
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

  await check({ id: 'AC-TEAM-005-02', scope: 'full', title: '内部消息刷新后持久且拒绝伪造发送和外部读取', run: async () => {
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
    await page.getByRole('region', { name: '成员与隔离' }).scrollIntoViewIfNeeded()
    await snapshot('刷新后的团队内部消息记录')
  } })

  await check({ id: 'AC-TEAM-002-02', scope: 'full', title: '其他会话无法读取团队成员或内部消息', run: async () => {
    const outsider = await page.evaluate(async () => {
      const response = await fetch('/api/sessions/main/team')
      return { status: response.status, body: await response.json() }
    })
    assert.equal(outsider.status, 200)
    assert.equal(outsider.body.team, null)
    assert.deepEqual(outsider.body.members, [])
    const currentSessionId = await page.locator('.session-row[aria-current="page"]').getAttribute('data-session-id')
    const projection = await page.evaluate(async id => {
      const response = await fetch('/api/sessions/' + encodeURIComponent(id) + '/team')
      return response.json()
    }, currentSessionId)
    const messagesStatus = await page.evaluate(async teamId => {
      const response = await fetch('/api/teams/' + encodeURIComponent(teamId) + '/messages?sessionId=main')
      return response.status
    }, projection.team.id)
    assert.equal(messagesStatus, 403, 'another session cannot read this internal team thread')
    await snapshot('其他会话的空团队隔离投影')
    return outsider.body
  } })

  await check({ id: 'AC-TEAM-004-02', scope: 'full', title: '投影失败可恢复并适配窄屏和键盘导航', run: async () => {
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
    const heading = page.getByRole('heading', { name: '团队与智能体' })
    await heading.click()
    const tabTrace = []
    let refreshFocused = false
    for (let index = 0; index < 100; index += 1) {
      await page.keyboard.press('Tab')
      const active = await page.evaluate(() => {
        const element = document.activeElement
        if (!(element instanceof HTMLElement)) return null
        return {
          tag: element.tagName,
          role: element.getAttribute('role') || '',
          label: element.getAttribute('aria-label') || '',
          text: (element.innerText || element.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 80),
          width: element.getBoundingClientRect().width,
        }
      })
      tabTrace.push(active)
      if (active?.tag === 'BUTTON' && (active.label === '刷新' || active.text === '刷新')) {
        refreshFocused = true
        break
      }
    }
    assert.equal(refreshFocused, true, `Tab navigation must reach the visible Refresh action: ${JSON.stringify(tabTrace)}`)
    assert.ok(tabTrace.every(entry => entry && entry.width > 0), 'each keyboard stop must be visible at the narrow viewport')
    const sessionId = await page.locator('.session-row[aria-current="page"]').getAttribute('data-session-id')
    let releaseTeamResponse
    const heldTeamResponse = new Promise(resolve => { releaseTeamResponse = resolve })
    const teamPath = `**/api/sessions/${encodeURIComponent(sessionId)}/team`
    const holdTeamResponse = async route => {
      await heldTeamResponse
      await route.continue()
    }
    await page.route(teamPath, holdTeamResponse)
    const refreshResponsePromise = page.waitForResponse(response => {
      const url = new URL(response.url())
      return url.pathname === `/api/sessions/${encodeURIComponent(sessionId)}/team` && response.request().method() === 'GET'
    })
    let refreshResponse
    try {
      await page.keyboard.press('Enter')
      await page.getByText('正在加载团队与智能体…', { exact: true }).waitFor()
      assert.equal(await page.locator('.team-member-list').count(), 0, 'a pending read must not present a false empty or partial roster')
      await snapshot('键盘刷新等待真实团队投影')
      releaseTeamResponse()
      refreshResponse = await refreshResponsePromise
    } finally {
      releaseTeamResponse()
      await page.unroute(teamPath, holdTeamResponse)
    }
    assert.equal(refreshResponse.status(), 200, 'Enter on the keyboard-focused Refresh control must read the real team projection')
    const refreshedProjection = await refreshResponse.json()
    assert.ok(refreshedProjection.team?.id, 'keyboard refresh must return the persisted team')
    assert.ok(Array.isArray(refreshedProjection.members) && refreshedProjection.members.length > 0, 'keyboard refresh must return persisted members')
    await page.getByRole('region', { name: '成员与隔离' }).getByText(refreshedProjection.team.name, { exact: true }).waitFor()
    await snapshot('375px键盘Tab进入刷新并Enter回读团队')

    await page.getByRole('heading', { name: '成员与隔离' }).click()
    const messageTrace = []
    let messageInputFocused = false
    for (let index = 0; index < 120; index += 1) {
      await page.keyboard.press('Tab')
      const active = await page.evaluate(() => {
        const element = document.activeElement
        if (!(element instanceof HTMLElement)) return null
        return {
          tag: element.tagName,
          label: element instanceof HTMLInputElement ? (element.labels?.[0]?.innerText || '') : '',
          text: (element.innerText || element.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 80),
          width: element.getBoundingClientRect().width,
        }
      })
      messageTrace.push(active)
      if (active?.tag === 'INPUT' && active.label.includes('发送团队内部消息')) {
        messageInputFocused = true
        break
      }
    }
    assert.equal(messageInputFocused, true, `Tab navigation must reach the internal message input: ${JSON.stringify(messageTrace)}`)
    const keyboardMessage = `P6 keyboard internal message ${Date.now()}`
    await page.keyboard.type(keyboardMessage)
    await page.keyboard.press('Tab')
    const sendButtonFocused = await page.evaluate(() => document.activeElement instanceof HTMLButtonElement && document.activeElement.textContent?.trim() === '发送')
    assert.equal(sendButtonFocused, true, 'the enabled internal-message action must be next in keyboard order')
    const sendResponsePromise = page.waitForResponse(response =>
      new URL(response.url()).pathname === '/api/actions/team.message.send' && response.request().method() === 'POST')
    await page.keyboard.press('Enter')
    const sendResponse = await sendResponsePromise
    assert.equal(sendResponse.status(), 200, 'keyboard Enter must send the internal message through the real action endpoint')
    await page.getByRole('status').filter({ hasText: '内部消息已投递' }).waitFor()
    await page.locator('.team-message-list').getByText(keyboardMessage, { exact: true }).waitFor()
    await snapshot('375px键盘发送并回读团队内部消息')
  } })
}
