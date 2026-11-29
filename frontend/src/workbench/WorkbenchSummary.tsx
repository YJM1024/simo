import { ErrorState, EmptyState, LoadingState, WorkbenchChart, formatTime, formatTokens } from '../components'
import type { PermissionState, Session, StatsBucket, StatsTotals } from '../types'

interface Props {
  totals: StatsTotals | null
  buckets: StatsBucket[]
  loading: boolean
  error: string
  permissions: PermissionState | null
  sessions: Session[]
  sessionLoading: boolean
  sessionError: string
  activeAt: Record<string, number>
  retry: () => void
  retrySessions: () => void
  open: (id: string) => void
}

export function WorkbenchSummary({
  totals,
  buckets,
  loading,
  error,
  permissions,
  sessions,
  sessionLoading,
  sessionError,
  activeAt,
  retry,
  retrySessions,
  open,
}: Props) {
  const live = sessions.filter((s) => !s.draft)
  const time = (s: Session) => activeAt[s.id] ?? s.createdAt
  const recent = [...live].sort((a, b) => time(b) - time(a)).slice(0, 6)
  const days = buckets.slice(-10)
  return (
    <>
      <div className="section-title">
        <h2>用量</h2>
        <span>当前实例</span>
      </div>
      {error ? (
        <ErrorState title="工作台加载失败" description={error} onRetry={retry} />
      ) : loading || !totals ? (
        <LoadingState label="统计加载中…" />
      ) : (
        <>
          <div className="grid-3">
            <div className="card">
              <span className="kicker">Token</span>
              <div className="metric">{formatTokens(totals.tokens)}</div>
              <p>
                消息 {totals.messages} 条 · 任务 {totals.tasks} 个
              </p>
            </div>
            <div className="card">
              <span className="kicker">会话</span>
              <div className="metric">{sessionLoading || sessionError ? '—' : live.length}</div>
              <p>{totals.messages} 条统计消息</p>
            </div>
            <div className="card">
              <span className="kicker">权限</span>
              <div className="metric">{permissions?.sandbox ?? '—'}</div>
              <p>{permissions ? '审批 ' + permissions.approval : '权限信息不可用'}</p>
            </div>
          </div>
          <div className="section-title">
            <h2>每日消息</h2>
            {days.length > 0 && <span>最近 {days.length} 天</span>}
          </div>
          {days.some((day) => day.messages > 0) ? (
            <WorkbenchChart buckets={days} />
          ) : (
            <EmptyState title="暂无统计数据" description="有消息后每日趋势会出现在这里。" />
          )}
        </>
      )}
      <div className="section-title">
        <h2>最近活动</h2>
        {!sessionError && !sessionLoading && <span>{recent.length} 个会话</span>}
      </div>
      {sessionError ? (
        <ErrorState title="最近活动加载失败" description={sessionError} onRetry={retrySessions} />
      ) : sessionLoading ? (
        <LoadingState label="最近活动加载中…" />
      ) : recent.length ? (
        <div className="list">
          {recent.map((session) => (
            <button key={session.id} className="row" type="button" onClick={() => open(session.id)}>
              <span className="kind">会话</span>
              <span className="title">{session.title}</span>
              <time className="time" dateTime={new Date(time(session)).toISOString()}>
                {formatTime(time(session))}
              </time>
            </button>
          ))}
        </div>
      ) : (
        <EmptyState title="暂无最近活动" description="新建或打开会话后会出现在这里。" />
      )}
    </>
  )
}
