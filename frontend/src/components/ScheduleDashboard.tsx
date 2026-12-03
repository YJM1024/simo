import React, { useEffect, useState } from 'react'
import { request } from '../api'
import { useAppPreferences } from '../preferences'

type Trigger = {
  type: 'once' | 'interval' | 'daily' | 'weekly' | 'cron'
  expr: string
  timezone: string
}

type Schedule = {
  id: string
  sessionId: string
  title: string
  trigger: Trigger
  prompt: string
  enabled: boolean
  nextRunAt: number
  lastRunAt: number
  lastStatus: string
  runCount: number
}

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

export function ScheduleDashboard({
  sessionId,
  onOpenSession,
}: {
  sessionId: string
  onOpenSession?: (sessionId: string) => void
}): React.ReactNode {
  const english = useAppPreferences().language === 'en-US'
  const text = (zh: string, en: string): string => english ? en : zh
  const [items, setItems] = useState<Schedule[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [title, setTitle] = useState('')
  const [prompt, setPrompt] = useState('')
  const [type, setType] = useState<Trigger['type']>('daily')
  const [expr, setExpr] = useState('09:00')
  const [timezone, setTimezone] = useState(zone)
  const [notice, setNotice] = useState('')
  const [editing, setEditing] = useState<Schedule | null>(null)

  async function refresh() {
    setLoading(true)
    setError('')
    try {
      const data = await request<{ schedules?: Schedule[] }>('/api/schedules')
      setItems(data.schedules ?? [])
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : text('读取调度失败', 'Could not load schedules.'))
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void refresh()
  }, [])

  useEffect(() => {
    const timer = window.setInterval(() => {
      void request<{ schedules?: Schedule[] }>('/api/schedules')
        .then(data => setItems(data.schedules ?? []))
        .catch(() => undefined)
    }, 5000)
    return () => window.clearInterval(timer)
  }, [])

  async function create(event: React.FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await request('/api/schedules', {
        method: 'POST',
        body: JSON.stringify({
          sessionId,
          title: title.trim(),
          prompt: prompt.trim(),
          trigger: { type, expr: type === 'interval' ? Number(expr) : expr, timezone },
          enabled: true,
        }),
      })
      setTitle('')
      setPrompt('')
      setNotice(text('定时任务已创建', 'Scheduled task created.'))
      await refresh()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : text('创建失败', 'Could not create the scheduled task.'))
    } finally {
      setBusy(false)
    }
  }

  async function mutate(id: string, action: 'run-now' | 'toggle' | 'delete', enabled?: boolean) {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      if (action === 'run-now') {
        await request(`/api/schedules/${encodeURIComponent(id)}/run-now`, { method: 'POST' })
        setNotice(text('已触发运行；执行结果会显示在最近状态中', 'Run started. The result will appear in the latest status.'))
      } else if (action === 'delete') {
        await request(`/api/schedules/${encodeURIComponent(id)}`, { method: 'DELETE' })
        setNotice(text('定时任务已删除', 'Scheduled task deleted.'))
      } else {
        await request(`/api/schedules/${encodeURIComponent(id)}`, {
          method: 'PATCH',
          body: JSON.stringify({ enabled: !enabled }),
        })
        setNotice(enabled ? text('已暂停', 'Paused.') : text('已启用', 'Enabled.'))
      }
      await refresh()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : text('操作失败', 'The operation failed.'))
    } finally {
      setBusy(false)
    }
  }

  async function saveEdit(event: React.FormEvent) {
    event.preventDefault()
    if (!editing) return
    setBusy(true)
    setError('')
    try {
      await request(`/api/schedules/${encodeURIComponent(editing.id)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          title: editing.title,
          prompt: editing.prompt,
          trigger: editing.trigger,
        }),
      })
      setEditing(null)
      setNotice(text('定时任务已更新', 'Scheduled task updated.'))
      await refresh()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : text('更新失败', 'Could not update the scheduled task.'))
    } finally {
      setBusy(false)
    }
  }

  function renderEditForm(item: Schedule) {
    if (editing?.id !== item.id) return null

    return (
      <form className="schedule-edit" onSubmit={saveEdit}>
        <label>
          {text('名称', 'Name')}
          <input
            value={editing.title}
            onChange={event => setEditing({ ...editing, title: event.target.value })}
            required
          />
        </label>
        <label>
          {text('执行内容', 'Instructions')}
          <textarea
            value={editing.prompt}
            onChange={event => setEditing({ ...editing, prompt: event.target.value })}
            required
          />
        </label>
        <label>
          {text('时区', 'Time zone')}
          <input
            value={editing.trigger.timezone}
            onChange={event =>
              setEditing({
                ...editing,
                trigger: { ...editing.trigger, timezone: event.target.value },
              })
            }
            required
          />
        </label>
        <label>
          {text('规则值', 'Rule value')}
          <input
            value={editing.trigger.expr}
            onChange={event =>
              setEditing({
                ...editing,
                trigger: { ...editing.trigger, expr: event.target.value },
              })
            }
            required
          />
        </label>
        <button className="btn sm" disabled={busy}>{text('保存修改', 'Save changes')}</button>
        <button className="btn sm" type="button" onClick={() => setEditing(null)}>
          {text('取消', 'Cancel')}
        </button>
      </form>
    )
  }

  function renderSchedule(item: Schedule) {
    return (
      <article key={item.id} className="schedule-card">
        <div className="schedule-card-main">
          <h3>{item.title}</h3>
          <p>{item.trigger.type} · {item.trigger.expr} · {item.trigger.timezone || 'UTC'}</p>
          <p>
            {text('下次运行：', 'Next run: ')}{item.nextRunAt ? new Date(item.nextRunAt).toLocaleString(english ? 'en-US' : 'zh-CN') : text('已暂停 / 无下次运行', 'Paused / no upcoming run')}
          </p>
          <p>
            {text('最近执行：', 'Last run: ')}{item.lastRunAt ? new Date(item.lastRunAt).toLocaleString(english ? 'en-US' : 'zh-CN') : text('尚未运行', 'Never run')}
            {' · '}{text('状态：', 'Status: ')}{item.lastStatus || '—'} · {text('已运行 ', 'Ran ')}{item.runCount}{text(' 次', ' times')}
          </p>
          {item.lastStatus === 'failed' && (
            <div className="schedule-failure" role="alert">
              <span>{text('最近一次执行失败，通知已写入关联会话。可重试或查看执行通知。', 'The latest run failed. A notice was added to the linked session. Retry or review the notice.')}</span>
              {onOpenSession && (
                <button
                  type="button"
                  className="btn sm"
                  onClick={() => onOpenSession(item.sessionId)}
                >
                  {text('查看执行通知', 'View run notice')}
                </button>
              )}
            </div>
          )}
          <p className="schedule-prompt">{item.prompt}</p>
          {renderEditForm(item)}
        </div>
        <div className="schedule-actions">
          <button
            type="button"
            className="btn sm"
            disabled={busy}
            onClick={() => void mutate(item.id, 'run-now')}
          >
            {item.lastStatus === 'failed' ? text('重试', 'Retry') : text('立即运行', 'Run now')}
          </button>
          <button
            type="button"
            className="btn sm"
            disabled={busy}
            onClick={() => void mutate(item.id, 'toggle', item.enabled)}
          >
            {item.enabled ? text('暂停', 'Pause') : text('启用', 'Enable')}
          </button>
          <button
            type="button"
            className="btn sm"
            disabled={busy}
            onClick={() => setEditing(item)}
          >
            {text('编辑', 'Edit')}
          </button>
          <button
            type="button"
            className="btn sm danger"
            disabled={busy}
            onClick={() => {
              if (window.confirm(text(`删除“${item.title}”？`, `Delete “${item.title}”?`))) void mutate(item.id, 'delete')
            }}
          >
            {text('删除', 'Delete')}
          </button>
        </div>
      </article>
    )
  }

  return (
    <section className="schedule-dashboard" aria-label={text('调度任务', 'Scheduled tasks')}>
      <header>
        <div>
          <h1>{text('调度', 'Schedules')}</h1>
          <p>{text('管理定时任务、下次运行时间与执行状态。时间使用指定的 IANA 时区。', 'Manage scheduled tasks, their next run, and execution status. Times use the selected IANA time zone.')}</p>
        </div>
        <button type="button" className="btn sm" onClick={() => void refresh()} disabled={loading}>
          {text('刷新', 'Refresh')}
        </button>
      </header>
      {notice && <p role="status" className="notice-text">{notice}</p>}
      {error && (
        <p role="alert" className="err-text">
          {error}
          <button type="button" onClick={() => void refresh()}>{text('重试', 'Retry')}</button>
        </p>
      )}
      <form className="schedule-form" onSubmit={create}>
        <h2>{text('新建定时任务', 'Create scheduled task')}</h2>
        <label>
          {text('名称', 'Name')}
          <input required value={title} onChange={event => setTitle(event.target.value)} maxLength={120} />
        </label>
        <label>
          {text('执行内容', 'Instructions')}
          <textarea required value={prompt} onChange={event => setPrompt(event.target.value)} rows={3} />
        </label>
        <div className="schedule-form-row">
          <label>
            {text('重复规则', 'Repeat rule')}
            <select
              value={type}
              onChange={event => {
                const value = event.target.value as Trigger['type']
                setType(value)
                setExpr(
                  value === 'daily' ? '09:00'
                    : value === 'weekly' ? '1 09:00'
                      : value === 'cron' ? '0 9 * * *'
                        : value === 'interval' ? '3600'
                          : new Date(Date.now() + 3600000).toISOString(),
                )
              }}
            >
              <option value="once">{text('单次', 'Once')}</option>
              <option value="interval">{text('间隔', 'Interval')}</option>
              <option value="daily">{text('每天', 'Daily')}</option>
              <option value="weekly">{text('每周', 'Weekly')}</option>
              <option value="cron">Cron</option>
            </select>
          </label>
          <label>
            {text('规则值', 'Rule value')}
            <input
              required
              value={expr}
              onChange={event => setExpr(event.target.value)}
              aria-describedby="schedule-rule-help"
            />
          </label>
          <label>
            {text('时区', 'Time zone')}
            <input required value={timezone} onChange={event => setTimezone(event.target.value)} />
          </label>
        </div>
        <small id="schedule-rule-help">
          {text('单次：RFC3339；间隔：秒数；每天：HH:MM；每周：星期序号 HH:MM；Cron：分 时 日 月 周。', 'Once: RFC3339; interval: seconds; daily: HH:MM; weekly: weekday number and HH:MM; Cron: minute hour day month weekday.')}
        </small>
        <button className="btn primary" disabled={busy}>
          {busy ? text('处理中…', 'Working…') : text('创建任务', 'Create task')}
        </button>
      </form>
      <div className="schedule-list">
        <h2>{text('任务列表', 'Task list')}</h2>
        {loading ? (
          <p role="status">{text('正在加载调度…', 'Loading schedules…')}</p>
        ) : items.length === 0 ? (
          <p>{text('暂无定时任务', 'No scheduled tasks yet.')}</p>
        ) : (
          items.map(renderSchedule)
        )}
      </div>
    </section>
  )
}
