import { useEffect, useState } from 'react'
import { listUserDeliverables, type BrowserFile } from '../fileApi'
import { FileRows } from './SessionFiles'

export function WorkbenchDeliverables({ onChat, renderMarkdown }: { onChat: () => void; renderMarkdown: (text: string) => React.ReactNode }): React.ReactNode {
  const [offset, setOffset] = useState(0)
  const [revision, retry] = useState(0)
  const [rows, setRows] = useState<BrowserFile[]>([])
  const [nextOffset, setNextOffset] = useState<number>()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError('')
    void listUserDeliverables(offset, controller.signal).then(data => {
      if (controller.signal.aborted) return
      setRows(previous => {
        if (offset === 0) return data.deliverables
        const seen = new Set(previous.map(item => item.id))
        return [...previous, ...data.deliverables.filter(item => !seen.has(item.id))]
      })
      setNextOffset(data.hasMore && data.deliverables.length ? offset + data.deliverables.length : undefined)
    }).catch(reason => {
      if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : '交付物加载失败')
    }).finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [offset, revision])
  return <section className="workbench-deliverables" aria-label="工作台交付物">
    <div className="section-title"><h2>交付物</h2><span>用户产物</span></div>
    {rows.length > 0 && <FileRows files={rows} renderMarkdown={renderMarkdown} />}
    {loading && <p role="status">交付物加载中…</p>}
    {error && <div role="alert">{error} <button className="btn sm" type="button" onClick={() => retry(n => n + 1)}>重试</button></div>}
    {!loading && !error && !rows.length && <div className="state empty"><strong>暂无交付物</strong><p>报告、文档、表格或文件会出现在这里。</p><button type="button" className="btn sm" onClick={onChat}>去对话</button></div>}
    {!loading && !error && nextOffset !== undefined && <button className="btn sm" type="button" onClick={() => setOffset(nextOffset)}>加载更多交付物</button>}
  </section>
}
