import assert from 'node:assert/strict'
import {clickEpochMs, installDeadlineSampler} from './deadline-sample.mjs'

export async function run({page,baseURL,check,snapshot}) {
  await page.addInitScript(installDeadlineSampler)
  await page.addInitScript(()=>{
    window.addEventListener('load',()=>{
      const navigation=performance.getEntriesByType('navigation')[0]
      if(!navigation)return
      const arm=()=>{
        if(typeof window.simoDeadlineSample!=='function'){requestAnimationFrame(arm);return}
        window.simoSendModeReloadSample=window.simoDeadlineSample(navigation.loadEventStart,1000,()=>({
          pressed:document.querySelector('.composer-hint-icon')?.getAttribute('aria-pressed'),
          stored:localStorage.getItem('simo.composer.sendMode')
        }),value=>value.pressed==='true'&&value.stored==='shift-enter')
      }
      arm()
    },{once:true})
  })
  await page.evaluate(installDeadlineSampler)
  const row=id=>page.locator('.session-row[data-session-id="'+id+'"]')
  const all=page.locator('.session-row')
  const box=page.getByRole('textbox',{name:'消息输入框'})
  const button=(name)=>page.getByRole('button',{name,exact:true})
  const menu=id=>row(id).getByRole('button',{name:'会话操作',exact:true}).click()
  const records=[]
  let original,subject,ordered,archivedChild
  const compare=(actual,expected)=>assert.deepEqual(actual,expected)
  const stamp=Date.now().toString(36)
  const browser='浏览器操作与页面观察'
  page.on('request',req=>{
    const url=new URL(req.url())
    if(req.method()==='POST') records.push(url.pathname)
  })
  async function select(id) {
    await row(id).locator('.session-title').click()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
  }
  async function create(parent,label) {
    await select(parent)
    const old=await all.evaluateAll(nodes=>nodes.map(n=>n.dataset.sessionId))
    await button('新建会话').first().click()
    await page.waitForFunction(seen=>{
      const id=document.querySelector('.session-row.is-active')?.dataset.sessionId
      return id && !seen.includes(id) && document.querySelector('aside.inspector')?.dataset.session===id
    },old)
    const id=await page.locator('.session-row.is-active').getAttribute('data-session-id')
    const text='你好，请回复收到。'+label
    await box.fill(text)
    await button('发送').click({timeout:20000})
    await page.locator('.conversation-scroll .from-agent[data-session-id="'+id+'"] .msg-text').filter({hasText:/./}).first().waitFor()
    await row(id).locator('.session-title').dblclick()
    const edit=page.getByRole('textbox',{name:'重命名会话'})
    await edit.fill(label)
    await edit.press('Enter')
    await row(id).getByText(label,{exact:true}).waitFor()
    return id
  }
  await check({id:'AC-CONV-001-03',scope:'partial',method:browser,title:'主会话无归档入口，普通会话能够归档，根行仍处于启用状态',run:async()=>{
    const root=row('main')
    await select('main')
    assert.equal(await root.getAttribute('data-archived'),'0')
    assert.equal(await root.getByRole('button',{name:'会话操作',exact:true}).count(),0)
    const child=await create('main','临时归档'+stamp)
    archivedChild=child
    const show=button('显示归档')
    if(await show.getAttribute('aria-pressed')!=='true') await show.click()
    await menu(child)
    await row(child).getByRole('button',{name:'归档',exact:true}).click()
    await page.locator('.session-row[data-session-id="'+child+'"][data-archived="1"]').waitFor()
    assert.equal(await root.getAttribute('data-archived'),'0')
    await select('main')
    await snapshot('已归档的子行与不能归档的根')
    await show.click()
    return {child,mainArchived:false,childArchived:true}
  }})
  await check({id:'AC-CONV-001-03',scope:'full',method:'页面与同实例正式接口对照',title:'根会话归档返回409及固定错误码，普通子会话能正常归档并重复恢复',run:async()=>{
    assert(archivedChild)
    const rejected=await page.request.post(baseURL+'/api/sessions/main/archive')
    assert.equal(rejected.status(),409)
    const refusal=await rejected.json()
    assert.equal(refusal.code,'main_session_protected')
    const endpoint='/api/sessions/'+archivedChild+'/unarchive'
    const restored=[]
    for(let i=0;i<2;i++) {
      const res=await page.request.post(baseURL+endpoint)
      assert.equal(res.status(),200)
      assert.equal((await res.json()).session.archived,0)
      restored.push(res.status())
    }
    const tree=await page.request.get(baseURL+'/api/sessions/tree')
    assert.equal(tree.status(),200)
    const data=await tree.json()
    const root=(data.tree||data.sessions).find(s=>s.id==='main')
    assert(root && !root.archived)
    assert(root.children.some(child=>child.id===archivedChild && !child.archived))
    await page.getByRole('button',{name:'刷新会话',exact:true}).click()
    await row(archivedChild).waitFor()
    assert.equal(await row('main').getAttribute('data-archived'),'0')
    await snapshot('主会话受保护且其他会话可以恢复')
    return {rootStatus:rejected.status(),rootCode:refusal.code,subject:archivedChild,restored}
  }})
  await check({id:'AC-CONV-001-04',scope:'full',method:browser,title:'真实置顶只影响同级次序，端点各调用一次，取消后恢复原序',run:async()=>{
    const parent='main'
    const siblings=[]
    for(const name of ['甲','乙','丙']) siblings.push(await create(parent,name+stamp))
    await select(siblings[0])
    await box.fill('请多轮迭代完成下月项目计划：1. 整理计划要求 2. 复核各项关键目标 3. 交付工作安排。')
    await button('发送').click()
    const plan=page.locator('.msg-plan-card[data-status="pending"][data-complexity="C3"]')
    await plan.getByRole('button',{name:'确认执行'}).click()
    const grandchild=all.and(page.locator('[data-depth="2"]')).first()
    await grandchild.waitFor()
    const grandchildID=await grandchild.getAttribute('data-session-id')
    const siblingOrder=async()=>all.evaluateAll((nodes,ids)=>nodes.map(n=>n.dataset.sessionId).filter(id=>ids.includes(id)),siblings)
    original=await siblingOrder()
    assert.equal(original.length,3)
    subject=original[2]
    const parentDepth=Number(await row(parent).getAttribute('data-depth'))
    assert.equal(Number(await row(subject).getAttribute('data-depth')),parentDepth+1)
    const stored=async()=>{
      const response=await page.request.get(baseURL+'/api/sessions/tree')
      assert.equal(response.status(),200)
      return (await response.json()).sessions.find(session=>session.id===subject)
    }
    assert.equal(Boolean((await stored()).pinned),false)
    await menu(subject)
    await row(subject).getByRole('button',{name:'置顶',exact:true}).click()
    const expected=[subject,...original.slice(0,2)]
    async function waitOrder(ids) {
      await page.waitForFunction(wanted=>JSON.stringify([...document.querySelectorAll('.session-row')].map(n=>n.dataset.sessionId).filter(id=>wanted.includes(id)))===JSON.stringify(wanted),ids)
    }
    await waitOrder(expected)
    ordered=await siblingOrder()
    compare(ordered,expected)
    assert.equal(Boolean((await stored()).pinned),true)
    const entire=await all.evaluateAll(nodes=>nodes.map(n=>n.dataset.sessionId))
    assert(entire.indexOf(parent)<entire.indexOf(subject))
    assert(entire.indexOf(siblings[0])<entire.indexOf(grandchildID))
    assert.equal(await grandchild.getAttribute('data-depth'),'2')
    await menu(subject)
    const undo=row(subject).getByRole('button',{name:'取消置顶',exact:true})
    await undo.waitFor()
    await snapshot('同父级置顶及取消入口')
    await undo.click()
    await waitOrder(original)
    assert.equal(Boolean((await stored()).pinned),false)
    await snapshot('取消置顶后同级恢复原序')
    const pin='/api/sessions/'+subject+'/pin',unpin='/api/sessions/'+subject+'/unpin'
    assert.equal(records.filter(path=>path===pin).length,1)
    assert.equal(records.filter(path=>path===unpin).length,1)
    return {parent,original,ordered,restored:await siblingOrder(),subject,grandchildID,pin:1,unpin:1}
  }})
  await check({id:'AC-SYNC-003-01',scope:'full',method:'网站正常操作，并核对本浏览器的持久化设置',
    title:'切换发送模式后百毫秒内状态反转，回车换行，刷新保留，再按 Shift+Enter 发送唯一新消息',run:async()=>{
      const mode=page.getByRole('button',{name:/切换发送方式/})
      assert.equal(await mode.getAttribute('aria-pressed'),'false')
      await page.locator('.composer-right').hover()
      await page.waitForFunction(()=>getComputedStyle(document.querySelector('.composer-hint-icon')).opacity==='1')
      const toggleEpoch=await clickEpochMs(mode)
      const toggleSample=await page.evaluate(epoch=>window.simoDeadlineSample(epoch-performance.timeOrigin,100,()=>({
        pressed:document.querySelector('.composer-hint-icon')?.getAttribute('aria-pressed'),
        stored:localStorage.getItem('simo.composer.sendMode')
      }),value=>value.pressed==='true'&&value.stored==='shift-enter'),toggleEpoch)
      assert.equal(await mode.getAttribute('aria-pressed'),'true')
      assert.equal(toggleSample.state.pressed,'true')
      assert.equal(await page.evaluate(()=>localStorage.getItem('simo.composer.sendMode')),'shift-enter')
      const marker='换行验证'+stamp
      await box.fill(marker)
      await box.press('Enter')
      assert.equal(await box.inputValue(),marker+'\n')
      assert.equal(await page.locator('.from-user').filter({hasText:marker}).count(),0)
      await page.reload({waitUntil:'load'})
      await mode.waitFor()
      assert.equal(await mode.getAttribute('aria-pressed'),'true')
      assert.equal(await page.evaluate(()=>localStorage.getItem('simo.composer.sendMode')),'shift-enter')
      const persistenceSample=await page.evaluate(()=>window.simoSendModeReloadSample)
      assert(persistenceSample && persistenceSample.sampledEpochMs,'reload+1s sample must be recorded from the actual navigation event')
      await box.fill(marker)
      await box.press('Shift+Enter')
      const sent=page.locator('.conversation-scroll .from-user').filter({hasText:marker})
      await sent.waitFor()
      assert.equal(await sent.count(),1)
      await snapshot('刷新后按切换的发送方式送出一条')
      return {toggleSample,persistenceSample,mode:'shift-enter',matchingMessages:1}
    }})
}
