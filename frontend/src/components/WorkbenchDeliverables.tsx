import { useEffect, useState } from 'react'
import { listUserDeliverables, type BrowserFile } from '../fileApi'
import { FileRows } from './SessionFiles'
import { useAppPreferences } from '../preferences'

export function WorkbenchDeliverables({ onChat, renderMarkdown }: { onChat: () => void; renderMarkdown: (text: string) => React.ReactNode }): React.ReactNode {
  const english = useAppPreferences().language === 'en-US'
  const text = (zh: string, en: string): string => english ? en : zh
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
      if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : text('交付物加载失败', 'Could not load deliverables.'))
    }).finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [offset, revision])
  return <section className="workbench-deliverables" aria-label={text('工作台交付物', 'Workbench deliverables')}>
    <div className="section-title"><h2>{text('交付物', 'Deliverables')}</h2><span>{text('用户产物', 'User files')}</span></div>
    {rows.length > 0 && <FileRows files={rows} renderMarkdown={renderMarkdown} />}
    {loading && <p role="status">{text('交付物加载中…', 'Loading deliverables…')}</p>}
    {error && <div role="alert">{error} <button className="btn sm" type="button" onClick={() => retry(n => n + 1)}>{text('重试', 'Retry')}</button></div>}
    {!loading && !error && !rows.length && <div className="state empty"><strong>{text('暂无交付物', 'No deliverables yet')}</strong><p>{text('报告、文档、表格或文件会出现在这里。', 'Reports, documents, spreadsheets, and files will appear here.')}</p><button type="button" className="btn sm" onClick={onChat}>{text('去对话', 'Open chat')}</button></div>}
    {!loading && !error && nextOffset !== undefined && <button className="btn sm" type="button" onClick={() => setOffset(nextOffset)}>{text('加载更多交付物', 'Load more deliverables')}</button>}
  </section>
}
