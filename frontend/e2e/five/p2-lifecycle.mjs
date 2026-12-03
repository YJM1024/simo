import assert from 'node:assert/strict'
import path from 'node:path'
import {DatabaseSync} from 'node:sqlite'

export async function run({page, baseURL, check, snapshot}) {
  const rail = page.locator('aside.inspector')
  const timeline = page.locator('.conversation-scroll')
  const row = id => page.locator('.session-row[data-session-id="' + id + '"]')
  const active = page.locator('.session-row.is-active')
  const taskCards = rail.locator('button.task-card')
  const plan = (complexity, status) => timeline.locator('.msg-plan-card[data-complexity="' + complexity + '"][data-status="' + status + '"]')
  const c2 = '请按三步完成月报：1. 收集反馈 2. 比较各项数据 3. 汇总本月情况。'
  const c3 = '请多轮迭代完成下月项目计划：1. 整理计划要求 2. 复核各项关键目标 3. 交付工作安排。'
  const c4 = '请跨部门并行完成交付：1. 核对业务 2. 整理预算 3. 调研市场 4. 审核文件 5. 拆解风险 6. 明确进度 7. 评估质量 8. 给出报告。'
  const test = (id, title, verify, scope='partial') => check({id: 'AC-TASK-' + id, title, scope, run: verify})
  async function select(id) {
    await row(id).locator('.session-title').click()
    await page.locator('aside.inspector[data-session="' + id + '"]').waitFor()
  }
  async function create() {
    await select('main')
    const created=page.waitForResponse(response=>response.request().method()==='POST' &&
      new URL(response.url()).pathname==='/api/sessions')
    await page.getByRole('button', {name: '新建会话', exact: true}).first().click()
    const response=await created
    assert.equal(response.status(),201)
    const {session}=await response.json()
    await active.and(row(session.id)).waitFor()
    await page.locator('aside.inspector[data-session="'+session.id+'"]').waitFor()
    return session.id
  }
  async function send(text) {
    const box = page.getByRole('textbox', {name: '消息输入框'})
    await box.fill(text)
    await box.press('Enter')
    await timeline.locator('.from-user').filter({hasText: text}).waitFor()
  }
  async function tab(key) {
    if (await rail.getAttribute('data-tab') !== key || await rail.getAttribute('data-collapsed') === 'true') {
      await rail.locator('button[data-tab="' + key + '"]').click()
    }
    await page.locator('aside.inspector[data-tab="' + key + '"][data-collapsed="false"]').waitFor()
  }
  async function emptyScope(session) {
    await tab('overview')
    const owned=rail.and(page.locator('[data-session="'+session+'"]'))
    const emptyTasks=owned.locator('button[data-tab="tasks"][aria-disabled="true"][title="本会话还没有任务"]')
    await emptyTasks.waitFor({timeout:20000})
    await rail.locator('.insp-block[data-block="tasks"]').waitFor()
    assert.equal(await rail.locator('.insp-children-toggle').count(), 0)
    const path = '/api/sessions/' + encodeURIComponent(session) + '/files'
    const response = await page.request.get(baseURL + path)
    assert.equal(response.status(), 200, '必须从会话文件面核对零交付物')
    const files = await response.json()
    assert.equal(files.total, 0)
    assert.deepEqual(files.files, [])
    const tasksResponse=await page.request.get(baseURL+'/api/tasks?sessionId='+encodeURIComponent(session))
    assert.equal(tasksResponse.status(),200)
    assert.deepEqual((await tasksResponse.json()).tasks,[])
    await tab('deliverables')
    await rail.getByRole('tab', {name:'文件', exact:true}).click()
    await rail.getByText('暂无文件', {exact:true}).waitFor()
    await tab('overview')
  }
  async function reject(tier, text) {
    const session = await create()
    await send(text)
    const pending = plan(tier, 'pending')
    await pending.waitFor()
    await emptyScope(session)
    await snapshot(tier + '等待确认且会话为空')
    await pending.getByRole('button', {name: '拒绝', exact:true}).click()
    const refused = plan(tier, 'rejected')
    await refused.waitFor()
    assert.equal(await refused.getByRole('button').count(), 0)
    await emptyScope(session)
    assert.equal(await timeline.locator('.msg-task-card').count(), 0)
    const archive=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    let confirmed,children
    try {
      confirmed=archive.prepare(`SELECT COUNT(*) AS count FROM events
        WHERE type='task_confirmed' AND json_extract(payload,'$.session_id')=?`).get(session).count
      children=archive.prepare('SELECT COUNT(*) AS count FROM sessions WHERE parent_id=?').get(session).count
    } finally {
      archive.close()
    }
    assert.equal(confirmed,0)
    assert.equal(children,0)
    await snapshot(tier + '已拒绝且会话仍为空')
    return {session,tier,confirmed,children,tasks:0,files:0}
  }

  await test('004-02', 'C3 拒绝后方案已关闭，任务、子会话和交付物仍为空', () => reject('C3', c3))
  await test('004-03', 'C4 拒绝前后检查真实确认卡、任务、出件和持久化事件', () => reject('C4', c4),'full')

  let parent, child, childTask
  await test('003-02', '直接子会话的开始汇报与任务卡同屏可读且唯一', async () => {
    parent = await create()
    await send(c3)
    await plan('C3', 'pending').getByRole('button', {name: '确认执行'}).click()
    await tab('overview')
    await rail.getByRole('button', {name:'含 1 个子会话'}).click()
    await page.waitForFunction(id => document.querySelector('.session-row.is-active')?.dataset.sessionId !== id, parent)
    child = await active.getAttribute('data-session-id')
    assert(child && child !== parent)
    await tab('tasks')
    await taskCards.first().waitFor()
    childTask = await taskCards.first().getAttribute('data-task-id')
    const scoped = timeline.locator('.msg[data-session-id="' + child + '"][data-task-id="' + childTask + '"]')
    const start = scoped.filter({hasText:'任务开始'})
    await start.waitFor({timeout:30000})
    assert.equal(await start.count(), 1)
    await timeline.locator('.msg-task-card').first().waitFor()
    assert.match(await start.innerText(), /进度/)
    const msgs=await page.request.get(baseURL+'/api/sessions/'+child+'/messages?scope=all')
    assert.equal(msgs.status(),200)
    const reports=(await msgs.json()).messages.filter(message=>message.role==='agent'&&message.taskId===childTask&&message.category==='progress'&&message.text.startsWith('任务开始'))
    assert.equal(reports.length,1)
    const detail=await page.request.get(baseURL+'/api/tasks/'+childTask+'?sessionId='+child)
    assert.equal(detail.status(),200)
    const {task}=await detail.json()
    assert.equal(task.reportMessageId,reports[0].id)
    assert.match(reports[0].text,/任务开始/)
    assert(reports[0].text.includes(task.title))
    await snapshot('子会话任务卡与唯一开始汇报')
    return {parent,child,childTask,report:reports[0]}
  },'full')
  await test('005-04', '归档父会话后从侧栏打开原子会话，任务详情仍可读且完成状态不变', async () => {
    assert(childTask)
    const card = taskCards.and(rail.locator('[data-task-id="' + childTask + '"]'))
    await card.filter({hasText:'已完成'}).waitFor({timeout:30000})
    const title = await card.locator('.task-card-title').innerText()
    const url=baseURL+'/api/tasks/'+childTask+'?sessionId='+child
    let before
    const deadline = Date.now() + 12000
    while (Date.now() < deadline) {
      const response = await page.request.get(url, {timeout:2000})
      assert.equal(response.status(),200,'原任务完成前仍应通过原会话读取')
      before = (await response.json()).task
      if (before.status === 'done') break
      await new Promise(resolve => setTimeout(resolve, 100))
    }
    assert.equal(before.sessionId,child)
    assert.equal(before.status,'done','归档前必须从任务接口读取完成态')
    await select(parent)
    const show = page.getByRole('button', {name:'显示归档', exact:true})
    if (await show.getAttribute('aria-pressed') === 'false') await show.click()
    await row(parent).getByRole('button', {name:'会话操作'}).click()
    await row(parent).getByRole('button', {name:'归档', exact:true}).click()
    await row(parent).and(page.locator('[data-archived="1"]')).waitFor()
    await select(child)
    await tab('tasks')
    await card.filter({hasText:'已完成'}).click()
    const detail = page.getByRole('dialog', {name:'任务详情'})
    await detail.getByRole('heading', {name:title, exact:true}).waitFor()
    assert.match(await detail.innerText(), /已完成/)
    assert.match(await detail.innerText(), /来源子会话/)
    const afterArchive=await page.request.get(url)
    assert.equal(afterArchive.status(),200)
    const {task:after}=await afterArchive.json()
    assert.deepEqual([after.id,after.sessionId,after.status],[before.id,before.sessionId,before.status],
      '归档父会话不能改变子任务身份、归属或状态')
    await snapshot('归档上级之后仍可读取原子任务')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    return {parent, child, childTask, title}
  },'full')
  let session, task
  await test('006-01', '取消正在执行的普通任务，卡片和结束消息显示已取消', async () => {
    session = await create()
    await send(c2)
    await plan('C2','pending').getByRole('button', {name:'确认执行'}).click()
    await tab('tasks')
    const current = rail.locator('#task-list').getByRole('button', {name:/取消任务/})
    const start = timeline.locator('.msg-progress').filter({hasText:'任务开始'})
    await start.waitFor({timeout:30000})
    task = await start.getAttribute('data-task-id')
    assert(task)
    await current.click({timeout:4000})
    const cancelled = rail.locator('button.task-card[data-task-id="' + task + '"]')
    await cancelled.filter({hasText:'已取消'}).waitFor()
    const end = timeline.locator('.msg[data-task-id="' + task + '"]').filter({hasText:'任务结束'})
    await end.waitFor()
    assert.match(await end.innerText(), /取消/)
    assert.equal(await current.count(), 0)
    await snapshot('取消后任务卡和结束回执')
    return {session, task}
  })
  await test('006-04', '重试后查看原任务第二次尝试及其新的开始回执', async () => {
    assert(task)
    const prior=await page.request.get(baseURL+'/api/tasks/'+task+'?sessionId='+session)
    assert.equal(prior.status(),200)
    const {task:before}=await prior.json()
    assert.equal(before.attempt,1)
    assert.equal(before.status,'cancelled')
    const retried=page.waitForResponse(response=>response.request().method()==='POST' && new URL(response.url()).pathname.endsWith('/tasks/'+task+'/retry'))
    await rail.locator('#task-list').getByRole('button', {name:/重试任务/}).click()
    const response=await retried
    assert.equal(response.status(),200)
    const {task:reset}=await response.json()
    assert.equal(reset.id,task)
    assert.equal(reset.status,'queued')
    assert.equal(reset.attempt,2)
    assert.equal(reset.progress,0)
    assert.equal(reset.summary ?? '','')
    const original = rail.locator('button.task-card[data-task-id="' + task + '"]')
    await original.click()
    const detail = page.getByRole('dialog', {name:'任务详情'})
    await detail.getByText(/尝试 2 次/).waitFor()
    await snapshot('原任务的第二次尝试')
    await detail.getByRole('button', {name:'关闭任务详情'}).click()
    const starts = timeline.locator('.msg[data-task-id="' + task + '"]').filter({hasText:'任务开始'})
    await starts.nth(1).waitFor({timeout:30000})
    assert.equal(await starts.count(), 2)
    await snapshot('两次尝试各有自己的开始回执')
    return {session,task,status:reset.status,attempt:reset.attempt,progress:reset.progress,summary:reset.summary??''}
  },'full')
}
