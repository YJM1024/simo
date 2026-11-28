import { useEffect, useRef, useState } from 'react'
import type { BrowserFile, FileKind, SessionFile, UploadedAttachment } from '../fileApi'
import { formatFileSize, listSessionFiles, previewType, readPreview, uploadFiles } from '../fileApi'
import { FileApprovals } from './FileApprovals'
import type { Session } from '../types'

const kinds: Record<FileKind, string> = { artifact: '产物', upload: '上传附件', workspace: '工作区文件' }
type MarkdownRenderer = (text: string) => React.ReactNode
const previewLimit = 128 * 1024

export function UploadButton({ sessionId, label, disabled, onUploaded, onBusy, remaining = 5 }: {
  sessionId: string; label: string; disabled?: boolean; remaining?: number
  onUploaded: (files: UploadedAttachment[]) => void; onBusy?: (busy: boolean) => void
}): React.ReactNode {
  const input = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function upload(selected: File[]): Promise<void> {
    if (!selected.length) return
    if (selected.length > remaining) { setError('单条消息最多 5 个附件'); return }
    setError('')
    setBusy(true)
    onBusy?.(true)
    try {
      onUploaded(await uploadFiles(sessionId, selected))
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : '上传失败')
    } finally {
      setBusy(false)
      onBusy?.(false)
    }
  }
  return <>
    <button type="button" className="btn sm" disabled={disabled || busy} onClick={() => input.current?.click()}>{busy ? '正在上传…' : label}</button>
    <input ref={input} hidden type="file" multiple aria-label={label} disabled={disabled || busy} onChange={event => {
      const selected = Array.from(event.currentTarget.files ?? [])
      event.currentTarget.value = ''
      void upload(selected)
    }} />
    {error && <span role="alert" className="err-text">{error}</span>}
  </>
}

function FilePreview({ file, renderMarkdown, onClose }: {
  file: BrowserFile; renderMarkdown: MarkdownRenderer; onClose: () => void
}): React.ReactNode {
  const type = previewType(file)
  const [content, setContent] = useState<{ text?: string; image?: string; truncated?: boolean }>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    if (type === 'download') return
    const controller = new AbortController()
    let imageUrl: string | undefined
    setContent(undefined)
    setError('')
    void readPreview(file.previewUrl, controller.signal).then(async blob => {
      if (controller.signal.aborted) return
      if (type === 'image') {
        imageUrl = URL.createObjectURL(blob)
        setContent({ image: imageUrl })
      } else {
        const text = await blob.slice(0, previewLimit).text()
        if (!controller.signal.aborted) setContent({ text, truncated: blob.size > previewLimit })
      }
    }).catch(reason => {
      if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : '预览失败')
    })
    return () => { controller.abort(); if (imageUrl) URL.revokeObjectURL(imageUrl) }
  }, [file.previewUrl, type, attempt])
  return <section className="file-preview" aria-label={`文件预览 ${file.name}`}>
    <div className="file-preview-heading"><strong>{file.name}</strong><button type="button" aria-label="关闭预览" onClick={onClose}>×</button></div>
    {type === 'download' ? <p>此格式可下载后查看。</p>
      : error ? <div role="alert">{error} <button type="button" onClick={() => setAttempt(attempt + 1)}>重试预览</button></div>
      : !content ? <p role="status">预览加载中…</p>
      : content.image ? <img alt={file.name} src={content.image} onError={() => setError('图片无法显示，请下载原文件查看')} />
      : type === 'markdown' ? <div className="file-markdown">{renderMarkdown(content.text ?? '')}</div>
      : <pre><code>{content.text}</code></pre>}
    {content?.truncated && <p>仅预览前 128 KB，完整内容可下载查看。</p>}
    <a href={file.downloadUrl} download={file.name}>下载原文件</a>
  </section>
}

export function FileRows({ files, renderMarkdown }: { files: BrowserFile[]; renderMarkdown: MarkdownRenderer }): React.ReactNode {
  const [selected, setSelected] = useState<string>()
  return <ul className="file-list">
    {files.map(file => <li className="file-row" key={file.id} data-file-id={file.id}>
      <strong>{file.name}</strong>
      <div className="file-meta"><span>{file.mime}</span><span>{formatFileSize(file.size)}</span><time dateTime={new Date(file.createdAt).toISOString()}>{new Date(file.createdAt).toLocaleString('zh-CN')}</time></div>
      <div className="file-actions">
        {previewType(file) === 'pdf'
          ? <a href={file.previewUrl} target="_blank" rel="noopener noreferrer" aria-label={`预览 ${file.name}`}>预览</a>
          : <button type="button" aria-label={`预览 ${file.name}`} aria-expanded={selected === file.id} onClick={() => setSelected(selected === file.id ? undefined : file.id)}>预览</button>}
        <a href={file.downloadUrl} download={file.name} aria-label={`下载 ${file.name}`}>下载</a>
      </div>
      {selected === file.id && <FilePreview file={file} renderMarkdown={renderMarkdown} onClose={() => setSelected(undefined)}/>}
    </li>)}
  </ul>
}

export function SessionFiles({ session, renderMarkdown }: { session: Session; renderMarkdown: MarkdownRenderer }): React.ReactNode {
  const [kind, setKind] = useState<FileKind | ''>('')
  const [revision, refresh] = useState(0)
  const [files, setFiles] = useState<SessionFile[]>()
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    setFiles(undefined)
    setError('')
    if (session.draft) return
    void listSessionFiles(session.id, kind, controller.signal).then(list => {
      if (!controller.signal.aborted) setFiles(list)
    }).catch(reason => {
      if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : '文件加载失败')
    })
    return () => controller.abort()
  }, [session.id, session.draft, kind, revision])
  if (session.draft) return <p>发送第一条消息后可查看会话文件。</p>
  return <section className="session-files" aria-label="会话文件">
    <div className="file-toolbar">
      <select aria-label="文件来源" value={kind} onChange={event => setKind(event.target.value as FileKind | '')}>
        <option value="">全部来源</option>
        {Object.entries(kinds).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
      </select>
      <UploadButton sessionId={session.id} label="上传文件" disabled={Boolean(session.archived)} onUploaded={() => { setKind('upload'); refresh(n => n + 1) }} />
      <button className="btn sm" type="button" aria-label="刷新文件" onClick={() => refresh(n => n + 1)}>刷新</button>
    </div>
    {!session.archived && <FileApprovals sessionId={session.id} onChanged={() => { setKind(''); refresh(n => n + 1) }} />}
    {error ? <div role="alert">{error} <button type="button" onClick={() => refresh(n => n + 1)}>重试</button></div>
      : !files ? <p role="status">文件加载中…</p>
      : files.length ? <FileRows files={files} renderMarkdown={renderMarkdown} />
      : <p>暂无文件</p>}
  </section>
}

export function MobileFiles({ session, renderMarkdown }: { session: Session; renderMarkdown: MarkdownRenderer }): React.ReactNode {
  const dialog = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)
  return <div className="mobile-files">
    <button type="button" className="btn sm" onClick={() => { dialog.current?.showModal(); setOpen(true) }}>文件</button>
    <dialog ref={dialog} aria-label="会话文件" onClose={() => setOpen(false)}>
      <div className="file-preview-heading"><b>文件</b><button type="button" aria-label="关闭文件" onClick={() => dialog.current?.close()}>×</button></div>
      {open && <SessionFiles session={session} renderMarkdown={renderMarkdown} />}
    </dialog>
  </div>
}
