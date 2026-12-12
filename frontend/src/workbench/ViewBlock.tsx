import { useState, type FormEvent, type ReactNode } from 'react'
import { renderFileMarkdown } from '../components/library'
import {
  displayName,
  record,
  rowsOf,
  sessionImage,
  valueText,
  type ActionBinding,
  type BindingResult,
  type Fields,
  type SessionFile,
  type ViewBlock,
} from './view-model'

type Invoke = (action: ActionBinding, vars?: Fields) => void
const labels: Record<string, string> = {
  chat: '会话消息',
  form: '表单',
  ask: '问题',
  action: '操作',
  deliverable: '交付物',
  text: '文本',
  markdown: '文档',
  table: '表格',
  image: '图片',
  progress: '进度',
  timeline: '事件时间线',
  dag: '任务依赖',
  kanban: '任务看板',
}
const statuses: Record<string, string> = {
  queued: '待执行',
  pending: '待执行',
  blocked: '阻塞',
  running: '执行中',
  done: '已完成',
  failed: '失败',
  cancelled: '已取消',
  interrupted: '中断',
}

function Actions({ actions, invoke, row }: { actions: ActionBinding[]; invoke: Invoke; row?: Fields }) {
  return (
    <>
      {actions.map((action) => (
        <button
          key={action.id}
          type="button"
          className="btn sm"
          onClick={() => invoke(action, { row: row ?? {} })}
        >
          {action.id}
        </button>
      ))}
    </>
  )
}

function BlockForm({
  props,
  action,
  invoke,
  chat,
}: {
  props: Fields
  action?: ActionBinding
  invoke: Invoke
  chat?: boolean
}) {
  const fields = chat
    ? [{ id: 'text', type: 'textarea', label: '消息', required: true }]
    : rowsOf(props.fields).slice(0, 20)
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!action) return
    const input = new FormData(event.currentTarget)
    const values = Object.fromEntries(
      fields.map((field) => {
        const name = valueText(field.id ?? field.name ?? field.key)
        const raw = input.get(name)
        const value =
          field.type === 'checkbox'
            ? raw !== null
            : field.type === 'number' && raw !== null && raw !== ''
              ? Number(raw)
              : (raw ?? '')
        return [name, value]
      })
    )
    invoke(action, { field: values, selection: values.text })
  }
  return (
    <form className="view-fields" onSubmit={submit}>
      {fields.map((field) => {
        const name = valueText(field.id ?? field.name ?? field.key),
          type = valueText(field.type)
        const common = { name, required: field.required === true, defaultValue: valueText(field.default) }
        return (
          <label key={name}>
            {valueText(field.label ?? name)}
            {type === 'select' ? (
              <select {...common}>
                <option value="">请选择</option>
                {rowsOf(field.options).map((opt) => (
                  <option key={valueText(opt.value ?? opt.text)} value={valueText(opt.value ?? opt.text)}>
                    {valueText(opt.label ?? opt.text ?? opt.value)}
                  </option>
                ))}
              </select>
            ) : type === 'textarea' ? (
              <textarea {...common} maxLength={8192} />
            ) : type === 'checkbox' ? (
              <input
                name={name}
                type="checkbox"
                required={field.required === true}
                defaultChecked={field.default === true}
              />
            ) : (
              <input
                {...common}
                type={type === 'date' || type === 'number' ? type : 'text'}
                maxLength={8192}
              />
            )}
          </label>
        )
      })}
      <button className="btn sm" disabled={!action}>
        {valueText(props.submitLabel) || (chat ? '发送消息' : '提交')}
      </button>
    </form>
  )
}

function ViewTable({
  rows,
  props,
  actions,
  invoke,
}: {
  rows: Fields[]
  props: Fields
  actions: ActionBinding[]
  invoke: Invoke
}) {
  const [sort, setSort] = useState({ key: '', ascending: true })
  const [page, setPage] = useState(0)
  const configured = rowsOf(props.columns)
  const columns = configured.length
    ? configured.map((c) => ({
        key: valueText(c.key ?? c.field ?? c.text),
        title: valueText(c.label ?? c.key ?? c.field ?? c.text),
      }))
    : Object.keys(rows[0] ?? {})
        .filter((k) => typeof rows[0][k] !== 'object')
        .map((k) => ({ key: k, title: k }))
  const limit = Math.max(1, Math.min(100, Number(props.pageSize) || 20)),
    last = Math.max(0, Math.ceil(rows.length / limit) - 1),
    current = Math.min(page, last)
  const sorted = sort.key
    ? [...rows].sort(
        (a, b) =>
          valueText(a[sort.key]).localeCompare(valueText(b[sort.key]), 'zh', { numeric: true }) *
          (sort.ascending ? 1 : -1)
      )
    : rows
  if (!rows.length) return <p>暂无记录</p>
  return (
    <>
      <div className="view-table-scroll">
        <table>
          <thead>
            <tr>
              {columns.slice(0, 12).map((c) => (
                <th key={c.key}>
                  {props.sortable === true ? (
                    <button
                      type="button"
                      onClick={() => {
                        setSort({ key: c.key, ascending: sort.key !== c.key || !sort.ascending })
                        setPage(0)
                      }}
                    >
                      {c.title}
                    </button>
                  ) : (
                    c.title
                  )}
                </th>
              ))}
              {actions.length > 0 && <th>操作</th>}
            </tr>
          </thead>
          <tbody>
            {sorted.slice(current * limit, (current + 1) * limit).map((row, i) => (
              <tr key={valueText(row.id) || i}>
                {columns.slice(0, 12).map((c) => (
                  <td key={c.key}>{valueText(row[c.key])}</td>
                ))}
                {actions.length > 0 && (
                  <td>
                    <Actions actions={actions} invoke={invoke} row={row} />
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {last > 0 && (
        <nav aria-label="表格翻页">
          <button type="button" disabled={!current} onClick={() => setPage(current - 1)}>
            上一页
          </button>
          <span>
            {current + 1} / {last + 1}
          </span>
          <button type="button" disabled={current === last} onClick={() => setPage(current + 1)}>
            下一页
          </button>
        </nav>
      )}
    </>
  )
}

function Question({ props, action, invoke }: { props: Fields; action?: ActionBinding; invoke: Invoke }) {
  const [custom, setCustom] = useState('')
  return (
    <fieldset>
      <legend>{valueText(props.question)}</legend>
      {rowsOf(props.options).map((opt) => {
        const value = valueText(opt.value ?? opt.text ?? opt.id)
        return (
          <button
            key={value}
            type="button"
            className="btn sm"
            disabled={!action}
            onClick={() => action && invoke(action, { selection: value, field: { answer: value } })}
          >
            {valueText(opt.label) || value}
          </button>
        )
      })}
      {props.allowCustom === true && (
        <form
          onSubmit={(e) => {
            e.preventDefault()
            if (action && custom.trim())
              invoke(action, { selection: custom.trim(), field: { answer: custom.trim() } })
          }}
        >
          <label>
            其他回答
            <input value={custom} maxLength={8192} onChange={(e) => setCustom(e.target.value)} />
          </label>
          <button disabled={!action || !custom.trim()}>提交回答</button>
        </form>
      )}
    </fieldset>
  )
}

export function ViewBlockContent({
  block,
  binding,
  files,
  filesError,
  retryFiles,
  invoke,
}: {
  block: ViewBlock
  binding?: BindingResult
  files: SessionFile[]
  filesError?: string
  retryFiles?: () => void
  invoke: Invoke
}) {
  const props = block.props ?? {},
    actions = block.actions ?? [],
    data = binding?.data
  if (block.data && (!binding || binding.status !== 'ready'))
    return (
      <p role="status">
        {binding?.message || (binding?.status === 'denied' ? '此会话无权读取此块' : '此块的数据暂不可用')}
      </p>
    )
  const rows = rowsOf(data),
    text = valueText(data) || valueText(props.text),
    first = actions[0]
  const rowActions = (row: Fields) => <Actions actions={actions} invoke={invoke} row={row} />
  switch (block.type) {
    case 'text':
      return <p>{text || '暂无文本'}</p>
    case 'markdown':
      return (
        <div className="msg-text">{renderFileMarkdown(valueText(data) || valueText(props.markdown))}</div>
      )
    case 'ask':
      return <Question props={props} action={first} invoke={invoke} />
    case 'form':
      return <BlockForm props={props} action={first} invoke={invoke} />
    case 'action':
      return first ? (
        <button type="button" className="btn" onClick={() => invoke(first)}>
          {valueText(props.label) || first.id}
        </button>
      ) : (
        <p>暂无可用操作</p>
      )
    case 'table':
      return <ViewTable rows={rows} props={props} actions={actions} invoke={invoke} />
    case 'image': {
      const ref = props.src ?? record(data).src,
        image = sessionImage(ref, files),
        alt = valueText(props.alt) || '会话图片'
      if (ref && filesError) {
        return <div role="alert">
          <p>{alt} · {filesError}</p>
          <button type="button" className="btn sm" onClick={retryFiles}>重试读取图片</button>
        </div>
      }
      return image ? (
        <a href={image} target="_blank" rel="noopener noreferrer">
          <img src={image} alt={alt} style={{ objectFit: props.fit === 'cover' ? 'cover' : 'contain' }} />
        </a>
      ) : (
        <p>{alt} · 无可用图片</p>
      )
    }
    case 'progress': {
      const row = rows[0] ?? {},
        raw = typeof data === 'number' ? data : (row.progress ?? row.percent)
      if (typeof raw !== 'number' || !Number.isFinite(raw)) return <p>暂无进度</p>
      const pct = Math.min(100, Math.max(0, raw))
      return (
        <>
          <progress aria-label={valueText(props.title) || '任务进度'} max="100" value={pct} />
          <span>{pct}%</span>
          {rowActions(row)}
        </>
      )
    }
    case 'kanban': {
      const group = props.groupBy === 'owner' ? 'owner' : 'status',
        key = (r: Fields) => valueText(r[group]) || '未分组'
      const columns = [
        ...new Set([...(Array.isArray(props.columns) ? props.columns.map(valueText) : []), ...rows.map(key)]),
      ]
      return columns.length ? (
        <div className="view-board">
          {columns.map((col) => (
            <section key={col}>
              <h5>{statuses[col] || col}</h5>
              <ul>
                {rows
                  .filter((r) => key(r) === col)
                  .map((r, i) => (
                    <li key={valueText(r.id) || i}>
                      {displayName(r)}
                      {rowActions(r)}
                    </li>
                  ))}
              </ul>
            </section>
          ))}
        </div>
      ) : (
        <p>暂无任务</p>
      )
    }
    case 'chat':
      return (
        <>
          <ol>
            {rows.slice(-200).map((r, i) => (
              <li key={valueText(r.id) || i}>
                {valueText(r.sender ?? r.role)} {valueText(r.text ?? r.content)}
              </li>
            ))}
          </ol>
          {!rows.length && <p>暂无消息</p>}
          {props.showComposer === true && (
            <BlockForm
              props={props}
              chat
              action={actions.find((a) => a.action === 'chat.send' || a.action === 'chat.reply')}
              invoke={invoke}
            />
          )}
        </>
      )
    case 'deliverable':
      return rows.length ? (
        <ul>
          {rows.map((r, i) => (
            <li key={valueText(r.id) || i}>
              {displayName(r)} {valueText(r.size)} {rowActions(r)}
            </li>
          ))}
        </ul>
      ) : (
        <p>暂无交付物</p>
      )
    case 'timeline':
      return rows.length ? (
        <ol>
          {rows.slice(0, Number(props.maxItems) || 100).map((r, i) => (
            <li key={valueText(r.id) || i}>
              {displayName(r) || valueText(r.type)} {valueText(r.at ?? r.createdAt)}
            </li>
          ))}
        </ol>
      ) : (
        <p>暂无事件</p>
      )
    case 'dag': {
      const graphRows = rowsOf(
        record(data).nodes ?? record(data).tasks ?? record(record(data).plan).tasks ?? data
      )
      return graphRows.length ? (
        <ol aria-label="任务依赖列表">
          {graphRows.map((r, i) => (
            <li key={valueText(r.id) || i}>
              {displayName(r)}{' '}
              {props.showStatus !== false && (statuses[valueText(r.status)] || valueText(r.status))}
              {valueText(r.dependsOn ?? r.depends) && (
                <span> · 依赖 {valueText(r.dependsOn ?? r.depends)}</span>
              )}
              {rowActions(r)}
            </li>
          ))}
        </ol>
      ) : (
        <p>暂无依赖节点</p>
      )
    }
    default:
      return <p>此视图块暂不支持。</p>
  }
}

export function BlockCard({
  block,
  children,
  span,
}: {
  block: ViewBlock
  children: ReactNode
  span: number
}) {
  return (
    <article
      className="view-block card"
      data-block-type={block.type}
      style={{ '--view-span': span } as React.CSSProperties}
    >
      <h4>{valueText(block.props?.title) || labels[block.type] || block.type}</h4>
      {children}
    </article>
  )
}
