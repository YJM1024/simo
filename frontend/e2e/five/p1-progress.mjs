import assert from 'node:assert/strict'
import path from 'node:path'
import {DatabaseSync} from 'node:sqlite'
import {propose} from './model-fixture.mjs'

export async function run({page,baseURL,check,snapshot}) {
  let handoff
  await check({id:'AC-CONV-011-02',scope:'full',title:'使用本地确定性上游，在没有第二条用户消息时，原任务进展派生直接子会话且两项工作各自完成',run:async()=>{
    const request='请生成预算核对报告。我授权你在子会话独立跟进此预算差额。仅供本任务的内部核对编号 QA-PARENT-PRIVATE-852。1. 整理记录 2. 比较支出 3. 汇总结论。'
    const {id,plan}=await propose(page,request)
    const owner=await page.request.put(baseURL+'/api/sessions/'+id+'/owner',{data:{agentId:'reviewer'}})
    assert.equal(owner.status(),200)
    assert.equal((await owner.json()).ownerAgentId,'reviewer')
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
    handoff={sourceSession:id,sourceInputId:inputId,parentTask,branch,childTask,relation:evidence,reason}
    await snapshot('下级的凭证核查结果')
    const panel=page.locator('aside.inspector[data-session="'+branch+'"]')
    const branchRelation=panel.locator('[data-followup-id="'+evidence+'"]')
    const deadline=performance.now()+8000
    const remaining=()=>Math.max(1,deadline-performance.now())
    const before=await panel.evaluate(node=>({tab:node.dataset.tab,collapsed:node.dataset.collapsed}),undefined,{timeout:remaining()})
    if (before.tab!=='overview' || before.collapsed==='true') {
      await panel.locator('.insp-rail button[data-tab="overview"]').click({timeout:remaining()})
    }
    await branchRelation.waitFor({timeout:remaining()})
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
      relation:evidence,reason,backlinkTask:parentTask,overviewBefore:before}
  }})
  await check({id:'AC-CONV-011-05',scope:'full',title:'实际子模型请求只包含批准的授权线索，负责人、源消息与任务回执各在正确会话',run:async()=>{
    assert(handoff)
    const {sourceSession,sourceInputId,parentTask,branch,childTask,relation,reason}=handoff
    const read=async url=>{
      const result=await page.request.get(baseURL+url)
      assert.equal(result.status(),200,url)
      return result.json()
    }
    const {followups}=await read('/api/sessions/'+branch+'/followups')
    const link=followups.find(item=>item.id===relation)
    assert.deepEqual([link.sourceSessionId,link.sourceTaskId,link.childSessionId,link.taskId],[sourceSession,parentTask,branch,childTask])
    assert.equal(link.summary,reason)
    const {task}=await read('/api/tasks/'+childTask+'?sessionId='+branch)
    const {ownerAgentId}=await read('/api/sessions/'+branch+'/owner')
    assert.equal(task.sessionId,branch)
    assert.equal(task.executorAgentId.replace(/^agent:/,''),ownerAgentId)
    const modelContext=await page.request.get(new URL('/acceptance/followup-context',process.env.SIMO_BASE_URL).href)
    assert.equal(modelContext.status(),200)
    assert.deepEqual(await modelContext.json(),{scopeInstruction:true,hasApprovedEvidence:true,hasParentOnlyMarker:false,agent:ownerAgentId})
    const denied=await page.request.get(baseURL+'/api/tasks/'+parentTask+'?sessionId='+branch)
    assert.equal(denied.status(),404)
    assert.ok(!(await denied.text()).includes('QA-PARENT-PRIVATE-852'))
    const {messages:source}=await read('/api/sessions/'+sourceSession+'/messages?scope=all')
    const original=source.find(item=>item.id===sourceInputId)
    assert.equal(original.sessionId,sourceSession)
    assert.match(original.text,/QA-PARENT-PRIVATE-852/)
    const {messages:child}=await read('/api/sessions/'+branch+'/messages?scope=all')
    assert.ok(child.every(message=>message.id!==sourceInputId && !message.text.includes('QA-PARENT-PRIVATE-852')))
    const receipts=child.filter(message=>message.taskId===childTask && message.category==='progress' && /任务开始|任务结束/.test(message.text))
    assert.deepEqual(receipts.map(message=>message.text.slice(0,4)).sort(),['任务开始','任务结束'].sort())
    assert.ok(receipts.every(message=>message.sessionId===branch))
    await page.locator('.session-row[data-session-id="'+branch+'"] .session-title').click()
    await page.locator('aside.inspector[data-session="'+branch+'"]').waitFor()
    const result=page.locator('.conversation-scroll .msg[data-message-id="'+task.endMessageId+'"]')
    await result.getByText(/凭证独立核查已完成/).waitFor()
    await snapshot('原生子负责人按授权线索交付，来源关系可查')
    return {ownerAgentId,sourceInputId,sourceSession,parentTask,branch,childTask,receiptIDs:receipts.map(message=>message.id),deniedOutsideScope:denied.status()}
  }})
  await check({id:'AC-CONV-011-03',scope:'partial',title:'同一步执行真实收到两次完全相同的跟进报告，回执一致且只有一份子任务和结果',run:async()=>{
    assert(handoff)
    const {sourceSession,parentTask,branch,childTask,relation}=handoff
    const fixture=new URL('/acceptance/followup-replays',process.env.SIMO_BASE_URL)
    const response=await page.request.get(fixture.href)
    assert.equal(response.status(),200)
    const {followupReceipts,childExecutions}=await response.json()
    assert.deepEqual(followupReceipts.map(item=>item.toolCallId),['one_progress_finding','same_progress_finding'])
    assert.equal(followupReceipts[0].content,followupReceipts[1].content)
    assert.doesNotMatch(followupReceipts[0].content,/^Error:/)
    assert.equal(childExecutions,1)
    const store=new DatabaseSync(path.join(process.env.SIMO_HOME,'simo.db'),{readOnly:true})
    let links, result
    try {
      links=store.prepare('SELECT id,event_key,child_session_id,task_id FROM session_followups WHERE source_task_id=?').all(parentTask)
      assert.equal(links.length,1)
      assert.equal(links[0].id,relation)
      assert.equal(links[0].child_session_id,branch)
      assert.equal(links[0].task_id,childTask)
      const {childCount}=store.prepare('SELECT count(*) AS childCount FROM sessions WHERE parent_id=?').get(sourceSession)
      assert.equal(childCount,1)
      const {taskCount}=store.prepare('SELECT count(*) AS taskCount FROM tasks WHERE session_id=?').get(branch)
      assert.equal(taskCount,1)
      result=store.prepare("SELECT id FROM messages WHERE session_id=? AND task_id=? AND text LIKE '任务结束%'").all(branch,childTask)
      assert.equal(result.length,1)
    } finally { store.close() }
    await page.reload()
    await page.locator('.session-row[data-session-id="'+branch+'"] .session-title').click()
    const visible=page.locator('.conversation-scroll article.msg[data-message-id="'+result[0].id+'"]')
    await visible.waitFor()
    assert.equal(await visible.count(),1)
    await snapshot('同一跟进进度事件重报后只保留原子任务和回执')
    return {relation,sourceSession,parentTask,childSession:branch,childTask,eventKey:links[0].event_key,
      childExecutions,endMessageId:result[0].id,toolCallIds:followupReceipts.map(item=>item.toolCallId)}
  }})
}
