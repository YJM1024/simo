import React, { useEffect, useState } from 'react'
import { request } from '../api'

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
      setError(cause instanceof Error ? cause.message : '读取调度失败')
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
      setNotice('定时任务已创建')
      await refresh()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '创建失败')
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
        setNotice('已触发运行；执行结果会显示在最近状态中')
      } else if (action === 'delete') {
        await request(`/api/schedules/${encodeURIComponent(id)}`, { method: 'DELETE' })
        setNotice('定时任务已删除')
      } else {
        await request(`/api/schedules/${encodeURIComponent(id)}`, {
          method: 'PATCH',
          body: JSON.stringify({ enabled: !enabled }),
        })
        setNotice(enabled ? '已暂停' : '已启用')
      }
      await refresh()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '操作失败')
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
      setNotice('定时任务已更新')
      await refresh()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '更新失败')
    } finally {
      setBusy(false)
    }
  }

  function renderEditForm(item: Schedule) {
    if (editing?.id !== item.id) return null

    return (
      <form className="schedule-edit" onSubmit={saveEdit}>
        <label>
          名称
          <input
            value={editing.title}
            onChange={event => setEditing({ ...editing, title: event.target.value })}
            required
          />
        </label>
        <label>
          执行内容
          <textarea
            value={editing.prompt}
            onChange={event => setEditing({ ...editing, prompt: event.target.value })}
            required
          />
        </label>
        <label>
          时区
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
          规则值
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
        <button className="btn sm" disabled={busy}>保存修改</button>
        <button className="btn sm" type="button" onClick={() => setEditing(null)}>
          取消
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
            下次运行：{item.nextRunAt ? new Date(item.nextRunAt).toLocaleString() : '已暂停 / 无下次运行'}
          </p>
          <p>
            最近执行：{item.lastRunAt ? new Date(item.lastRunAt).toLocaleString() : '尚未运行'}
            {' · '}状态：{item.lastStatus || '—'} · 已运行 {item.runCount} 次
          </p>
          {item.lastStatus === 'failed' && (
            <div className="schedule-failure" role="alert">
              <span>最近一次执行失败，通知已写入关联会话。可重试或查看执行通知。</span>
              {onOpenSession && (
                <button
                  type="button"
                  className="btn sm"
                  onClick={() => onOpenSession(item.sessionId)}
                >
                  查看执行通知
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
            {item.lastStatus === 'failed' ? '重试' : '立即运行'}
          </button>
          <button
            type="button"
            className="btn sm"
            disabled={busy}
            onClick={() => void mutate(item.id, 'toggle', item.enabled)}
          >
            {item.enabled ? '暂停' : '启用'}
          </button>
          <button
            type="button"
            className="btn sm"
            disabled={busy}
            onClick={() => setEditing(item)}
          >
            编辑
          </button>
          <button
            type="button"
            className="btn sm danger"
            disabled={busy}
            onClick={() => {
              if (window.confirm(`删除“${item.title}”？`)) void mutate(item.id, 'delete')
            }}
          >
            删除
          </button>
        </div>
      </article>
    )
  }

  return (
    <section className="schedule-dashboard" aria-label="调度任务">
      <header>
        <div>
          <h1>调度</h1>
          <p>管理定时任务、下次运行时间与执行状态。时间使用指定的 IANA 时区。</p>
        </div>
        <button type="button" className="btn sm" onClick={() => void refresh()} disabled={loading}>
          刷新
        </button>
      </header>
      {notice && <p role="status" className="notice-text">{notice}</p>}
      {error && (
        <p role="alert" className="err-text">
          {error}
          <button type="button" onClick={() => void refresh()}>重试</button>
        </p>
      )}
      <form className="schedule-form" onSubmit={create}>
        <h2>新建定时任务</h2>
        <label>
          名称
          <input required value={title} onChange={event => setTitle(event.target.value)} maxLength={120} />
        </label>
        <label>
          执行内容
          <textarea required value={prompt} onChange={event => setPrompt(event.target.value)} rows={3} />
        </label>
        <div className="schedule-form-row">
          <label>
            重复规则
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
              <option value="once">单次</option>
              <option value="interval">间隔</option>
              <option value="daily">每天</option>
              <option value="weekly">每周</option>
              <option value="cron">Cron</option>
            </select>
          </label>
          <label>
            规则值
            <input
              required
              value={expr}
              onChange={event => setExpr(event.target.value)}
              aria-describedby="schedule-rule-help"
            />
          </label>
          <label>
            时区
            <input required value={timezone} onChange={event => setTimezone(event.target.value)} />
          </label>
        </div>
        <small id="schedule-rule-help">
          单次：RFC3339；间隔：秒数；每天：HH:MM；每周：星期序号 HH:MM；Cron：分 时 日 月 周。
        </small>
        <button className="btn primary" disabled={busy}>
          {busy ? '处理中…' : '创建任务'}
        </button>
      </form>
      <div className="schedule-list">
        <h2>任务列表</h2>
        {loading ? (
          <p role="status">正在加载调度…</p>
        ) : items.length === 0 ? (
          <p>暂无定时任务</p>
        ) : (
          items.map(renderSchedule)
        )}
      </div>
    </section>
  )
}
