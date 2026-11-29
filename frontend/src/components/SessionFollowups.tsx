import { useEffect, useState } from 'react'
import { request } from '../api'

interface SessionFollowup {
  id: string
  sourceSessionId: string
  sourceMessageId?: string
  sourceTaskId?: string
  childSessionId?: string
  taskId?: string
  title: string
  summary: string
  status: 'pending' | 'active' | 'rejected'
}

export interface FollowupLocation {
  sessionId: string
  messageId?: string
  taskId?: string
}

export function SessionFollowups({ sessionId, revision, onNavigate }: {
  sessionId: string
  revision: number
  onNavigate: (location: FollowupLocation) => void
}) {
  const [rows, setRows] = useState<SessionFollowup[]>([])
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    setError('')
    request<{ followups: SessionFollowup[] }>(`/api/sessions/${encodeURIComponent(sessionId)}/followups`, { signal: controller.signal })
      .then((result) => {
        if (!controller.signal.aborted) setRows(result.followups ?? [])
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '读取失败')
      })
    return () => controller.abort()
  }, [sessionId, revision, retry])

  if (!error && rows.length === 0) return null
  return (
    <section aria-label="跟进事项" className="insp-children">
      <b>跟进事项</b>
      {error && <p role="alert">跟进事项读取失败：{error} <button type="button" className="btn sm" onClick={() => setRetry((value) => value + 1)}>重试</button></p>}
      {rows.map((row) => (
        <div key={row.id} data-followup-id={row.id}>
          <p className="insp-text"><b>{row.title}</b> · {{ active: '已交接', pending: '待确认', rejected: '已拒绝' }[row.status]}</p>
          {row.summary && <p className="insp-text">{row.summary}</p>}
          {row.sourceMessageId && <button type="button" className="insp-more" onClick={() => onNavigate({ sessionId: row.sourceSessionId, messageId: row.sourceMessageId })}>来源消息</button>}
          {row.sourceTaskId && <button type="button" className="insp-more" onClick={() => onNavigate({ sessionId: row.sourceSessionId, taskId: row.sourceTaskId })}>来源任务</button>}
          {row.childSessionId && (sessionId !== row.childSessionId || row.taskId) && <button type="button" className="insp-more" onClick={() => onNavigate({ sessionId: row.childSessionId!, taskId: row.taskId })}>{row.taskId ? '跟进任务' : '跟进会话'}</button>}
        </div>
      ))}
    </section>
  )
}
