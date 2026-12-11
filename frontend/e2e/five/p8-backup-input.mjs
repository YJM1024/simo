import assert from 'node:assert/strict'
import {readFile} from 'node:fs/promises'
import path from 'node:path'

export async function run({page,baseURL,check,snapshot,out}) {
  const base='/api/system/backups'
  const pathIs=(endpoint,method)=>result=>new URL(result.url()).pathname===endpoint && result.request().method()===method
  const request=(endpoint,method,action)=>Promise.all([page.waitForResponse(pathIs(endpoint,method)),action()]).then(([response])=>response)
  const listed=async()=>{
    const response=await page.request.get(baseURL+base)
    assert.equal(response.status(),200)
    return response.json()
  }
  const button=name=>page.getByRole('button',{name,exact:true})
  const alert=page.locator('.system-alert[role="alert"]')
  const file=page.locator('input[type="file"][accept=".zip,application/zip"]')
  const backupCard=page.locator('article.system-card').filter({
    has:page.getByRole('heading',{name:'数据目录·备份·恢复',exact:true}),
  })
  const loading=page.getByText('正在读取设置与运行状态…',{exact:true})
  await check({id:'AC-SET-004-02',scope:'full',title:'真实空列表、读取在途、无效导入和权限拒绝，重新导入只新增一份',run:async()=>{
    await button('设置与系统').click()
    await button('数据与能力').click()
    await backupCard.getByText('暂无已保存备份',{exact:true}).waitFor()
    assert.deepEqual((await listed()).backups,[])
    await snapshot('全新数据目录的真实备份清单为空')
    const refresh=()=>button('刷新状态').click()
    let release
    const held=new Promise(resolve=>{release=resolve})
    const match=url=>url.pathname===base
    const hold=async route=>{await held;await route.continue()}
    await page.route(match,hold)
    const unblocked=page.waitForResponse(pathIs(base,'GET'))
    try {
      await refresh()
      await loading.waitFor()
      assert.equal(await backupCard.count(),0)
      await snapshot('等待真实备份列表时提示正在加载')
    } finally {
      release()
      try {await unblocked} finally {await page.unroute(match,hold)}
    }
    await backupCard.getByText('暂无已保存备份',{exact:true}).waitFor()
    const importPath=base+'/import'
    const malformed=await request(importPath,'POST',()=>file.setInputFiles({
      name:'acceptance-invalid.zip',mimeType:'application/zip',buffer:Buffer.from('This isolated fixture is not a ZIP.'),
    }))
    assert.equal(malformed.status(),400)
    await alert.getByText(/导入失败.*400/).waitFor()
    const afterInvalid=await listed()
    assert.deepEqual(afterInvalid.backups,[])
    assert(!afterInvalid.pending)
    await snapshot('实际不合法ZIP导入被拒，无备份或待恢复记录')
    await alert.getByRole('button',{name:'重试',exact:true}).click()
    await alert.waitFor({state:'hidden'})
    const created=await request(base,'POST',()=>button('立即备份').click())
    assert.equal(created.status(),201)
    const {backup:original}=await created.json()
    const item=backupCard.locator('.backup-row').filter({hasText:original.id})
    const downloadEvent=page.waitForEvent('download')
    await item.getByRole('button',{name:'下载',exact:true}).click()
    const downloaded=await downloadEvent
    const destination=path.join(out,'backup-approved-source.zip')
    await downloaded.saveAs(destination)
    const bytes=await readFile(destination)
    assert.equal(bytes.subarray(0,2).toString('ascii'),'PK')
    const fixture={name:'acceptance-reimport.zip',mimeType:'application/zip',buffer:bytes}
    const deniedURL=url=>url.pathname===importPath
    const deny=route=>route.fulfill({status:403,json:{code:'qa_backup_not_allowed'}})
    await page.route(deniedURL,deny)
    try {
      const denied=await request(importPath,'POST',()=>file.setInputFiles(fixture))
      assert.equal(denied.status(),403)
      await alert.getByText(/导入失败.*403/).waitFor()
      const afterDenied=await listed()
      assert.deepEqual(afterDenied.backups.map(item=>item.id),[original.id])
      assert(!afterDenied.pending)
      await snapshot('隔离权限拒绝后原备份与恢复状态保持一致')
    } finally { await page.unroute(deniedURL,deny) }
    await alert.getByRole('button',{name:'重试',exact:true}).click()
    await alert.waitFor({state:'hidden'})
    await file.setInputFiles([])
    const imported=await request(importPath,'POST',()=>file.setInputFiles(fixture))
    assert.equal(imported.status(),201)
    await page.getByRole('status').filter({hasText:'备份已导入'}).waitFor()
    const persisted=await listed()
    assert.equal(persisted.backups.length,2,'a successful import should add exactly one backup')
    const added=persisted.backups.find(item=>item.id!==original.id)
    assert(added?.id,'the service list should expose the newly imported backup ID')
    assert.deepEqual(persisted.backups.map(item=>item.id).sort(),[original.id,added.id].sort(),
      'the imported source and its new copy should both remain in the durable list')
    assert(!persisted.pending)
    await page.reload({waitUntil:'domcontentloaded'})
    await button('设置与系统').click()
    await button('数据与能力').click()
    await backupCard.locator('.backup-row').filter({hasText:added.id}).waitFor()
    assert.equal(await backupCard.locator('.backup-row').count(),2)
    await snapshot('真实备份重试后两份确切原件且跨重载无重复')
    return {malformedStatus:malformed.status(),deniedStatus:403,originalId:original.id,importedId:added.id,
      onDiskBytes:bytes.length,persistedBackups:2,pendingRestore:false}
  }})
}
