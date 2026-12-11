import assert from 'node:assert/strict'
import {createHash, randomUUID} from 'node:crypto'
import {readFile, readdir, realpath, rename, stat} from 'node:fs/promises'
import {tmpdir} from 'node:os'
import path from 'node:path'
import {DatabaseSync} from 'node:sqlite'
import {propose} from './model-fixture.mjs'

const reportName = '季度报告.md'
const reportText = '# 季度报告\n三项记录已经核对。'
const fileFields = ['id', 'kind', 'name', 'mime', 'size', 'createdAt', 'source', 'previewUrl', 'downloadUrl']
const checksum = bytes => createHash('sha256').update(bytes).digest('hex')

function route(response, url, method = 'GET') {
  const actual = new URL(response.url())
  return response.request().method() === method && actual.pathname + actual.search === url
}

function assertChild(root, file) {
  const relative = path.relative(root, file)
  assert(relative && !relative.startsWith('..' + path.sep) && relative !== '..' && !path.isAbsolute(relative))
  return relative
}

async function isolatedHome() {
  const root = await realpath(tmpdir())
  const home = await realpath(process.env.SIMO_HOME)
  assert.equal(path.dirname(home), root)
  assert.match(path.basename(home), /^simo-five-p4-more-/)
  return home
}

async function finishWrite(page, session, plan) {
  await plan.getByRole('button',{name:'确认执行'}).click()
  assert.equal(await page.locator('.session-row.is-active').getAttribute('data-session-id'),session)
  const card = page.locator('.conversation-scroll .msg-task-card').filter({has:page.getByRole('button',{name:'确认',exact:true})})
  await card.waitFor({timeout:25000})
  const task = await card.getAttribute('data-task-id')
  assert(task)
  await card.getByRole('button',{name:'确认',exact:true}).click()
  const end = page.locator('.conversation-scroll .msg[data-session-id="'+session+'"][data-task-id="'+task+'"]')
    .filter({hasText:'任务结束'}).filter({hasText:reportName})
  await end.waitFor({timeout:25000})
  return task
}

async function downloadFromPage(page, link, contentURL) {
  const notification=page.waitForEvent('download')
  await link.click()
  const download=await notification
  const bytes=await readFile(await download.path())
  // Read the same public URL directly to verify the untouched response headers
  // and match its body to the native Chrome download on each host.
  const response=await page.request.get(new URL(contentURL,page.url()).href)
  assert.equal(response.status(),200)
  assert.deepEqual(await response.body(),bytes)
  return {bytes,headers:response.headers(),name:download.suggestedFilename(),status:response.status()}
}

export async function run({page,context,baseURL,check:record,snapshot}) {
  const check = item=>record({method:'网站正常操作，并对照该页面真实响应',...item})
  const nav = page.getByRole('navigation',{name:'页面'})
  const panel = page.getByRole('region',{name:'会话文件',exact:true})
  const work = page.getByRole('region',{name:'工作台交付物',exact:true})
  const home = await isolatedHome()
  const allIds = new Set()
  const workRoutes = new Set()
  page.on('request', request=>{
    const uri = new URL(request.url())
    if (uri.pathname==='/api/deliverables') workRoutes.add(uri.search)
  })
  await check({id:'AC-FILE-003-04',title:'新工作台显示零张交付物卡片，页面发出的请求也返回零条',scope:'full',run:async()=>{
    const network = page.waitForResponse(res=>route(res,'/api/deliverables?limit=5&offset=0'))
    await nav.getByRole('button',{name:'工作台'}).click()
    const response = await network
    assert.equal(response.status(),200)
    const body = await response.json()
    assert.equal(body.total,0)
    assert.deepEqual(body.deliverables,[])
    await work.getByText('暂无交付物',{exact:true}).waitFor()
    assert.equal(await work.locator('.file-row').count(),0)
    await snapshot('全新工作台空态与去对话入口')
    return {total:body.total,deliverables:body.deliverables,cards:0}
  }})
  await work.getByRole('button',{name:'去对话'}).click()
  const requestText = '请按三步完成季度报告：1. 汇总输入 2. 核对三项记录 3. 写文件 季度报告.md，供我核对下载。'
  const {id:session,plan} = await propose(page,requestText)
  const task = await finishWrite(page,session,plan)
  const filesURL = '/api/sessions/'+encodeURIComponent(session)+'/files'
  const filter = panel.getByRole('combobox',{name:'文件来源'})
  const rows = panel.locator('.file-row')
  const rowFor = id=>panel.locator('.file-row[data-file-id="'+id+'"]')
  const queryFiles = async (kind='')=>{
    const list = page.waitForResponse(res=>route(res,filesURL+(kind?'?kind='+kind:'')))
    if (!await panel.isVisible()) {
      const tab = page.getByRole('tab',{name:'文件',exact:true})
      if (!await tab.isVisible()) await page.getByRole('navigation',{name:'右栏导航'}).getByRole('button',{name:'交付物',exact:true}).click()
      await tab.click()
      assert.equal(kind,'')
    } else if (await filter.inputValue()!==kind) {
      await filter.selectOption(kind)
    } else {
      await panel.getByRole('button',{name:'刷新文件'}).click()
    }
    const response = await list
    assert.equal(response.status(),200)
    const {ok,total,files} = await response.json()
    assert.equal(ok,true)
    assert.equal(files.length,total)
    if (files.length) {
      for (const entry of files) await rowFor(entry.id).waitFor()
    } else await panel.getByText('暂无文件',{exact:true}).waitFor()
    assert.equal(await rows.count(),total)
    return files
  }
  const [artifact] = await queryFiles()
  assert.equal(artifact.name,reportName)
  assert.equal(artifact.source.taskId,task)
  allIds.add(artifact.id.replace(/^file-artifact-/,''))
  const preview = panel.getByRole('region',{name:'文件预览 '+reportName,exact:true})
  const previewButton = ()=>rowFor(artifact.id).getByRole('button',{name:'预览 '+reportName,exact:true})
  const openPreview = async()=>{
    const response = page.waitForResponse(res=>route(res,artifact.previewUrl))
    await previewButton().focus()
    await page.keyboard.press('Enter')
    return response
  }
  await check({id:'AC-FILE-004-01',title:'从会话用键盘预览实际生成的季度报告，核对内联响应及 Markdown 标题',scope:'full',run:async()=>{
    const response = await openPreview()
    assert.equal(response.status(),200)
    const headers = await response.allHeaders()
    assert.match(headers['content-type'],/^text\/(markdown|plain)/)
    assert.match(headers['content-disposition'],/^inline(?:;|$)/)
    assert.equal(await response.text(),reportText)
    await preview.getByRole('heading',{name:'季度报告',exact:true}).waitFor()
    await preview.getByText('三项记录已经核对。',{exact:true}).waitFor()
    assert(!(await preview.innerText()).includes('# 季度报告'))
    await snapshot('键盘打开任务生成的正文与标题')
    return {session,task,id:artifact.id,status:response.status(),type:headers['content-type'],disposition:headers['content-disposition'],body:reportText}
  }})
  await check({id:'AC-FILE-004-02',title:'网页点击下载季度报告，保留 RFC 5987 中文名与真实文件字节',scope:'full',run:async()=>{
    const downloaded = await downloadFromPage(page,rowFor(artifact.id).getByRole('link',{name:'下载 '+reportName,exact:true}),artifact.downloadUrl)
    const disposition = downloaded.headers['content-disposition']
    assert.match(disposition,/^attachment;/)
    const encoded = disposition.match(/filename\*=UTF-8''([^;]+)/i)
    assert(encoded)
    assert.equal(decodeURIComponent(encoded[1]),reportName)
    assert.equal(downloaded.name,reportName)
    assert.equal(downloaded.bytes.toString(),reportText)
    await snapshot('中文报告下载入口及预览正文')
    return {status:downloaded.status,disposition,name:downloaded.name,bytes:downloaded.bytes.length,sha256:checksum(downloaded.bytes)}
  }})
  const workspace = await realpath(path.join(home,'workspace'))
  const artifacts = await realpath(path.join(home,'artifacts'))
  const filePath = await realpath(path.join(home,artifact.source.path))
  const publishedRoot = artifact.source.path.startsWith('artifacts/') ? artifacts : workspace
  const rel = assertChild(publishedRoot,filePath)
  const segments = rel.split(path.sep)
  assert(segments.includes(session) && segments.includes(task) && segments.includes('output'))
  assert((await stat(filePath)).isFile())
  assert.equal(await readFile(filePath,'utf8'),reportText)
  await check({id:'AC-FILE-004-04',title:'移开独立测试会话刚刚生成的文件，网页显示真实 404 与重试，恢复原文件后再次预览',method:'网页与临时文件夹具',scope:'full',run:async()=>{
    if (await preview.isVisible()) await preview.getByRole('button',{name:'关闭预览'}).click()
    const backup = path.join(path.dirname(filePath),'.p4-more-'+randomUUID())
    await rename(filePath,backup)
    let status, message
    try {
      const response = await openPreview()
      status = response.status()
      assert.equal(status,404)
      message = (await response.json()).error.message
      assert.equal(message,'产物不存在')
      await preview.getByRole('alert').filter({hasText:message}).waitFor()
      await preview.getByRole('button',{name:'重试预览'}).waitFor()
      assert(await panel.getByRole('combobox').isVisible())
      await snapshot('磁盘文件临时缺失的真实404及重试按钮')
    } finally {
      await rename(backup,filePath)
    }
    const recovered = page.waitForResponse(res=>route(res,artifact.previewUrl))
    await preview.getByRole('button',{name:'重试预览'}).click()
    assert.equal((await recovered).status(),200)
    await preview.getByRole('heading',{name:'季度报告',exact:true}).waitFor()
    await snapshot('文件恢复后用户重试看到季度报告')
    return {id:artifact.id,status,message,recovered:200,sha256:checksum(await readFile(filePath))}
  }})
  if (publishedRoot===workspace) await check({id:'AC-FILE-005-05',title:'工作区筛选仅列出当前任务的一份旧式公开报告，真实路径与预览内容属于本次会话',method:'网页与只读磁盘核对',scope:'partial',run:async()=>{
    const files = await queryFiles('workspace')
    assert.equal(files.length,1)
    assert.equal(files[0].id,artifact.id)
    assert.equal(files[0].kind,'workspace')
    assert.equal(files[0].source.path,artifact.source.path)
    assert.equal(files[0].previewUrl,artifact.previewUrl)
    if (await preview.isVisible()) await preview.getByRole('button',{name:'关闭预览'}).click()
    assert.equal((await openPreview()).status(),200)
    await preview.getByText('三项记录已经核对。',{exact:true}).waitFor()
    await snapshot('工作区唯一公开产物与实际内容')
    return {relative:rel,workspaceRows:1,notObserved:'异常工作区路径的拒绝响应'}
  }})
  await check({id:'AC-FILE-005-01',title:'正常生成的公开交付物在原生 ArtifactsRoot、数据库、真实预览和下载地址一致',method:'真实 Chrome、只读 SQLite 与原生文件',scope:'full',run:async()=>{
    const database=new DatabaseSync(path.join(home,'simo.db'),{readOnly:true})
    let record
    try {
      record=database.prepare(`SELECT id,task_id,storage_scope,delivery_kind,rel_path,workspace_rel_path,size FROM task_artifacts
        WHERE id=? AND task_id=? AND delivery_kind='user_delivery'`).get(artifact.id.replace(/^file-artifact-/,''),task)
    } finally { database.close() }
    assert(record,'真实前端文件必须对应 SQLite 正式登记产物')
    assert.equal(record.storage_scope,'artifacts')
    assert.equal(record.workspace_rel_path,'')
    assert.equal(publishedRoot,artifacts)
    assert.equal(path.normalize(record.rel_path),assertChild(artifacts,filePath))
    const bytes=await readFile(filePath)
    assert.equal(bytes.toString('utf8'),reportText)
    assert.equal(record.size,bytes.length)
    const actual=await page.request.get(new URL(artifact.downloadUrl,baseURL).href)
    assert.equal(actual.status(),200)
    assert.deepEqual(await actual.body(),bytes)
    await rowFor(artifact.id).waitFor()
    await snapshot('正式产物可从真实文件页预览和下载')
    return {root:artifacts,relative:rel,source:artifact.source.path,record,bytes:bytes.length,sha256:checksum(bytes)}
  }})
  const uploadURL = '/api/uploads?sessionId='+encodeURIComponent(session)
  const note = {name:'note.txt',mimeType:'text/plain',buffer:Buffer.alloc(1024,78)}
  const upload = async files=>{
    const post = page.waitForResponse(res=>route(res,uploadURL,'POST'))
    const picked = page.waitForEvent('filechooser')
    await panel.getByRole('button',{name:'上传文件'}).click()
    await (await picked).setFiles(files)
    return post
  }
  let noteEntry
  await check({id:'AC-FILE-002-01',title:'上传 1024 字节 note.txt，核对服务返回的 ID、实际下载头和相同字节',scope:'full',run:async()=>{
    const list = page.waitForResponse(res=>route(res,filesURL+'?kind=upload'))
    const posted = await upload([note])
    assert.equal(posted.status(),200)
    const {attachments} = await posted.json()
    assert.equal(attachments.length,1)
    assert(attachments[0].id)
    const document = await (await list).json()
    assert.equal(document.total,1)
    noteEntry = document.files[0]
    assert.equal(noteEntry.source.uploadId,attachments[0].id)
    const download = await downloadFromPage(page,rowFor(noteEntry.id).getByRole('link',{name:'下载 note.txt',exact:true}),noteEntry.downloadUrl)
    assert.equal(download.headers['content-length'],'1024')
    assert.deepEqual(download.bytes,note.buffer)
    assert.equal(download.name,note.name)
    await snapshot('真实上传并下载一千零二十四字节')
    return {id:attachments[0].id,status:posted.status(),downloadStatus:download.status,contentLength:download.headers['content-length'],sha256:checksum(download.bytes)}
  }})
  await check({id:'AC-FILE-002-02',title:'用上传返回的 ID 对照正常文件筛选、预览地址和下载入口',scope:'full',run:async()=>{
    const [entry] = await queryFiles('upload')
    assert.equal(entry.id,noteEntry.id)
    assert.equal(entry.kind,'upload')
    const uri = '/api/uploads/'+encodeURIComponent(entry.source.uploadId)
    assert.equal(new URL(entry.previewUrl,baseURL).pathname,uri)
    assert.equal(entry.downloadUrl,uri)
    assert.equal(await rowFor(entry.id).getByRole('link',{name:'下载 note.txt'}).getAttribute('href'),entry.downloadUrl)
    const response = page.waitForResponse(res=>route(res,entry.previewUrl))
    await rowFor(entry.id).getByRole('button',{name:'预览 note.txt'}).click()
    assert.equal((await response).status(),200)
    const inline = panel.getByRole('region',{name:'文件预览 note.txt'})
    await inline.locator('pre code').waitFor()
    assert.equal(await inline.locator('code').innerText(),note.buffer.toString())
    await snapshot('上传ID对应的一份附件及完整正文')
    return {id:entry.id,uploadId:entry.source.uploadId,preview:entry.previewUrl,download:entry.downloadUrl}
  }})
  const large = {name:'过大.txt',mimeType:'text/plain',buffer:Buffer.alloc(20*1024*1024+1,65)}
  const invalidUpload = async (files,code,status,message)=>{
    // Keep the browser's passive capture large enough for the 20-MiB multipart request.
    const capture = await context.newCDPSession(page)
    let response, json
    try {
      await capture.send('Network.enable',{maxTotalBufferSize:96*1024*1024,maxResourceBufferSize:48*1024*1024})
      const matching = new Set()
      capture.on('Network.responseReceived',event=>{
        if (event.response.url===new URL(uploadURL,baseURL).href) matching.add(event.requestId)
      })
      const finished = new Promise(resolve=>capture.on('Network.loadingFinished',event=>{
        if (matching.has(event.requestId)) resolve(event.requestId)
      }))
      response = await upload(files)
      await panel.getByRole('alert').filter({hasText:message}).waitFor()
      const requestId = await finished
      const result = await capture.send('Network.getResponseBody',{requestId})
      json = JSON.parse(result.base64Encoded ? Buffer.from(result.body,'base64').toString() : result.body)
    } finally {
      await capture.detach()
    }
    assert.equal(response.status(),status)
    assert.equal(json.error.code,code)
    assert.equal(json.error.message,message)
    await panel.getByRole('alert').filter({hasText:message}).waitFor()
    return {status,code,message,files:files.map(f=>f.name)}
  }
  await check({id:'AC-FILE-002-03',title:'通过网页上传 20 MiB 加一字节，显示 413 对应错误，刷新后仍只有原附件',scope:'full',run:async()=>{
    const error = await invalidUpload([large],'file_too_large',413,'单文件超过 20 MiB')
    const files = await queryFiles('upload')
    assert.deepEqual(files.map(f=>f.id),[noteEntry.id])
    await snapshot('超限真实响应与原附件')
    return {error,bytes:large.buffer.length,after:files.map(f=>f.name)}
  }})
  await check({id:'AC-FILE-002-04',title:'独立会话拒收无内容和不受支持的附件，核对界面、真实错误和存储目录',method:'网页与只读磁盘核对',scope:'full',run:async()=>{
    const uploadRoot = await realpath(path.join(workspace,'uploads',session))
    assertChild(workspace,uploadRoot)
    const before = (await readdir(uploadRoot)).sort()
    const errors = []
    errors.push(await invalidUpload([{name:'empty.txt',mimeType:'text/plain',buffer:Buffer.alloc(0)}],'empty_file',400,'不能上传空文件'))
    await snapshot('空附件的错误提示')
    errors.push(await invalidUpload([{name:'evil.exe',mimeType:'application/octet-stream',buffer:Buffer.from('harmless text')}],'unsupported_type',415,'不支持该附件类型'))
    const files = await queryFiles('upload')
    assert.deepEqual(files.map(f=>f.id),[noteEntry.id])
    const after = (await readdir(uploadRoot)).sort()
    assert.deepEqual(before,after)
    assert(after.every(name=>!name.endsWith('evil.exe')&&!name.endsWith('empty.txt')))
    await snapshot('不支持的附件未进入文件列表')
    return {errors,before,after}
  }})
  await check({id:'AC-FILE-002-05',title:'一次选择 a.txt 与超限文件，真实批次返回 413，刷新前后对应条数均为零',scope:'full',run:async()=>{
    const before = (await queryFiles('upload')).map(f=>f.name)
    assert.deepEqual(before,[note.name])
    const error = await invalidUpload([{name:'a.txt',mimeType:'text/plain',buffer:Buffer.from('batch')},large],'file_too_large',413,'单文件超过 20 MiB')
    const after = (await queryFiles('upload')).map(f=>f.name)
    assert.deepEqual(after,before)
    await snapshot('整批失败刷新后a文件仍为零条')
    return {before,after,error}
  }})
  const apiTab = await context.newPage()
  const readPublicJSON = async uri=>{
    const response = await apiTab.goto(new URL(uri,baseURL).href)
    assert(response)
    assert.match(response.headers()['content-type'],/application\/json/)
    return {status:response.status(),body:await response.json()}
  }
  try {
    // The real task executor records its own report as an internal artifact.
    // Read its identity from the isolated test database without altering it.
    const archive = new DatabaseSync(path.join(home,'simo.db'),{readOnly:true})
    let internal
    try {
      internal=archive.prepare(`SELECT id,storage_scope,rel_path,workspace_rel_path FROM task_artifacts
        WHERE task_id=? AND delivery_kind='internal' ORDER BY created_at,id LIMIT 1`).get(task)
    } finally {
      archive.close()
    }
    const contentRoute='/api/artifacts/'+encodeURIComponent(internal?.id || 'missing-internal-artifact')+'/content'
    await check({id:'AC-FILE-005-04',title:'真实任务内用报告默认拒读，在文件来源中可读并与磁盘内容一致',method:'浏览器读取实际生成的原生文件',scope:'full',run:async()=>{
      assert(internal,'The actual task must have created an internal report')
      const root=internal.storage_scope==='workspace'?workspace:artifacts
      const location=internal.storage_scope==='workspace'?internal.workspace_rel_path:internal.rel_path
      assert(location)
      const raw=await realpath(path.join(root,location))
      assertChild(root,raw)
      const plain=await readPublicJSON(contentRoute)
      assert.equal(plain.status,404)
      assert.equal(plain.body.error.message,'产物路径非法或不可作为用户交付物')
      await snapshot('内用报告不走默认交付物入口',apiTab)
      const files=await apiTab.goto(new URL(contentRoute+'?source=files',baseURL).href)
      assert.equal(files.status(),200)
      const actual=await files.body()
      assert.deepEqual(actual,await readFile(raw))
      await snapshot('获准文件来源读取实际内用报告',apiTab)
      return {id:internal.id,defaultStatus:plain.status,filesStatus:files.status(),bytes:actual.length,sha256:checksum(actual)}
    }})
    await check({id:'AC-FILE-004-06',title:'未识别的来源仍遵从默认交付物可见范围',method:'浏览器读取实际生成的原生文件',scope:'full',run:async()=>{
      assert(internal?.id,'The actual task must have created an internal report')
      const denied=await readPublicJSON(contentRoute+'?source=other')
      assert.equal(denied.status,404)
      assert.equal(denied.body.error.message,'产物路径非法或不可作为用户交付物')
      await snapshot('未知来源仍拒绝内用报告',apiTab)
      return {id:internal.id,status:denied.status,error:denied.body.error}
    }})
    await check({id:'AC-FILE-001-05',title:'页面下拉只提供三种来源；另在浏览器打开公开列表，查证未支持的 docx 返回 400',method:'页面选项与独立公开HTTP',scope:'full',run:async()=>{
      assert.deepEqual(await filter.locator('option').evaluateAll(nodes=>nodes.map(n=>n.value)),['','artifact','upload','workspace'])
      const {status,body} = await readPublicJSON(filesURL+'?kind=docx')
      assert.equal(status,400)
      assert.equal(body.error.message,'kind 只支持 artifact|upload|workspace')
      await snapshot('浏览器直接访问公开列表的来源参数校验',apiTab)
      return {status,error:body.error,nonUI:'参数校验来自浏览器地址栏，正常界面仅提供合法来源'}
    }})
    await check({id:'AC-FILE-001-06',title:'会话文件已经失效时，真实服务返回 404，页面明确报错且没有假空态',method:'页面显示真实缺失会话响应',scope:'full',run:async()=>{
      const missing='/api/sessions/nope/files'
      const {status,body} = await readPublicJSON(missing)
      assert.equal(status,404)
      assert.equal(body.error.message,'会话不存在')
      await snapshot('公开列表缺失会话响应',apiTab)
      const matching=url=>url.pathname===filesURL
      async function staleSession(route) {
        const backend=await route.fetch({url:new URL(missing,baseURL).href})
        assert.equal(backend.status(),404)
        await route.fulfill({response:backend})
      }
      await page.route(matching,staleSession)
      try {
        await panel.getByRole('button',{name:'刷新文件'}).click()
        await panel.getByRole('alert').filter({hasText:'会话不存在'}).waitFor()
        assert.equal(await rows.count(),0)
        assert.equal(await panel.getByText('暂无文件',{exact:true}).count(),0)
        await snapshot('侧栏显示真实404而非空态')
      } finally { await page.unroute(matching,staleSession) }
      await panel.getByRole('button',{name:'重试',exact:true}).click()
      await rows.first().waitFor()
      return {status,error:body.error}
    }})
    await check({id:'AC-FILE-003-05',title:'公开分页的四个无效参数分别返回约定代码，工作台实际发出的分页参数合法',method:'页面请求与独立公开HTTP',scope:'full',run:async()=>{
      const results = []
      for (const [param,code] of [['limit=0','invalid_limit'],['limit=101','invalid_limit'],['offset=-1','invalid_offset'],['foo=1','invalid_argument']]) {
        const {status,body} = await readPublicJSON('/api/deliverables?'+param)
        assert.equal(status,400)
        assert.equal(body.error.code,code)
        results.push({param,status,code})
      }
      assert(workRoutes.size)
      for (const query of workRoutes) {
        const params = new URLSearchParams(query)
        assert.deepEqual([...params.keys()].sort(),['limit','offset'])
        assert(+params.get('limit')>=1 && +params.get('limit')<=100 && +params.get('offset')>=0)
      }
      await snapshot('公开分页参数验证响应',apiTab)
      return {results,workbenchRequests:[...workRoutes],nonUI:'四个无效参数由地址栏提交'}
    }})
    const secondTask = await check({id:'AC-FILE-001-02',title:'在同一会话写第二个产物，逐行核对两个产物和一个附件的九字段、尺寸与时间',scope:'full',run:async()=>{
      const answer = '请按三步重新核对另一个季度：1. 汇总输入 2. 核对三项记录 3. 写文件 季度报告.md，供我复核下载。'
      const composer = page.locator('.composer')
      await composer.getByRole('textbox',{name:'消息输入框'}).fill(answer)
      await composer.getByRole('button',{name:'发送',exact:true}).click()
      const nextPlan = page.locator('.msg-plan-card[data-status="pending"][data-complexity="C2"]')
      await nextPlan.waitFor()
      const second = await finishWrite(page,session,nextPlan)
      assert.notEqual(second,task)
      const files = await queryFiles('')
      assert.deepEqual(files.map(f=>f.kind).sort(),['artifact','artifact','upload'])
      for (const file of files) {
        for (const field of fileFields) assert(Object.hasOwn(file,field),field+' missing for '+file.id)
        const row = rowFor(file.id)
        assert.equal(await row.locator('strong').first().innerText(),file.name)
        assert.equal(await row.locator('.file-meta span').nth(0).innerText(),file.mime)
        const expectedSize = file.size>=1024?(file.size/1024).toFixed(1)+' KB':file.size+' B'
        assert.equal(await row.locator('.file-meta span').nth(1).innerText(),expectedSize)
        const stamp = row.locator('time')
        assert.equal(await stamp.getAttribute('datetime'),new Date(file.createdAt).toISOString())
        assert.equal(await stamp.innerText(),await stamp.evaluate((_,ts)=>new Date(ts).toLocaleString('zh-CN'),file.createdAt))
        assert.equal(await row.getByRole('link',{name:'下载 '+file.name,exact:true}).getAttribute('href'),file.downloadUrl)
        if (file.kind==='artifact') allIds.add(file.id.replace(/^file-artifact-/,''))
      }
      await snapshot('两个真实生成产物和一个上传附件逐行比对')
      return {ids:files.map(f=>f.id),fields:fileFields,tasks:[task,second]}
    }})
    if (secondTask.result!=='passed') return
    await check({id:'AC-FILE-001-01',title:'从右栏真实点击文件标签，按原顺序核对两项产物和一个附件',scope:'full',run:async()=>{
      await page.getByRole('tab',{name:'任务交付物',exact:true}).click()
      const requested=page.waitForResponse(response=>route(response,filesURL))
      await page.getByRole('tab',{name:'文件',exact:true}).click()
      const response=await requested
      assert.equal(response.status(),200)
      const payload=await response.json()
      assert.equal(payload.ok,true)
      assert.equal(payload.total,3)
      assert.deepEqual(payload.files.map(file=>file.kind).sort(),['artifact','artifact','upload'])
      await rows.nth(2).waitFor()
      assert.deepEqual(await rows.locator('strong').allTextContents(),payload.files.map(file=>file.name))
      await snapshot('右栏实际文件标签的三个原件')
      return {session,ids:payload.files.map(file=>file.id),names:payload.files.map(file=>file.name)}
    }})
    await check({id:'AC-FILE-003-03',title:'逐次生成六个公开产物，工作台翻页后以独立公开 HTTP 核验 3+3 的准确集合',method:'页面翻页与独立公开HTTP',scope:'full',run:async()=>{
      for (let index=3;index<=6;index++) {
        const composer = page.locator('.composer')
        await composer.getByRole('textbox',{name:'消息输入框'}).fill(requestText+' 归档批次 '+index+'。')
        await composer.getByRole('button',{name:'发送',exact:true}).click({timeout:25000})
        const pending = page.locator('.msg-plan-card[data-status="pending"][data-complexity="C2"]')
        await pending.waitFor({timeout:15000})
        assert(await finishWrite(page,session,pending))
      }
      const firstPage = page.waitForResponse(res=>route(res,'/api/deliverables?limit=5&offset=0'))
      await nav.getByRole('button',{name:'工作台'}).click()
      const first = await (await firstPage).json()
      assert.equal(first.total,6)
      assert.equal(first.deliverables.length,5)
      const nextPage = page.waitForResponse(res=>route(res,'/api/deliverables?limit=5&offset=5'))
      await work.getByRole('button',{name:'加载更多交付物'}).click()
      const tail = await (await nextPage).json()
      assert.equal(tail.deliverables.length,1)
      await work.locator('.file-row').nth(5).waitFor()
      const visibleIds = await work.locator('.file-row').evaluateAll(list=>list.map(n=>n.dataset.fileId).sort())
      assert.equal(new Set(visibleIds).size,6)
      for (const id of allIds) assert(visibleIds.includes(id))
      const slices = []
      for (const offset of [0,3]) {
        const {status,body} = await readPublicJSON('/api/deliverables?limit=3&offset='+offset)
        assert.equal(status,200)
        assert.equal(body.total,6)
        assert.equal(body.hasMore,offset===0)
        assert.equal(body.deliverables.length,3)
        slices.push(body.deliverables.map(f=>f.id))
      }
      assert.equal(new Set(slices.flat()).size,6)
      assert.deepEqual(slices.flat().sort(),visibleIds)
      await snapshot('工作台加载更多展示完整六项')
      await snapshot('独立公开接口后三条交付物',apiTab)
      return {visibleIds,slices,uiPageSizes:[5,1],nonUI:'每页三条由独立公开 HTTP 验证'}
    }})
  } finally {
    await apiTab.close()
  }
}
