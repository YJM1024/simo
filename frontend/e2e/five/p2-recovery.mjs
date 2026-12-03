import assert from 'node:assert/strict'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'

const seeded=[{id:'qa-native-queued',title:'重启恢复前排队',status:'queued',attempt:2},
  {id:'qa-native-running',title:'重启恢复前进行中',status:'running',attempt:4}]
const archiveName='task-recovery-before.json'
const interrupted=seeded[1]
const priorNotice='qa-running-started-before-recovery'
const legacy=[
  {id:'qa-history-1',name:'原始记录一.md',text:'第一次留下的真实文件一。'},
  {id:'qa-history-2',name:'原始记录二.md',text:'第一次留下的真实文件二。'},
]

function taskNotices(store) {
  const values=store.prepare(`SELECT id,text FROM messages WHERE task_id=? AND category='progress' ORDER BY at,id`).all(interrupted.id)
  return {starts:values.filter(row=>row.text.startsWith('任务开始')).map(row=>row.id),
    ends:values.filter(row=>row.text.startsWith('任务结束')).map(row=>row.id)}
}


function readTasks(store) {
  return store.prepare('SELECT id,title,status,attempt FROM tasks WHERE session_id=? ORDER BY id').all('main').map(row=>({...row}))
}
function events(store,id) {
  return store.prepare(`SELECT type, id, json_extract(payload,'$.status') AS status FROM events
    WHERE type GLOB 'task.*' AND (json_extract(payload,'$.taskId')=? OR json_extract(payload,'$.id')=?) ORDER BY id`).all(id,id)
}

export async function run({page,baseURL,out,check,snapshot}) {
  const restart=process.env.SIMO_TEST_RESTART==='1'
  const dir=process.env.SIMO_HOME
  assert.match(path.basename(dir),/^simo-five-p2-recovery-/,'必须使用隔离数据根')
  const storage=new DatabaseSync(path.join(dir,'simo.db'),{readOnly:restart})
  storage.exec('PRAGMA busy_timeout=3000')
  const sidebar=page.locator('aside.inspector[data-session="main"]')
  const showTasks=async()=>{
    await sidebar.waitFor()
    if(await sidebar.getAttribute('data-tab')!=='tasks') await sidebar.locator('button[data-tab="tasks"]:not([aria-disabled="true"])').click()
  }
  const scopedTask=async id=>{
    const response=await page.request.get(baseURL+'/api/tasks/'+id+'?sessionId=main')
    assert.equal(response.status(),200)
    return (await response.json()).task
  }
  try {
    await check({id:'AC-TASK-006-07',scope:restart?'full':'partial',title:restart?'重启后原排队任务运行、原进行中任务中断及事件计数核对':'在隔离 SQLite 前置两个唯一任务并从真实页面读取',run:async()=>{
      if(!restart) {
        assert.deepEqual(readTasks(storage),[])
        const insert=storage.prepare(`INSERT INTO tasks(id,session_id,title,kind,status,payload,attempt,created_at,updated_at)
          VALUES(?,'main',?,'conv',?,'',?,?,?)`)
        for(const task of seeded) insert.run(task.id,task.title,task.status,task.attempt,Date.now(),Date.now())
        storage.prepare(`INSERT INTO messages(id,session_id,role,text,at,status,category,task_id)
          VALUES(?,'main','agent',?,?,'done','progress',?)`).run(priorNotice,'任务开始：'+interrupted.title,Date.now(),interrupted.id)
        storage.prepare('UPDATE tasks SET report_message_id=? WHERE id=?').run(priorNotice,interrupted.id)
        const relative='main/tasks/'+interrupted.id+'/output'
        const output=path.join(dir,'workspace',relative)
        await mkdir(output,{recursive:true})
        const records=storage.prepare(`INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
          VALUES(?,?,?,'','text/markdown',?,?,'user_delivery','workspace',?)`)
        for(const file of legacy) {
          await writeFile(path.join(output,file.name),file.text,{flag:'wx'})
          records.run(file.id,interrupted.id,file.name,Buffer.byteLength(file.text),Date.now(),relative+'/'+file.name)
        }
        await page.reload()
        await showTasks()
        for(const task of seeded) await sidebar.locator('button.task-card[data-task-id="'+task.id+'"] .task-status[data-status="'+task.status+'"]').waitFor()
        const before={taskRows:readTasks(storage),eventsByTask:Object.fromEntries(seeded.map(task=>[task.id,events(storage,task.id)])),
          notices:taskNotices(storage),artifacts:(await scopedTask(interrupted.id)).artifacts.map(item=>item.id).sort(),
          processId:Number(process.env.SIMO_TEST_SERVER_PID)}
        assert.deepEqual(before.taskRows,seeded)
        await snapshot('真实重启之前的一条排队与一条进行中')
        await writeFile(path.join(out,archiveName),JSON.stringify(before,null,2)+'\n',{flag:'wx'})
        return before
      }
      const start=Date.now()
      const before=JSON.parse(await readFile(path.join(out,'..','p2-recovery',archiveName),'utf8'))
      assert.notEqual(before.processId,Number(process.env.SIMO_TEST_SERVER_PID))
      await showTasks()
      const desired=['running','interrupted']
      for(let i=0;i<seeded.length;i++) {
        const task=seeded[i]
        await sidebar.locator('button.task-card[data-task-id="'+task.id+'"] .task-status[data-status="'+desired[i]+'"]').waitFor({timeout:10000})
      }
      const enteredMs=Date.now()-start
      assert(enteredMs<=10000)
      const persisted=readTasks(storage)
      assert.deepEqual(persisted,seeded.map((task,index)=>({...task,status:desired[index]})))
      for(const task of persisted) {
        const visible=await scopedTask(task.id)
        assert.deepEqual([visible.id,visible.attempt,visible.status],[task.id,task.attempt,task.status])
      }
      const queued=seeded[0].id
      const changes=events(storage,queued).filter(event=>!before.eventsByTask[queued].some(old=>old.id===event.id))
      await snapshot('重启后保持原任务与尝试编号，排队兑现、进行中标记中断')
      const result={before,enteredMs,persisted,queuedNewEvents:changes,processId:Number(process.env.SIMO_TEST_SERVER_PID)}
      if(changes.length>1 || changes.some(event=>event.type!=='task.updated')) {
        const failure=new Error('原排队任务应至多新增一条 task.updated，实际：'+changes.map(event=>event.type).join('、'))
        failure.observed=result
        throw failure
      }
      return result
    }})
    if(restart) {
      let before,after,retryResponse
      await check({id:'AC-TASK-003-04',scope:'full',title:'实际重启不重写上一尝试的开始消息，用户重试恰好产生一条新开始消息',run:async()=>{
        await showTasks()
        before=JSON.parse(await readFile(path.join(out,'..','p2-recovery',archiveName),'utf8'))
        assert.deepEqual(before.notices,{starts:[priorNotice],ends:[]})
        assert.deepEqual(taskNotices(storage),before.notices)
        assert.equal((await scopedTask(interrupted.id)).status,'interrupted')
        const timeline=page.locator('.conversation-scroll .from-agent[data-task-id="'+interrupted.id+'"]')
        await timeline.filter({hasText:'任务开始'}).waitFor()
        await snapshot('真实重启后原任务中断且仅保留第一次的开始消息')
        const accepted=page.waitForResponse(response=>response.request().method()==='POST' &&
          new URL(response.url()).pathname.endsWith('/tasks/'+interrupted.id+'/retry'))
        await sidebar.getByRole('button',{name:'重试任务：'+interrupted.title,exact:true}).click()
        const retry=await accepted
        assert.equal(retry.status(),200)
        retryResponse=(await retry.json()).task
        assert.equal(retryResponse.id,interrupted.id)
        assert.equal(retryResponse.attempt,interrupted.attempt+1)
        await timeline.filter({hasText:'任务开始'}).nth(1).waitFor({timeout:10000})
        after=taskNotices(storage)
        assert.equal(after.starts.length,2)
        assert.equal(after.starts[0],priorNotice)
        assert.notEqual(after.starts[1],priorNotice)
        assert.deepEqual(after.ends,[])
        await snapshot('原任务重试产生单独开始消息且仍未生成结束消息')
        return {original:before.notices,after,attempt:retryResponse.attempt}
      }})
      await check({id:'AC-TASK-006-05',scope:'full',title:'真实重试后两件真实历史文件按原 ID 保留且字节未变',run:async()=>{
        assert(before && after && retryResponse,'前置真实重试必须通过')
        const details=await scopedTask(interrupted.id)
        assert.deepEqual(before.artifacts,legacy.map(item=>item.id).sort())
        assert.deepEqual(details.artifacts.map(item=>item.id).sort(),before.artifacts)
        for(const file of legacy) {
          const response=await page.request.get(baseURL+'/api/artifacts/'+file.id+'/content?source=files')
          assert.equal(response.status(),200)
          assert.equal(await response.text(),file.text)
        }
        await sidebar.locator('button.task-card[data-task-id="'+interrupted.id+'"]').click()
        const detail=page.getByRole('dialog',{name:'任务详情'})
        for(const file of legacy) await detail.getByText(file.name,{exact:true}).waitFor()
        await snapshot('重试后的任务详情仍列出两份历史交付物')
        return {taskId:interrupted.id,attempt:details.attempt,artifactIDs:before.artifacts}
      }})
    }
  } finally { storage.close() }
}
