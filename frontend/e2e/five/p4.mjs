import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { createHash, randomUUID } from 'node:crypto'

function formatFixture(name, mimeType, data) {
  return { name, mimeType, buffer: Buffer.isBuffer(data) ? data : Buffer.from(data) }
}

export async function run({ page, context, baseURL, check, snapshot }) {
  const suffix = randomUUID().slice(0, 8)
  const data = {
    note: formatFixture('季度核对-' + suffix + '.txt', 'text/plain', Buffer.from('校验内容 ' + suffix + '\n'.padEnd(1024)).subarray(0, 1024)),
    markdown: formatFixture('记录.md', 'text/markdown', '# 核对结论\n\n**已记录**'),
    code: formatFixture('计算.ts', 'text/plain', 'const budget = 120000;'),
    image: formatFixture('凭证.png', 'image/png', Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jZQAAAABJRU5ErkJggg==', 'base64')),
    pdf: formatFixture('报告.pdf', 'application/pdf', '%PDF-1.4\n1 0 obj <</Type/Catalog/Pages 2 0 R>> endobj\n2 0 obj <</Type/Pages/Count 1/Kids[3 0 R]>> endobj\n3 0 obj <</Type/Page/Parent 2 0 R/MediaBox[0 0 90 90]>> endobj\ntrailer <</Root 1 0 R>>\n%%EOF'),
  }
  const panel = page.getByRole('region', {name:'会话文件', exact:true})
  const upload = panel.locator('input[type=file]')
  const row = name => panel.locator('li.file-row').filter({has:page.getByText(name,{exact:true}).first()})
  const button = name => page.getByRole('button', {name,exact:true})
  async function addBatch(files) {
    const chooser = page.waitForEvent('filechooser')
    await panel.getByRole('button', {name:'上传文件'}).click()
    await (await chooser).setFiles(files)
  }
  async function selectFiles() {
    if (!await panel.isVisible()) {
      const fileTab=page.getByRole('tab',{name:'文件',exact:true})
      if (!await fileTab.isVisible()) await page.getByRole('navigation',{name:'右栏导航'}).getByRole('button',{name:'交付物',exact:true}).click()
      await fileTab.click()
    }
    await panel.waitFor()
  }
  async function send(text) {
    const sessionId = await page.locator('.session-row.is-active').getAttribute('data-session-id')
    assert(sessionId && sessionId !== 'main', '文件测试消息需要发送到已选中的子会话')
    const messages = page.locator('.conversation-scroll .from-user[data-session-id="'+sessionId+'"]').filter({hasText:text})
    const before = await messages.count()
    const composer = page.locator('.composer')
    await composer.getByRole('textbox',{name:'消息输入框'}).fill(text)
    await composer.getByRole('button',{name:'发送',exact:true}).click({timeout:45000})
    await messages.nth(before).waitFor({timeout:15000})
  }
  await check({id:'AC-FILE-001-03',title:'新建会话的文件页空态',scope:'full',run:async()=>{
    await button('新建会话').first().click()
    await page.locator('.session-row.is-active:not([data-session-id="main"])').waitFor()
    await send('这是文件归档会话 ' + suffix)
    const sessionId=await page.locator('.session-row.is-active').getAttribute('data-session-id')
    const filesPath='/api/sessions/'+encodeURIComponent(sessionId)+'/files'
    const responsePromise=page.waitForResponse(response=>{
      const url=new URL(response.url())
      return response.request().method()==='GET' && url.pathname===filesPath && !url.search
    })
    if (await panel.isVisible()) await panel.getByRole('button',{name:'刷新文件'}).click()
    else await selectFiles()
    const response=await responsePromise
    assert.equal(response.status(),200)
    const payload=await response.json()
    assert.equal(payload.ok,true)
    assert.equal(payload.total,0)
    assert.deepEqual(payload.files,[])
    await panel.getByText('暂无文件',{exact:true}).waitFor()
    const visibleRows=await panel.locator('li.file-row').count()
    assert.equal(visibleRows,0)
    await snapshot('会话文件初始空态')
    return {sessionId,total:payload.total,files:payload.files,visibleRows}
  }})
  await check({id:'AC-FILE-002-01',title:'从网页批量上传，下载 1024 字节附件并逐字节比对',scope:'full',run:async()=>{
    await addBatch(Object.values(data))
    const name=data.note.name
    const url = panel.getByRole('link',{name:'下载 '+name,exact:true})
    await url.waitFor()
    const finished=page.waitForEvent('download')
    await url.click()
    const download=await finished
    assert.equal(download.suggestedFilename(),name)
    assert.deepEqual(await readFile(await download.path()),data.note.buffer)
    await snapshot('五个文件上传成功')
    return {filename:name, bytes: data.note.buffer.length}
  }})
  await check({id:'AC-FILE-002-02',title:'上传附件出现在本会话并可预览和下载',scope:'full',run:async()=>{
    const filter = panel.getByRole('combobox', {name:'文件来源'})
    assert.equal(await filter.inputValue(),'upload')
    await panel.getByRole('button',{name:'预览 '+data.note.name,exact:true}).click()
    await panel.getByRole('region',{name:'文件预览 '+data.note.name}).getByText('校验内容 '+suffix,{exact:true}).waitFor()
    assert.match(await panel.getByRole('link',{name:'下载 '+data.note.name,exact:true}).getAttribute('href'),/^\/api\/uploads\//)
  }})
  await check({id:'AC-FILE-001-04',title:'单次文件读取返回 500，错误期间没有旧行，点击重试仅发出一次新请求',scope:'full',run:async()=>{
    const sessionId=await page.locator('.session-row.is-active').getAttribute('data-session-id')
    const endpoint='/api/sessions/'+encodeURIComponent(sessionId)+'/files'
    const matches=url=>url.pathname===endpoint
    let requests=0
    async function firstFailure(route) {
      requests++
      if (requests!==1) return route.continue()
      return route.fulfill({status:500,json:{ok:false,error:{message:'真实文件重试验收的受控错误'}}})
    }
    await page.route(matches,firstFailure)
    try {
      const failed=page.waitForResponse(response=>matches(new URL(response.url())))
      await panel.getByRole('button',{name:'刷新文件'}).click()
      assert.equal((await failed).status(),500)
      await panel.getByRole('alert').filter({hasText:'真实文件重试验收的受控错误'}).waitFor()
      assert.equal(await panel.locator('li.file-row').count(),0)
      assert.equal(requests,1)
      await snapshot('文件列表一次500且清除旧文件行')
      const network=page.waitForResponse(response=>matches(new URL(response.url())))
      await panel.getByRole('button',{name:'重试',exact:true}).click()
      assert.equal((await network).status(),200)
      await panel.locator('li.file-row').nth(4).waitFor()
      assert.equal(requests,2)
      assert.equal(await panel.getByRole('alert').count(),0)
      await snapshot('仅一次重试恢复真文件')
      return {failedStatus:500,retryStatus:200,requests}
    } finally { await page.unroute(matches,firstFailure) }
  }})
  await check({id:'AC-FILE-001-01',title:'文件标签可按会话聚合已上传的五个文件',run:async()=>{
    await panel.getByRole('combobox').selectOption('')
    await panel.locator('.file-row').first().waitFor()
    const names=await panel.locator('.file-row > strong').allTextContents()
    for(const file of Object.values(data)) assert(names.includes(file.name))
    return names
  }})
  await check({id:'AC-FILE-001-02',title:'每行显示真实文件名、类型、大小和时间',scope:'full',run:async()=>{
    const note=row(data.note.name)
    assert.match(await note.innerText(), /1\.0 KB/)
    assert.match(await note.innerText(), /text\/plain/)
    assert(!Number.isNaN(Date.parse(await note.locator('time').getAttribute('datetime'))))
    await snapshot('会话文件字段')
  }})
  await check({id:'AC-FILE-001-05',title:'用户能选择约定的三个来源',run:async()=>{
    assert.deepEqual(await panel.locator('option').evaluateAll(options=>options.map(o=>o.value)),['','artifact','upload','workspace'])
  }})
  await check({id:'AC-FILE-005-05',title:'工作区来源与本次上传文件隔离',run:async()=>{
    await panel.getByRole('combobox').selectOption('workspace')
    await panel.getByText('暂无文件',{exact:true}).waitFor()
    assert.equal(await panel.locator('.file-row').count(),0)
    await panel.getByRole('combobox').selectOption('upload')
    await panel.locator('.file-row').first().waitFor()
  }})
  await check({id:'AC-FILE-004-03',title:'抽屉内预览 Markdown、代码与图片，PDF 打开新标签',scope:'full',run:async()=>{
    for(const file of [data.markdown,data.code,data.image]){
      await panel.getByRole('button',{name:'预览 '+file.name,exact:true}).click()
      const preview=panel.getByRole('region',{name:'文件预览 '+file.name,exact:true})
      await preview.getByRole('link',{name:'下载原文件'}).waitFor()
      if(file===data.markdown) await preview.getByRole('heading',{name:'核对结论',exact:true}).waitFor()
      if(file===data.code) {
        await preview.locator('pre code').waitFor()
        assert.match(await preview.locator('pre code').innerText(), /120000/)
        assert.match(await preview.locator('pre code').evaluate(node=>getComputedStyle(node).fontFamily), /monospace/)
      }
      if(file===data.image) {
        const img=preview.locator('img')
        await img.waitFor()
        await img.evaluate(async node=>{await node.decode(); if(node.naturalWidth<1) throw new Error('图片没有宽度')})
      }
      await snapshot('预览-'+file.name)
    }
    const link=panel.getByRole('link',{name:'预览 '+data.pdf.name})
    const href=await link.getAttribute('href')
    const opened=context.waitForEvent('page')
    await link.click()
    const pdf=await opened
    try {
      await pdf.waitForURL(url=>url.pathname+url.search===href,{waitUntil:'commit'})
      assert.equal(await panel.locator('iframe,embed,object').count(),0)
      await snapshot('PDF新标签',pdf)
    } finally {await pdf.close()}
  }})
  await check({id:'AC-FILE-004-02',title:'下载链接保存原中文文件名和实际字节',run:async()=>{
    const result=page.waitForEvent('download')
    await panel.getByRole('link',{name:'下载 '+data.markdown.name,exact:true}).click()
    const download=await result
    assert.equal(download.suggestedFilename(),data.markdown.name)
    assert.deepEqual(await readFile(await download.path()),data.markdown.buffer)
    return {name:download.suggestedFilename(),bytes:data.markdown.buffer.length}
  }})
  await check({id:'AC-FILE-002-04',title:'空文件和不支持类型均有可见错误，文件数不变',run:async()=>{
    for(const file of [formatFixture('empty.txt','text/plain',''),formatFixture('sample.exe','application/octet-stream','sample')]){
      await upload.setInputFiles(file)
      await panel.getByRole('alert').waitFor()
      assert.equal(await panel.locator('.file-row').count(),5)
      assert.equal(await row(file.name).count(),0)
    }
    await snapshot('上传格式拒绝')
  }})
  const large=formatFixture('超限.txt','text/plain',Buffer.alloc(20*1024*1024+1,65))
  await check({id:'AC-FILE-002-03',title:'超限文件显示大小限制且没有增加文件记录',run:async()=>{
    await addBatch([large])
    await panel.getByText('单文件超过 20 MiB',{exact:true}).waitFor()
    assert.equal(await row(large.name).count(),0)
    await snapshot('超限附件拒绝')
  }})
  await check({id:'AC-FILE-002-05',title:'包含超限文件的批次失败，刷新后普通附件也未入列表',run:async()=>{
    await addBatch([formatFixture('本批回滚.txt','text/plain','batch'),large])
    await panel.getByText('单文件超过 20 MiB',{exact:true}).waitFor()
    await panel.getByRole('button',{name:'刷新文件'}).click()
    await panel.locator('.file-row').first().waitFor()
    assert.equal(await panel.locator('.file-row').count(),5)
    assert.equal(await row('本批回滚.txt').count(),0)
    await snapshot('失败批次刷新核对')
  }})
  await check({id:'AC-FILE-003-04',title:'从工作台查看实际用户交付物状态',run:async()=>{
    await page.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'工作台'}).click()
    const work = page.getByRole('region',{name:'工作台交付物'})
    await work.getByText('暂无交付物',{exact:true}).or(work.locator('.file-row').first()).waitFor()
    const rows=await work.locator('.file-row').count()
    if(rows===0) assert(await work.getByRole('button',{name:'去对话'}).isVisible())
    else assert.equal(await work.getByText('暂无交付物',{exact:true}).count(),0)
    await snapshot('工作台交付物')
    return {rows}
  }})
  await page.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'对话'}).click()
  const previous=await page.locator('.session-row.is-active').getAttribute('data-session-id')
  await button('新建会话').first().click()
  await page.locator('.session-row.is-active:not([data-session-id="'+previous+'"])').waitFor()
  await send('季度交付登记 '+suffix)
  await selectFiles()
  await addBatch([data.note])
  await panel.getByRole('link',{name:'下载 '+data.note.name,exact:true}).waitFor()
  const model = process.env.SIMO_TEST_MODEL || ''
  const specs = [
    { tool:'make-pdf', name:'m12-test.pdf', kind:'PDF', header:Buffer.from('%PDF-') },
    { tool:'make-xlsx', name:'m12-test.xlsx', kind:'Excel 工作簿', header:Buffer.from([0x50,0x4b,0x03,0x04]) },
    { tool:'make-image', name:'m12-test.png', kind:'PNG 图片', header:Buffer.from([0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a]) },
  ]
  const requests = new Map()
  let visibleWithin
  let secondPageIDs
  let twoArtifactsAndOneUpload
  async function generate(spec, index=1) {
    const requested=spec.name.replace('m12-test',model==='mock'?'m12-test':'五域-'+suffix)
    const name=index===1?requested:requested.replace(/(\.[^.]+)$/, '-'+index+'$1')
    const text=(model==='mock'?('mock:'+spec.tool+' '):'')+'请使用文件生成工具生成一个'+spec.kind+'，文件名为 '+requested+'，内容为季度记录。'
    await send(text)
    await selectFiles()
    const reviewButton=panel.getByRole('button',{name:'文件生成审批'})
    if(await reviewButton.getAttribute('aria-expanded')!=='true') await reviewButton.click()
    const request=panel.getByRole('article',{name:'生成 '+requested,exact:true})
    // 工具调用与接收用户消息异步；通过页面刷新审批观察真实待办。
    const until=Date.now()+(model==='real'?90000:12000)
    while(!await request.isVisible() && Date.now()<until){
      const refresh=panel.getByRole('button',{name:'刷新审批'})
      await refresh.click()
      await request.waitFor({timeout:600}).catch(()=>{})
    }
    await request.waitFor({timeout:1000})
    if(index===1) await snapshot('生成审批-'+spec.kind)
    const decision=page.waitForResponse(response=>response.request().method()==='POST' &&
      new URL(response.url()).pathname.startsWith('/api/approvals/'),{timeout:40000})
    const [response]=await Promise.all([decision,request.getByRole('button',{name:'允许本次生成'}).click()])
    const readyAt=Date.now()
    assert.equal(response.status(),200)
    if (!visibleWithin) {
      const result=JSON.parse((await response.json()).result)
      assert.equal(result.artifact.name,name)
      const list=page.waitForResponse(reply=>reply.request().method()==='GET' && new URL(reply.url()).pathname==='/api/deliverables')
      await page.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'工作台'}).click()
      const listed=await list
      assert.equal(listed.status(),200)
      const expected=(await listed.json()).deliverables.find(item=>item.id===result.artifact.id)
      assert(expected?.previewUrl)
      const visible=page.getByRole('region',{name:'工作台交付物'}).locator('.file-row[data-file-id="'+result.artifact.id+'"]')
      await visible.waitFor()
      const elapsedMs=Date.now()-readyAt
      const preview=await page.request.get(baseURL+expected.previewUrl)
      assert.equal(preview.status(),200)
      assert((await preview.body()).subarray(0,spec.header.length).equals(spec.header))
      visibleWithin={name,elapsedMs,id:result.artifact.id,previewStatus:preview.status()}
      await snapshot('审批完成后的工作台真实产物及预览入口')
      await page.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'对话'}).click()
      await selectFiles()
    }
    const download=panel.getByRole('link',{name:'下载 '+name,exact:true})
    await download.waitFor({timeout:45000})
    const completed=page.waitForEvent('download')
    await download.click()
    const saved=await completed
    assert.equal(saved.suggestedFilename(),name)
    const bytes=await readFile(await saved.path())
    assert(bytes.subarray(0,spec.header.length).equals(spec.header))
    const fileRow=download.locator('xpath=ancestor::li')
    const id=await fileRow.getAttribute('data-file-id')
    const when=await fileRow.locator('time').getAttribute('datetime')
    const size=await fileRow.locator('.file-meta span').nth(1).innerText()
    const sha256=createHash('sha256').update(bytes).digest('hex')
    requests.set(name,{id,when,size,bytes:bytes.length,sha256})
    await snapshot('真实产出-'+name)
    return {name,id,when,size,bytes:bytes.length}
  }
  const first=await check({id:'AC-FILE-006-01',title:'经网页生成审批后下载 PDF、工作簿和图片并核验文件头',scope:'full',run:async()=>{
    const generated=[]
    for(const spec of specs) {
      generated.push(await generate(spec))
      if(generated.length===2){
        const network=page.waitForResponse(r=>r.request().method()==='GET' && /\/api\/sessions\/[^/]+\/files$/.test(new URL(r.url()).pathname) && new URL(r.url()).search==='')
        await panel.getByRole('button',{name:'刷新文件'}).click()
        const response=await network
        const payload=await response.json()
        await panel.locator('li.file-row').nth(2).waitFor()
        twoArtifactsAndOneUpload={total:payload.total,ok:payload.ok,apiNames:payload.files.map(f=>f.name),kinds:payload.files.map(f=>f.kind).sort(),pageNames:await panel.locator('li.file-row > strong').allTextContents(),screenshot:await snapshot('两个产物和一个上传附件')}
      }
    }
    return {model: model || '未指定',generated}
  }})
  if(first.result!=='passed')return
  await check({id:'AC-FILE-001-01',title:'同一会话列出两个生成产物和一个上传附件，页面同名逐条核对',scope:'full',run:async()=>{
    assert.equal(twoArtifactsAndOneUpload.ok,true)
    assert.equal(twoArtifactsAndOneUpload.total,3)
    assert.deepEqual(twoArtifactsAndOneUpload.kinds,['artifact','artifact','upload'])
    assert.deepEqual(twoArtifactsAndOneUpload.apiNames,twoArtifactsAndOneUpload.pageNames)
    return twoArtifactsAndOneUpload
  }})
  await check({id:'AC-FILE-006-03',title:'生成返回后五秒内工作台呈现同一文件',scope:'full',run:async()=>{
    assert(visibleWithin && visibleWithin.elapsedMs<=5000, JSON.stringify(visibleWithin))
    const preview=await page.request.get(baseURL+'/api/artifacts/'+encodeURIComponent(visibleWithin.id)+'/content')
    assert.equal(preview.status(),200)
    await snapshot('生成时间与预览均核对后的文件入口')
    return visibleWithin
  }})
  await check({id:'AC-FILE-006-04',title:'重复生成同名文件三次后初始文件不变',scope:'full',run:async()=>{
    const spec=specs[0]
    const initial=[...requests.entries()][0]
    const second=await generate(spec,2)
    const third=await generate(spec,3)
    const original=panel.getByRole('link',{name:'下载 '+initial[0],exact:true}).locator('xpath=ancestor::li')
    assert.equal(await original.getAttribute('data-file-id'),initial[1].id)
    assert.equal(await original.locator('time').getAttribute('datetime'),initial[1].when)
    assert.equal(await original.locator('.file-meta span').nth(1).innerText(),initial[1].size)
    assert.equal(new Set([initial[1].id,second.id,third.id]).size,3)
    return {original:initial,second,third}
  }})
  await check({id:'AC-FILE-003-01',title:'工作台每页显示五条交付物，加载下一页后显示更多',scope:'full',run:async()=>{
    await generate(specs[1],2)
    await page.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'工作台'}).click()
    const work=page.getByRole('region',{name:'工作台交付物'})
    const more=work.getByRole('button',{name:'加载更多交付物'})
    await more.waitFor()
    assert.equal(await work.locator('.file-row').count(),5)
    await snapshot('工作台前五个交付物')
    await more.click()
    await work.locator('.file-row').nth(5).waitFor()
    const ids=await work.locator('.file-row').evaluateAll(rows=>rows.map(row=>row.dataset.fileId))
    secondPageIDs=ids
    assert.equal(new Set(ids).size,ids.length)
    assert(ids.length>=6)
    await snapshot('翻页后的交付物')
    return {ids}
  }})
  await check({id:'AC-FILE-003-03',title:'两页用户交付物保持不同身份',run:async()=>{
    assert(secondPageIDs && secondPageIDs.length>=6)
    assert.equal(new Set(secondPageIDs).size,secondPageIDs.length)
    return {firstPage:secondPageIDs.slice(0,5),secondPage:secondPageIDs.slice(5)}
  }})
  await check({id:'AC-FILE-003-02',title:'产物卡片显示四项元数据，预览与下载入口可点击',scope:'full',run:async()=>{
    const work=page.getByRole('region',{name:'工作台交付物'})
    const card=work.locator('.file-row').first()
    const name=await card.locator('strong').first().innerText()
    const meta=await card.locator('.file-meta span').allTextContents()
    assert.equal(meta.length,2)
    assert(meta.every(Boolean))
    assert(!Number.isNaN(Date.parse(await card.locator('time').getAttribute('datetime'))))
    for(const action of ['预览 ','下载 ']){
      const box=await card.getByLabel(action+name,{exact:true}).boundingBox()
      assert(box && box.width>=32 && box.height>=32)
    }
    const [imageName,image]=[...requests.entries()].find(([filename])=>filename.endsWith('.png'))
    const imageRow=work.locator('.file-row[data-file-id="'+image.id.replace(/^file-artifact-/,'')+'"]')
    await imageRow.getByRole('button',{name:'预览 '+imageName,exact:true}).click()
    const imagePreview=imageRow.getByRole('img',{name:imageName})
    await imagePreview.waitFor()
    const width=await imagePreview.evaluate(async node=>{await node.decode();return node.naturalWidth})
    assert(width>0)
    await imagePreview.scrollIntoViewIfNeeded()
    await snapshot('工作台预览真实生成的图片')
    const saving=page.waitForEvent('download')
    await imageRow.getByRole('link',{name:'下载 '+imageName,exact:true}).click()
    const saved=await saving
    assert.equal(saved.suggestedFilename(),imageName)
    const downloaded=await readFile(await saved.path())
    const sha256=createHash('sha256').update(downloaded).digest('hex')
    assert.equal(sha256,image.sha256)
    return {name,meta,workbenchImage:imageName,displayWidth:width,downloadedBytes:downloaded.length,sha256}
  }})

  if(model==='mock')await check({id:'AC-FILE-006-02',title:'审批一个无效表格模板后可见生成错误，刷新未留下该文件',run:async()=>{
    await page.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'对话'}).click()
    await send('mock:tool=make_xlsx sheets=invalid filename=无效模板.xlsx')
    await selectFiles()
    const approvals=panel.getByRole('button',{name:'文件生成审批'})
    if(await approvals.getAttribute('aria-expanded')!=='true') await approvals.click()
    const request=panel.getByRole('article',{name:'生成 无效模板.xlsx'})
    for(let attempt=0;attempt<15 && !await request.isVisible();attempt++){
      await panel.getByRole('button',{name:'刷新审批'}).click()
      await request.waitFor({timeout:500}).catch(()=>{})
    }
    await request.getByRole('button',{name:'允许本次生成'}).click()
    const error=panel.getByRole('status').filter({hasText:/Error:|生成失败/})
    await error.waitFor()
    const msg=await error.innerText()
    await panel.getByRole('button',{name:'刷新文件'}).click()
    await panel.locator('li.file-row').first().waitFor()
    assert.equal(await panel.getByRole('link',{name:'下载 无效模板.xlsx'}).count(),0)
    await snapshot('生成失败无输出')
    return {msg,filename:'无效模板.xlsx'}
  }})

  await check({id:'P4-A3-A4',title:'375px 页面可用键盘进入文件抽屉、预览、下载实际字节并返回会话',scope:'full',run:async()=>{
    await page.setViewportSize({width:375,height:812})
    try {
      const tabTo=async target=>{
        for(let index=0;index<160;index++) {
          if(await target.evaluate(element=>element===document.activeElement)) {
            assert.equal(await target.evaluate(element=>element.matches(':focus-visible')),true,'keyboard focus must be visible')
            return
          }
          await page.keyboard.press('Tab')
        }
        throw new Error('Tab navigation did not reach '+(await target.getAttribute('aria-label')||await target.innerText()))
      }
      const conversation=page.getByRole('navigation',{name:'页面'}).getByRole('button',{name:'对话'})
      await tabTo(conversation)
      await page.keyboard.press('Enter')
      const sessionId=await page.locator('.session-row.is-active').getAttribute('data-session-id')
      assert(sessionId)
      const trigger=page.locator('.composer').getByRole('button',{name:'文件',exact:true})
      await tabTo(trigger)
      let releaseFiles
      const filesGate=new Promise(resolve=>{releaseFiles=resolve})
      const filesRoute='**/api/sessions/'+encodeURIComponent(sessionId)+'/files*'
      let notifyRouteEntered
      const routeEntered=new Promise(resolve=>{notifyRouteEntered=resolve})
      let pendingFilesRoutes=0,settleFilesRoutes,filesRoutesSettled=Promise.resolve()
      const holdFiles=async route=>{
        notifyRouteEntered()
        if(pendingFilesRoutes++===0)filesRoutesSettled=new Promise(resolve=>{settleFilesRoutes=resolve})
        try {await filesGate;await route.continue()}
        finally {if(--pendingFilesRoutes===0)settleFilesRoutes()}
      }
      await page.route(filesRoute,holdFiles)
      const filesRequest=page.waitForRequest(request=>request.method()==='GET'&&new URL(request.url()).pathname==='/api/sessions/'+encodeURIComponent(sessionId)+'/files')
      try {
        await page.keyboard.press('Enter')
        const modal=page.getByRole('dialog',{name:'会话文件'})
        await modal.waitFor()
        await filesRequest
        await routeEntered
        await modal.getByRole('status').filter({hasText:'文件加载中…'}).waitFor()
        assert.equal(await modal.locator('li.file-row').count(),0,'pending file response must not render a fake empty result')
        assert.equal(await modal.getByText('暂无文件',{exact:true}).count(),0,'pending file response must not report an empty directory')
      } finally {
        releaseFiles()
        if(pendingFilesRoutes>0)await filesRoutesSettled
        await page.unroute(filesRoute,holdFiles)
      }
      const modal=page.getByRole('dialog',{name:'会话文件'})
      const list=modal.locator('li.file-row')
      await list.first().waitFor()
      assert.equal(await modal.getByText('暂无文件',{exact:true}).count(),0)
      const preview=modal.getByRole('button',{name:'预览 '+data.note.name,exact:true})
      await tabTo(preview)
      await page.keyboard.press('Enter')
      const content=modal.getByRole('region',{name:'文件预览 '+data.note.name,exact:true})
      await content.getByText('校验内容 '+suffix,{exact:true}).waitFor()
      await content.scrollIntoViewIfNeeded()
      const widths=await page.evaluate(()=>{const rect=document.querySelector('dialog[open]').getBoundingClientRect();return {viewport:innerWidth,body:document.documentElement.scrollWidth,dialog:rect.width,left:rect.left,right:rect.right}})
      assert(widths.body<=widths.viewport && widths.dialog<=widths.viewport && widths.left>=0 && widths.right<=widths.viewport)
      const downloadLink=content.getByRole('link',{name:'下载原文件',exact:true})
      await tabTo(downloadLink)
      const downloadEvent=page.waitForEvent('download')
      await page.keyboard.press('Enter')
      const download=await downloadEvent
      assert.equal(download.suggestedFilename(),data.note.name)
      assert.deepEqual(await readFile(await download.path()),data.note.buffer)
      await snapshot('375px键盘预览并下载原始文件字节')
      await page.keyboard.press('Escape')
      await modal.waitFor({state:'hidden'})
      assert(await trigger.evaluate(el=>document.activeElement===el))
      return {...widths,keyboardPath:true,preview:data.note.name,download:download.suggestedFilename(),bytes:data.note.buffer.length}
    } finally {await page.setViewportSize({width:1600,height:1000})}
  }})

}
