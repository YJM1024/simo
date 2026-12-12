import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { readdir } from 'node:fs/promises'
import { join } from 'node:path'
import { randomUUID } from 'node:crypto'

export async function run({ page, baseURL, check, snapshot }) {
  await check({
    id: 'AC-FILE-006-02',
    title: '批准无效 PDF 生成后，同一任务失败且没有产物或临时文件',
    scope: 'full',
    run: async () => {
      const suffix = randomUUID().slice(0, 8)
      const title = '文件生成失败验收 ' + suffix
      const filename = '无效模板-' + suffix + '.pdf'

      await page.getByRole('navigation', { name: '页面' }).getByRole('button', { name: '对话' }).click()
      await page.getByRole('button', { name: '新建会话', exact: true }).first().click()
      const sessionRow = page.locator('.session-row.is-active:not([data-session-id="main"])')
      await sessionRow.waitFor()
      const sessionId = await sessionRow.getAttribute('data-session-id')
      assert(sessionId)
      const composer = page.getByRole('textbox', { name: '消息输入框' })
      await composer.fill('建立文件生成验收会话。')
      await page.getByRole('button', { name: '发送', exact: true }).click()
      await page.locator('.conversation-scroll .from-user[data-session-id="' + sessionId + '"]').waitFor()

      // Create the task through the public session task endpoint; its execution and file
      // approval are observed through the normal task and file controls in Chrome.
      const createdResponse = await page.request.post(baseURL + '/api/sessions/' + encodeURIComponent(sessionId) + '/tasks', {
        data: {
          mode: 'react',
          tasks: [{
            key: 'invalid-file-' + suffix,
            title,
            mode: 'react',
            goal: '尝试调用 make_pdf 生成 ' + filename + '，文件生成工具会收到缺少正文的参数以验证失败清理。',
          }],
        },
      })
      assert.equal(createdResponse.status(), 201)
      const created = await createdResponse.json()
      assert.equal(created.tasks?.length, 1)
      const taskId = created.tasks[0].id
      assert(taskId)

      const rightNav = page.getByRole('navigation', { name: '右栏导航' })
      const taskTab = rightNav.getByRole('button', { name: /^任务(?:，|$)/ })
      await taskTab.waitFor()
      await taskTab.click()
      const taskCard = page.locator('aside.inspector button.task-card[data-task-id="' + taskId + '"]')
      await taskCard.waitFor()

      const deliveryTab = rightNav.getByRole('button', { name: '交付物', exact: true })
      await deliveryTab.click()
      const filesTab = page.getByRole('tab', { name: '文件', exact: true })
      await filesTab.click()
      const filePanel = page.getByRole('region', { name: '会话文件', exact: true })
      await filePanel.waitFor()
      const approvalToggle = filePanel.getByRole('button', { name: '文件生成审批' })
      if (await approvalToggle.getAttribute('aria-expanded') !== 'true') await approvalToggle.click()
      const request = filePanel.getByRole('article', { name: '生成 ' + filename, exact: true })
      const requestDeadline = Date.now() + 20000
      while (!await request.isVisible() && Date.now() < requestDeadline) {
        await filePanel.getByRole('button', { name: '刷新审批' }).click()
        await request.waitFor({ timeout: 500 }).catch(() => {})
      }
      await request.waitFor()
      await snapshot('文件生成失败审批待办')
      await request.getByRole('button', { name: '允许本次生成' }).click()

      let detail
      const taskDeadline = Date.now() + 15000
      while (Date.now() < taskDeadline) {
        const response = await page.request.get(baseURL + '/api/sessions/' + encodeURIComponent(sessionId) + '/tasks/' + encodeURIComponent(taskId))
        assert.equal(response.status(), 200)
        detail = await response.json()
        if (detail.task?.status === 'failed') break
        await page.waitForTimeout(100)
      }
      assert.equal(detail?.task?.id, taskId)
      assert.equal(detail?.task?.status, 'failed', 'The same task did not reach failed state')
      assert(detail.task.outcome, 'Failed task has no outcome')
      assert(detail.task.failReason, 'Failed task has no failure reason')
      assert.deepEqual(detail.deliverables, [])

      await taskTab.click()
      await taskCard.click()
      const taskDetails = page.getByRole('dialog', { name: '任务详情', exact: true })
      await taskDetails.waitFor()
      await taskDetails.getByText(title, { exact: true }).waitFor()
      await taskDetails.locator('.task-status[data-status="failed"]').waitFor()
      await taskDetails.locator('.task-detail-note').filter({ hasText: detail.task.failReason }).waitFor()
      const failedStep = taskDetails.locator('.task-step[data-status="failed"]')
      await failedStep.waitFor()
      await failedStep.locator('.task-step-fail').getByText('失败：' + detail.task.failReason, { exact: true }).waitFor()

      const home = process.env.SIMO_HOME
      assert(home, 'Isolated service home is unavailable')
      const database = new DatabaseSync(join(home, 'simo.db'), { readOnly: true })
      let artifactCount
      try {
        artifactCount = Number(database.prepare('SELECT COUNT(*) AS count FROM task_artifacts WHERE task_id=?').get(taskId).count)
      } finally {
        database.close()
      }
      assert.equal(artifactCount, 0, 'Failed task persisted an artifact row')
      let temporaryFiles = []
      try {
        temporaryFiles = await readdir(join(home, 'tmp'))
      } catch (error) {
        if (error.code !== 'ENOENT') throw error
      }
      assert.deepEqual(temporaryFiles, [], 'Generator left temporary files')

      const filesResponse = await page.request.get(baseURL + '/api/sessions/' + encodeURIComponent(sessionId) + '/files')
      assert.equal(filesResponse.status(), 200)
      const files = await filesResponse.json()
      assert.equal(files.total, 0)
      assert.deepEqual(files.files, [])
      const deliverablesResponse = await page.request.get(baseURL + '/api/deliverables')
      assert.equal(deliverablesResponse.status(), 200)
      assert(!(await deliverablesResponse.text()).includes(filename))
      await snapshot('任务失败且没有产物')

      await taskDetails.getByRole('button', { name: '关闭任务详情' }).click()
      const validTitle = '合法文件生成验收 ' + suffix
      const validFilename = '合法文件-' + suffix + '.pdf'
      const validCreatedResponse = await page.request.post(baseURL + '/api/sessions/' + encodeURIComponent(sessionId) + '/tasks', {
        data: {
          mode: 'react',
          tasks: [{ key: 'valid-file-' + suffix, title: validTitle, mode: 'react',
            goal: '新授权后调用 make_pdf 生成 ' + validFilename + '，内容为合法验收文档。' }],
        },
      })
      assert.equal(validCreatedResponse.status(), 201)
      const validTask = (await validCreatedResponse.json()).tasks[0]
      assert(validTask?.id)
      const validCard = page.locator('aside.inspector button.task-card[data-task-id="' + validTask.id + '"]')
      await validCard.waitFor()
      await deliveryTab.click()
      await filesTab.click()
      const validApprovalToggle = filePanel.getByRole('button', { name: '文件生成审批' })
      if (await validApprovalToggle.getAttribute('aria-expanded') !== 'true') await validApprovalToggle.click()
      const validRequest = filePanel.getByRole('article', { name: '生成 ' + validFilename, exact: true })
      const validRequestDeadline = Date.now() + 20000
      while (!await validRequest.isVisible() && Date.now() < validRequestDeadline) {
        await filePanel.getByRole('button', { name: '刷新审批' }).click()
        await validRequest.waitFor({ timeout: 500 }).catch(() => {})
      }
      await validRequest.waitFor()
      await snapshot('合法文件生成审批')
      await validRequest.getByRole('button', { name: '允许本次生成' }).click()

      let validDetail
      const validDeadline = Date.now() + 20000
      while (Date.now() < validDeadline) {
        const response = await page.request.get(baseURL + '/api/sessions/' + encodeURIComponent(sessionId) + '/tasks/' + encodeURIComponent(validTask.id))
        assert.equal(response.status(), 200)
        validDetail = await response.json()
        if (validDetail.task?.status === 'done') break
        await page.waitForTimeout(100)
      }
      assert.equal(validDetail?.task?.id, validTask.id)
      assert.equal(validDetail?.task?.status, 'done')
      assert.equal(validDetail?.task?.outcome, 'success')

      const validFilesResponse = await page.request.get(baseURL + '/api/sessions/' + encodeURIComponent(sessionId) + '/files?kind=artifact')
      assert.equal(validFilesResponse.status(), 200)
      const validFiles = (await validFilesResponse.json()).files
      const validFile = validFiles.find(file => file.name === validFilename)
      assert(validFile?.previewUrl)
      const validContent = await page.request.get(baseURL + validFile.previewUrl)
      assert.equal(validContent.status(), 200)
      const pdfBytes = Buffer.from(await validContent.body())
      assert.equal(pdfBytes.subarray(0, 5).toString(), '%PDF-')
      const validDatabase = new DatabaseSync(join(home, 'simo.db'), { readOnly: true })
      let validArtifactCount
      let namedValidArtifactCount
      try {
        validArtifactCount = Number(validDatabase.prepare('SELECT COUNT(*) AS count FROM task_artifacts WHERE task_id=?').get(validTask.id).count)
        namedValidArtifactCount = Number(validDatabase.prepare('SELECT COUNT(*) AS count FROM task_artifacts WHERE task_id=? AND name=?').get(validTask.id, validFilename).count)
      } finally {
        validDatabase.close()
      }
      assert(validArtifactCount >= 1, 'Successful task did not persist an artifact row')
      assert.equal(namedValidArtifactCount, 1, 'Successful task did not persist exactly one artifact with the requested name')
      await snapshot('授权后合法 PDF 已入库并可读取')
      return {
        setup: 'public session task endpoint', sessionId, taskId, status: detail.task.status,
        outcome: detail.task.outcome, artifactCount, temporaryFiles,
        sessionFiles: files.files, deliverables: detail.deliverables,
        validTaskId: validTask.id, validTaskStatus: validDetail.task.status,
        validTaskOutcome: validDetail.task.outcome, validFilename, validArtifactCount, namedValidArtifactCount,
        validPDFMagic: pdfBytes.subarray(0, 5).toString(),
      }
    },
  })
}
