import assert from 'node:assert/strict'
import {createHash} from 'node:crypto'
import {readFile} from 'node:fs/promises'
import path from 'node:path'
import {setTimeout as wait} from 'node:timers/promises'
import {propose} from './model-fixture.mjs'

export async function run({page,baseURL,check,snapshot,out}) {
  await check({id:'AC-TASK-003-03',scope:'full',title:'任务真实交付文件，结束后 30 秒内开始、结束回执原样且未重复',run:async()=>{
    const {id,plan}=await propose(page,'请按三步完成验收台账：1. 汇总输入 2. 核对三项记录 3. 写文件 验收台账.md，供我核对下载。')
    await plan.getByRole('button',{name:'确认执行'}).click()
    const card=page.locator('.msg-task-card').filter({has:page.getByRole('button',{name:'确认',exact:true})})
    await card.waitFor({timeout:25000})
    const task=await card.getAttribute('data-task-id')
    await snapshot('独立写入操作等待单次审批')
    await card.getByRole('button',{name:'确认',exact:true}).click()
    const messages=page.locator('.conversation-scroll .msg[data-session-id="'+id+'"][data-task-id="'+task+'"]')
    const end=messages.filter({hasText:'任务结束'}).filter({hasText:'验收台账.md'})
    await end.waitFor({timeout:25000})
    assert.equal(await end.count(),1)
    assert.match(await end.innerText(),/结论/)
    assert.match(await end.innerText(),/产物[：:]\s*验收台账\.md/)
    const start=messages.filter({hasText:'任务开始'})
    assert.equal(await start.count(),1)
    const detailResponse=await page.request.get(baseURL+'/api/sessions/'+id+'/tasks/'+task)
    assert.equal(detailResponse.status(),200)
    const taskDetail=await detailResponse.json()
    assert.equal(taskDetail.task.status,'done')
    assert.equal(taskDetail.task.reportMessageId,await start.getAttribute('data-message-id'))
    assert.equal(taskDetail.task.endMessageId,await end.getAttribute('data-message-id'))
    const receiptIds=async()=>{
      const result=await page.request.get(baseURL+'/api/sessions/'+id+'/messages?scope=all')
      assert.equal(result.status(),200)
      return (await result.json()).messages.filter(item=>item.taskId===task).map(item=>item.id)
    }
    const initialReceiptIds=await receiptIds()
    const sampledAt=Date.now()
    const before=await messages.evaluateAll(rows=>rows.map(row=>row.dataset.messageId))
    await snapshot('成功结束的回执列出公开文件名')
    await page.locator('.insp-rail button[data-tab="tasks"]').click()
    await page.locator('button.task-card[data-task-id="'+task+'"]').click()
    const detail=page.getByRole('dialog',{name:'任务详情'})
    const entry=detail.locator('.task-file').filter({hasText:'验收台账.md'})
    await entry.waitFor()
    assert.equal(await detail.locator('.task-file').count(),1)
    await snapshot('任务详情显示同一公开文件')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    await page.locator('.insp-rail button[data-tab="deliverables"]').click()
    const files=page.getByRole('tab',{name:'文件',exact:true})
    await files.click()
    const row=page.locator('aside.inspector .file-row').filter({hasText:'验收台账.md'})
    await row.waitFor()
    const df=page.waitForEvent('download')
    await row.getByRole('link',{name:/下载/}).click()
    const dl=await df
    assert.equal(dl.suggestedFilename(),'验收台账.md')
    const durablePath=path.join(out,dl.suggestedFilename())
    await dl.saveAs(durablePath)
    const bytes=await readFile(durablePath)
    assert.match(bytes.toString('utf8'),/三项记录已经核对/)
    await page.getByRole('button',{name:'刷新会话'}).click()
    await end.waitFor()
    await wait(Math.max(0,sampledAt+30000-Date.now()))
    const laterReceiptIds=await receiptIds()
    assert.deepEqual(laterReceiptIds,initialReceiptIds)
    assert.deepEqual(await messages.evaluateAll(rows=>rows.map(item=>item.dataset.messageId)),before)
    await snapshot('同名台账可下载且终态 30 秒后回执没有重复')
    return {session:id,task,filename:dl.suggestedFilename(),sha256:createHash('sha256').update(bytes).digest('hex'),
      sampledAt,sampledAgainAt:Date.now(),initialReceiptIds,laterReceiptIds}
  }})
}
