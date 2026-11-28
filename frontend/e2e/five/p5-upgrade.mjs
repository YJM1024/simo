import assert from 'node:assert/strict'

// Use an independent copy of the repository's M8 SQLite fixture. Its v1 database
// has 28 memory_items, a WAL, and no v3 memories table. Starting SiMo against that
// SIMO_HOME performs the production file rename, data migration and index creation.
// git archive 08a47ca .m8-eval-home | tar -x -C "$TEMP_FIXTURES"
// SIMO_HOME="$TEMP_FIXTURES/.m8-eval-home" simo serve -model mock -addr 127.0.0.1:33108
// Run again after restarting the same installation to verify persistence.
// node frontend/e2e/five/run.mjs --domains p5 --suite p5-upgrade --base <url> --out <directory>
export async function run({page,check,snapshot}) {
  await check({id:'AC-MEM-006-01',scope:'full',title:'M8 v1 历史库升级后可由原 ID 召回同一条记忆，保留原内容、来源和时间',run:async()=>{
    await page.getByRole('button',{name:'记忆',exact:true}).click()
    const panel=page.getByRole('dialog',{name:'记忆'})
    const evidence={screenshot:options=>panel.screenshot(options),url:()=>page.url()}
    const field=name=>panel.getByText(name,{exact:true}).locator('xpath=following-sibling::dd[1]').innerText()
    await panel.getByRole('button',{name:'迁移与索引'}).click()
    await panel.getByText('数据版本',{exact:true}).waitFor()
    const oldCount=Number(await field('旧版条目'))
    assert.equal(oldCount,28)
    assert.equal(Number(await field('当前条目')),oldCount)
    assert.equal(await field('待迁移条目'),'0')
    assert.equal(await field('当前读源'),'v3')
    assert.ok(Number(await field('数据版本'))>1)
    await snapshot('M8历史库已迁移',evidence)
    await panel.getByRole('button',{name:'重建记忆索引'}).click()
    await panel.getByText(/已重建索引/).waitFor()
    assert.equal(await field('待索引条目'),'0')
    assert.ok(Number(await field('已索引条目'))>0)
    await snapshot('M8历史库索引已重建',evidence)
    const sources=[]
    const legacyFacts=[
      {marker:'evals-mem-mw5tr3h1-h1zz',expected:'Atlas',id:'mem-0fa926b5e4f81bb1',updatedAt:1794020971894},
      {marker:'evals-scope-mw5tr3h1-h1zz',expected:'KF-27',id:'mem-c1065481815be41e',updatedAt:1794020973486},
    ]
    for(const {marker,expected,id,updatedAt} of legacyFacts) {
      await panel.getByRole('button',{name:'条目',exact:true}).click()
      await panel.getByLabel('记忆作用域').selectOption('global')
      await panel.getByLabel('记忆关键词').fill(marker)
      await panel.getByRole('button',{name:'搜索',exact:true}).click()
      const result=panel.getByRole('list',{name:'记忆条目'}).getByRole('listitem').filter({hasText:expected}).filter({hasText:marker})
      await result.first().waitFor()
      assert.equal(await result.count(),1)
      assert.match(await result.innerText(),/全局 · 用户 · 用户确认 · v1/)
      assert.equal(await result.locator('time').getAttribute('datetime'),new Date(updatedAt).toISOString())
      const entry=await result.innerText()
      await snapshot('查到历史原始记忆-'+expected,evidence)
      await panel.getByRole('button',{name:'召回',exact:true}).click()
      await panel.getByLabel('召回问题').fill(marker)
      await panel.getByRole('button',{name:'查询召回'}).click()
      const recalled=panel.getByRole('listitem').filter({hasText:marker}).filter({hasText:expected})
      const expectedCite='来源 [mem:'+id+'@1]'
      await recalled.getByText(expectedCite,{exact:true}).waitFor()
      assert.equal(await recalled.count(),1)
      await snapshot('召回保留原始ID-'+expected,{screenshot:opts=>recalled.screenshot(opts),url:()=>page.url()})
      sources.push({entry,citation:expectedCite,updatedAt})
    }
    return { fixture:'08a47ca:.m8-eval-home', oldCount, sources }
  }})
}
