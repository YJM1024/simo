import { useRef, useState, type ReactNode } from 'react'
import { request } from '../api'
import { MemoryRead, memoryPath, errorMessage } from './MemoryRead'

interface Recall {
  mode: string
  vectorEnabled: boolean
  items: { itemId: string; content: string; cite: string; why: string; score?: number }[]
  paths: { entities: string[]; cite: string[] }[]
  warnings: string[]
  trace?: { paths?: { name: string; ranks: number }[] }
}
interface Job {
  id: string; status: string; reason?: string; createdCount: number; mergedCount: number; conflictCount: number
}
interface Jobs { jobs: Job[]; enabled: boolean; threshold: number }
interface ConsolidationResult {
  job: Job
  data?: { warnings?: string[]; idempotent?: boolean }
}
interface IndexStatus {
  schemaVersion: number; readModel: string; legacyItems: number; items: number; missingItems: number; unmigratedItems: number
  indexedItems: number; lastRebuiltAt: number; vectorEnabled: boolean; vectorDocuments: number
}
const statusLabels: Record<string, string> = { done: '已完成', completed: '已完成', skipped: '已跳过', failed: '失败', running: '进行中', queued: '等待中' }
const statusTitle = (value: string) => statusLabels[value] ?? value
const warningLabels: Record<string, string> = {
  vector_unavailable: '向量检索不可用', fts_unavailable: '全文检索不可用', graph_degraded: '关系检索已降级',
  no_semantic_path: '未找到语义路径', truncated: '结果已按预算截断', ambiguous: '存在多个可能匹配项',
  no_progress: '未找到更多线索',
}

export function RecallView({ sessionId }: { sessionId: string }) {
  const [draft, setDraft] = useState('')
  const [query, setQuery] = useState('')
  return <>
    <form className="memory-filter" onSubmit={e => { e.preventDefault(); setQuery(draft.trim()) }}>
      <input aria-label="召回问题" placeholder="输入需要回忆的内容" value={draft} onChange={e => setDraft(e.target.value)} />
      <button type="submit" className="btn sm" disabled={!draft.trim()}>查询召回</button>
    </form>
    {query && <MemoryRead<Recall> path={memoryPath('recall', { q: query, sessionId })}>{data =>
      <>
        <p>召回模式 {data.mode} · 向量召回{data.vectorEnabled ? '已启用' : '已关闭'}</p>
        {data.vectorEnabled && <p className="memory-meta">本次向量候选 {data.trace?.paths?.find(path => path.name === 'vector')?.ranks ?? 0} 条</p>}
        {data.items.length ? <ol aria-label="按分数排序的召回结果" className="memory-rank">{data.items.map(item =>
          <li key={item.itemId}>{item.content}<p className="memory-meta"><span>来源 {item.cite}</span>
            {typeof item.score === 'number' && <span> · 召回分数 {item.score.toFixed(4)}</span>}
          </p></li>)}</ol>
          : <p className="memory-empty">没有召回匹配记忆。</p>}
        {data.paths?.length > 0 && <><h3>关联路径</h3><ul>{data.paths.map((path, i) =>
          <li key={i}>{path.entities.join(' → ')} <span className="memory-meta">{path.cite.join('、')}</span></li>
        )}</ul></>}
        {data.warnings?.length > 0 && <p className="memory-meta">召回提示 · {data.warnings.map(warning => warningLabels[warning] ?? warning).join('、')}</p>}
      </>
    }</MemoryRead>}
  </>
}

function Maintenance<Data, Result>({ path, action, apply, summary, children, disabled }: {
  path: string
  action: string
  apply: () => Promise<Result>
  summary: (result: Result) => string
  children: (data: Data) => ReactNode
  disabled?: (data: Data) => boolean
}) {
  const busy = useRef(false)
  const [pending, setPending] = useState(false)
  const [message, setMessage] = useState('')
  const [failure, setFailure] = useState(false)
  const [revision, setRevision] = useState(0)
  async function run() {
    if (busy.current) return
    busy.current = true
    setPending(true)
    setFailure(false)
    setMessage('')
    try {
      const result = await apply()
      setMessage(summary(result))
      setRevision(value => value + 1)
    } catch (error) {
      setFailure(true)
      setMessage(errorMessage(error))
    } finally {
      busy.current = false
      setPending(false)
    }
  }
  return <>
    <MemoryRead<Data> key={revision} path={path}>{data => <>
      {children(data)}
      <button className="btn sm" type="button" disabled={disabled?.(data) || pending} onClick={() => void run()}>{pending ? '处理中…' : action}</button>
    </>}</MemoryRead>
    {message && <p role={failure ? 'alert' : 'status'}>{message}</p>}
  </>
}

export function ConsolidationView({ sessionId }: { sessionId: string }) {
  return <Maintenance<Jobs, ConsolidationResult> path={memoryPath('consolidation', { sessionId })} action="巩固本会话"
    disabled={data => !data.enabled}
    apply={() => request('/api/maintenance/memory/consolidate', { method: 'POST', body: JSON.stringify({ sessionId }) })}
    summary={({ job, data }) => data?.idempotent || data?.warnings?.includes('no_new_messages')
      ? '本会话没有新消息可巩固。' : '巩固处理结果 · ' + statusTitle(job.status)}>{data => <>
        <p>本会话自动巩固{data.enabled ? '已启用' : '已关闭'} · 消息阈值 {data.threshold}</p>
        {data.jobs.length ? <ul>{data.jobs.map(job => <li key={job.id}>
          <strong>{statusTitle(job.status)}</strong> · 新增 {job.createdCount} · 合并 {job.mergedCount} · 争议 {job.conflictCount}
          {job.reason && <p className="memory-meta">{job.reason}</p>}
        </li>)}</ul> : <p className="memory-empty">本会话暂无巩固记录。</p>}
    </>}</Maintenance>
}

export function IndexView() {
  return <Maintenance<IndexStatus, { entities: number; edges: number; vectors: { documents: number } }> path="/api/memory/maintenance" action="重建记忆索引" apply={() =>
    request('/api/maintenance/memory/rebuild', { method: 'POST' })
  } summary={result => '已重建索引 · ' + result.entities + ' 个实体 · ' + result.edges + ' 条关系 · ' + result.vectors.documents + ' 条向量'}>
    {data =>
      <dl>
        <dt>数据版本</dt><dd>{data.schemaVersion}</dd>
        <dt>当前读源</dt><dd>{data.readModel}</dd>
        <dt>旧版条目</dt><dd>{data.legacyItems}</dd>
        <dt>当前条目</dt><dd>{data.items}</dd>
        <dt>待迁移条目</dt><dd>{data.unmigratedItems}</dd>
        <dt>待索引条目</dt><dd>{data.missingItems}</dd>
        <dt>已索引条目</dt><dd>{data.indexedItems}</dd>
        <dt>向量索引</dt><dd>{data.vectorEnabled ? '已启用' : '已关闭'} · {data.vectorDocuments} 条</dd>
        <dt>最近重建</dt><dd>{data.lastRebuiltAt ? new Date(data.lastRebuiltAt).toLocaleString() : '尚无记录'}</dd>
      </dl>
    }
  </Maintenance>
}
