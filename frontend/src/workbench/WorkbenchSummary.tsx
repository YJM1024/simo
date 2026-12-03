import { ErrorState, EmptyState, LoadingState, WorkbenchChart, formatTime, formatTokens } from '../components'
import { useAppPreferences } from '../preferences'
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
  const english = useAppPreferences().language === 'en-US'
  const text = (zh: string, en: string): string => english ? en : zh
  const live = sessions.filter((s) => !s.draft)
  const time = (s: Session) => activeAt[s.id] ?? s.createdAt
  const recent = [...live].sort((a, b) => time(b) - time(a)).slice(0, 6)
  const days = buckets.slice(-10)
  return (
    <>
      <div className="section-title">
        <h2>{text('用量', 'Usage')}</h2>
        <span>{text('当前实例', 'This instance')}</span>
      </div>
      {error ? (
        <ErrorState title={text('工作台加载失败', 'Workbench could not load')} description={error} onRetry={retry} />
      ) : loading || !totals ? (
        <LoadingState label={text('统计加载中…', 'Loading statistics…')} />
      ) : (
        <>
          <div className="grid-3">
            <div className="card">
              <span className="kicker">Token</span>
              <div className="metric">{formatTokens(totals.tokens)}</div>
              <p>
                {english ? `Messages ${totals.messages} · Tasks ${totals.tasks}` : `消息 ${totals.messages} 条 · 任务 ${totals.tasks} 个`}
              </p>
            </div>
            <div className="card">
              <span className="kicker">{text('会话', 'Sessions')}</span>
              <div className="metric">{sessionLoading || sessionError ? '—' : live.length}</div>
              <p>{totals.messages}{text(' 条统计消息', ' messages counted')}</p>
            </div>
            <div className="card">
              <span className="kicker">{text('权限', 'Permissions')}</span>
              <div className="metric">{permissions?.sandbox ?? '—'}</div>
              <p>{permissions ? text('审批 ', 'Approval ') + permissions.approval : text('权限信息不可用', 'Permission information unavailable')}</p>
            </div>
          </div>
          <div className="section-title">
            <h2>{text('每日消息', 'Messages by day')}</h2>
            {days.length > 0 && <span>{english ? `Last ${days.length} days` : `最近 ${days.length} 天`}</span>}
          </div>
          {days.some((day) => day.messages > 0) ? (
            <WorkbenchChart buckets={days} />
          ) : (
            <EmptyState title={text('暂无统计数据', 'No statistics for this period')} description={text('有消息后每日趋势会出现在这里。', 'Daily trends will appear after messages are available.')} />
          )}
        </>
      )}
      <div className="section-title">
        <h2>{text('最近活动', 'Recent activity')}</h2>
        {!sessionError && !sessionLoading && <span>{english ? `${recent.length} sessions` : `${recent.length} 个会话`}</span>}
      </div>
      {sessionError ? (
        <ErrorState title={text('最近活动加载失败', 'Recent activity could not load')} description={sessionError} onRetry={retrySessions} />
      ) : sessionLoading ? (
        <LoadingState label={text('最近活动加载中…', 'Loading recent activity…')} />
      ) : recent.length ? (
        <div className="list">
          {recent.map((session) => (
            <button key={session.id} className="row" type="button" onClick={() => open(session.id)}>
              <span className="kind">{text('会话', 'Session')}</span>
              <span className="title">{session.title}</span>
              <time className="time" dateTime={new Date(time(session)).toISOString()}>
                {formatTime(time(session))}
              </time>
            </button>
          ))}
        </div>
      ) : (
        <EmptyState title={text('暂无最近活动', 'No recent activity')} description={text('新建或打开会话后会出现在这里。', 'New or opened sessions will appear here.')} />
      )}
    </>
  )
}
