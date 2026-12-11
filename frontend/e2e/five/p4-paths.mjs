import assert from 'node:assert/strict'
import { mkdir, readFile, realpath, stat, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'

const fixtureText='隔离测试目录的无敏感标记。'

export async function run({page,baseURL,check,snapshot}) {
  const home=await realpath(process.env.SIMO_HOME)
  assert.equal(path.dirname(home),await realpath(tmpdir()))
  assert.match(path.basename(home),/^simo-five-p4-paths-/)
  const workspace=await realpath(path.join(home,'workspace'))
  const artifacts=await realpath(path.join(home,'artifacts'))
  const db=new DatabaseSync(path.join(home,'simo.db'))
  db.exec('PRAGMA busy_timeout=5000')
  const marker='qa-file-path-marker.md'
  await writeFile(path.join(home,marker),fixtureText,{flag:'wx'})
  const insert=db.prepare(`INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
    VALUES(?,'session:main',?,?, 'text/markdown',?,?,'user_delivery',?,?)`)
  const put=(id,name,file,scope='legacy_artifacts')=>insert.run(id,name,scope==='workspace'?'':file,
    Buffer.byteLength(fixtureText),Date.now(),scope,scope==='workspace'?file:'')
  const content=(id,download=false)=>baseURL+'/api/artifacts/'+id+'/content?source=files'+(download?'&download=1':'')
  const openFiles=async()=>{
    const tab=page.getByRole('tab',{name:'文件',exact:true})
    if(!await tab.isVisible()) await page.getByRole('navigation',{name:'右栏导航'}).getByRole('button',{name:'交付物',exact:true}).click()
    await tab.click()
  }
  const fetchFiles=async(kind)=>{
    const response=await page.request.get(baseURL+'/api/sessions/main/files?kind='+kind)
    assert.equal(response.status(),200)
    return response.json()
  }
  try {
    await check({id:'AC-FILE-005-02',scope:'full',title:'产物记录指向根目录之外的同一临时目录标记，正式读取拒绝暴露',run:async()=>{
      put('qa-artifact-escape','外部标记.md','../'+marker)
      const url=content('qa-artifact-escape')
      const tab=await page.context().newPage()
      try {
        const visit=await tab.goto(url)
        const body=await visit.json()
        assert.equal(visit.status(),404)
        assert.equal(body.error.message,'产物路径非法')
        assert(!JSON.stringify(body).includes(fixtureText))
        await snapshot('真实浏览器产物边界拒绝',tab)
        return {status:visit.status(),message:body.error.message}
      } finally { await tab.close() }
    }})
    await check({id:'AC-FILE-005-03',scope:'full',title:'带有目录段的上传原文件名被正式端点拒绝且不创建文件',run:async()=>{
      const countUploads=db.prepare('SELECT count(*) AS count FROM uploads WHERE session_id=?')
      const before=countUploads.get('main').count
      const boundary='simo-qa-p4-file-guard'
      const name='qa-rejected-upload.txt'
      const body=Buffer.from('--'+boundary+'\r\nContent-Disposition: form-data; name="file"; filename="../'+name+'"\r\n'+
        'Content-Type: text/plain\r\n\r\n未获接纳的隔离测试文本\r\n--'+boundary+'--\r\n')
      const response=await page.request.post(baseURL+'/api/uploads?sessionId=main',{
        data:body,headers:{'Content-Type':'multipart/form-data; boundary='+boundary}})
      assert(response.status()>=400 && response.status()<500)
      const refusal=await response.json()
      assert.equal(refusal.error.code,'invalid_path')
      assert.equal(countUploads.get('main').count,before)
      for(const parent of [home,workspace,artifacts]) await assert.rejects(stat(path.join(parent,name)),{code:'ENOENT'})
      await openFiles()
      await page.getByRole('combobox',{name:'文件来源'}).selectOption('upload')
      const actual=await fetchFiles('upload')
      assert.equal(actual.total,0)
      await page.getByText('暂无文件',{exact:true}).waitFor()
      await snapshot('违规上传未进入当前会话文件')
      return {status:response.status(),body:refusal,persistedAttachments:before}
    }})
    await check({id:'AC-FILE-004-05',scope:'full',title:'有目录段的产物显示名不会成为浏览器保存路径',run:async()=>{
      const name='qa-download-leaf.md'
      await writeFile(path.join(artifacts,name),fixtureText,{flag:'wx'})
      put('qa-download-name','../'+name,name)
      const url=content('qa-download-name',true)
      const response=await page.request.get(url)
      if(response.status()===404) {
        const result=await response.json()
        assert.equal(result.error.message,'产物路径非法')
        const tab=await page.context().newPage()
        try {
          await tab.goto(content('qa-download-name'))
          await snapshot('不接收含目录段的产物文件名',tab)
        } finally { await tab.close() }
        return {status:404,message:result.error.message}
      }
      assert.equal(response.status(),200)
      const disposition=response.headers()['content-disposition']
      const encoded=disposition.match(/filename\*=UTF-8''([^;]+)/i)
      const leaf=encoded?decodeURIComponent(encoded[1]):disposition.match(/filename="?([^";]+)/)?.[1]
      assert.equal(leaf,name)
      const pending=page.waitForEvent('download')
      await page.evaluate(url=>{ const link=document.createElement('a');link.href=url;link.click() },url)
      const download=await pending
      assert.equal(download.suggestedFilename(),name)
      assert.equal(await readFile(await download.path(),'utf8'),fixtureText)
      await openFiles()
      await snapshot('同会话下载仍保留安全的叶文件名')
      return {status:200,disposition,nativeDownload:download.suggestedFilename()}
    }})
    await check({id:'AC-FILE-005-05',scope:'full',title:'合法工作区报告在根内可预览，跨根工作区记录得到真实拒绝',run:async()=>{
      const name='qa-workspace-root.md'
      const relative='main/conversations/main/tasks/qa-paths/output/'+name
      const location=path.join(workspace,relative)
      await mkdir(path.dirname(location),{recursive:true})
      await writeFile(location,fixtureText,{flag:'wx'})
      put('qa-workspace-file',name,relative,'workspace')
      put('qa-workspace-outside','工作区外无害标记.md','../'+marker,'workspace')
      await openFiles()
      const remote=await fetchFiles('workspace')
      const safe=remote.files.find(file=>file.name===name)
      assert(safe)
      const real=await realpath(location)
      const inside=path.relative(workspace,real)
      assert(inside && !path.isAbsolute(inside) && !inside.split(path.sep).includes('..'))
      const preview=await page.request.get(baseURL+safe.previewUrl)
      assert.equal(preview.status(),200)
      assert.equal(await preview.text(),fixtureText)
      const denied=await page.request.get(content('qa-workspace-outside'))
      assert.equal(denied.status(),404)
      assert.equal((await denied.json()).error.message,'产物路径非法')
      const pane=page.getByRole('region',{name:'会话文件',exact:true})
      const source=page.getByRole('combobox',{name:'文件来源'})
      await source.selectOption('workspace')
      await page.getByRole('button',{name:'预览 '+name,exact:true}).click()
      await page.getByRole('region',{name:'文件预览 '+name,exact:true}).getByText(fixtureText).waitFor()
      assert.equal(await pane.getByText('工作区外无害标记.md',{exact:true}).count(),0)
      await snapshot('工作区仅预览实际根目录内报告')
      return {nativeRelativePath:inside,previewStatus:preview.status(),outsideStatus:denied.status()}
    }})
  } finally { db.close() }
}
