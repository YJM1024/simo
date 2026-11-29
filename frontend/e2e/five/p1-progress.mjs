import assert from 'node:assert/strict'
import {propose} from './model-fixture.mjs'

export async function run({page,check,snapshot}) {
  await check({id:'AC-CONV-011-02',scope:'full',title:'使用本地确定性上游，在没有第二条用户消息时，原任务进展派生直接子会话且两项工作各自完成',run:async()=>{
    const request='请生成预算核对报告。我授权你在子会话独立跟进此预算差额。1. 整理记录 2. 比较支出 3. 汇总结论。'
    const {id,plan}=await propose(page,request)
    const localInput=page.locator('.conversation-scroll .from-user[data-session-id="'+id+'"]')
    assert.equal(await localInput.count(),1)
    const inputId=await localInput.getAttribute('data-message-id')
    const relation=page.locator('aside.inspector [data-followup-id]').filter({hasText:'预算差额核验'})
    assert.equal(await relation.count(),0)
    const branches=page.locator('.session-row[data-depth="2"]')
    assert.equal(await branches.count(),0)
    await snapshot('唯一的用户输入及待执行预算任务')
    await plan.getByRole('button',{name:'确认执行'}).click()
    await relation.first().waitFor({timeout:25000})
    const finished=page.locator('.conversation-scroll .msg[data-session-id="'+id+'"][data-task-id]').filter({hasText:'原任务继续并已核对其余记录'})
    await finished.first().waitFor()
    const parentTask=await finished.first().getAttribute('data-task-id')
    assert.equal(await localInput.count(),1)
    assert.equal(await localInput.getAttribute('data-message-id'),inputId)
    const evidence=await relation.first().getAttribute('data-followup-id')
    const reason='执行当前预算核对时发现一处差额，需要独立核验凭证。'
    assert(evidence)
    assert((await relation.first().innerText()).includes(reason))
    assert.equal(await relation.first().getByRole('button',{name:'来源任务'}).count(),1)
    assert.equal(await relation.first().getByRole('button',{name:'来源消息'}).count(),0)
    await snapshot('原工作继续并产生独立跟进关系')
    await relation.first().getByRole('button',{name:'跟进任务'}).click()
    const detail=page.getByRole('dialog',{name:'任务详情'})
    await detail.locator('.task-detail-title').waitFor()
    const branch=await page.locator('.session-row.is-active[data-depth="2"]').getAttribute('data-session-id')
    const childTask=await detail.getAttribute('data-task-id')
    assert(branch!==id && parentTask!==childTask)
    assert.deepEqual(await branches.evaluateAll(nodes=>nodes.map(n=>n.dataset.sessionId)),[branch])
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    await page.locator('.conversation-scroll .msg[data-session-id="'+branch+'"][data-task-id="'+childTask+'"]').filter({hasText:'凭证独立核查已完成'}).first().waitFor()
    await snapshot('下级的凭证核查结果')
    const branchRelation=page.locator('aside.inspector [data-followup-id="'+evidence+'"]')
    if (!await branchRelation.isVisible()) {
      await page.locator('aside.inspector .insp-rail button[data-tab="overview"]').click()
    }
    await branchRelation.waitFor()
    assert((await branchRelation.innerText()).includes(reason))
    assert.equal(await branchRelation.getByRole('button',{name:'来源消息'}).count(),0)
    await snapshot('下级同一线索的来源任务入口')
    await branchRelation.getByRole('button',{name:'来源任务',exact:true}).click()
    await page.locator('.session-row.is-active[data-session-id="'+id+'"]').waitFor()
    await detail.locator('.task-detail-title').waitFor()
    assert.equal(await detail.getAttribute('data-task-id'),parentTask)
    await snapshot('下级所指来源为同一项原任务')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    await finished.first().waitFor()
    assert.equal(await localInput.count(),1)
    return {sourceSession:id,sourceInputId:inputId,sourceUserMessages:1,parentTask,branch,childTask,
      relation:evidence,reason,backlinkTask:parentTask}
  }})
}
