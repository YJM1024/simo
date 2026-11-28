import { useEffect, useState } from 'react'
import { decideFileApproval, listFileApprovals, type FileApproval } from '../fileApi'

const toolLabels: Record<string, string> = { make_pdf: 'PDF', make_xlsx: 'Excel', make_docx: 'Word', make_pptx: 'PowerPoint', make_image: '图片' }

function approvalName(item: FileApproval): string {
  try {
    const { filename } = JSON.parse(item.args)
    if (typeof filename === 'string' && filename) return filename
  } catch { /* Older requests may omit the filename. */ }
  return toolLabels[item.tool]
}

export function FileApprovals({ sessionId, onChanged }: { sessionId: string; onChanged: () => void }): React.ReactNode {
  const [open, setOpen] = useState(false)
  const [revision, refresh] = useState(0)
  const [items, setItems] = useState<FileApproval[]>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState('')
  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    setItems(undefined)
    setError('')
    void listFileApprovals(sessionId, controller.signal).then(rows => {
      if (!controller.signal.aborted) setItems(rows)
    }).catch(reason => { if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : '审批加载失败') })
    return () => controller.abort()
  }, [sessionId, open, revision])
  async function decide(id: string, allow: boolean): Promise<void> {
    setBusy(true)
    setError('')
    setResult('')
    try {
      const output = await decideFileApproval(sessionId, id, allow)
      let message = output || '已允许本次生成'
      if (allow && output.startsWith('{')) {
        try {
          const generated = JSON.parse(output)
          if (generated.ok && typeof generated.artifact?.name === 'string') message = '已生成 ' + generated.artifact.name
        } catch { /* Some tool results are plain text. */ }
      }
      setResult(allow ? message : '已拒绝本次生成')
      refresh(n => n + 1)
      onChanged()
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : '审批提交失败')
    } finally { setBusy(false) }
  }
  return <div className="file-approvals">
    <button type="button" className="btn sm" aria-expanded={open} onClick={() => setOpen(!open)}>文件生成审批</button>
    {open && <div>
      <button className="btn sm" type="button" disabled={busy} onClick={() => refresh(n => n + 1)}>刷新审批</button>
      {error && <p role="alert">{error}</p>}
      {result && <p role="status">{result}</p>}
      {!items && !error && <p role="status">审批加载中…</p>}
      {items?.length === 0 && <p>本会话暂无待审批的文件。</p>}
      {items?.map(item => <article key={item.id} className="file-row" aria-label={`生成 ${approvalName(item)}`}>
        <strong>{approvalName(item)}</strong> <span>{toolLabels[item.tool]}</span>
        <details><summary>查看生成参数</summary><pre>{item.args}</pre></details>
        <div className="file-actions">
          <button type="button" disabled={busy} onClick={() => void decide(item.id,true)}>允许本次生成</button>
          <button type="button" disabled={busy} onClick={() => void decide(item.id,false)}>拒绝生成</button>
        </div>
      </article>)}
    </div>}
  </div>
}
