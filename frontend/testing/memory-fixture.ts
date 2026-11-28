export const fixtureItem = {
  id: 'm-a', content: '海棠预算采用人民币', scope: 'global', source: 'user',
  authority: 'user_confirmed', updatedAt: 1770000000000, version: 2,
}

export function dialogInJsdom() {
  // jsdom has HTMLDialogElement but does not implement native modal methods.
  Object.defineProperties(HTMLDialogElement.prototype, {
    showModal: { configurable: true, value(this: HTMLDialogElement) { this.open = true } },
    close: { configurable: true, value(this: HTMLDialogElement) {
      this.open = false
      this.dispatchEvent(new Event('close'))
    } },
  })
}

export function memoryFixture() {
  let rebuilt = 0
  let consolidated = 0
  const denied = new Set<string>()
  const empty = new Set<string>()
  const calls: { path: string; method: string; body: string }[] = []
  return {
    denied, empty, calls,
    route(url: string, method = 'GET', body = '') {
      const { pathname, searchParams } = new URL(url, 'http://localhost/')
      const resource = pathname.split('/').pop()!
      const noData = empty.has(resource)
      calls.push({ path: url, method, body })
      if (denied.has(resource)) return { code: 403, body: { code: 'permission_denied' } }
      let result: unknown
      switch (resource) {
        case 'items':
          result = { items: !noData && (!searchParams.get('q') || fixtureItem.content.includes(searchParams.get('q')!)) ? [fixtureItem] : [] }
          break
        case 'scopes': result = { scopes: [{ scope: 'global', count: 1 }] }; break
        case 'entities': result = { entities: noData ? [] : [
          { id: 's1', name: '海棠', kind: 'project' }, { id: 'a1', name: '司墨', kind: 'agent' },
        ] }; break
        case 'graph': result = { edges: searchParams.get('entityId') === 's1' ? [{ from: 's1', to: 'a1', relType: 'owned_by' }] : [] }; break
        case 'pyramid': result = { nodes: [{ id: 'n1', entityId: 's1', text: '海棠的预算摘要' }] }; break
        case 'conflicts': result = { conflicts: noData ? [] : [{ id: 'c1', scope: 'global', status: 'disputed', reason: '币种不一致',
          items: [fixtureItem, { ...fixtureItem, id: 'm-b', content: '海棠预算采用美元', version: 3 }] }] }; break
        case 'recall': result = {
          mode: 'R2', vectorEnabled: !noData, items: noData ? [] : [{ itemId: 'm-a', content: fixtureItem.content, cite: 'm-a@v2', score: 0.925 }],
          trace: { paths: noData ? [] : [{ name:'vector', ranks:3 }] },
          paths: noData ? [] : [{ entities: ['海棠', '司墨'], cite: ['m-a@v2'] }], warnings: noData ? ['no_semantic_path'] : [],
        }; break
        case 'maintenance': result = {
          schemaVersion: 3, readModel: 'v3', legacyItems: 1, items: 1, indexedItems: rebuilt ? 1 : 0,
          unmigratedItems: 0, missingItems: 0, lastRebuiltAt: rebuilt ? 1770000000000 : 0, vectorEnabled: !noData, vectorDocuments: rebuilt,
        }; break
        case 'rebuild':
          rebuilt = 1
          result = { rebuilt: true, entities: 2, edges: 1, vectors: { documents: 1, terms: 2 } }; break
        case 'consolidation': result = {
          enabled: !noData, threshold: 8, jobs: consolidated ? [{ id: 'j1', status: 'done',
            createdCount: 1, mergedCount: 2, conflictCount: 0, reason: '已处理 3 条记录' }] : [],
        }; break
        case 'consolidate':
          consolidated = 1
          result = { job: { id: 'j1', status: 'done' } }; break
        default: throw new Error('Unexpected URL ' + url)
      }
      return { code: 200, body: result }
    },
  }
}
