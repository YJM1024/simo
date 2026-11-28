import { ApiError } from './api'

export type FileKind = 'artifact' | 'upload' | 'workspace'
export interface BrowserFile {
  id: string
  name: string
  mime: string
  size: number
  createdAt: number
  previewUrl: string
  downloadUrl: string
}

export interface SessionFile extends BrowserFile {
  kind: FileKind
  source: Record<string, string>
}

export interface UploadedAttachment {
  id: string
  name: string
  mime: string
}

export function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  return bytes < 1024 * 1024 ? `${(bytes / 1024).toFixed(1)} KB` : `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

export function previewType(file: Pick<BrowserFile, 'mime' | 'name'>): 'pdf' | 'image' | 'markdown' | 'text' | 'download' {
  const mime = file.mime.toLowerCase().split(';')[0]
  if (mime === 'application/pdf' || /\.pdf$/i.test(file.name)) return 'pdf'
  if (mime.startsWith('image/')) return 'image'
  if (mime === 'text/markdown' || /\.(md|markdown)$/i.test(file.name)) return 'markdown'
  if (mime.startsWith('text/') || /\.(ts|tsx|js|jsx|json|py|go|css|sql|sh|toml|ya?ml)$/i.test(file.name)) return 'text'
  return 'download'
}

async function fileResponse(path: string, init?: RequestInit): Promise<Response> {
  let response: Response
  try {
    response = await fetch(path, init)
  } catch (error) {
    if (init?.signal?.aborted) throw error
    throw new ApiError('网络请求失败，请检查连接后重试')
  }
  if (response.ok) return response
  const body = await response.json().catch(() => ({}))
  const error = body?.error
  const message = typeof error === 'string' ? error : error?.message
  throw new ApiError(message || (response.status === 403 ? '没有访问文件的权限' : `文件请求失败（${response.status}）`), response.status)
}

export async function listSessionFiles(id: string, kind: FileKind | '', signal: AbortSignal): Promise<SessionFile[]> {
  const path = '/api/sessions/' + encodeURIComponent(id) + '/files' + (kind ? '?kind=' + kind : '')
  const response = await fileResponse(path, { signal })
  return (await response.json()).files
}

export async function uploadFiles(id: string, files: File[]): Promise<UploadedAttachment[]> {
  const body = new FormData()
  for (const file of files) body.append('file', file)
  const response = await fileResponse('/api/uploads?sessionId=' + encodeURIComponent(id), { method: 'POST', body })
  return (await response.json()).attachments
}

export async function readPreview(url: string, signal: AbortSignal): Promise<Blob> {
  return (await fileResponse(url, { signal })).blob()
}

export async function listUserDeliverables(offset: number, signal: AbortSignal): Promise<{ deliverables: BrowserFile[]; total: number; hasMore: boolean }> {
  const response = await fileResponse('/api/deliverables?limit=5&offset=' + offset, { signal })
  return response.json()
}

export interface FileApproval {
  id: string
  tool: string
  args: string
  status: string
}
const fileTools = new Set(['make_pdf', 'make_docx', 'make_xlsx', 'make_pptx', 'make_image'])

export async function listFileApprovals(sessionId: string, signal: AbortSignal): Promise<FileApproval[]> {
  const response = await fileResponse('/api/approvals?sessionId=' + encodeURIComponent(sessionId), { signal })
  const { approvals } = await response.json() as { approvals: FileApproval[] }
  return approvals.filter(approval => approval.status === 'pending' && fileTools.has(approval.tool))
}

export async function decideFileApproval(sessionId: string, id: string, allow: boolean): Promise<string> {
  const path = '/api/approvals/' + encodeURIComponent(id) + '?sessionId=' + encodeURIComponent(sessionId)
  const response = await fileResponse(path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ decision: allow ? 'allow_once' : 'deny' }),
  })
  const { result } = await response.json() as { result?: string }
  return result ?? ''
}
