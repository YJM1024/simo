import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'

// This isolated suite runs the real executor against a loopback model that
// returns token usage. No step cap is configured for this scenario.
export async function run({ page, baseURL, check, snapshot }) {
  const detail = page.getByRole('dialog', { name: '任务详情' }).or(page.locator('[aria-label="任务详情"]')).first()
  const db = new DatabaseSync(path.join(process.env.SIMO_HOME, 'simo.db'), { readOnly: true })
  const scalar = db.prepare('SELECT status,waiting_reason,outcome,attempt,progress,budget_json FROM tasks WHERE id=?')
  const stepRows = db.prepare('SELECT id,status,seq FROM task_steps WHERE task_id=? ORDER BY seq')
  const eventRows = db.prepare("SELECT type,json_extract(payload,'$.status') status FROM events WHERE coalesce(json_extract(payload,'$.taskId'),json_extract(payload,'$.id'))=? ORDER BY id")
  const actionRows = db.prepare("SELECT step_id,tool,text FROM task_traces WHERE task_id=? AND category='action' ORDER BY seq")
  async function request(endpoint) {
    const response = await page.request.get(baseURL + endpoint)
    assert.equal(response.status(), 200, endpoint)
    return response.json()
  }

  await check({ id: 'AC-TASK-006-06', scope: 'full', title: '真实token用量耗尽后持久等待同一步，追加预算恢复原任务与步骤', run: async () => {
    try {
      const allowedFile = path.join(process.env.SIMO_HOME, 'workspace', 'main', 'acceptance', 'allowed.txt')
      fs.mkdirSync(path.dirname(allowedFile), { recursive: true })
      fs.writeFileSync(allowedFile, 'token预算恢复测试使用的本地只读凭证。\n', { mode: 0o600 })
      await page.getByRole('button', { name: '新建会话', exact: true }).first().click()
      const active = page.locator('.session-row.is-active:not([data-session-id="main"])')
      await active.waitFor()
      const sessionId = await active.getAttribute('data-session-id')
      await page.locator('aside.inspector[data-session="' + sessionId + '"]').waitFor()
      const box = page.getByRole('textbox', { name: '消息输入框' })
      await box.fill('请按三步完成真实预算核对：1. 读取凭证 2. 复核金额 3. 汇总结果。')
      await box.press('Enter')
      const plan = page.locator('.msg-plan-card[data-status="pending"][data-complexity="C2"]')
      await plan.waitFor()
      await plan.getByRole('button', { name: '确认执行' }).click()
      const card = page.locator('.msg-task-card').filter({ has: page.getByRole('button', { name: '恢复', exact: true }) })
      await card.waitFor({ timeout: 20000 })
      const taskId = await card.getAttribute('data-task-id')
      assert(taskId)
      await card.getByRole('button', { name: /查看任务/ }).click()
      await detail.waitFor()
      await detail.locator('[data-task-resume="resource"]').waitFor()
      const taskEndpoint = '/api/sessions/' + encodeURIComponent(sessionId) + '/tasks/' + encodeURIComponent(taskId)
      const initial = await request(taskEndpoint)
      const runtime = await request('/api/tasks/' + encodeURIComponent(taskId) + '/runtime')
      const row = scalar.get(taskId)
      assert.equal(initial.task.id, taskId)
      assert.equal(initial.task.sessionId, sessionId)
      assert.equal(initial.task.status, 'running')
      assert.equal(initial.task.waitingReason, 'resource')
      assert.equal(initial.task.outcome, 'budget_exceeded')
      assert.equal(initial.task.attempt, 1)
      assert.equal(initial.task.progress, row.progress)
      assert.equal(row.status, 'running')
      assert.equal(row.waiting_reason, 'resource')
      assert.equal(row.outcome, 'budget_exceeded')
      assert.equal(row.attempt, 1)
      const persistedBudget = JSON.parse(row.budget_json)
      assert.equal(persistedBudget.maxTokens, 10)
      assert.equal(persistedBudget.usedTokens, 13, 'usage must come from the real model usage frame')
      assert.equal(initial.budget.maxTokens, 10)
      assert.equal(initial.budget.usedTokens, 13)
      assert.equal(runtime.runtime.budget.taskTokenBudget, 10)
      assert.equal(runtime.runtime.budget.used, 13)
      assert.equal(runtime.runtime.budget.remaining, 0)
      await detail.locator('.task-budget').filter({ hasText: /13\/10 tokens/ }).waitFor()
      assert.match(await detail.locator('.task-budget').innerText(), /已用 13\/10 tokens/)
      const resumeButton = detail.locator('[data-task-resume="resource"]').getByRole('button', { name: '恢复任务' })
      assert.equal(await resumeButton.count(), 1)
      assert.equal(await resumeButton.isEnabled(), true)
      const stepsAtPause = stepRows.all(taskId)
      assert.equal(stepsAtPause.length, 3)
      const currentStepAtPause = initial.currentStepId
      assert(currentStepAtPause)
      assert.equal(stepsAtPause.filter(step => step.status === 'running').length, 1)
      assert.equal(stepsAtPause.find(step => step.id === currentStepAtPause)?.status, 'running')
      const actionsAtPause = actionRows.all(taskId)
      assert.equal(actionsAtPause.length, 1, 'the authorized read must have one persisted action receipt before budget exhaustion')
      assert.equal(actionsAtPause[0].tool, 'read')
      assert.equal(actionsAtPause[0].step_id, currentStepAtPause)
      assert.match(actionsAtPause[0].text, /工具 read 调用成功/)
      const progressAtPause = initial.task.progress
      await snapshot('token预算真实耗尽并持久等待')

      const resumeResponse = page.waitForResponse(response => response.request().method() === 'POST' &&
        new URL(response.url()).pathname.endsWith('/resume'))
      const beforeResume = await request(taskEndpoint)
      assert.equal(beforeResume.task.progress, progressAtPause)
      assert.equal(beforeResume.currentStepId, currentStepAtPause)
      await resumeButton.click()
      const receipt = await resumeResponse
      assert.equal(new URL(receipt.url()).pathname, taskEndpoint + '/resume')
      assert.equal(receipt.status(), 200)
      const confirmation = await receipt.json()
      assert.equal(confirmation.resumedStepId, currentStepAtPause)
      assert.equal(confirmation.task.id, taskId)
      const resumed = await request(taskEndpoint)
      assert.equal(resumed.task.id, taskId)
      assert.equal(resumed.task.attempt, 1)
      assert.equal(resumed.task.waitingReason ?? '', '')
      assert.notEqual(resumed.task.outcome, 'budget_exceeded')
      assert.equal(resumed.budget.maxTokens, 12010)
      assert.equal(resumed.budget.usedTokens, 0)
      const resumedSteps = stepRows.all(taskId)
      assert.deepEqual(resumedSteps.map(step => step.id), stepsAtPause.map(step => step.id))
      assert.equal(resumed.currentStepId, currentStepAtPause, 'resuming must continue the same normalized task step')
      assert(resumed.task.progress >= progressAtPause)
      // The loopback model starts recovery normally, but sends its next usage frame
      // only after the public read has observed the just-reset budget.
      const release = await fetch(new URL('/acceptance/release-token-recovery', process.env.SIMO_BASE_URL), {
        method: 'POST', signal: AbortSignal.timeout(2000),
      })
      assert.equal(release.status, 204)
      await detail.locator('.task-detail-title-row .task-status[data-status="done"]').waitFor({ timeout: 30000 })
      const final = await request(taskEndpoint)
      assert.equal(final.task.status, 'done')
      assert.equal(final.task.waitingReason ?? '', '')
      assert.notEqual(final.task.outcome, 'budget_exceeded')
      assert.equal(final.task.attempt, 1)
      assert.equal(stepRows.all(taskId).length, 3)
      assert.equal(stepRows.all(taskId).filter(step => step.status === 'done').length, 3)
      assert.deepEqual(actionRows.all(taskId), actionsAtPause, 'the successful read must not be replayed after resume')
      const durableEvents = eventRows.all(taskId)
      assert(durableEvents.some(event => event.status === 'running'))
      assert(durableEvents.some(event => event.status === 'done'))
      await snapshot('追加token预算后同任务完成')
      return { sessionId, taskId, paused: initial.task, runtimeBudget: runtime.runtime.budget,
        stepsAtPause, currentStepAtPause, completedAction: actionsAtPause[0], final: final.task, eventCount: durableEvents.length }
    } finally {
      db.close()
    }
  }})
}
