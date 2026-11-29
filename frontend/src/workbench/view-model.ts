export type Fields = Record<string, unknown>

export interface ActionBinding {
  id: string
  action: string
  args?: Fields
  confirm?: string
}
export interface ViewBlock {
  id: string
  type: string
  props?: Fields
  data?: { action: string; args?: Fields; select?: string; refresh?: { on: string[]; maxEverySec?: number } }
  actions?: ActionBinding[]
}
export interface ViewSchema {
  schemaVersion: number
  title: string
  blocks: ViewBlock[]
  layout: { kind: string; columns?: number; areas?: { block: string; colSpan?: number }[] }
  equivalence?: { chatPrompt?: string }
}
export interface BindingResult {
  blockId: string
  status: string
  data?: unknown
  message?: string
}
export interface ViewItem {
  id: string
  title: string
  version: number
}
export type SessionFile = { id: string; name?: string; previewUrl?: string; mime?: string; kind?: string }

export function record(value: unknown): Fields {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? (value as Fields) : {}
}

export function valueText(value: unknown): string {
  if (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean')
    return String(value)
  if (Array.isArray(value)) return value.map(valueText).filter(Boolean).join('、')
  return ''
}

export function rowsOf(value: unknown): Fields[] {
  if (value == null) return []
  const object = record(value)
  const list = Array.isArray(value)
    ? value
    : ['items', 'tasks', 'messages', 'events', 'nodes', 'files', 'workflows']
        .map((key) => object[key])
        .find(Array.isArray)
  if (Array.isArray(list))
    return list.map((row) => (typeof row === 'object' && row !== null ? record(row) : { text: row }))
  return Object.keys(object).length ? [object] : []
}

export function displayName(row: Fields): string {
  return valueText(row.title ?? row.name ?? row.text ?? row.message ?? row.label ?? row.id)
}

export function resolveArgs(args: Fields, variables: Fields): Fields {
  function resolve(value: unknown): unknown {
    if (Array.isArray(value)) return value.map(resolve)
    if (value !== null && typeof value === 'object') {
      return Object.fromEntries(Object.entries(value).map(([key, val]) => [key, resolve(val)]))
    }
    if (typeof value !== 'string' || !value.startsWith('$')) return value
    const parts = value.slice(1).split('.')
    let current: unknown = variables
    for (const part of parts) {
      const fields = record(current)
      if (!Object.hasOwn(fields, part)) throw new Error('缺少动作所需的数据：' + value)
      current = fields[part]
    }
    return current
  }
  return record(resolve(args))
}

export async function viewRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, init)
  const body = await response.json().catch(() => ({}))
  if (!response.ok || body.ok === false) {
    const message = typeof body.error === 'string' ? body.error : body.error?.message
    throw new Error(
      message ||
        (response.status === 403 ? '没有权限查看或操作此视图' : '视图请求失败（' + response.status + '）')
    )
  }
  return body as T
}

export function executeViewAction<T>(sessionId: string, name: string, args: Fields): Promise<{ data: T }> {
  return viewRequest('/api/actions/' + encodeURIComponent(name), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...args, sessionId }),
  })
}

export const blockNames: Record<string, string> = {
  kanban: '任务看板',
  chat: '会话消息',
  deliverable: '会话文件',
  text: '文本',
  markdown: 'Markdown',
  table: '任务表格',
  progress: '任务进度',
  timeline: '会话时间线',
  dag: '任务依赖',
  image: '图片',
  form: '输入表单',
  ask: '选项问题',
  action: '会话详情',
}

export function makeView(
  sessionId: string,
  title: string,
  sections: string[],
  note = '',
  question = '',
  options = '',
  image = ''
) {
  const binding = (action: string) => ({
    action,
    args: { sessionId: '$session' },
    refresh: { on: action === 'chat.list' ? ['ws:message.created'] : ['ws:task.updated'], maxEverySec: 5 },
  })
  const send = (id: string, text: string) => ({ id, action: 'chat.send', args: { text } })
  const templates: Record<string, ViewBlock> = {
    chat: {
      id: 'chat',
      type: 'chat',
      props: { title: '会话消息', showComposer: true },
      data: binding('chat.list'),
      actions: [send('发送消息', '$field.text')],
    },
    kanban: {
      id: 'tasks',
      type: 'kanban',
      props: { title: '任务看板', columns: ['queued', 'running', 'done', 'failed'] },
      data: binding('task.list'),
    },
    deliverable: {
      id: 'files',
      type: 'deliverable',
      props: { title: '会话文件' },
      data: binding('file.list'),
      actions: [
        { id: '预览', action: 'file.preview', args: { id: '$row.id' } },
        { id: '下载', action: 'file.download', args: { id: '$row.id' } },
      ],
    },
    text: { id: 'note', type: 'text', props: { text: note } },
    markdown: { id: 'document', type: 'markdown', props: { markdown: note } },
    table: {
      id: 'table',
      type: 'table',
      props: {
        columns: [
          { key: 'title', label: '任务' },
          { key: 'status', label: '状态' },
        ],
        sortable: true,
      },
      data: binding('task.list'),
    },
    progress: {
      id: 'progress',
      type: 'progress',
      props: { title: '任务进度' },
      data: { ...binding('task.list'), select: 'items[0]' },
    },
    timeline: {
      id: 'timeline',
      type: 'timeline',
      props: { title: '会话时间线' },
      data: binding('chat.list'),
    },
    dag: { id: 'dependencies', type: 'dag', props: { showStatus: true }, data: binding('task.list') },
    image: { id: 'image', type: 'image', props: { alt: note || title, ...(image ? { src: image } : {}) } },
    form: {
      id: 'form',
      type: 'form',
      props: {
        fields: [{ id: 'text', type: 'textarea', label: '发送到本会话', required: true }],
        submitLabel: '提交',
      },
      actions: [send('提交', '$field.text')],
    },
    ask: {
      id: 'question',
      type: 'ask',
      props: {
        question: question || '下一步如何处理？',
        options: options
          .split(/[，,、]/)
          .map((x) => x.trim())
          .filter(Boolean)
          .slice(0, 5),
        allowCustom: true,
      },
      actions: [send('回复', '$selection')],
    },
    action: {
      id: 'details',
      type: 'action',
      props: { label: '查看会话详情' },
      actions: [{ id: '详情', action: 'session.get', args: { id: '$session' } }],
    },
  }
  const blocks = sections.map((key) => templates[key]).filter(Boolean)
  return {
    schemaVersion: 1,
    title: title.trim(),
    sessionId,
    layout: { kind: 'rows', areas: blocks.map((block) => ({ block: block.id })) },
    blocks,
    equivalence: {
      chatPrompt:
        '请在当前会话提供这些内容：' +
        sections
          .map((key) => blockNames[key])
          .filter(Boolean)
          .join('、') +
        '。任务按状态分组，文件列出可读取的名称，回复或表单内容发到本会话。',
      actionSequence: [
        ...new Set(
          blocks.flatMap((b) => [
            ...(b.data ? [b.data.action] : []),
            ...(b.actions ?? []).map((a) => a.action),
          ])
        ),
      ].map((action) => ({ action })),
    },
    meta: { createdBy: 'user' },
  }
}

/** Only use a preview URL returned by the current session's file index. */
export function sessionImage(ref: unknown, files: SessionFile[]): string | undefined {
  if (typeof ref !== 'string') return
  const match = /^(artifact|attachment):([^/?#]+)$/.exec(ref)
  if (!match) return
  const artifact = match[1] === 'artifact'
  const prefix = artifact ? 'file-artifact-' : 'file-upload-'
  const raw = match[2].startsWith(prefix) ? match[2].slice(prefix.length) : match[2]
  const file = files.find((f) => f.id === prefix + raw)
  if (!file?.previewUrl || !/^image\/(png|jpeg|gif|webp|avif|bmp)$/i.test(file.mime ?? '')) return
  let url: URL
  try {
    url = new URL(file.previewUrl, location.origin)
  } catch {
    return
  }
  const expected = artifact
    ? '/api/artifacts/' + encodeURIComponent(raw) + '/content'
    : '/api/uploads/' + encodeURIComponent(raw)
  if (url.origin === location.origin && url.pathname === expected) return url.pathname + url.search
}
