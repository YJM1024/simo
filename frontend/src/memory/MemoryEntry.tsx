import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { MemoryRead, memoryPath } from './MemoryRead'
import { RecallView, ConsolidationView, IndexView } from './MemoryOperations'

interface Item {
  id: string
  content: string
  scope: string
  source: string
  updatedAt: number
  version: number
  authority: string
}
interface Scope { scope: string; count: number }
interface Conflict { id: string; scope: string; items: Item[]; reason: string; status: string }
interface Entity { id: string; kind: string; name: string }
interface Edge { from: string; to: string; relType: string }
interface PyramidNode { id: string; entityId: string; text: string }

const labels: Record<string, string> = {
  global: '全局', conversation: '会话', user: '用户', inferred: '推断', migration: '迁移',
  system_verified: '系统验证', user_confirmed: '用户确认', tool: '工具', disputed: '有争议', resolved: '已解决',
  active: '有效', project: '项目', domain: '领域', task: '任务', agent: '智能体', parent_of: '上级',
  belongs_to: '归属', about: '关于', owned_by: '负责人', mapped_to: '映射', produced: '产出',
  depends_on: '依赖', references: '引用', supersedes: '替代', conflicts_with: '冲突',
}
const titleOf = (value: string) => labels[value] ?? value
const nav = ['条目', '实体与关系', '争议', '召回', '向量与巩固', '迁移与索引'] as const

export function MemoryEntry({ sessionId }: { sessionId: string }) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)
  const keepTabFocusInDialog = (event: KeyboardEvent<HTMLDialogElement>) => {
    if (event.key !== 'Tab') return
    const panel = event.currentTarget
    const focusable = Array.from(panel.querySelectorAll<HTMLElement>(
      'a[href],button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea:not(:disabled),[tabindex]:not([tabindex="-1"])',
    )).filter(element => !element.hidden && element.getAttribute('aria-hidden') !== 'true')
    if (!focusable.length) return
    const first = focusable[0]
    const last = focusable[focusable.length - 1]
    const active = document.activeElement
    if (event.shiftKey && (active === first || active === panel)) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && (active === last || active === panel)) {
      event.preventDefault()
      first.focus()
    }
  }
  useEffect(() => {
    if (open && dialog.current && !dialog.current.open) dialog.current.showModal()
  }, [open])
  return <>
    <button className="btn sm" type="button" aria-haspopup="dialog" onClick={() => setOpen(true)}>记忆</button>
    {open && <dialog ref={dialog} className="memory-panel" aria-label="记忆" onClose={() => setOpen(false)} onKeyDown={keepTabFocusInDialog}>
      <header><h2>记忆</h2><button className="btn sm" type="button" onClick={() => dialog.current?.close()}>关闭记忆</button></header>
      <MemoryViews key={sessionId} sessionId={sessionId} />
    </dialog>}
  </>
}

function MemoryViews({ sessionId }: { sessionId: string }) {
  const [tab, setTab] = useState<typeof nav[number]>('条目')
  const views: Record<typeof tab, ReactNode> = {
    '条目': <Entries />, '实体与关系': <Entities />, '争议': <Conflicts />,
    '召回': <RecallView sessionId={sessionId} />, '向量与巩固': <ConsolidationView sessionId={sessionId} />,
    '迁移与索引': <IndexView />,
  }
  return <>
    <nav aria-label="记忆分类">{nav.map(name =>
      <button className="btn sm" type="button" key={name} aria-pressed={name === tab} onClick={() => setTab(name)}>{name}</button>
    )}</nav>
    <section className="memory-content" aria-label={tab}>{views[tab]}</section>
  </>
}

function Entries() {
  const [scope, setScope] = useState('')
  const [draft, setDraft] = useState('')
  const [query, setQuery] = useState('')
  return <>
    <MemoryRead<{ scopes: Scope[] }> path="/api/memory/scopes">{({ scopes }) =>
      <form className="memory-filter" onSubmit={e => { e.preventDefault(); setQuery(draft.trim()) }}>
        <select aria-label="记忆作用域" value={scope} onChange={e => setScope(e.target.value)}>
          <option value="">全部作用域</option>{scopes.map(s => <option key={s.scope} value={s.scope}>{titleOf(s.scope)}（{s.count}）</option>)}
        </select>
        <input aria-label="记忆关键词" value={draft} onChange={e => setDraft(e.target.value)} placeholder="搜索记忆" />
        <button className="btn sm" type="submit">搜索</button>
      </form>
    }</MemoryRead>
    <MemoryRead<{ items: Item[] }> path={memoryPath('items', { scope, q: query })}>{({ items }) => items.length
      ? <ul aria-label="记忆条目">{items.map(item => <li key={item.id}>
        <p>{item.content}</p>
        <p className="memory-meta">{titleOf(item.scope)} · {titleOf(item.source)} · {titleOf(item.authority)} · v{item.version} · <time dateTime={new Date(item.updatedAt).toISOString()}>{new Date(item.updatedAt).toLocaleString()}</time></p>
      </li>)}</ul>
      : <p className="memory-empty">{query || scope ? '没有匹配的记忆。' : '暂无记忆条目。可在对话中告诉司墨要记住的内容。'}</p>
    }</MemoryRead>
  </>
}

function Conflicts() {
  return <MemoryRead<{ conflicts: Conflict[] }> path="/api/memory/conflicts">{({ conflicts }) => conflicts.length
    ? <ul>{conflicts.map(c => <li key={c.id}><strong>{titleOf(c.status)} · {titleOf(c.scope)}</strong>
      {c.reason && <p>{c.reason}</p>}
      <ul>{c.items.map(item => <li key={item.id}>{item.content} <span className="memory-meta">v{item.version} · {titleOf(item.authority)}</span></li>)}</ul>
      <p className="memory-meta">可在对话中说明应采用哪条记忆。</p>
    </li>)}</ul> : <p className="memory-empty">暂无争议记录。</p>
  }</MemoryRead>
}

const views = { what_happened: '发生了什么', what_is: '是什么', what_should: '应该怎样', how_to: '怎么做', current_state: '当前状态' }

function Entities() {
  const [id, setId] = useState('')
  const [level, setLevel] = useState('0')
  const [view, setView] = useState('what_happened')
  return <MemoryRead<{ entities: Entity[] }> path="/api/memory/entities">{({ entities }) => {
    if (!entities.length) return <p className="memory-empty">暂无记忆实体。</p>
    const current = id || entities[0].id
    const nameOf = (key: string) => entities.find(entity => entity.id === key)?.name || key
    return <>
      <label>实体 <select aria-label="记忆实体" value={current} onChange={e => setId(e.target.value)}>
        {entities.map(entity => <option key={entity.id} value={entity.id}>{entity.name}（{titleOf(entity.kind)}）</option>)}
      </select></label>
      <h3>关系</h3><MemoryRead<{ edges: Edge[] }> path={memoryPath('graph', { entityId: current })}>{({ edges }) => edges.length
        ? <ul>{edges.map((edge, i) => <li key={i}>{nameOf(edge.from)} · {titleOf(edge.relType)} · {nameOf(edge.to)}</li>)}</ul>
        : <p className="memory-empty">该实体暂无关系。</p>}</MemoryRead>
      <h3>金字塔摘要</h3><div className="memory-filter">
        <select aria-label="摘要视角" value={view} onChange={e => setView(e.target.value)}>
          {Object.entries(views).map(([key, label]) => <option key={key} value={key}>{label}</option>)}</select>
        <select aria-label="摘要层级" value={level} onChange={e => setLevel(e.target.value)}>
          {[0, 1, 2, 3, 4].map(n => <option key={n} value={n}>L{n}</option>)}</select></div>
      <MemoryRead<{ nodes: PyramidNode[] }> path={memoryPath('pyramid', { entityId: current, level, view })}>{({ nodes }) => {
        const matches = nodes.filter(node => node.entityId === current)
        return matches.length ? <ul>{matches.map(node => <li key={node.id}>{node.text}</li>)}</ul> : <p className="memory-empty">该实体在此视角和层级暂无摘要。</p>
      }}</MemoryRead>
    </>
  }}</MemoryRead>
}
