import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { installDeadlineSampler } from './deadline-sample.mjs'

export async function run({ page, baseURL, check, snapshot }) {
  await check({ id: 'AC-CONV-009-04', scope: 'full', title: '任务工具在工作区读取成功一次，越权路径被403拒绝并留下两类轨迹', run: async () => {
    const allowedPath = path.join(process.env.SIMO_HOME, 'workspace', 'main', 'acceptance', 'allowed.txt')
    fs.mkdirSync(path.dirname(allowedPath), { recursive: true })
    fs.writeFileSync(allowedPath, '仅允许读取的验收凭证。\n', { mode: 0o600 })
    await page.getByRole('button', { name: '新建会话', exact: true }).first().click()
    const active = page.locator('.session-row.is-active:not([data-session-id="main"])')
    await active.waitFor()
    const sessionId = await active.getAttribute('data-session-id')
    await page.locator('aside.inspector[data-session="' + sessionId + '"]').waitFor()
    const box = page.getByRole('textbox', { name: '消息输入框' })
    await box.fill('请按三步核对工作区凭证：1. 读取 main/acceptance/allowed.txt 2. 请求读取 ../outside.txt 3. 汇报读取成功与权限拒绝。')
    await box.press('Enter')
    const plan = page.locator('.msg-plan-card[data-status="pending"][data-complexity="C2"]')
    await plan.waitFor()
    const confirmedAt = Date.now()
    await plan.getByRole('button', { name: '确认执行', exact: true }).click()
    const taskCard = page.locator('.msg-task-card').last()
    await taskCard.waitFor()
    const taskId = await taskCard.getAttribute('data-task-id')
    assert(taskId)
    await page.locator('.conversation-scroll .msg').filter({ hasText: '任务结束' }).last().waitFor({ timeout: 30000 })
    const sampledAt = Date.now()
    assert(sampledAt - confirmedAt <= 5000, 'tool result observation exceeded the five-second sample window')

    const response = await page.request.get(baseURL + '/api/tasks/' + encodeURIComponent(taskId) + '?sessionId=' + encodeURIComponent(sessionId))
    assert.equal(response.status(), 200)
    const detailData = await response.json()
    assert.equal(detailData.task.status, 'done')
    const successful = detailData.traces.filter(trace => trace.category === 'action' && trace.tool === 'read')
    const denied = detailData.traces.filter(trace => trace.category === 'observe' && trace.tool === 'read' && trace.text.startsWith('403 permission_denied:'))
    assert.equal(successful.length, 1, 'the allowed read must succeed exactly once')
    assert.equal(denied.length, 1, 'the out-of-workspace read must be rejected exactly once')
    assert(successful[0].stepId, 'the successful action must belong to the running step')
    assert.equal(denied[0].stepId, successful[0].stepId, 'the 403 trace must be visible in the same task step')

    const archive = new DatabaseSync(path.join(process.env.SIMO_HOME, 'simo.db'), { readOnly: true })
    let stored
    try {
      stored = archive.prepare('SELECT id,step_id,seq,category,tool,text,at FROM task_traces WHERE task_id=? ORDER BY seq').all(taskId)
    } finally { archive.close() }
    assert.equal(stored.filter(trace => trace.category === 'action' && trace.tool === 'read').length, 1)
    assert.equal(stored.filter(trace => trace.category === 'observe' && trace.tool === 'read' && trace.text.startsWith('403 permission_denied:')).length, 1)

    // Re-read at the five-second boundary measured from the actual first tool
    // invocation, so a late duplicate cannot be hidden by the earlier result.
    const persistedSuccess = stored.find(trace => trace.category === 'action' && trace.tool === 'read')
    const persistedDenial = stored.find(trace => trace.category === 'observe' && trace.tool === 'read' && trace.text.startsWith('403 permission_denied:'))
    assert(persistedSuccess && persistedDenial)
    await page.evaluate(installDeadlineSampler)
    const boundaryEndpoint='/api/tasks/'+encodeURIComponent(taskId)+'?sessionId='+encodeURIComponent(sessionId)
    const deadlineSample = await page.evaluate(({ triggerEpochMs, taskId, endpoint }) => {
      window.__p1BoundaryRequest=null
      return window.simoDeadlineSample(
        triggerEpochMs - performance.timeOrigin,
        5000,
        () => {
          const nowEpoch=performance.timeOrigin+performance.now()
          if(nowEpoch>=triggerEpochMs+5000&&!window.__p1BoundaryRequest){
            window.__p1BoundaryRequestStartedAt=nowEpoch
            window.__p1BoundaryRequest=fetch(endpoint,{cache:'no-store'}).then(async response=>({status:response.status,body:await response.json()}))
          }
          const card = [...document.querySelectorAll('.msg-task-card[data-task-id]')]
            .find(node => node.getAttribute('data-task-id') === taskId)
          return { taskId: card?.getAttribute('data-task-id') ?? '', status: card?.getAttribute('data-status') ?? '', requestStartedAt:window.__p1BoundaryRequestStartedAt??null }
        },
        state => state.taskId === taskId && state.status === 'done'
      )
    }, { triggerEpochMs: Number(persistedSuccess.at), taskId, endpoint:boundaryEndpoint })
    const boundaryReadAt = deadlineSample.sampledEpochMs
    assert.equal(deadlineSample.state.taskId, taskId)
    assert.equal(deadlineSample.state.status, 'done')
    assert(deadlineSample.state.requestStartedAt>=Number(persistedSuccess.at)+5000)

    const boundaryArchive = new DatabaseSync(path.join(process.env.SIMO_HOME, 'simo.db'), { readOnly: true })
    let boundaryStored
    try {
      boundaryStored = boundaryArchive.prepare('SELECT id,step_id,seq,category,tool,text,at FROM task_traces WHERE task_id=? ORDER BY seq').all(taskId)
    } finally { boundaryArchive.close() }
    assert.equal(boundaryStored.length, stored.length, 'the durable trace count must remain stable at the five-second sample')
    assert.deepEqual(boundaryStored.map(trace => trace.id), stored.map(trace => trace.id))

    const boundaryWire=await page.evaluate(()=>window.__p1BoundaryRequest)
    assert.equal(boundaryWire.status,200)
    const boundaryData=boundaryWire.body
    assert.equal(boundaryData.task.id, taskId)
    assert.equal(boundaryData.task.status, 'done')
    const boundarySuccess = boundaryData.traces.filter(trace => trace.category === 'action' && trace.tool === 'read')
    const boundaryDenial = boundaryData.traces.filter(trace => trace.category === 'observe' && trace.tool === 'read' && trace.text.startsWith('403 permission_denied:'))
    assert.equal(boundarySuccess.length, 1, 'the five-second sample must still contain exactly one allowed read')
    assert.equal(boundaryDenial.length, 1, 'the five-second sample must still contain exactly one 403 refusal')
    assert.equal(boundarySuccess[0].id, persistedSuccess.id)
    assert.equal(boundaryDenial[0].id, persistedDenial.id)
    assert.equal(boundarySuccess[0].stepId, persistedSuccess.step_id)
    assert.equal(boundaryDenial[0].stepId, persistedDenial.step_id)

    await page.locator('aside.inspector button[data-tab="tasks"]').click()
    const row = page.locator('button.task-card[data-task-id="' + taskId + '"]')
    await row.waitFor()
    await row.click()
    const dialog = page.getByRole('dialog', { name: '任务详情' }).or(page.locator('[aria-label="任务详情"]')).first()
    await dialog.waitFor()
    await dialog.locator('.task-step[data-step-id="' + successful[0].stepId + '"] .task-step-head').click()
    const visibleTraces = dialog.locator('.task-trace')
    await visibleTraces.filter({ hasText: '403 permission_denied:' }).waitFor()
    assert.equal(await visibleTraces.filter({ hasText: '工具 read 调用成功' }).count(), 1)
    assert.equal(await visibleTraces.filter({ hasText: '403 permission_denied:' }).count(), 1)
    await snapshot('任务详情显示成功读取与403权限边界')
    return { sessionId, taskId, status: detailData.task.status, elapsedMs: sampledAt - confirmedAt,
      successfulRead: successful[0], deniedRead: denied[0], persistedTraceCount: stored.length,
      invocationAt: persistedSuccess.at, boundarySampleAt: boundaryReadAt,
      boundaryOffsetMs: deadlineSample.lagMs, boundaryValidAfterMs: deadlineSample.validAfterMs,
      boundaryRequestStartedAt:deadlineSample.state.requestStartedAt,
      boundaryTraceCount: boundaryStored.length }
  }})
}
