import { watchViewBindings, watchViewList } from './view-events'
import { useEffect, useRef, useState } from 'react'
import { listSessionFiles } from '../fileApi'
import { BlockCard, ViewBlockContent } from './ViewBlock'
import {
  blockNames,
  executeViewAction,
  makeView,
  record,
  resolveArgs,
  viewRequest,
  type ActionBinding,
  type BindingResult,
  type Fields,
  type SessionFile,
  type ViewItem,
  type ViewSchema,
} from './view-model'

interface PageData {
  version: number
  schema: ViewSchema
  bindings: BindingResult[]
  versions: { version: number }[]
  files: SessionFile[]
  filesError: string
}
function errorText(error: unknown) {
  return error instanceof Error ? error.message : '视图加载失败'
}
function scoped(path: string, sessionId: string) {
  return path + '?sessionId=' + encodeURIComponent(sessionId)
}

async function loadPage(id: string, sessionId: string, signal: AbortSignal): Promise<PageData> {
  const path = '/api/views/' + encodeURIComponent(id)
  const get = <T,>(suffix: string) => viewRequest<T>(scoped(path + suffix, sessionId), { signal })
  const [page, state, history] = await Promise.all([
    get<{ version: number; sessionId: string; schema: ViewSchema }>(''),
    get<{ version: number; sessionId: string; bindings: BindingResult[] }>('/render-state'),
    get<{ versions: { version: number }[] }>('/versions'),
  ])
  if (page.sessionId !== sessionId || state.sessionId !== sessionId || page.version !== state.version)
    throw new Error('会话或视图版本已变化，请刷新视图')
  let files: SessionFile[] = []
  let filesError = ''
  if (page.schema.blocks.some((b) => b.type === 'image')) {
    try {
      files = await listSessionFiles(sessionId, '', signal)
    } catch (error) {
      if (signal.aborted) throw error
      filesError = errorText(error)
    }
  }
  return {
    version: page.version,
    schema: page.schema,
    bindings: state.bindings,
    versions: history.versions,
    files,
    filesError,
  }
}

function Editor({
  sessionId,
  onSaved,
  onCancel,
}: {
  sessionId: string
  onSaved: (id: string) => void
  onCancel: () => void
}) {
  const [name, setName] = useState(''),
    [selected, setSelected] = useState<string[]>(['kanban'])
  const [note, setNote] = useState(''),
    [question, setQuestion] = useState(''),
    [options, setOptions] = useState('继续,稍后')
  const [image, setImage] = useState(''),
    [files, setFiles] = useState<SessionFile[]>([]),
    [fileError, setFileError] = useState('')
  const wantImage = selected.includes('image')
  useEffect(() => {
    if (!wantImage) return
    const c = new AbortController()
    setFileError('')
    listSessionFiles(sessionId, '', c.signal)
      .then((v) => {
        if (!c.signal.aborted) setFiles(v.filter((f) => f.mime.startsWith('image/')))
      })
      .catch((err) => {
        if (!c.signal.aborted) setFileError(errorText(err))
      })
    return () => c.abort()
  }, [sessionId, wantImage])
  const [error, setError] = useState(''),
    [busy, setBusy] = useState(false)
  const busyRef = useRef(false)
  return (
    <form
      className="view-editor"
      aria-label="新建自定义视图"
      onSubmit={async (e) => {
        e.preventDefault()
        if (!name.trim() || !selected.length || busyRef.current) return
        busyRef.current = true
        setBusy(true)
        setError('')
        try {
          const response = await executeViewAction<{ pageId: string }>(sessionId, 'ui.set_view', {
            mode: 'create',
            reason: '在工作台创建会话视图',
            createdBy: 'user',
            schema: makeView(sessionId, name, selected, note, question, options, image),
          })
          onSaved(response.data.pageId)
        } catch (err) {
          setError(errorText(err))
        } finally {
          busyRef.current = false
          setBusy(false)
        }
      }}
    >
      <label>
        视图名称
        <input required maxLength={80} value={name} onChange={(e) => setName(e.target.value)} />
      </label>
      <fieldset>
        <legend>视图内容</legend>
        {Object.entries(blockNames).map(([type, label]) => (
          <label key={type}>
            <input
              type="checkbox"
              checked={selected.includes(type)}
              onChange={(e) =>
                setSelected((prev) => (e.target.checked ? [...prev, type] : prev.filter((x) => x !== type)))
              }
            />
            {label}
          </label>
        ))}
      </fieldset>
      {(selected.includes('text') || selected.includes('markdown')) && (
        <label>
          正文
          <textarea value={note} maxLength={8192} onChange={(e) => setNote(e.target.value)} />
        </label>
      )}
      {selected.includes('ask') && (
        <>
          <label>
            问题
            <input value={question} onChange={(e) => setQuestion(e.target.value)} maxLength={300} />
          </label>
          <label>
            选项（以逗号分隔）
            <input value={options} onChange={(e) => setOptions(e.target.value)} />
          </label>
        </>
      )}
      {wantImage && (
        <label>
          会话图片
          <select value={image} onChange={(e) => setImage(e.target.value)}>
            <option value="">未选择图片</option>
            {files.map((f) => (
              <option key={f.id} value={(f.kind === 'upload' ? 'attachment:' : 'artifact:') + f.id}>
                {f.name}
              </option>
            ))}
          </select>
          {fileError && <span role="alert">{fileError}</span>}
        </label>
      )}
      {error && <p role="alert">{error}</p>}
      <button className="btn" disabled={busy || !name.trim() || !selected.length}>
        保存视图
      </button>
      <button type="button" className="btn sm" disabled={busy} onClick={onCancel}>
        取消
      </button>
    </form>
  )
}

function ViewDetail({
  id,
  sessionId,
  goToChat,
  onChanged,
}: {
  id: string
  sessionId: string
  goToChat: (text: string) => void
  onChanged: () => void
}) {
  const [turn, setTurn] = useState(0),
    [page, setPage] = useState<PageData | null>(null),
    [loading, setLoading] = useState(true),
    [error, setError] = useState('')
  const [busy, setBusy] = useState(false),
    [actionError, setActionError] = useState(''),
    [notice, setNotice] = useState('')
  const [fileLink, setFileLink] = useState<{ href: string; download: boolean } | null>(null)
  const [version, setVersion] = useState(''),
    [rename, setRename] = useState<string | null>(null)
  const busyRef = useRef(false)
  useEffect(() => {
    const c = new AbortController()
    setLoading(true)
    setError('')
    loadPage(id, sessionId, c.signal)
      .then((v) => {
        if (!c.signal.aborted) {
          setPage(v)
          setVersion('')
        }
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(errorText(e))
      })
      .finally(() => {
        if (!c.signal.aborted) setLoading(false)
      })
    return () => c.abort()
  }, [id, sessionId, turn])
  useEffect(() => {
    if (!page) return
    return watchViewBindings(sessionId, id, page.schema.blocks, () => setTurn((t) => t + 1))
  }, [id, sessionId, page])
  async function run(name: string, args: Fields, description: string) {
    if (busyRef.current) return
    busyRef.current = true
    setBusy(true)
    setActionError('')
    setNotice('')
    setFileLink(null)
    try {
      const result = await executeViewAction<unknown>(sessionId, name, args)
      if (name === 'file.preview' || name === 'file.download') {
        const url = record(result.data).url
        if (typeof url !== 'string' || !/^\/api\/(?:uploads|artifacts)\/[^/]+/.test(url))
          throw new Error('文件地址不可用')
        setFileLink({ href: url, download: name === 'file.download' })
      }
      const output = ['task.get', 'session.get', 'workflow.get'].includes(name)
        ? JSON.stringify(result.data, null, 2)
        : ''
      setNotice(output || description)
      setRename(null)
      setTurn((t) => t + 1)
      if (name === 'ui.set_view' || name === 'ui.view.rollback') onChanged()
    } catch (e) {
      setActionError(errorText(e))
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }
  function invoke(blockId: string, action: ActionBinding, vars: Fields = {}) {
    try {
      const args = resolveArgs(action.args ?? {}, { ...vars, session: sessionId, page: id, viewer: 'user' })
      if (
        (action.confirm === 'always' || action.confirm === 'risk') &&
        !window.confirm('确认执行 ' + action.id + '？')
      )
        return
      void run(
        action.action,
        { ...args, source: { kind: 'view', pageId: id, blockId, actionId: action.id } },
        '动作已执行'
      )
    } catch (e) {
      setActionError(errorText(e))
    }
  }
  if (loading && !page) return <p role="status">视图内容加载中…</p>
  if (error || !page)
    return (
      <div role="alert">
        {error || '视图不存在'}{' '}
        <button type="button" className="btn sm" onClick={() => setTurn((t) => t + 1)}>
          重试视图
        </button>
      </div>
    )
  const { schema } = page
  const areaMap = new Map((schema.layout.areas ?? []).map((a) => [a.block, a]))
  const blocks = new Map(schema.blocks.map((b) => [b.id, b]))
  const sequence = areaMap.size
    ? [...areaMap.keys()].map((id) => blocks.get(id)).filter((b) => !!b)
    : schema.blocks
  const columns = schema.layout.kind === 'grid' ? Math.min(12, Math.max(1, schema.layout.columns || 1)) : 1
  return (
    <section aria-label="视图内容" className="view-detail">
      {loading && <p role="status">正在刷新视图…</p>}
      <div className="view-toolbar">
        <h3>{schema.title}</h3>
        <span>版本 {page.version}</span>
        <button type="button" className="btn sm" disabled={busy} onClick={() => setRename(schema.title)}>
          更名
        </button>
        <button type="button" className="btn sm" disabled={busy} onClick={() => setTurn((t) => t + 1)}>
          刷新视图
        </button>
      </div>
      {rename !== null && (
        <form
          onSubmit={(e) => {
            e.preventDefault()
            void run(
              'ui.set_view',
              {
                mode: 'patch',
                pageId: id,
                baseVersion: page.version,
                patch: { ops: [{ op: 'set_page_props', title: rename.trim() }] },
                reason: '修改视图名称',
                createdBy: 'user',
              },
              '视图已保存'
            )
          }}
        >
          <label>
            新名称
            <input required maxLength={80} value={rename} onChange={(e) => setRename(e.target.value)} />
          </label>
          <button disabled={busy || !rename.trim()}>保存更名</button>
          <button type="button" onClick={() => setRename(null)}>
            取消
          </button>
        </form>
      )}
      {page.versions.some((v) => v.version < page.version) && (
        <form
          className="view-toolbar"
          onSubmit={(e) => {
            e.preventDefault()
            if (version)
              void run(
                'ui.view.rollback',
                {
                  pageId: id,
                  baseVersion: page.version,
                  targetVersion: Number(version),
                  reason: '用户恢复历史版本',
                  createdBy: 'user',
                },
                '历史版本已恢复'
              )
          }}
        >
          <label>
            历史版本
            <select value={version} onChange={(e) => setVersion(e.target.value)}>
              <option value="">请选择</option>
              {page.versions
                .filter((v) => v.version < page.version)
                .map((v) => (
                  <option key={v.version} value={v.version}>
                    版本 {v.version}
                  </option>
                ))}
            </select>
          </label>
          <button disabled={!version || busy}>恢复版本</button>
        </form>
      )}
      {actionError && <p role="alert">{actionError}</p>}
      {notice && <output>{notice}</output>}
      {fileLink && (
        <a
          href={fileLink.href}
          download={fileLink.download || undefined}
          target="_blank"
          rel="noopener noreferrer"
        >
          {fileLink.download ? '下载文件' : '打开文件预览'}
        </a>
      )}
      <fieldset
        disabled={busy}
        className="view-grid"
        style={{ '--view-columns': columns } as React.CSSProperties}
      >
        {sequence.map((block) => (
          <BlockCard
            key={block.id}
            block={block}
            span={Math.max(1, Math.min(columns, areaMap.get(block.id)?.colSpan || columns))}
          >
            <ViewBlockContent
              block={block}
              binding={page.bindings.find((b) => b.blockId === block.id)}
              files={page.files}
              filesError={page.filesError}
              retryFiles={() => setTurn((t) => t + 1)}
              invoke={(a, v) => invoke(block.id, a, v)}
            />
          </BlockCard>
        ))}
      </fieldset>
      {schema.equivalence?.chatPrompt && (
        <button className="btn sm" type="button" onClick={() => goToChat(schema.equivalence!.chatPrompt!)}>
          在对话中继续
        </button>
      )}
    </section>
  )
}

export function CustomViews({
  sessionId,
  goToChat,
}: {
  sessionId: string
  goToChat: (text: string) => void
}) {
  const [views, setViews] = useState<ViewItem[]>([]),
    [id, setId] = useState(''),
    [editing, setEditing] = useState(false)
  const [refresh, setRefresh] = useState(0),
    [loading, setLoading] = useState(true),
    [error, setError] = useState('')
  useEffect(() => {
    const c = new AbortController()
    setLoading(true)
    setError('')
    viewRequest<{ views: ViewItem[] }>(scoped('/api/views', sessionId), { signal: c.signal })
      .then((result) => {
        if (!c.signal.aborted) {
          setViews(result.views)
          setId((current) => (result.views.some((v) => v.id === current) ? current : ''))
        }
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(errorText(e))
      })
      .finally(() => {
        if (!c.signal.aborted) setLoading(false)
      })
    return () => c.abort()
  }, [sessionId, refresh])
  useEffect(() => watchViewList(sessionId, () => setRefresh((n) => n + 1)), [sessionId])
  return (
    <section aria-label="自定义视图">
      <div className="section-title">
        <h2>自定义视图</h2>
        <div>
          <button
            type="button"
            className="btn sm"
            onClick={() => goToChat('请为当前会话创建一个自定义视图，展示')}
          >
            用对话设计
          </button>
          <button type="button" className="btn sm" onClick={() => setEditing(!editing)}>
            新建视图
          </button>
        </div>
      </div>
      {editing && (
        <Editor
          sessionId={sessionId}
          onCancel={() => setEditing(false)}
          onSaved={(id) => {
            setEditing(false)
            setId(id)
            setRefresh((r) => r + 1)
          }}
        />
      )}
      {loading ? (
        <p role="status">视图列表加载中…</p>
      ) : error ? (
        <p role="alert">
          {error}{' '}
          <button type="button" onClick={() => setRefresh((r) => r + 1)}>
            重试列表
          </button>
        </p>
      ) : views.length ? (
        <div className="view-toolbar" role="group" aria-label="会话视图">
          {views.map((v) => (
            <button
              type="button"
              className="btn sm"
              aria-pressed={id === v.id}
              key={v.id}
              onClick={() => setId(v.id)}
            >
              {v.title}
            </button>
          ))}
        </div>
      ) : (
        <p>当前会话还没有自定义视图。</p>
      )}
      {id && !error && (
        <ViewDetail
          key={id}
          id={id}
          sessionId={sessionId}
          goToChat={goToChat}
          onChanged={() => setRefresh((r) => r + 1)}
        />
      )}
    </section>
  )
}
