import {publishViewChange} from './workbench/view-events'
import { CustomViews } from './workbench/CustomViews'
import { WorkbenchSummary } from './workbench/WorkbenchSummary'
import { WorkbenchDeliverables } from './components/WorkbenchDeliverables'
import { TeamHub } from './components/TeamHub'
import { renderFileMarkdown } from './components'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import {
  connectEvents,
  ApiError,
  type ChatEvents,
  archiveSession,
  confirmTaskPlan,
  createSessionDraft,
  decideTaskConfirmation,
  getArtifactContent,
  getSessionDeliverables,
  getTaskDetail,
  getTaskGraph,
  listSessionTasks,
  changeTaskState,
  markSessionRead,
  resumeTask,
  rejectTaskPlan,
  unarchiveSession,
  getPermissions,
  getAllSessionMessages,
  getMetrics,
  getSpecProjection,
  getStats,
  listMessages,
  listSessions,
  peekSpecProjection,
  pinSession,
  renameSession,
  sendChat,
  submitCardAction,
  unpinSession,
} from './api'
import type { Card, DeliverableGroup, Message, PermissionState, Session, StatsBucket, StatsTotals, TaskCounts, TaskDetailPayload, TaskEvent, TaskFile, TaskGraphPayload, TaskView } from './types'
import { publishTabSync, tabId, useTabSync, winsTabSyncTiebreak } from './tabsync'
import { compareMessages, mergeMessagePage } from './messageOrder'
import { appendTrace, mergeTaskStep, mergeTaskStepView, mergeTaskView, preferTaskSnapshot, TaskEventLog } from './taskEvents'
import { recordTaskDeadlineReminder, taskWithDeadlineReminder, type TaskDeadlineReminders } from './taskDeadline'
import { normalizeTaskDetail, normalizeTaskGraph, normalizeTaskView, normalizeTrace } from './taskData'
import { MemoryEntry } from './memory/MemoryEntry'
import { SessionFollowups, type FollowupLocation } from './components/SessionFollowups'
import { ScheduleDashboard } from './components/ScheduleDashboard'
import { SettingsAndSystem, ToolsCapabilities } from './components/SystemConsole'
import { applyPreferences, readPreferences, useAppPreferences } from './preferences'
import { decodeUIState, dismissedThemeRevision, dismissThemeRevision, getUIState, type UIPage as Page, type UIState } from './uiCommands'
import { Composer, ConversationPanel, EmptyState, ErrorState, Icon, MessageItem, MetricsDashboard, RightPanel, Segmented, Sidebar, StatusBar, TimelineGroups, readInspCollapsed, saveInspCollapsed, type MessageTaskInfo, type RightTab, type RightTaskGroup, type TaskFilter } from './components'

/** 底部全局汇总的刷新节流窗口：窗口内连续到达的消息事件合并成一次 GET /api/stats。 */
const STATS_REFRESH_THROTTLE_MS = 1000

/** 主会话 id：没有可恢复的会话（从未选过、已删除或已归档）时的兜底。 */
const MAIN_SESSION_ID = 'main'

const TASK_PROGRESS_POLL_MS = 4000

type RightForegroundRead = {
  first: boolean
  status: 'pending' | 'ready' | 'failed'
  refreshAfterSuccess: boolean
}

function newRightReads() {
  return { sequence: 0, latest: new Map<RightTaskGroup | undefined, number>(), snapshotSequence: 0, taskLimit: 3, foreground: null as RightForegroundRead | null }
}

function metricsLoadErrorMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) return '当前账号没有查看指标的权限。'
  if (error instanceof ApiError && error.status === 0) return '网络连接失败，请检查连接后重试。'
  return '指标服务暂不可用，请稍后重试。'
}

/**
 * 本标签上次的 active 会话，存 localStorage 供跨标签共享同一份：
 * 刷新后恢复它，而不是重置回主会话；挂载恢复不广播，避免把其它标签的 active 拉走。
 */
export const ACTIVE_SESSION_KEY = 'simo.active-session'

function readActiveSession(): string | null {
  try {
    return window.localStorage.getItem(ACTIVE_SESSION_KEY) || null
  } catch {
    return null
  }
}

function saveActiveSession(id: string): void {
  try {
    if (id) window.localStorage.setItem(ACTIVE_SESSION_KEY, id)
    else window.localStorage.removeItem(ACTIVE_SESSION_KEY)
  } catch {
    // 隐私模式或存储被禁用：退化为只保留内存状态，不影响会话切换本身。
  }
}

function flattenTree(roots: Session[]): Session[] {
  const result: Session[] = []
  const seen = new Set<string>()
  const walk = (nodes: Session[]): void => {
    for (const node of nodes) {
      if (seen.has(node.id)) continue
      seen.add(node.id)
      result.push(node)
      walk(node.children ?? [])
    }
  }
  walk(roots)
  return result
}

/**
 * /api/sessions/tree 同时返回平铺的 sessions 数组与嵌套 tree，同一会话可能在两处各出现一次；
 * 渲染前按 id 去重（先出现者优先，子树跟随先出现者），避免侧栏出现重复行与重复计数。
 */
function dedupeTree(roots: Session[]): Session[] {
  const seen = new Set<string>()
  const walk = (nodes: Session[]): Session[] => {
    const next: Session[] = []
    for (const node of nodes) {
      if (seen.has(node.id)) continue
      seen.add(node.id)
      const children = node.children ? walk(node.children) : node.children
      next.push(children === node.children ? node : { ...node, children })
    }
    return next
  }
  return walk(roots)
}

/** 平铺列表（搜索结果）按 id 去重，保留首次出现。 */
function dedupeSessions(list: Session[]): Session[] {
  const seen = new Set<string>()
  return list.filter((session) => {
    if (seen.has(session.id)) return false
    seen.add(session.id)
    return true
  })
}

type UnreadPosition = { at: number; order: number }
type UnreadMark = { revision: number; hasUnread: boolean }
type UnreadHistory = { unread?: UnreadPosition; read?: UnreadPosition; unreadRevision?: number }

function unreadPosition(payload: unknown): UnreadPosition | undefined {
  if (!payload || typeof payload !== 'object' || !('position' in payload)) return
  const position = payload.position
  if (!position || typeof position !== 'object' || !('at' in position) || !('order' in position)) return
  const { at, order } = position
  if (typeof at === 'number' && typeof order === 'number' && Number.isSafeInteger(at) && Number.isSafeInteger(order) && order > 0) {
    return { at, order }
  }
}

function compareUnreadPosition(left: UnreadPosition, right: UnreadPosition): number {
  return left.at - right.at || left.order - right.order
}

function applyUnreadMarks(roots: Session[], marks: ReadonlyMap<string, UnreadMark>): Session[] {
  let changed = false
  const next = roots.map((session) => {
    const children = session.children ? applyUnreadMarks(session.children, marks) : session.children
    const hasUnread = marks.get(session.id)?.hasUnread ?? session.hasUnread
    if (children === session.children && hasUnread === session.hasUnread) return session
    changed = true
    return { ...session, children, hasUnread }
  })
  return changed ? next : roots
}

function extractSessionId(payload: unknown): string | null {
  if (!payload || typeof payload !== 'object') return null
  const obj = payload as Record<string, unknown>
  if (typeof obj.id === 'string') return obj.id
  if (typeof obj.sessionId === 'string') return obj.sessionId
  if (obj.session && typeof obj.session === 'object') return extractSessionId(obj.session)
  return null
}

export default function App(): React.ReactNode {
  const english = useAppPreferences().language === 'en-US'
  const [page, setPage] = useState<Page>('chat')
  const [composerDrafts, setComposerDrafts] = useState<Record<string, string>>({})
  const [sessions, setSessions] = useState<Session[]>([])
  // The server keeps empty drafts in memory and deliberately omits them from the persisted tree.
  const pendingSessions = useRef(new Map<string, { session: Session; firstSendRead?: number }>())
  const storedSessionIds = useRef(new Set<string>())
  const sessionTreeRead = useRef(0)
  const unreadRevision = useRef(0)
  const unreadHistory = useRef(new Map<string, UnreadHistory>())
  const [unreadMarks, setUnreadMarks] = useState(new Map<string, UnreadMark>())
  const sessionCreation = useRef(0)
  const sessionSelection = useRef(0)
  const [sessionsLoading, setSessionsLoading] = useState(true)
  const [sessionsError, setSessionsError] = useState('')
  const [searchQuery, setSearchQuery] = useState('')
  /** 标题搜索的服务端结果；null = 未搜索，展示完整会话树。 */
  const [searchResults, setSearchResults] = useState<Session[] | null>(null)
  const [searching, setSearching] = useState(false)
  /** 搜索请求失败（区别于“搜索成功但没有命中”）：错误态可重试，且不得显示空态文案。 */
  const [searchError, setSearchError] = useState('')
  /** 递增即重试上一次搜索（searchQuery 不变）。 */
  const [searchRetry, setSearchRetry] = useState(0)
  // 刷新后先恢复上次的 active 会话（没有就按“主会话”占位），会话树返回后由 loadSessions 校正。
  const [activeId, setActiveId] = useState(() => readActiveSession() ?? MAIN_SESSION_ID)
  const [sessionUI, setSessionUI] = useState<UIState>()
  const [manualThemeChoices, setManualThemeChoices] = useState<Record<string, number>>({})
  const uiRevisions = useRef(new Map<string, { snapshot: number; live: number }>())
  const [panelCommands, setPanelCommands] = useState<Array<{ sessionId: string; revision: number; tab: RightTab }>>([])
  const appearance = sessionUI?.sessionId === activeId ? sessionUI : undefined
  const themeRevision = appearance?.themeRevision
  const themeOverride = themeRevision !== undefined &&
    manualThemeChoices[activeId] !== themeRevision && dismissedThemeRevision(activeId) !== themeRevision
    ? appearance?.theme : undefined
  const takeOverTheme = (): void => {
    if (themeRevision === undefined) return
    dismissThemeRevision(activeId, themeRevision)
    setManualThemeChoices(current => ({ ...current, [activeId]: themeRevision }))
  }
  useEffect(() => {
    const apply = (): void => {
      const preferences = readPreferences()
      applyPreferences(themeOverride ? { ...preferences, theme: themeOverride } : preferences)
    }
    const media = window.matchMedia?.('(prefers-color-scheme: dark)')
    apply()
    media?.addEventListener?.('change', apply)
    window.addEventListener('storage', apply)
    window.addEventListener('simo-preferences-change', apply)
    return () => {
      media?.removeEventListener?.('change', apply)
      window.removeEventListener('storage', apply)
      window.removeEventListener('simo-preferences-change', apply)
    }
  }, [themeOverride])
  const restoringActiveRef = useRef<boolean | null>(null)
  if (restoringActiveRef.current === null) restoringActiveRef.current = readActiveSession() !== null
  /** 只有 true 的那次 activeId 变化来自用户主动切会话；挂载恢复与会话树校正都不广播。 */
  const userActiveChangeRef = useRef(false)
  const [messages, setMessages] = useState<Message[]>([])
  const visibleMessagesRef = useRef(messages)
  visibleMessagesRef.current = messages
  const lastVisibleReadRef = useRef(new Map<string, string>())
  const [ancestorMessages, setAncestorMessages] = useState<Message[]>([])
  const [ancestorLoading, setAncestorLoading] = useState(false)
  const ancestorLoadingRef = useRef(false)
  const ancestorRequestRef = useRef<Promise<void> | null>(null)
  const ancestorScope = useRef(0)
  const [ancestorError, setAncestorError] = useState('')
  /** 403 无权读取上级：非错误态提示，用中性样式，不阻断发送。 */
  const [ancestorHint, setAncestorHint] = useState('')
  const [emptyAncestorIds, setEmptyAncestorIds] = useState<Set<string>>(new Set())
  const [activityAt, setActivityAt] = useState<Record<string, number>>({})
  const prependAnchorRef = useRef<{ scrollTop: number; scrollHeight: number; id: string; offset: number } | null>(null)
  const [projection, setProjection] = useState<import('./types').SessionSpecProjection | null>(null)
  const [permissions, setPermissions] = useState<PermissionState | null>(null)
  const [connection, setConnection] = useState('connecting')
  const [loadingMessages, setLoadingMessages] = useState(false)
  const messageLoadSequence = useRef(0)
  const [rightLoading, setRightLoading] = useState(false)
  const [rightError, setRightError] = useState('')
  const [rightGroupErrors, setRightGroupErrors] = useState<Partial<Record<RightTaskGroup, string>>>({})
  const rightReads = useRef(newRightReads())
  // ---- §17 任务域：右栏三标签的列表、详情、任务图与消息流任务卡 ----
  const [followupRevision, setFollowupRevision] = useState(0)
  const [followupLocation, setFollowupLocation] = useState<FollowupLocation | null>(null)
  const [rightTab, setRightTab] = useState<RightTab>('overview')
  const [rightCollapsed, setRightCollapsed] = useState(false)
  const [tasks, setTasks] = useState<TaskView[]>([])
  const [taskCounts, setTaskCounts] = useState<TaskCounts | null>(null)
  const [tasksLoading, setTasksLoading] = useState(false)
  const [tasksError, setTasksError] = useState('')
  const [tasksHasMore, setTasksHasMore] = useState(false)
  const [taskFilter, setTaskFilter] = useState<TaskFilter>('all')
  const [jumpTaskId, setJumpTaskId] = useState<string | null>(null)
  const taskFilterRef = useRef<TaskFilter>('all')
  taskFilterRef.current = taskFilter
  const taskBeforeRef = useRef<string | undefined>(undefined)
  // 任务列表请求序号：切换会话与切筛选几乎同时发请求时，先发的空结果可能后到。
  // 只让最后一次请求落地，避免旧响应把新列表覆盖成空（路径 8 曾因此 8 秒看不到计划卡）。
  const taskLoadSeqRef = useRef(0)
  const taskListInFlight = useRef<number | null>(null)
  const taskListAppended = useRef(false)
  const taskChangeSequence = useRef(0)
  const taskEventRevisions = useRef(new Map<string, number>())
  /** 消息流任务卡可能落在筛选结果之外，单独累积一份 id→任务 的索引。 */
  const [taskIndex, setTaskIndex] = useState<Record<string, TaskView>>({})
  const [batchTasks, setBatchTasks] = useState<Record<string, { tasks: TaskView[]; total: number; limit: number; error?: string }>>({})
  const batchRequestedRef = useRef(new Map<string, number>())
  const [batchRetry, setBatchRetry] = useState(0)
  const [expandedBatches, setExpandedBatches] = useState<Set<string>>(new Set())
  const [taskActionBusyId, setTaskActionBusyId] = useState('')
  const resumeRequestRef = useRef<object | null>(null)
  const [resumeError, setResumeError] = useState<{ taskId: string; message: string } | null>(null)
  const [taskActionError, setTaskActionError] = useState<{ taskId: string; message: string } | null>(null)
  const [planActionBusyId, setPlanActionBusyId] = useState('')
  const [planActionError, setPlanActionError] = useState<{ planId: string; message: string } | null>(null)
  /** 恢复成功后详情层里的落点提示：说明从第几步继续，避免用户以为重头跑。 */
  const [resumeNotice, setResumeNotice] = useState<{ taskId: string; text: string } | null>(null)
  const [deliverableGroups, setDeliverableGroups] = useState<DeliverableGroup[]>([])
  const [tabDeliverablesLoading, setTabDeliverablesLoading] = useState(false)
  const [tabDeliverablesError, setTabDeliverablesError] = useState('')
  const [tabDeliverablesHasMore, setTabDeliverablesHasMore] = useState(false)
  const [tabDeliverablesTotal, setTabDeliverablesTotal] = useState(0)
  const [tabDeliverablesFileCount, setTabDeliverablesFileCount] = useState<number | null>(null)
  const deliverablesLoadSequence = useRef(0)
  const [detailTaskId, setDetailTaskId] = useState<string | null>(null)
  const currentDetailId = useRef<string | null>(null)
  const detailLoadSequence = useRef(0)
  const detailInFlight = useRef<number | null>(null)
  const pendingDetailRefresh = useRef<string | null>(null)
  /** 详情打开后要对齐的步骤行：来自图节点或任务卡的跳转；null 时按任务状态落点（§17.7.5）。 */
  const [jumpStepId, setJumpStepId] = useState<string | null>(null)
  const [taskDetail, setTaskDetail] = useState<TaskDetailPayload | null>(null)
  const [taskDeadlineReminders, setTaskDeadlineReminders] = useState<TaskDeadlineReminders>({})
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState('')
  const [detailNotFound, setDetailNotFound] = useState(false)
  const [graphOpen, setGraphOpen] = useState(false)
  const [taskGraph, setTaskGraph] = useState<TaskGraphPayload | null>(null)
  const [graphLoading, setGraphLoading] = useState(false)
  const [graphError, setGraphError] = useState('')
  const taskEventLogRef = useRef(new TaskEventLog())
  const taskRefreshTimer = useRef<number | null>(null)

  const [error, setError] = useState('')
  // 失败回复的「重试」把触发它的用户消息填回输入框；seq 只用于让 Composer 感知重复点击。
  const [composerPrefill, setComposerPrefill] = useState<{ text: string; seq: number } | null>(null)
  const composerPrefillSeq = useRef(0)
  /** 侧栏操作（重命名/归档）的全局提示：这些操作在工作台页也可见，不能只依赖对话页的 err-text。 */
  const [opError, setOpError] = useState('')
  const [activeMessage, setActiveMessage] = useState(0)
  /**
   * 时间轴跳转后的钉住：末尾几条消息受滚动上限约束到不了视口顶部（真机 1600×1000 下
   * 第 69–74 条最多只能对齐第 68 条），平滑滚动触发的 onScroll 会把 active 重算回 68。
   * 钉住期内 syncTimeline 只同步滚动位置与贴底状态，不改 active；用户下一次手动滚动
   * （滚轮、触摸、拖动滚动条）立刻释放，另外 3 秒兜底，避免发送消息等程序滚动被长期挡住。
   */
  const pinnedActiveRef = useRef<{ index: number; until: number } | null>(null)
  const [statsTotals, setStatsTotals] = useState<StatsTotals | null>(null)
  const [statsError, setStatsError] = useState('')
  const [sessionCount, setSessionCount] = useState(0)
  const [buckets, setBuckets] = useState<StatsBucket[]>([])
  const [workbenchError, setWorkbenchError] = useState('')
  const [workbenchLoading, setWorkbenchLoading] = useState(true)
  const [metricsRange, setMetricsRange] = useState<'7d' | '30d'>('7d')
  const [metrics, setMetrics] = useState<import('./api').MetricsPayload | null>(null)
  const [metricsLoading, setMetricsLoading] = useState(true)
  const [metricsRefresh, setMetricsRefresh] = useState(0)
  const [metricsError, setMetricsError] = useState('')
  const [statsRefresh, setStatsRefresh] = useState(0)
  const scrollerRef = useRef<HTMLDivElement>(null)
  const stickToBottomRef = useRef(true)
  const scrollRafRef = useRef<number | null>(null)
  const scrollPositionsRef = useRef<Map<string, number>>(new Map())
  const restoreScrollRef = useRef<number | null>(null)
  const prevMessageCountRef = useRef(0)
  const [atBottom, setAtBottom] = useState(true)
  const [unread, setUnread] = useState(0)
  const remoteActiveRef = useRef(false)
  const lastActiveOpRef = useRef<{ at: number; tabId: string }>({ at: 0, tabId: '' })
  const eventIdsRef = useRef(new Set<string>())
  const sendingRef = useRef(false)
  /**
   * WS 续接游标：事件日志的数字序号（信封顶层 id），不是消息 id。
   * null 表示本页还没收到过任何带序号的事件，首次订阅不带 since。
   */
  const syncStateRef = useRef({ readCursor: {} as Record<string, number>, lastEventId: null as number | null, clientMutationId: '' })
  /** 每个会话最近一次被应用的读游标决策，用于同 at 时按 tabId 决胜；与 active 切换同一套规则。 */
  const lastReadOpRef = useRef<Record<string, { at: number; tabId: string }>>({})
  const pendingSendRef = useRef<{ sessionId: string; text: string; attachments?: string[]; clientMutationId: string } | null>(null)
  const mutationSeqRef = useRef(0)
  const deltaSeqRef = useRef(new Map<string, number>())
  const remoteAncestorChainRef = useRef<Record<string, string>>({})
  const activeIdRef = useRef(activeId)
  activeIdRef.current = activeId
  const reloadTimer = useRef<number | null>(null)
  /** session_unread 广播的合并定时器：300ms 内的连续帧只触发一次列表刷新。 */
  const unreadTimer = useRef<number | null>(null)
  /**
   * 进入会话标读的 1 秒去重窗口：记录最近一次发过标读请求的会话与时刻。
   * 只挡同一 sessionId 的连续重复（列表刷新会让标读 effect 重跑）；切到别的会话后
   * 记录里的 sessionId 就变了，切回来会重新发。
   */
  const lastMarkReadRef = useRef<{ sessionId: string; at: number } | null>(null)
  /**
   * 全局统计刷新的节流定时器：非 null 表示节流窗口仍开着，窗口内的事件直接丢弃。
   * 只在定时器回调里置 null，不用 state，避免 WS 回调因节流状态变化而重连。
   */
  const statsThrottleTimer = useRef<number | null>(null)
  /** 供 WS 回调读取最新搜索词（不把 searchQuery 放进 WS effect 依赖，避免每次输入重连）。 */
  const searchQueryRef = useRef(searchQuery)
  searchQueryRef.current = searchQuery
  const wasDisconnected = useRef(false)
  const eventsRef = useRef<ChatEvents | null>(null)
  const ignoredReplyIds = useRef<Set<string>>(new Set())

  const flatSessions = useMemo(() => flattenTree(sessions), [sessions])
  const activeSession = flatSessions.find((session) => session.id === activeId) ?? null
  // 供 effect 读取当前会话的草稿标记，而不把 sessions 放进 active-session effect 的依赖（否则每次列表刷新都会重载消息/右栏）。
  const activeSessionRef = useRef<Session | null>(activeSession)
  activeSessionRef.current = activeSession

  const applyStats = useCallback((data: { buckets?: StatsBucket[]; totals?: StatsTotals }): void => {
    const buckets = data?.buckets ?? []
    if (!data?.totals && buckets.length === 0) throw new Error('统计加载失败')
    const summed = buckets.reduce((acc, bucket) => ({
      tokens: acc.tokens + (bucket.tokens ?? 0),
      messages: acc.messages + (bucket.messages ?? 0),
      tasks: acc.tasks + (bucket.tasks ?? 0),
    }), { tokens: 0, messages: 0, tasks: 0 })
    const totals = data.totals && (data.totals.tokens > 0 || summed.tokens === 0) ? data.totals : summed
    setStatsTotals(totals)
    setBuckets(buckets)
    setStatsError('')
  }, [])

  /**
   * 新消息到达后静默刷新底部汇总：走 applyStats 更新数字，但失败时不设置 statsError，
   * 只保留旧值并留一条 console 诊断，避免底部统计被一次后台失败打成错误态。
   */
  const refreshStatsQuietly = useCallback((): void => {
    void getStats('messages')
      .then((data) => applyStats(data))
      .catch((err: unknown) => {
        console.warn('全局统计刷新失败，保留旧值', err)
      })
  }, [applyStats])

  /**
   * 统计节流：窗口打开时立即刷新并关闭窗口 1 秒，窗口内的后续消息事件只丢弃不再请求。
   * 它只读 /api/stats，不写会话列表缓存、不设未读点，因此不会与会话列表刷新或未读点刷新互相触发。
   */
  const scheduleStatsRefresh = useCallback((): void => {
    if (statsThrottleTimer.current !== null) return
    statsThrottleTimer.current = window.setTimeout(() => {
      statsThrottleTimer.current = null
    }, STATS_REFRESH_THROTTLE_MS)
    refreshStatsQuietly()
  }, [refreshStatsQuietly])

  const showSessionUnread = useCallback((sessionId: string, hasUnread: boolean, revision: number, onlyHint = false): void => {
    setUnreadMarks(current => {
      if (onlyHint && current.get(sessionId)?.hasUnread !== true) return current
      return new Map(current).set(sessionId, { revision, hasUnread })
    })
  }, [])

  const receiveUnread = useCallback((sessionId: string, position: UnreadPosition | undefined): void => {
    const history = unreadHistory.current.get(sessionId) ?? {}
    if (position && ((history.read && compareUnreadPosition(position, history.read) <= 0) ||
      (history.unread && compareUnreadPosition(position, history.unread) <= 0))) return
    const revision = ++unreadRevision.current
    unreadHistory.current.set(sessionId, { ...history, unread: position, unreadRevision: revision })
    if (position && activeIdRef.current !== sessionId) showSessionUnread(sessionId, true, revision)
  }, [showSessionUnread])

  const receiveRead = useCallback((sessionId: string, position: UnreadPosition | undefined, requestRevision?: number): void => {
    const history = unreadHistory.current.get(sessionId) ?? {}
    if (position) {
      if (history.read && compareUnreadPosition(position, history.read) < 0) return
      unreadHistory.current.set(sessionId, { ...history, read: position })
      if (history.unread && compareUnreadPosition(position, history.unread) < 0) return
    }
    // The read frame can clear a known unread message it covers. Without a
    // position, only a local acknowledgement without any newer hint can clear.
    if (requestRevision === undefined) {
      if (!position || !history.unread) return
    } else if ((!position || !history.unread) && (history.unreadRevision ?? 0) > requestRevision) {
      return
    }
    showSessionUnread(sessionId, false, ++unreadRevision.current, requestRevision === undefined)
  }, [showSessionUnread])

  const loadSessions = useCallback(async (): Promise<void> => {
    const read = ++sessionTreeRead.current
    const markRevision = unreadRevision.current
    setSessionsLoading(true)
    setSessionsError('')
    try {
      const data = await listSessions()
      if (read !== sessionTreeRead.current || data.notModified) return
      const roots = dedupeTree(data.tree ?? data.sessions ?? [])
      const flat = flattenTree(roots)
      const ids = new Set(flat.map(session => session.id))
      storedSessionIds.current = ids
      for (const [id, pending] of pendingSessions.current) {
        // A read started after the first accepted send can authoritatively
        // report absence. A preceding read never displaces that local row.
        if (ids.has(id) || (pending.firstSendRead !== undefined && read > pending.firstSendRead)) {
          pendingSessions.current.delete(id)
        }
      }
      const local = Array.from(pendingSessions.current.values(), pending => pending.session).reverse()
      // Only a snapshot requested after a realtime change can replace that change.
      setUnreadMarks(current => {
        const pending = [...current].filter(([, mark]) => mark.revision > markRevision)
        return pending.length === current.size ? current : new Map(pending)
      })
      setSessions([...local, ...roots])
      setSessionCount(flat.length)
      const restoring = restoringActiveRef.current
      restoringActiveRef.current = false
      const active = activeIdRef.current
      if (pendingSessions.current.has(active)) return
      const selected = flat.find(session => session.id === active)
      if (!selected || (restoring && Boolean(selected.archived))) {
        const fallback = restoring
          ? flat.find(session => session.id === MAIN_SESSION_ID && !session.archived) ?? flat.find(session => !session.archived) ?? flat[0]
          : flat[0]
        const id = fallback?.id ?? ''
        activeIdRef.current = id
        setActiveId(id)
      }
    } catch (err) {
      if (read === sessionTreeRead.current) setSessionsError(err instanceof Error ? err.message : '会话加载失败')
    } finally {
      if (read === sessionTreeRead.current) setSessionsLoading(false)
    }
  }, [])

  /**
   * 实时未读刷新：先刷新会话树（不打断当前会话），搜索态下再按当前 q 静默重查，
   * 让搜索结果里的未读点也跟上；q 响应慢/失败时保留旧结果，不冲掉输入。
   */
  const refreshSessions = useCallback(async (): Promise<void> => {
    await loadSessions()
    const q = searchQueryRef.current.trim()
    if (!q) return
    try {
      const data = await listSessions(q)
      if (searchQueryRef.current.trim() !== q) return
      // 304：搜索结果没变，保留旧数组与选中态
      if (data.notModified) return
      setSearchResults(dedupeSessions(data.sessions ?? (data.tree ? flattenTree(data.tree) : [])))
      setSearchError('')
    } catch {
      // 后台刷新失败不覆盖现有搜索结果，也不改动 searchQuery（用户输入优先）
    }
  }, [loadSessions])

  const retrySearch = useCallback((): void => setSearchRetry((value) => value + 1), [])

  const markRead = useCallback(async (sessionId: string): Promise<void> => {
    lastMarkReadRef.current = { sessionId, at: Date.now() }
    const requestRevision = unreadRevision.current
    try {
      const receipt = await markSessionRead(sessionId)
      receiveRead(sessionId, unreadPosition(receipt), requestRevision)
    } catch (err) {
      if (activeIdRef.current === sessionId) setOpError(`标记已读失败：${err instanceof Error ? err.message : '请稍后重试'}`)
    }
  }, [receiveRead])

  const loadMessages = useCallback(async (sessionId: string): Promise<void> => {
    const sequence = ++messageLoadSequence.current
    setLoadingMessages(true)
    setError('')
    try {
      const data = await listMessages(sessionId)
      const list = data.messages ?? []
      if (activeIdRef.current !== sessionId || sequence !== messageLoadSequence.current) return
      setMessages((current) => mergeMessagePage(current, list))
    } catch (err) {
      if (activeIdRef.current === sessionId && sequence === messageLoadSequence.current) setError(err instanceof Error ? err.message : '消息加载失败')
    } finally {
      if (activeIdRef.current === sessionId && sequence === messageLoadSequence.current) setLoadingMessages(false)
    }
  }, [])

  const publishReadCursor = useCallback((): void => {
    const sessionId = activeIdRef.current
    if (!sessionId || activeSessionRef.current?.draft) return
    // Read only the current conversation. The first render after a switch may still hold the old messages.
    const current = visibleMessagesRef.current.filter((message) => message.sessionId === sessionId)
    const latest = current.reduce<Message | undefined>((last, message) => !last || compareMessages(last, message) <= 0 ? message : last, undefined)
    if (!latest) return
    const previousMessage = lastVisibleReadRef.current.get(sessionId)
    if (latest.id !== previousMessage) {
      lastVisibleReadRef.current.set(sessionId, latest.id)
      // Entering already records the first visible page. Messages that arrive later while reading must also persist.
      if (previousMessage !== undefined) void markRead(sessionId)
    }
    const cursor = latest.at
    if (cursor <= (syncStateRef.current.readCursor[sessionId] ?? 0)) return
    syncStateRef.current.readCursor[sessionId] = cursor
    lastReadOpRef.current[sessionId] = { at: cursor, tabId }
    publishTabSync({ type: 'read_cursor_changed', tabId, opId: `${tabId}:${Date.now()}`, at: cursor, sessionId })
  }, [markRead])

  const scrollToBottom = useCallback((): void => {
    restoreScrollRef.current = null
    stickToBottomRef.current = true
    setUnread(0)
    setAtBottom(true)
    publishReadCursor()
    if (scrollRafRef.current !== null) cancelAnimationFrame(scrollRafRef.current)
    scrollRafRef.current = requestAnimationFrame(() => {
      const scroller = scrollerRef.current
      if (scroller) scroller.scrollTop = scroller.scrollHeight
      scrollRafRef.current = requestAnimationFrame(() => {
        const next = scrollerRef.current
        if (next) next.scrollTop = next.scrollHeight
        scrollRafRef.current = null
      })
    })
  }, [publishReadCursor])

  useLayoutEffect(() => {
    const anchor = prependAnchorRef.current
    const scroller = scrollerRef.current
    if (!anchor || !scroller) return
    prependAnchorRef.current = null
    // 增量校正：以"当前 scrollTop"为基准，只补上目标元素位置的变化。
    // 这样连续 apply（同步一次 + rAF 一次）是幂等的：第二次算出 delta 0，不会把第一次的修正写回旧值。
    const apply = (): void => {
      const target = anchor.id ? [...scroller.querySelectorAll<HTMLElement>('[data-timeline-message]')].find(node => node.dataset.timelineMessage === anchor.id) : null
      if (target) {
        const nextTop = target.getBoundingClientRect().top - scroller.getBoundingClientRect().top
        scroller.scrollTop += nextTop - anchor.offset
        return
      }
      scroller.scrollTop += scroller.scrollHeight - anchor.scrollHeight
    }
    apply()
    requestAnimationFrame(apply)
  }, [ancestorMessages])

  useLayoutEffect(() => {
    if (restoreScrollRef.current !== null) {
      if (loadingMessages || messages.length === 0) return
      const target = restoreScrollRef.current
      restoreScrollRef.current = null
      const apply = (): void => { const scroller = scrollerRef.current; if (scroller) scroller.scrollTop = target }
      apply()
      requestAnimationFrame(apply)
      return
    }
    if (stickToBottomRef.current) scrollToBottom()
  }, [messages, loadingMessages, activeId, scrollToBottom])

  useEffect(() => {
    const previous = prevMessageCountRef.current
    prevMessageCountRef.current = messages.length
    if (messages.length > previous && !stickToBottomRef.current) setUnread((value) => value + (messages.length - previous))
  }, [messages])

  useEffect(() => () => {
    if (scrollRafRef.current !== null) cancelAnimationFrame(scrollRafRef.current)
  }, [])

  useEffect(() => {
    // 先落盘：刷新后从同一份 localStorage 恢复本标签的 active 会话。
    saveActiveSession(activeId)
    const userInitiated = userActiveChangeRef.current
    userActiveChangeRef.current = false
    // 挂载恢复、会话树校正与远端同步都不广播；只有用户在本标签主动切会话才通知其它标签。
    if (!userInitiated || remoteActiveRef.current) { remoteActiveRef.current = false; return }
    lastActiveOpRef.current = { at: Date.now(), tabId }
    publishTabSync({ type: 'active_session_changed', tabId, opId: `${tabId}:${Date.now()}`, at: lastActiveOpRef.current.at, sessionId: activeId })
  }, [activeId])

  useTabSync((message) => {
    if (message.tabId === tabId) return
    if (message.type === 'active_session_changed') {
      const newer = winsTabSyncTiebreak(message, lastActiveOpRef.current)
      if (!newer || message.sessionId === activeIdRef.current) return
      lastActiveOpRef.current = { at: message.at, tabId: message.tabId }
      remoteActiveRef.current = true
      sessionSelection.current++
      activeIdRef.current = message.sessionId
      setActiveId(message.sessionId)
      setAncestorMessages([])
      setEmptyAncestorIds(new Set())
      return
    }
    if (message.type === 'read_cursor_changed' && message.sessionId === activeIdRef.current) {
      const sessionId = message.sessionId
      const cursor = syncStateRef.current.readCursor[sessionId] ?? 0
      if (message.at < cursor) return
      const applied = lastReadOpRef.current[sessionId] ?? { at: cursor, tabId: '' }
      // 有 tabId 的帧走与 active 切换相同的 tiebreak；旧版本帧没有 tabId（兼容分支），沿用历史行为：at >= 本地游标即接受。
      const newer = message.tabId ? winsTabSyncTiebreak({ at: message.at, tabId: message.tabId }, applied) : message.at >= cursor
      if (!newer) return
      syncStateRef.current.readCursor[sessionId] = message.at
      if (message.tabId) lastReadOpRef.current[sessionId] = { at: message.at, tabId: message.tabId }
      setUnread(0)
    }
    if (message.type === 'ancestor_chain_changed' && message.sessionId === activeIdRef.current) {
      if (message.chain.length === 0) { setAncestorMessages([]); setEmptyAncestorIds(new Set()); remoteAncestorChainRef.current[message.sessionId] = ''; return }
      const key = message.chain.join('|')
      if (remoteAncestorChainRef.current[message.sessionId] === key) return
      remoteAncestorChainRef.current[message.sessionId] = key
      const scope = ancestorScope.current
      void (async () => {
        const incoming: Message[] = []
        for (const id of message.chain) {
          try { const data = await getAllSessionMessages(id); incoming.push(...(data.messages ?? [])) } catch { /* 单块失败不影响其他 */ }
        }
        if (scope !== ancestorScope.current || remoteAncestorChainRef.current[message.sessionId] !== key) return
        setAncestorMessages((current) => {
          return mergeMessagePage(current.filter(item => message.chain.includes(item.sessionId)), incoming)
        })
      })()
    }
  }, [])

  const loadRight = useCallback(async function readProjection(sessionId: string, silent = false, group?: RightTaskGroup): Promise<void> {
    if (!sessionId || activeIdRef.current !== sessionId) return
    const reads = rightReads.current
    const pending = reads.foreground
    if (silent && !group && pending && pending.status !== 'ready') {
      if (pending.first && pending.status === 'pending') pending.refreshAfterSuccess = true
      return
    }
    const foreground: RightForegroundRead | null = silent ? null : { first: !pending, status: 'pending', refreshAfterSuccess: false }
    if (foreground) reads.foreground = foreground
    const taskLimit = group ? 50 : reads.taskLimit
    const sequence = ++reads.sequence
    reads.latest.set(group, sequence)
    const isCurrent = (): boolean => reads === rightReads.current && activeIdRef.current === sessionId && reads.latest.get(group) === sequence
    // 同一会话同一 taskLimit 已有上一份投影：先占位再用 If-None-Match 条件请求。
    // 命中 304 时服务端没有新数据，占位内容原样保留；因此这类请求从一开始就不亮骨架，也不清空右栏。
    const cached = peekSpecProjection(sessionId, taskLimit)
    if (!silent) {
      if (cached) setProjection((current) => current ?? cached)
      setRightLoading(cached === null)
      setRightError('')
    }
    if (group) setRightGroupErrors((current) => ({ ...current, [group]: undefined }))
    try {
      const result = await getSpecProjection(sessionId, taskLimit)
      if (!isCurrent()) return
      // 窄快照可以补首屏，但不能缩回已经补齐的列表。同宽快照按请求顺序更新。
      if (result.projection && (taskLimit > reads.taskLimit || (taskLimit === reads.taskLimit && sequence > reads.snapshotSequence))) {
        reads.taskLimit = taskLimit
        reads.snapshotSequence = sequence
        setProjection(result.projection)
      }
      if (foreground) foreground.status = 'ready'
      if (!group) setRightError('')
    } catch (err) {
      if (!isCurrent()) return
      const message = err instanceof Error ? err.message : '右栏数据加载失败，可稍后刷新重试'
      if (foreground) foreground.status = 'failed'
      if (group) setRightGroupErrors((current) => ({ ...current, [group]: message }))
      else if (!silent || (reads.snapshotSequence === 0 && !cached)) setRightError(message)
    } finally {
      if (!group && isCurrent()) setRightLoading(false)
    }
    // 首次读取尚在途时，成功返回后再补订阅前的变化。失败留给用户重试。
    if (foreground?.status === 'ready' && foreground.refreshAfterSuccess) void readProjection(sessionId, true)
  }, [])

  const captureRightRefresh = useCallback((sessionId: string, firstSubscription = false): (() => void) | undefined => {
    const reads = rightReads.current
    const foreground = reads.foreground
    // 用户已接手读取，后台刷新不能成为它之后的额外重试。
    if (foreground && (foreground.status === 'failed' || (!foreground.first && (firstSubscription || foreground.status === 'pending')))) return
    return () => {
      if (reads === rightReads.current && foreground === reads.foreground) void loadRight(sessionId, true)
    }
  }, [loadRight])

  // 展开和重试使用相同的组请求，保留已有快照和其它组的错误。
  const expandRightGroup = useCallback((group: RightTaskGroup): void => {
    void loadRight(activeIdRef.current, true, group)
  }, [loadRight])

  const chooseTaskSnapshot = useCallback((current: TaskView | undefined, incoming: TaskView, requestedAt: number): TaskView =>
    preferTaskSnapshot(current, incoming, (taskEventRevisions.current.get(incoming.id) ?? 0) > requestedAt), [])

  const mergeTaskIndex = useCallback((items: TaskView[], requestedAt = taskChangeSequence.current): void => {
    if (items.length === 0) return
    const normalized = items.map((task) => normalizeTaskView(task))
    setTaskIndex((current) => {
      const next = { ...current }
      let changed = false
      for (const task of normalized) {
        const fresh = chooseTaskSnapshot(next[task.id], task, requestedAt)
        if (next[task.id] !== fresh) { next[task.id] = fresh; changed = true }
      }
      return changed ? next : current
    })
  }, [chooseTaskSnapshot])

  const loadTasks = useCallback(async (sessionId: string, filter: TaskFilter, append = false, signal?: AbortSignal): Promise<TaskView[] | undefined> => {
    if (signal && taskListInFlight.current !== null) return
    const seq = ++taskLoadSeqRef.current
    const requestedAt = taskChangeSequence.current
    taskListInFlight.current = seq
    const isCurrent = (): boolean => seq === taskLoadSeqRef.current && activeIdRef.current === sessionId && !signal?.aborted
    if (!signal) {
      setTasksLoading(true)
      if (!append) setTasksError('')
    }
    try {
      const query = { status: filter === 'all' ? undefined : filter, limit: 50, before: append ? taskBeforeRef.current : undefined }
      const data = await (signal ? listSessionTasks(sessionId, query, signal) : listSessionTasks(sessionId, query))
      if (!isCurrent()) return
      const normalized = data.tasks.map((task) => normalizeTaskView(task, sessionId)).filter((task) => task.sessionId === sessionId)
      setTaskCounts(data.counts)
      setTasksError('')
      const keepTail = Boolean(signal) && taskListAppended.current && data.hasMore
      setTasks((current) => {
        const previous = new Map(current.map((task) => [task.id, task]))
        const unique = new Map(normalized.map((task) => [task.id, chooseTaskSnapshot(previous.get(task.id), task, requestedAt)]))
        if (append) return [...current, ...[...unique].filter(([id]) => !previous.has(id)).map(([, task]) => task)]
        const tail = keepTail ? current.slice(query.limit).filter((task) => !unique.has(task.id)) : []
        return [...unique.values(), ...tail]
      })
      if (!keepTail) {
        setTasksHasMore(data.hasMore)
        taskBeforeRef.current = data.nextBefore ?? undefined
      }
      taskListAppended.current = append || keepTail
      mergeTaskIndex(normalized, requestedAt)
      const detail = normalized.find((task) => task.id === currentDetailId.current)
      if (detail) setTaskDetail((current) => current?.task.id === detail.id ? { ...current, task: chooseTaskSnapshot(current.task, { ...current.task, ...detail }, requestedAt) } : current)
      return normalized
    } catch (err) {
      if (isCurrent() && !signal) setTasksError(err instanceof Error ? err.message : '任务加载失败')
    } finally {
      if (taskListInFlight.current === seq) taskListInFlight.current = null
      if (isCurrent() && !signal) setTasksLoading(false)
    }
  }, [chooseTaskSnapshot, mergeTaskIndex])

  const loadTabDeliverables = useCallback(async (sessionId: string): Promise<void> => {
    const sequence = ++deliverablesLoadSequence.current
    const isCurrent = (): boolean => sequence === deliverablesLoadSequence.current && activeIdRef.current === sessionId
    setTabDeliverablesLoading(true)
    setTabDeliverablesError('')
    try {
      const data = await getSessionDeliverables(sessionId, { limit: 50 })
      if (!isCurrent()) return
      setDeliverableGroups(data.groups)
      setTabDeliverablesTotal(data.total)
      setTabDeliverablesFileCount(data.fileCount)
      setTabDeliverablesHasMore(data.hasMore)
    } catch (err) {
      if (isCurrent()) setTabDeliverablesError(err instanceof Error ? err.message : '交付物加载失败')
    } finally {
      if (isCurrent()) setTabDeliverablesLoading(false)
    }
  }, [])

  const loadMoreTabDeliverables = useCallback(async (): Promise<void> => {
    const sessionId = activeIdRef.current
    if (!sessionId || tabDeliverablesLoading) return
    const files = deliverableGroups.flatMap((group) => group.files)
    const last = files[files.length - 1]
    const sequence = ++deliverablesLoadSequence.current
    const isCurrent = (): boolean => sequence === deliverablesLoadSequence.current && activeIdRef.current === sessionId
    setTabDeliverablesLoading(true)
    try {
      const data = await getSessionDeliverables(sessionId, { limit: 50, before: last ? String(last.createdAt) : undefined })
      if (!isCurrent()) return
      setDeliverableGroups((prev) => {
        const next = prev.map((group) => ({ ...group, files: [...group.files] }))
        for (const group of data.groups) {
          const existing = next.find((item) => item.taskId === group.taskId)
          if (!existing) { next.push({ ...group, files: [...group.files] }); continue }
          const seen = new Set(existing.files.map((file) => file.id))
          existing.files.push(...group.files.filter((file) => !seen.has(file.id)))
        }
        return next
      })
      setTabDeliverablesTotal(data.total)
      setTabDeliverablesFileCount(data.fileCount)
      setTabDeliverablesHasMore(data.hasMore)
    } catch (err) {
      setTabDeliverablesError(err instanceof Error ? err.message : '交付物加载失败')
    } finally {
      setTabDeliverablesLoading(false)
    }
  }, [deliverableGroups, tabDeliverablesLoading])

  const openTaskFile = useCallback((file: TaskFile): void => {
    const url = file.previewUrl ?? file.downloadUrl
    if (url) window.open(url, '_blank', 'noopener')
  }, [])

  const loadTaskDetail = useCallback(async (sessionId: string, taskId: string): Promise<void> => {
    const sequence = ++detailLoadSequence.current
    const requestedAt = taskChangeSequence.current
    detailInFlight.current = sequence
    const isCurrent = (): boolean => activeIdRef.current === sessionId && currentDetailId.current === taskId && detailLoadSequence.current === sequence
    setDetailLoading(true)
    setDetailError('')
    try {
      const raw = await getTaskDetail(sessionId, taskId)
      if (!isCurrent()) return
      const data = normalizeTaskDetail(raw, sessionId)
      if (data.task.sessionId !== sessionId || data.task.id !== taskId) throw new ApiError('任务不存在', 404, 'task_not_found')
      setDetailNotFound(false)
      setTaskDetail((current) => ({ ...data, task: chooseTaskSnapshot(current?.task, data.task, requestedAt) }))
      mergeTaskIndex([data.task], requestedAt)
    } catch (err) {
      if (isCurrent()) {
        if (err instanceof ApiError && err.status === 404) {
          setDetailNotFound(true)
          setTaskDetail(null)
        }
        setDetailError(err instanceof Error ? err.message : '任务详情加载失败')
      }
    } finally {
      if (detailInFlight.current === sequence) detailInFlight.current = null
      if (isCurrent()) setDetailLoading(false)
    }
  }, [chooseTaskSnapshot, mergeTaskIndex])

  const pollTaskDetail = useCallback(async (sessionId: string, taskId: string, signal: AbortSignal): Promise<void> => {
    if (detailInFlight.current !== null) return
    const sequence = detailLoadSequence.current
    const requestedAt = taskChangeSequence.current
    try {
      const data = normalizeTaskDetail(await getTaskDetail(sessionId, taskId, { traceLimit: 1, signal }), sessionId)
      if (signal.aborted || activeIdRef.current !== sessionId || currentDetailId.current !== taskId ||
          detailLoadSequence.current !== sequence || data.task.sessionId !== sessionId || data.task.id !== taskId) return
      setTaskDetail((current) => current?.task.id === taskId ? { ...current, task: chooseTaskSnapshot(current.task, data.task, requestedAt) } : current)
      mergeTaskIndex([data.task], requestedAt)
    } catch { /* Keep the last good detail when a background read fails. */ }
  }, [chooseTaskSnapshot, mergeTaskIndex])

  /** 打开只读详情：详情打开时不发写请求，也不改右栏边界；打开详情同时收起任务图（§17.8.3）。 */
  const openTaskDetail = useCallback((task: TaskView | string, stepId: string | null = null): void => {
    const sessionId = activeIdRef.current
    if (!sessionId) return
    const taskId = typeof task === 'string' ? task : task.id
    setGraphOpen(false)
    setJumpStepId(stepId)
    currentDetailId.current = taskId
    setDetailTaskId(taskId)
    setTaskDetail(null)
    setDetailNotFound(false)
    setResumeError(null)
    setResumeNotice(null)
    void loadTaskDetail(sessionId, taskId)
  }, [loadTaskDetail])

  const closeTaskDetail = useCallback((): void => {
    currentDetailId.current = null
    setDetailTaskId(null)
    setTaskDetail(null)
    setDetailError('')
    setDetailNotFound(false)
    setJumpStepId(null)
    setResumeError(null)
    setResumeNotice(null)
  }, [])

  const loadTaskGraph = useCallback(async (sessionId: string): Promise<void> => {
    setGraphLoading(true)
    setGraphError('')
    try {
      const raw = await getTaskGraph(sessionId)
      if (activeIdRef.current === sessionId) setTaskGraph(normalizeTaskGraph(raw))
    } catch (err) {
      if (activeIdRef.current === sessionId) setGraphError(err instanceof Error ? err.message : '任务图加载失败')
    } finally {
      if (activeIdRef.current === sessionId) setGraphLoading(false)
    }
  }, [])

  const openTaskGraph = useCallback((): void => {
    if (!taskCounts?.all) return
    closeTaskDetail()
    setGraphOpen(true)
    void loadTaskGraph(activeIdRef.current)
  }, [closeTaskDetail, loadTaskGraph, taskCounts?.all])

  /** 筛选切换、标签切换、收起右栏都不改变角标，只重取列表与 counts（§17.3）。 */
  const refreshTasksSoon = useCallback((firstSubscription = false): void => {
    const sessionId = activeIdRef.current
    if (!sessionId) return
    const refreshRight = captureRightRefresh(sessionId, firstSubscription)
    if (taskRefreshTimer.current !== null) window.clearTimeout(taskRefreshTimer.current)
    taskRefreshTimer.current = window.setTimeout(() => {
      taskRefreshTimer.current = null
      if (activeIdRef.current !== sessionId) return
      void loadTasks(sessionId, taskFilterRef.current)
      refreshRight?.()
      const detailId = pendingDetailRefresh.current
      pendingDetailRefresh.current = null
      if (detailId && detailId === currentDetailId.current) void loadTaskDetail(sessionId, detailId)
    }, 300)
  }, [loadTasks, captureRightRefresh, loadTaskDetail])

  const decideTask = useCallback(async (taskId: string, decision: 'confirm' | 'cancel'): Promise<void> => {
    const sessionId = activeIdRef.current
    if (!sessionId) return
    setTaskActionBusyId(taskId)
    setTaskActionError(null)
    try {
      await decideTaskConfirmation(sessionId, taskId, decision)
      refreshTasksSoon()
      if (detailTaskId === taskId) void loadTaskDetail(sessionId, taskId)
    } catch (err) {
      setTaskActionError({ taskId, message: err instanceof Error ? err.message : '任务操作失败' })
    } finally {
      setTaskActionBusyId('')
    }
  }, [detailTaskId, loadTaskDetail, refreshTasksSoon])

  // PRD-TASK-004：确认才派生任务与子会话；拒绝不动任务。两者都按方案卡消息回流刷新。
  const decidePlan = useCallback(async (planId: string, decision: 'confirm' | 'reject'): Promise<void> => {
    const sessionId = activeIdRef.current
    if (!sessionId) return
    setPlanActionBusyId(planId)
    setPlanActionError(null)
    try {
      const payload = decision === 'confirm'
        ? await confirmTaskPlan(sessionId, planId)
        : await rejectTaskPlan(sessionId, planId, '用户拒绝方案')
      const plan = payload.plan
      if (plan) setMessages((current) => current.map((message) => message.taskPlan?.id === planId ? { ...message, taskPlan: plan } : message))
      refreshTasksSoon()
      if (plan?.childSessionIds?.length) void refreshSessions()
      void loadMessages(sessionId)
    } catch (err) {
      setPlanActionError({ planId, message: err instanceof Error ? err.message : '方案操作失败' })
    } finally {
      setPlanActionBusyId('')
    }
  }, [loadMessages, refreshTasksSoon, refreshSessions])

  const changeListTask = useCallback(async (task: TaskView, action: 'cancel' | 'retry'): Promise<void> => {
    const sessionId = activeIdRef.current
    if (task.sessionId !== sessionId) return
    await changeTaskState(sessionId, task.id, action)
    if (activeIdRef.current === sessionId) refreshTasksSoon()
  }, [refreshTasksSoon])

  const resumeTaskById = useCallback(async (taskId: string): Promise<void> => {
    const sessionId = activeIdRef.current
    if (!sessionId) return
    const request = {}
    resumeRequestRef.current = request
    const isCurrent = (): boolean => resumeRequestRef.current === request && activeIdRef.current === sessionId
    setTaskActionBusyId(taskId)
    setTaskActionError(null)
    setResumeError(null)
    setResumeNotice(null)
    try {
      const payload = await resumeTask(sessionId, taskId, '用户从任务卡恢复')
      if (!isCurrent()) return
      const resumedStepId = payload.resumedStepId
      // resumedStepId 优先对齐详情层步骤；对不上时退到「详情层里正在跑或待跑的步骤」，
      // 再退到响应体 task.steps 里的 running 步，保证提示始终写清从哪一步继续。
      const detailSteps = taskDetail?.task.id === taskId ? taskDetail.steps : []
      const detailStep = (resumedStepId ? detailSteps.find((step) => step.id === resumedStepId) : undefined)
        ?? detailSteps.find((step) => step.status === 'running')
        ?? detailSteps.find((step) => step.status === 'pending')
      const apiTask = payload.task as { steps?: Array<{ id?: string; seq?: number; title?: string; status?: string }> } | undefined
      const apiSteps = Array.isArray(apiTask?.steps) ? apiTask.steps : []
      const apiStep = (resumedStepId ? apiSteps.find((step) => step.id === resumedStepId) : undefined)
        ?? apiSteps.find((step) => step.status === 'running')
      const step = detailStep ?? (apiStep && typeof apiStep.title === 'string'
        ? { seq: apiStep.seq ?? apiSteps.indexOf(apiStep) + 1, title: apiStep.title }
        : undefined)
      setResumeNotice({
        taskId,
        text: step && step.title ? `已从第 ${step.seq} 步「${step.title}」继续` : '已从暂停步骤继续',
      })
      refreshTasksSoon()
      if (detailTaskId === taskId) void loadTaskDetail(sessionId, taskId)
    } catch (err) {
      if (isCurrent()) {
        const failure = { taskId, message: err instanceof Error ? err.message : '任务恢复失败' }
        setTaskActionError(failure)
        setResumeError(failure)
      }
    } finally {
      if (isCurrent()) { resumeRequestRef.current = null; setTaskActionBusyId('') }
    }
  }, [detailTaskId, loadTaskDetail, refreshTasksSoon, taskDetail])

  const changeRightTab = useCallback((tab: RightTab): void => {
    setRightTab(tab)
    // 交付物标签每次进入都重取一次 N9：任务在页面打开后仍会产出文件，缓存的分组会过期（§17.7）。
    if (tab === 'deliverables') {
      if (activeIdRef.current) void loadTabDeliverables(activeIdRef.current)
      return
    }
    if (tab !== 'tasks') return
    // 概览「还有 N 个」跳任务标签：重置筛选并把首个任务作为落点，落点距滚动口顶 0–8px。
    setTaskFilter('all')
    const target = tasks[0]?.id ?? null
    setJumpTaskId(target)
    if (target) window.setTimeout(() => setJumpTaskId((current) => current === target ? null : current), 1200)
  }, [tasks])

  /** 概览任务块「还有 N 个」：切任务标签、筛选回全部，落点是首个没在概览里显示的任务（§17.4.1）。 */
  const jumpToTasks = useCallback((firstHiddenId?: string): void => {
    setRightTab('tasks')
    setTaskFilter('all')
    const target = firstHiddenId ?? tasks[2]?.id ?? tasks[0]?.id ?? null
    setJumpTaskId(target)
    if (target) window.setTimeout(() => setJumpTaskId((current) => current === target ? null : current), 1200)
  }, [tasks])

  const changeRightCollapsed = useCallback((next: boolean): void => {
    setRightCollapsed(next)
    if (activeIdRef.current) saveInspCollapsed(activeIdRef.current, next)
    // 详情层随右栏收放改变右缘（vw−320 ⇄ vw−40），收起不销毁详情：CT-CONV-543 要求收起后仍量得到详情右缘。
  }, [])

  /** WS 任务增量：按事件 id / (taskId,stepId,stepSeq) / (taskId,traceSeq) 去重后就地合并，300ms 后对账 counts。 */
  const applyTaskEvent = useCallback((event: TaskEvent): void => {
    if (event.sessionId && event.sessionId !== activeIdRef.current) return
    const verdict = taskEventLogRef.current.accept(event)
    if (!verdict.applied) return
    if (event.type === 'task.reminder') {
      const sessionId = activeIdRef.current
      setTaskDeadlineReminders(current => recordTaskDeadlineReminder(current, event, sessionId))
      return
    }
    if (event.type === 'task.progress' || event.type === 'task.updated' || event.type === 'task.created' || event.type === 'task.report' || event.type === 'task.step') {
      taskEventRevisions.current.set(event.id, ++taskChangeSequence.current)
    }
    const terminal = event.type === 'task.updated' && (event.displayStatus === 'done' || event.displayStatus === 'failed')
    if (verdict.gap || terminal || event.type === 'task.report') {
      if (currentDetailId.current === event.id) pendingDetailRefresh.current = event.id
      refreshTasksSoon()
    }
    if (event.type === 'task.trace') {
      const trace = normalizeTrace({
        id: typeof event.traceId === 'string' ? event.traceId : undefined,
        taskId: event.id,
        stepId: typeof event.stepId === 'string' ? event.stepId : undefined,
        traceSeq: typeof event.traceSeq === 'number' ? event.traceSeq : undefined,
        category: typeof event.category === 'string' ? event.category : 'action',
        tool: typeof event.tool === 'string' ? event.tool : undefined,
        text: typeof event.text === 'string' ? event.text : '',
        at: typeof event.at === 'number' ? event.at : Date.now(),
      })
      setTaskDetail((prev) => prev && prev.task.id === event.id ? { ...prev, traces: appendTrace(prev.traces, trace) } : prev)
      return
    }
    if (event.type === 'task.step') {
      setTasks((prev) => prev.map((task) => task.id === event.id ? mergeTaskStepView(task, event) : task))
      setTaskIndex((current) => {
        const existing = current[event.id]
        return existing ? { ...current, [event.id]: mergeTaskStepView(existing, event) } : current
      })
      setTaskDetail((prev) => prev && prev.task.id === event.id ? { ...prev, steps: prev.steps.map((step) => step.id === event.stepId ? mergeTaskStep(step, event) : step) } : prev)
      refreshTasksSoon()
      return
    }
    if (event.type === 'task.progress') {
      // 进度只改任务自身的 progress：就地合并任务卡与详情，不整表重取；
      // 计数由状态决定，进度事件不改变计数，因此不触发 refreshTasksSoon。
      setTasks((prev) => prev.map((task) => task.id === event.id ? mergeTaskView(task, event) : task))
      setTaskDetail((prev) => prev && prev.task.id === event.id ? { ...prev, task: mergeTaskView(prev.task, event) } : prev)
      setTaskIndex((current) => {
        const existing = current[event.id]
        return existing ? { ...current, [event.id]: mergeTaskView(existing, event) } : current
      })
      return
    }
    setTasks((prev) => prev.map((task) => task.id === event.id ? mergeTaskView(task, event) : task))
    setTaskDetail((prev) => prev && prev.task.id === event.id ? { ...prev, task: mergeTaskView(prev.task, event) } : prev)
    refreshTasksSoon()
  }, [refreshTasksSoon])

  useEffect(() => {
    void loadSessions().catch((err: unknown) => setError(err instanceof Error ? err.message : '会话加载失败'))
    void getPermissions('main').then((data) => setPermissions(data.permissions ?? null)).catch(() => setPermissions(null))
    void getStats('messages').then(applyStats).catch((err: unknown) => setStatsError(err instanceof Error ? err.message : '统计加载失败'))
  }, [loadSessions, applyStats])


  // 清理上一会话的内容后再绘制新标题，同时使旧会话尚在途的祖先请求失效。
  useLayoutEffect(() => {
    ancestorScope.current += 1
    setPanelCommands([])
    rightReads.current = newRightReads()
    setRightGroupErrors({})
    deliverablesLoadSequence.current += 1
    taskListAppended.current = false
    if (taskRefreshTimer.current !== null) { window.clearTimeout(taskRefreshTimer.current); taskRefreshTimer.current = null }
    pendingDetailRefresh.current = null
    taskEventRevisions.current.clear()
    taskLoadSeqRef.current += 1
    taskListInFlight.current = null
    setTabDeliverablesFileCount(null)
    if (resumeRequestRef.current) { resumeRequestRef.current = null; setTaskActionBusyId('') }
    remoteAncestorChainRef.current = {}
    if (!activeId) {
      // 没有选中会话（例如会话树为空）：清掉上一轮的会话内容，避免中栏/右栏继续显示已不存在的会话。
      setMessages([])
      setAncestorMessages([])
      setAncestorError('')
      setAncestorHint('')
      setEmptyAncestorIds(new Set())
      setAncestorLoading(false)
      ancestorLoadingRef.current = false
      ancestorRequestRef.current = null
      setProjection(null)
      setRightError('')
      setRightLoading(false)
      setTasks([])
      setTaskCounts(null)
      setTasksError('')
      taskBeforeRef.current = undefined
      setDeliverableGroups([])
      setTabDeliverablesError('')
      closeTaskDetail()
      setGraphOpen(false)
      setTaskGraph(null)
      setError('')
      setLoadingMessages(false)
      return
    }
    const saved = scrollPositionsRef.current.get(activeId)
    restoreScrollRef.current = saved ?? null
    stickToBottomRef.current = saved === undefined
    void getPermissions(activeId).then((data) => setPermissions(data.permissions ?? null)).catch(() => setPermissions(null))
    setMessages([])
    setAncestorMessages([])
    setAncestorError('')
    setAncestorHint('')
    setEmptyAncestorIds(new Set())
    setAncestorLoading(false)
    ancestorLoadingRef.current = false
    ancestorRequestRef.current = null
    setProjection(null)
    // 切换会话：筛选与标签保留，列表、详情、任务图与批次展开态全部重来（§17.4）。
    setTasks([])
    setTaskCounts(null)
    setTasksError('')
    taskBeforeRef.current = undefined
    setDeliverableGroups([])
    setTabDeliverablesError('')
    setExpandedBatches(new Set())
    setBatchTasks({})
    batchRequestedRef.current = new Map()
    closeTaskDetail()
    setGraphOpen(false)
    setTaskGraph(null)
    // 收起状态按会话持久化；760–1023 抽屉档不读写（§17.2.3）。
    setRightCollapsed(typeof window.matchMedia === 'function' && window.matchMedia('(min-width: 760px) and (max-width: 1179px)').matches ? false : readInspCollapsed(activeId))
    void loadMessages(activeId)
    // 草稿会话还没落库，spec-projection 只会 404：不发请求，右栏显示占位；首条消息物化后再加载。
    if (activeSessionRef.current?.draft !== true) {
      void loadRight(activeId)
      void loadTabDeliverables(activeId)
    }
  }, [activeId, loadMessages, loadRight, loadTabDeliverables, closeTaskDetail])

  const applyUIState = useCallback((snapshot: UIState | null, live: boolean): void => {
    if (!snapshot || snapshot.sessionId !== activeIdRef.current) return
    const previous = uiRevisions.current.get(snapshot.sessionId) ?? { snapshot: -1, live: -1 }
    if (snapshot.revision < previous.snapshot || (live && snapshot.revision <= previous.live)) return
    uiRevisions.current.set(snapshot.sessionId, {
      snapshot: snapshot.revision,
      live: live ? snapshot.revision : previous.live,
    })
    setSessionUI(snapshot)
    if (!live) return
    if (snapshot.changed === 'page' && snapshot.page) {
      setPanelCommands([])
      setPage(snapshot.page)
    }
    if (snapshot.changed === 'panel' && snapshot.panel) {
      const command = { sessionId: snapshot.sessionId, revision: snapshot.revision, tab: snapshot.panel }
      setPanelCommands(current => [...current, command])
      setPage('chat')
    }
  }, [])
  const applyPanelCommand = useCallback((revision: number): void => {
    setPanelCommands(current => current[0]?.revision === revision ? current.slice(1) : current)
  }, [])
  useEffect(() => {
    if (!activeId || activeSession?.draft) return
    const controller = new AbortController()
    void getUIState(activeId, controller.signal).then(state => {
      if (!controller.signal.aborted && state?.sessionId === activeId) applyUIState(state, false)
    }).catch(() => {})
    return () => controller.abort()
  }, [activeId, activeSession?.draft, applyUIState])

  // 任务列表随会话与筛选重取；筛选值在会话之间保留。
  useEffect(() => {
    if (!activeId) return
    if (activeSessionRef.current?.draft === true) { setTasks([]); setTaskCounts(null); return }
    taskBeforeRef.current = undefined
    // 切换筛选后列表回顶（前端 spec §17.5.1）：滚动口是右栏内容区。
    if (typeof requestAnimationFrame === 'function') requestAnimationFrame(() => { const scroller = document.getElementById('insp-panel'); if (scroller) scroller.scrollTop = 0 })
    void loadTasks(activeId, taskFilter)
  }, [activeId, taskFilter, activeSession?.draft, loadTasks])

  const needsTaskPolling = !taskCounts || taskCounts.running > 0 || taskCounts.pending > 0
  useEffect(() => {
    if (!activeId || activeSession?.draft || page !== 'chat' || !needsTaskPolling) return
    const controller = new AbortController()
    let polling = false
    const poll = async (): Promise<void> => {
      if (polling || controller.signal.aborted || taskRefreshTimer.current !== null || activeIdRef.current !== activeId) return
      polling = true
      try {
        const taskId = currentDetailId.current
        const snapshot = await loadTasks(activeId, taskFilter, false, controller.signal)
        if (snapshot && !controller.signal.aborted && taskId && !snapshot.some((task) => task.id === taskId)) {
          await pollTaskDetail(activeId, taskId, controller.signal)
        }
      } finally { polling = false }
    }
    const timer = window.setInterval(() => { void poll() }, TASK_PROGRESS_POLL_MS)
    return () => { controller.abort(); window.clearInterval(timer) }
  }, [activeId, activeSession?.draft, loadTasks, needsTaskPolling, page, pollTaskDetail, taskFilter])


  // 进入会话即标记已读（POST /api/sessions/{id}/read，无 body），成功后本地即时清除该会话未读点；
  // 刷新页面后的未读状态仍完全以后端返回为准。
  // 判据是“进入即已读”，所以不看本地 hasUnread：列表可能还没刷新出未读，靠它判断会漏发标读请求，
  // 未读点就一直留着。草稿会话还没落库（draft.go CreateDraft），发过去只会 404，跳过。
  // 同一会话 1 秒内只发一次：列表刷新会让本 effect 重跑，不能重复发；切到别的会话再切回会重新发。
  useEffect(() => {
    if (!activeId) return
    const target = flatSessions.find((session) => session.id === activeId)
    if (!target || target.draft === true) return
    const now = Date.now()
    const last = lastMarkReadRef.current
    if (last !== null && last.sessionId === activeId && now - last.at < 1000) return
    void markRead(activeId)
  }, [activeId, flatSessions, markRead])

  useEffect(() => {
    if (!activeId) return
    let hasSubscribed = false
    const uiRead = new AbortController()
    let legacyRefresh: number | undefined
    let projectionTimer: number | undefined
    const refreshProjection = (): void => {
      window.clearTimeout(projectionTimer)
      const refreshRight = captureRightRefresh(activeId)
      if (refreshRight) projectionTimer = window.setTimeout(refreshRight, 250)
    }
    const events = connectEvents(activeId, {
      // since 是事件日志序号（数字），由 onCursor 从 WS 信封顶层 id 维护；消息 id 不能当游标。
      since: () => syncStateRef.current.lastEventId,
      onSubscribed: () => {
        // 首次 GET 和服务端注册之间可能已提交任务。队列生效后补取列表、计数和右栏投影。
        if (activeIdRef.current === activeId && activeSessionRef.current?.draft !== true) refreshTasksSoon(!hasSubscribed)
        if (activeSessionRef.current?.draft !== true) {
          void getUIState(activeId, uiRead.signal).then(state => {
            if (!uiRead.signal.aborted && state?.sessionId === activeId) applyUIState(state, false)
          }).catch(() => {})
        }
        hasSubscribed = true
      },
      onCursor: (eventId) => {
        const previous = syncStateRef.current.lastEventId
        if (previous === null || eventId > previous) syncStateRef.current.lastEventId = eventId
      },
      onError: (message) => {
        setConnection('error')
        setOpError(`实时订阅失败：${message}`)
      },
      onStatus: (next) => {
        setConnection(next)
        if (next === 'reconnecting') wasDisconnected.current = true
        if (next === 'open' && wasDisconnected.current) {
          wasDisconnected.current = false
          publishViewChange(activeId, 'reconnected')
          setFollowupRevision((value) => value + 1)
          refreshTasksSoon()
          void refreshSessions()
          void loadMessages(activeIdRef.current)
        }
      },
      onEvent: ({ type, id, eventId, data }) => {
        if (type === 'ui.state.changed') {
          if (!uiRead.signal.aborted && activeIdRef.current === activeId) applyUIState(decodeUIState(data), true)
          return
        }
        publishViewChange(activeId, type, type === 'view.updated' ? id : undefined)
        // 已读事件来自其他标签页/端：刷新列表让未读点跟随服务端状态；它不带事件游标，不能写入 since
        if (type === 'followup.updated') {
          if (data?.sourceSessionId === activeIdRef.current || data?.childSessionId === activeIdRef.current) {
            setFollowupRevision((value) => value + 1)
            void loadMessages(activeIdRef.current)
            refreshTasksSoon()
            void refreshSessions()
          }
          return
        }
        if (type === 'session_read') {
          receiveRead(id, unreadPosition(data))
          void loadSessions()
          return
        }
        // Project committed hints immediately and coalesce the authoritative tree refresh.
        if (type === 'session_unread') {
          receiveUnread(id, unreadPosition(data))
          if (unreadTimer.current !== null) window.clearTimeout(unreadTimer.current)
          unreadTimer.current = window.setTimeout(() => {
            unreadTimer.current = null
            void refreshSessions()
          }, 300)
          // 未读广播背后就是一条新消息：底部汇总也要跟上（与列表刷新同一节流，不互相触发）。
          scheduleStatsRefresh()
          return
        }
        // 任务域事件：按事件 id 与 (任务,步骤,序号)/(任务,轨迹序号) 去重后就地合并，不整页重载消息。
        if (type.startsWith('task.')) {
          applyTaskEvent({ ...(data ?? {}), type: type as TaskEvent['type'], id, eventId })
          return
        }
        if (type === 'reply.done' || type === 'message.done' || type === 'reply.retracted') refreshProjection()
        if (type === 'reply.retracted') {
          ignoredReplyIds.current.add(id)
          setMessages(current => current.map(message => message.id === id
            ? { ...message, status: 'retracted', text: '' } : message))
          return
        }
        const key = `${type}:${id}`
        if (eventIdsRef.current.has(key)) return
        eventIdsRef.current.add(key)
        if (eventIdsRef.current.size > 500) eventIdsRef.current = new Set([...eventIdsRef.current].slice(-250))
        // 消息类事件意味着 /api/stats 的 messages/tokens 已变；节流后静默刷新底部汇总。
        if (type === 'message.created' || type === 'reply.done' || type === 'message.done') scheduleStatsRefresh()
        if (reloadTimer.current !== null) window.clearTimeout(reloadTimer.current)
        reloadTimer.current = window.setTimeout(() => { void loadMessages(activeIdRef.current) }, 300)
      },
      onMessageCreated: (message) => {
        if (activeIdRef.current !== message.sessionId) return
        setMessages((current) => {
          const known = current.find(item => item.id === message.id)
          if (!known) return [...current, message].sort(compareMessages)
          // A replayed creation can supply the persisted order, but its initial body may
          // predate a live delta or a completed reply already shown on this client.
          if (known.sequence !== undefined || message.sequence === undefined) return current
          return current.map(item => item.id === message.id ? { ...item, at: message.at, sequence: message.sequence } : item).sort(compareMessages)
        })
      },
      onDelta: ({ id, delta, seq, sessionId }) => {
        if (activeIdRef.current !== activeId || (sessionId && sessionId !== activeId) || ignoredReplyIds.current.has(id)) return
        // An old server can broadcast unscoped deltas. Discover the message in this session
        // through its scoped history before displaying any part of an unknown reply.
        if (!sessionId && legacyRefresh === undefined) {
          legacyRefresh = window.setTimeout(() => {
            legacyRefresh = undefined
            if (activeIdRef.current === activeId) void loadMessages(activeId)
          }, 300)
        }
        if (typeof seq === 'number') { const prev = deltaSeqRef.current.get(id) ?? -1; if (seq <= prev) return; deltaSeqRef.current.set(id, seq) }
        setMessages((current) => {
          if (activeIdRef.current !== activeId) return current
          const index = current.findIndex((message) => message.id === id && message.sessionId === activeId)
          if (index < 0) {
            if (!sessionId) return current
            return [...current, { id, sessionId, role: 'agent', text: delta, at: Date.now(), status: 'streaming', agentId: 'simo' }]
          }
          const existing = current[index]
          if (existing.status !== 'streaming' && existing.text.endsWith(delta)) return current
          const next = [...current]
          next[index] = { ...existing, text: `${existing.text}${delta}`, status: 'streaming' }
          return next
        })
        if (reloadTimer.current !== null) window.clearTimeout(reloadTimer.current)
        reloadTimer.current = window.setTimeout(() => { void loadMessages(activeIdRef.current) }, 1400)
      },
    })
    eventsRef.current = events
    return () => {
      uiRead.abort()
      events.close()
      window.clearTimeout(projectionTimer)
      if (legacyRefresh !== undefined) window.clearTimeout(legacyRefresh)
      eventsRef.current = null
      if (reloadTimer.current !== null) window.clearTimeout(reloadTimer.current)
      if (unreadTimer.current !== null) { window.clearTimeout(unreadTimer.current); unreadTimer.current = null }
    }
  }, [activeId, applyTaskEvent, applyUIState, captureRightRefresh, loadMessages, loadSessions, receiveRead, receiveUnread, refreshSessions, refreshTasksSoon, scheduleStatsRefresh])

  // 组件卸载时清掉统计节流窗口，避免定时器回调落在已卸载的组件上。
  useEffect(() => () => {
    if (statsThrottleTimer.current !== null) {
      window.clearTimeout(statsThrottleTimer.current)
      statsThrottleTimer.current = null
    }
  }, [])

  useEffect(() => {
    const q = searchQuery.trim()
    if (!q) { setSearchResults(null); setSearchError(''); setSearching(false); return }
    let cancelled = false
    setSearching(true)
    setSearchError('')
    const timer = window.setTimeout(() => {
      // 左栏搜索 = 标题搜索：GET /api/sessions?q=（服务端含子会话），不再默认调消息正文搜索
      void listSessions(q)
        .then((data) => {
          if (cancelled) return
          if (data.notModified) {
            // 304：列表没变，保留当前结果引用（同一引用 React 不重渲染，界面不闪空）；
            // 只有当前还没有结果（例如重挂载后命中旧缓存）时才用缓存体兜底。
            setSearchResults((current) => current ?? dedupeSessions(data.sessions ?? (data.tree ? flattenTree(data.tree) : [])))
          } else {
            setSearchResults(dedupeSessions(data.sessions ?? (data.tree ? flattenTree(data.tree) : [])))
          }
          setSearchError('')
        })
        .catch((err: unknown) => {
          if (cancelled) return
          // 失败 ≠ 空结果：置空结果并用 searchError 进入错误态；侧栏错误分支优先，不会落到空态文案
          setSearchResults([])
          setSearchError(err instanceof Error ? err.message : '请稍后重试')
        })
        .finally(() => { if (!cancelled) setSearching(false) })
    }, 250)
    return () => { cancelled = true; window.clearTimeout(timer) }
  }, [searchQuery, searchRetry])

  useEffect(() => {
    if (page !== 'workbench') return
    let cancelled = false
    setWorkbenchError('')
    setWorkbenchLoading(true)
    void getStats('messages')
      .then(data => { if (!cancelled) applyStats(data) })
      .catch((err: unknown) => { if (!cancelled) setWorkbenchError(err instanceof Error ? err.message : '统计加载失败') })
      .finally(() => { if (!cancelled) setWorkbenchLoading(false) })
    return () => { cancelled = true }
  }, [page, applyStats, statsRefresh])

  useEffect(() => {
    if (page !== 'workbench') return
    let cancelled = false
    setMetricsLoading(true)
    setMetricsError('')
    void getMetrics(metricsRange)
      .then((data) => { if (!cancelled) setMetrics(data) })
      .catch((err: unknown) => { if (!cancelled) setMetricsError(metricsLoadErrorMessage(err)) })
      .finally(() => { if (!cancelled) setMetricsLoading(false) })
    return () => { cancelled = true }
  }, [page, metricsRange, metricsRefresh])

  const jumpToMessage = (index: number): void => {
    const node = document.querySelectorAll<HTMLElement>('.conversation-scroll [data-timeline-message]')[index]
    pinnedActiveRef.current = { index, until: performance.now() + 3000 }
    node?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    setActiveMessage(index)
  }

  const syncTimeline = (): void => {
    const scroller = scrollerRef.current
    if (!scroller) return
    const distance = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight
    stickToBottomRef.current = distance < 64
    setAtBottom(distance < 64)
    if (distance < 64) { setUnread(0); publishReadCursor() }
    scrollPositionsRef.current.set(activeIdRef.current, scroller.scrollTop)
    // 跳转后的平滑滚动全程都在重算 active；钉住期内保持点击的那一条，用户滚动或超时再交还。
    const pinned = pinnedActiveRef.current
    if (pinned && performance.now() < pinned.until) return
    pinnedActiveRef.current = null
    const nodes = [...scroller.querySelectorAll<HTMLElement>('[data-timeline-message]')]
    const top = scroller.getBoundingClientRect().top + 64
    let next = 0
    nodes.forEach((node, index) => { if (node.getBoundingClientRect().top <= top) next = index })
    setActiveMessage(next)
  }

  useEffect(() => {
    // 监听挂在 document 上而不是滚动容器本身：会话面板晚于首次 effect 挂载时，
    // 容器 ref 还是空的；按事件目标是否落在当前滚动容器内判断，晚挂载也能捕获。
    const releasePin = (event: Event): void => {
      const scroller = scrollerRef.current
      const target = event.target as Node | null
      if (scroller && target && (target === scroller || scroller.contains(target))) {
        pinnedActiveRef.current = null
      }
    }
    document.addEventListener('wheel', releasePin, { passive: true, capture: true })
    document.addEventListener('touchstart', releasePin, { passive: true, capture: true })
    document.addEventListener('pointerdown', releasePin, true)
    return () => {
      document.removeEventListener('wheel', releasePin, { capture: true })
      document.removeEventListener('touchstart', releasePin, { capture: true })
      document.removeEventListener('pointerdown', releasePin, true)
    }
  }, [])

  useEffect(() => {
    const onResize = (): void => { requestAnimationFrame(() => syncTimeline()) }
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  const stopStreaming = useCallback((): void => {
    const streaming = messages.filter((message) => message.status === 'streaming')
    // Composer 的「停止」是全局停止（streaming 为真时只渲染一个按钮，app.tsx:1028），
    // 因此对每条流式消息各发一帧，由后端按 messageId 精确取消；只带 sessionId 会让
    // 后端退化为“停该会话最新一条”，多流并发时会停错。
    for (const message of streaming) {
      ignoredReplyIds.current.add(message.id)
      eventsRef.current?.stop(message.id)
    }
    if (streaming.length === 0) return
    setMessages((current) => current.map((message) => message.status === 'streaming' ? { ...message, status: 'stopped' } : message))
  }, [messages])

  const send = async (text: string, attachments?: string[]): Promise<void> => {
    if (sendingRef.current) return
    sendingRef.current = true
    const sessionId = activeIdRef.current
    // 先记下发送前是否草稿：setSessions 清掉 draft 标记发生在 await loadMessages 之前，事后再读 ref 会拿到 false。
    const wasDraft = activeSessionRef.current?.draft === true
    setError('')
    // 同一次发送（重试/重连/失败重发）复用同一幂等键；只有新消息才生成新键。
    // 刷新后不要求跨会话保持，失败时保留 pending，成功后清除。
    const pending = pendingSendRef.current
    const clientMutationId = pending && pending.sessionId === sessionId && pending.text === text && JSON.stringify(pending.attachments) === JSON.stringify(attachments)
      ? pending.clientMutationId
      : `${tabId}:${Date.now()}:${++mutationSeqRef.current}`
    pendingSendRef.current = { sessionId, text, attachments, clientMutationId }
    try {
      try {
        syncStateRef.current.clientMutationId = clientMutationId
        await sendChat(sessionId, text, clientMutationId, attachments)
      } catch (err) {
        setError(err instanceof Error ? err.message : '发送失败')
        // 继续抛给 Composer：失败时保留用户输入（与卡片动作一致，library.tsx:578-580）
        throw err
      }
      pendingSendRef.current = null
      // 首条消息已送达 → 服务端把草稿物化成库记录（draft.go MaterializeDraft），侧栏菜单恢复可用。
      const local = pendingSessions.current.get(sessionId)
      if (local?.session.draft) {
        local.session = { ...local.session, draft: false }
        local.firstSendRead = sessionTreeRead.current
      }
      setSessions((current) => current.map((session) => session.id === sessionId && session.draft ? { ...session, draft: false } : session))
      try {
        await loadMessages(sessionId)
      } catch (err) {
        setError(err instanceof Error ? err.message : '消息刷新失败')
      }
      // 只针对本次发送前仍是草稿的会话请求投影：物化后右栏从占位切到真实数据；普通会话不额外刷新。
      if (wasDraft) void loadRight(sessionId)
    } finally { sendingRef.current = false }
  }

  const handleCardAction = async (card: Card, action: string, payload: Record<string, unknown>): Promise<void> => {
    if (activeSession?.archived) { setError('已归档会话为只读，不能提交卡片'); return }
    setError('')
    try {
      await submitCardAction(card.id, action, payload)
    } catch (err) {
      setError(err instanceof Error ? err.message : '卡片提交失败')
      // 继续抛给 CardBlock：保留卡片内联错误与「重试」态（library.tsx:254-261）
      throw err
    }
    await loadMessages(activeIdRef.current)
    await loadRight(activeIdRef.current)
  }

  const toggleArchive = async (id: string, archived: boolean): Promise<void> => {
    setOpError('')
    // 草稿只存在于服务端内存（draft.go CreateDraft），尚无可归档的库记录；归档接口对它只会 404。
    if (sessions.some((session) => session.id === id && session.draft)) {
      setOpError('发送第一条消息后可用')
      return
    }
    try {
      if (archived) await archiveSession(id)
      else await unarchiveSession(id)
    } catch (err) {
      setOpError(err instanceof Error ? err.message : (archived ? '归档失败' : '恢复失败'))
      return
    }
    await loadSessions()
    if (activeIdRef.current === id) void loadRight(id, true)
  }

  const togglePin = async (id: string, pinned: boolean): Promise<void> => {
    setOpError('')
    // AC-CONV-001-04：仅未归档会话可置顶。菜单已不渲染入口，这里再守一道，
    // 防止搜索结果等旧列表视图在会话被归档后仍拿着过期行触发置顶。
    // 用展平后的列表：sessions 只存根节点，子会话的归档状态在 children 里。
    if (flatSessions.some((session) => session.id === id && session.archived)) {
      setOpError('归档会话不可置顶')
      return
    }
    try {
      if (pinned) await pinSession(id)
      else await unpinSession(id)
    } catch (err) {
      setOpError(err instanceof Error ? err.message : (pinned ? '置顶失败' : '取消置顶失败'))
      return
    }
    // 置顶顺序以后端返回为准：重新拉取会话树，前端不做任何本地重排。
    await loadSessions()
  }

  const openArtifact = async (id: string): Promise<void> => {
    try {
      const target = projection?.deliverables.items.find((item) => item.id === id)
      if (target?.previewUrl) { window.open(target.previewUrl, '_blank', 'noopener,noreferrer'); return }
      if (target?.downloadUrl) { window.open(target.downloadUrl, '_blank', 'noopener,noreferrer'); return }
      const text = await getArtifactContent(id)
      const win = window.open('', '_blank', 'noopener,noreferrer')
      if (win) { win.document.write(`<pre style="white-space:pre-wrap;font:14px/1.6 Consolas,monospace;padding:24px">${text.replace(/[&<>]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' }[c] ?? c))}</pre>`); win.document.close() }
    } catch (err) {
      setRightError(err instanceof Error ? err.message : '交付物打开失败')
    }
  }

  const loadAncestor = async (): Promise<void> => {
    if (!nextParent) return
    if (ancestorLoadingRef.current) return ancestorRequestRef.current ?? Promise.resolve()
    ancestorLoadingRef.current = true
    const scope = ancestorScope.current
    ancestorRequestRef.current = (async (): Promise<void> => {
    const scroller = scrollerRef.current
    if (scroller) {
      const top = scroller.getBoundingClientRect().top
      const nodes = [...scroller.querySelectorAll<HTMLElement>('[data-timeline-message]')]
      const visible = nodes.find((node) => node.getBoundingClientRect().bottom > top + 1)
      prependAnchorRef.current = {
        scrollTop: scroller.scrollTop,
        scrollHeight: scroller.scrollHeight,
        id: visible?.dataset.timelineMessage ?? '',
        offset: visible ? visible.getBoundingClientRect().top - top : 0,
      }
    }
    setAncestorLoading(true)
    setAncestorError('')
    setAncestorHint('')
    try {
      const data = await getAllSessionMessages(nextParent.id)
      if (scope !== ancestorScope.current) return
      const incoming = (data.messages ?? []).filter((message) => !messages.some((existing) => existing.id === message.id) && !ancestorMessages.some((existing) => existing.id === message.id))
      // 空上级是常态：只记入已访问，按无上级处理，不渲染任何提示。
      if (incoming.length === 0) { setEmptyAncestorIds((current) => new Set(current).add(nextParent.id)) }
      else {
        setAncestorMessages((current) => mergeMessagePage(current, incoming))
        const chain = [...new Set([...ancestorMessages.map((message) => message.sessionId), nextParent.id])]
        publishTabSync({ type: 'ancestor_chain_changed', tabId, opId: `${tabId}:${Date.now()}`, at: Date.now(), sessionId: activeIdRef.current, chain })
      }
      stickToBottomRef.current = false
    } catch (err) {
      if (scope !== ancestorScope.current) return
      const raw = err instanceof Error ? err.message : '上级消息加载失败'
      // 403 只说明该段上下文不可读，用 1 条中性提示；413 仍是可重试的错误态。
      if (raw.includes('403')) setAncestorHint('无权读取该上级会话')
      else setAncestorError(raw.includes('413') ? '消息过多，暂不能完整加载' : raw)
    } finally {
      if (scope === ancestorScope.current) {
        ancestorLoadingRef.current = false
        ancestorRequestRef.current = null
        setAncestorLoading(false)
      }
    }
    })()
    return ancestorRequestRef.current ?? Promise.resolve()
  }

  const locateTask = (task: { title: string; id: string; messageId?: string }): void => {
    const exactId = task.messageId
    const index = exactId
      ? combinedMessages.findIndex((message) => message.id === exactId)
      : combinedMessages.findIndex((message) => message.sessionId === activeId && message.taskId === task.id)
    if (index < 0) {
      if (exactId) navigateFollowup({ sessionId: activeId, messageId: exactId })
      else openTaskDetail(task.id)
      return
    }
    jumpToMessage(index)
    const target = scrollerRef.current?.querySelectorAll<HTMLElement>('[data-timeline-message]')[index]
    target?.focus({ preventScroll: true })
    const card = target?.querySelector('article')
    card?.classList.add('is-flash')
    if (card) window.setTimeout(() => card.classList.remove('is-flash'), 1200)
  }

  const rename = async (id: string, title: string): Promise<void> => {
    setOpError('')
    try {
      await renameSession(id, title)
    } catch (err) {
      setOpError(err instanceof Error ? err.message : '重命名失败')
      // 继续抛给 Sidebar：由它在失败时保留编辑框与用户输入（library.tsx commit）
      throw err
    }
    await loadSessions()
  }

  const createSession = async (): Promise<void> => {
    const available = sessions.filter(session => !session.draft)
    // A materialized local draft can precede the root until the next tree read.
    const root = available.find(session => session.id === 'main') ?? available.find(session => session.parentId === '')
    const creation = ++sessionCreation.current
    const selection = ++sessionSelection.current
    setOpError('')
    try {
      const created = await createSessionDraft(root?.id ?? 'main', '新会话')
      const id = extractSessionId(created)
      if (!id || creation !== sessionCreation.current) return
      if (!storedSessionIds.current.has(id) && !pendingSessions.current.has(id)) {
        const session = { id, parentId: root?.id ?? 'main', title: '新会话', createdAt: Date.now(), archived: 0, pinned: false, draft: true }
        pendingSessions.current.set(id, { session })
        setSessions(current => [session, ...current])
      }
      if (selection === sessionSelection.current) switchSession(id)
    } catch (err) {
      if (selection === sessionSelection.current) setOpError(err instanceof Error ? err.message : '新建会话失败')
    }
  }

  const flatAll = useMemo(() => flattenTree(sessions), [sessions])
  // 搜索决定显示哪些行，读点来自同一份会话树。迟到的标题搜索响应不应复活刚清除的未读点。
  const sidebarSessions = useMemo(() => {
    if (!searchResults) return unreadMarks.size ? applyUnreadMarks(sessions, unreadMarks) : sessions
    const live = new Map(flatAll.map((session) => [session.id, session.hasUnread]))
    return searchResults.map((session) => {
      const hasUnread = unreadMarks.get(session.id)?.hasUnread ?? live.get(session.id)
      return hasUnread === undefined || hasUnread === session.hasUnread ? session : { ...session, hasUnread }
    })
  }, [searchResults, sessions, flatAll, unreadMarks])
  const activeMeta = flatAll.find((session) => session.id === activeId) ?? null
  // PRD-TASK-005：父层右栏「含 N 个子会话」的展开列表。数量以投影为准，这里只补标题与 id。
  const childSessions = useMemo(
    () => flatAll.filter((session) => session.parentId === activeId && !session.draft).map((session) => ({ id: session.id, title: session.title })),
    [flatAll, activeId],
  )
  const loadedAncestorIds = useMemo(() => new Set(ancestorMessages.map((message) => message.sessionId)), [ancestorMessages])
  const visitedAncestorIds = useMemo(() => new Set([...loadedAncestorIds, ...emptyAncestorIds]), [loadedAncestorIds, emptyAncestorIds])
  const nextParent = useMemo(() => {
    let cursor = activeMeta
    while (cursor && cursor.parentId) {
      const parent = flatAll.find((session) => session.id === cursor?.parentId)
      if (!parent) return null
      if (!visitedAncestorIds.has(parent.id)) return parent
      cursor = parent
    }
    return null
  }, [activeMeta, flatAll, visitedAncestorIds])
  useEffect(() => {
    let cancelled = false
    void Promise.all(flatAll.map(async (session) => {
      // 草稿会话没有可投影的 SessionSpec，不请求（请求只会 404，还会把失败当成交互时间）。
      if (session.draft === true) return [session.id, session.createdAt] as const
      try { const data = await getSpecProjection(session.id, 1, false); return [session.id, data.projection?.updatedAt ?? session.createdAt] as const } catch { return [session.id, session.createdAt] as const }
    })).then((entries) => { if (!cancelled) setActivityAt(Object.fromEntries(entries)) })
    return () => { cancelled = true }
  }, [flatAll])

  const ancestorChain = useMemo(() => {
    const ids: string[] = []
    let cursor = activeMeta
    while (cursor && cursor.parentId) {
      const parent = flatAll.find((session) => session.id === cursor?.parentId)
      if (!parent) break
      ids.unshift(parent.id)
      cursor = parent
    }
    return ids.filter((id) => loadedAncestorIds.has(id))
  }, [activeMeta, flatAll, loadedAncestorIds])

  const switchSession = useCallback((sessionId: string): void => {
    sessionSelection.current++
    if (activeIdRef.current === sessionId) return
    const scroller = scrollerRef.current
    if (scroller) scrollPositionsRef.current.set(activeIdRef.current, scroller.scrollTop)
    pinnedActiveRef.current = null
    userActiveChangeRef.current = true
    restoringActiveRef.current = false
    activeIdRef.current = sessionId
    setActiveId(sessionId)
  }, [])

  const navigateFollowup = (location: FollowupLocation): void => {
    setOpError('')
    setFollowupLocation(location)
    if (activeId !== location.sessionId) switchSession(location.sessionId)
  }

  useEffect(() => {
    if (!followupLocation || followupLocation.sessionId !== activeId) return
    const { sessionId, messageId, taskId } = followupLocation
    if (taskId) {
      setFollowupLocation(null)
      openTaskDetail(taskId)
      return
    }
    if (!messageId) { setFollowupLocation(null); return }
    if (loadingMessages) return
    if (messages.some((message) => message.id === messageId && message.sessionId === sessionId)) {
      const node = [...document.querySelectorAll<HTMLElement>('.conversation-scroll [data-timeline-message]')]
        .find((item) => item.dataset.timelineMessage === messageId)
      node?.scrollIntoView({ block: 'center' })
      node?.focus({ preventScroll: true })
      setFollowupLocation(null)
      return
    }
    // The source may predate the newest page. Keep only the referenced message in the timeline.
    let cancelled = false
    void getAllSessionMessages(sessionId).then((data) => {
      if (cancelled) return
      const source = data.messages?.find((message) => message.id === messageId && message.sessionId === sessionId)
      if (!source) {
        setOpError('来源消息已不可用')
        setFollowupLocation(null)
        return
      }
      setMessages((existing) => existing.some((message) => message.id === source.id) ? existing : [...existing, source].sort(compareMessages))
    }).catch((err: unknown) => {
      if (cancelled) return
      setOpError(err instanceof Error ? err.message : '来源消息读取失败')
      setFollowupLocation(null)
    })
    return () => { cancelled = true }
  }, [activeId, followupLocation, loadingMessages, messages, openTaskDetail])

  const combinedMessages = useMemo(() => {
    const seen = new Set<string>()
    return [...ancestorMessages, ...messages].filter((message) => { if (seen.has(message.id)) return false; seen.add(message.id); return true }).sort(compareMessages)
  }, [ancestorMessages, messages])
  const timelineGroupMessages = useMemo(() => {
    const order = new Map<string, number>()
    ancestorChain.forEach((id, index) => order.set(id, index))
    order.set(activeId, ancestorChain.length)
    return combinedMessages.map((message) => ({
      id: message.id, sessionId: message.sessionId, sessionTitle: message.sessionTitle ?? (flatAll.find((session) => session.id === message.sessionId)?.title ?? '会话'),
      sessionOrder: order.get(message.sessionId) ?? 0, isCurrentSession: message.sessionId === activeId,
      role: message.role, category: message.category as 'clarification' | 'progress' | 'confirmation' | 'result' | 'error' | undefined,
      at: message.at, dateKey: new Date(message.at).toISOString().slice(0, 10), summary: message.text,
    }))
  }, [combinedMessages, ancestorChain, activeId, flatAll])
  // 消息流任务卡的数据：详情最准，其次标签列表与累积索引里最近的一版（任务可能不在当前筛选里）。
  const taskLookup = useMemo(() => {
    const map = new Map<string, TaskView>()
    for (const task of Object.values(taskIndex)) map.set(task.id, task)
    for (const task of tasks) map.set(task.id, task)
    if (taskDetail) map.set(taskDetail.task.id, taskDetail.task)
    return map
  }, [taskIndex, tasks, taskDetail])

  // 汇总卡按 batchId 取任务：首屏 10 条，展开后 100 条；同一批次同一档只请求一次；失败保留卡片并可重试。
  useEffect(() => {
    if (!activeId) return
    for (const message of combinedMessages) {
      const batchId = message.batchId
      if (!batchId) continue
      // 批量消息同时带首个任务的 taskId 与 batchId：只要按汇总卡渲染就必须取批次条目。
      // taskCount 为 1 或缺失且带 taskId 时前端按单任务卡渲染，不取批次数据。
      if (message.taskId && (message.taskCount ?? 0) <= 1) continue
      const limit = expandedBatches.has(batchId) ? 100 : 10
      const requested = batchRequestedRef.current.get(batchId)
      if (requested !== undefined && requested >= limit) continue
      batchRequestedRef.current.set(batchId, limit)
      void (async () => {
        try {
          const data = await listSessionTasks(message.sessionId, { batchId, limit })
          if (activeIdRef.current !== activeId || batchRequestedRef.current.get(batchId) !== limit) return
          const normalized = data.tasks.map((task) => normalizeTaskView(task, message.sessionId))
          setBatchTasks((prev) => ({ ...prev, [batchId]: { tasks: normalized, total: data.total, limit } }))
          mergeTaskIndex(normalized)
        } catch {
          // 汇总卡加载失败不阻塞消息流：卡片保留标题与错误提示，重试时重新请求。
          if (activeIdRef.current !== activeId || batchRequestedRef.current.get(batchId) !== limit) return
          setBatchTasks((prev) => ({ ...prev, [batchId]: { tasks: [], total: message.taskCount ?? 0, limit, error: '任务加载失败' } }))
        }
      })()
    }
  }, [activeId, combinedMessages, expandedBatches, batchRetry, mergeTaskIndex])
  const retryFailedReply = (message: Message): void => {
    const index = combinedMessages.findIndex((item) => item.id === message.id)
    for (let cursor = index - 1; cursor >= 0; cursor -= 1) {
      const previous = combinedMessages[cursor]
      if (previous.sessionId !== message.sessionId || previous.role !== 'user') continue
      composerPrefillSeq.current += 1
      setComposerPrefill({ text: previous.text, seq: composerPrefillSeq.current })
      return
    }
  }
  const quotaPct = statsTotals?.tokens ? Math.min(100, Math.max(1, Math.round(statsTotals.tokens / 100000 * 100))) : 0
  const currentTaskDetail = taskDetail?.task.id === detailTaskId && taskDetail.task.sessionId === activeId ? taskDetail : null
  const selectedTask = currentTaskDetail?.task ?? tasks.find(task => task.id === detailTaskId && task.sessionId === activeId) ?? null
  const displayedTask = taskWithDeadlineReminder(selectedTask, taskDeadlineReminders)
  // 行数字直接取会话对象上的 messageCount（后端按会话自身统计），底部汇总仍用 statsTotals.messages。

  const taskInfoFor = (message: Message): MessageTaskInfo => {
    const task = message.taskId ? taskLookup.get(message.taskId) : undefined
    const batch = message.batchId ? batchTasks[message.batchId] : undefined
    const batchId = message.batchId
    const plan = message.taskPlan
    const openMessageTask = (taskId?: string): void => {
      if (!taskId) return
      if (message.sessionId === activeId) openTaskDetail(taskId)
      else navigateFollowup({sessionId: message.sessionId, taskId})
    }
    return {
      task,
      tasks: batch?.tasks ?? [],
      total: batch?.total ?? message.taskCount ?? 0,
      expanded: batchId ? expandedBatches.has(batchId) : false,
      busy: plan ? planActionBusyId === plan.id : task ? taskActionBusyId === task.id : false,
      error: plan
        ? (planActionError?.planId === plan.id ? planActionError.message : '')
        : (task && taskActionError?.taskId === task.id ? taskActionError.message : ''),
      onOpen: () => openMessageTask(message.taskId),
      onOpenTask: (item) => openMessageTask(item.id),
      onOpenSummary: () => {
        if (message.sessionId === activeId) changeRightTab('tasks')
        else {
          switchSession(message.sessionId)
          setRightTab('tasks')
          setTaskFilter('all')
          setJumpTaskId(null)
        }
      },
      summaryError: batch?.error,
      onRetrySummary: () => {
        if (!batchId) return
        batchRequestedRef.current.delete(batchId)
        setBatchRetry(attempt => attempt + 1)
      },
      onToggle: () => {
        if (!batchId) return
        setExpandedBatches((prev) => {
          const next = new Set(prev)
          if (next.has(batchId)) next.delete(batchId); else next.add(batchId)
          return next
        })
      },
      onConfirm: () => { if (task) void decideTask(task.id, 'confirm') },
      onCancel: () => { if (task) void decideTask(task.id, 'cancel') },
      onResume: () => { if (task) void resumeTaskById(task.id) },
      onConfirmPlan: plan ? () => { void decidePlan(plan.id, 'confirm') } : undefined,
      onRejectPlan: plan ? () => { void decidePlan(plan.id, 'reject') } : undefined,
    }
  }

  const emptyConversation = <EmptyState title={english ? 'Start a conversation with SIMO' : '开始和司墨对话'} description={english ? 'Share a request, save a note, or delegate a task. Progress and results will appear here.' : '说需求、记信息、派任务，过程和结果都会回流到这里。'} action={<button className="btn sm" type="button" onClick={() => document.querySelector<HTMLTextAreaElement>('.composer textarea')?.focus()}>{english ? 'Send the first message' : '发送第一条消息'}</button>} />

  return (
    <div className="app">
      <aside className="sidebar">
        <div className="brand"><span className="mark" /><b>司墨</b><span>v4.1</span></div>
        <Sidebar sessions={sidebarSessions} activeId={activeId} onSelect={switchSession} onRename={rename} onCreate={() => void createSession()} onRefresh={() => void loadSessions()} connection={connection} loading={sessionsLoading} error={sessionsError} searchQuery={searchQuery} onSearch={setSearchQuery} searching={searching} searchError={searchError} onRetrySearch={retrySearch} onArchive={(id, archived) => void toggleArchive(id, archived)} onPin={(id, pinned) => void togglePin(id, pinned)} usageTotal={statsTotals?.tokens ?? null} quotaPct={quotaPct} sessionCount={sessionCount || flatSessions.length} archivedCount={flatSessions.filter((session) => Boolean(session.archived)).length} messageCount={statsTotals?.messages ?? null} statsError={statsError} />
      </aside>
      <div className="main">
        <header className="topbar">
          <div className="crumb">司墨 / <b>{page === 'chat' ? activeSession?.title ?? (english ? 'No session selected' : '未选择会话') : page === 'schedules' ? (english ? 'Schedules' : '调度') : page === 'settings' ? (english ? 'Settings & system' : '设置与系统') : page === 'tools' ? (english ? 'Tools & capabilities' : '工具与能力') : page === 'team' ? (english ? 'Teams & agents' : '团队与智能体') : (english ? 'Workbench' : '工作台')}</b></div>
          <Segmented value={page} onChange={setPage} />
          <div className="top-right">
            <MemoryEntry sessionId={activeId} />
            {page === 'chat' && taskCounts && taskCounts.all > 0 && (
              <button type="button" className="topbar-task-graph" aria-label={english ? 'Task graph' : '任务图'} title={english ? 'Task graph' : '任务图'} aria-disabled={taskCounts.all === 0} onClick={openTaskGraph}>{english ? 'Task graph' : '任务图'}</button>
            )}
            <span className="status"><i className={`connection-dot ${connection === 'open' ? 'open' : connection === 'error' || connection === 'closed' ? 'closed' : ''}`} />{connection === 'open' ? (english ? 'Connected' : '已连接') : connection === 'reconnecting' ? (english ? 'Reconnecting' : '重连中') : connection === 'error' ? (english ? 'Subscription failed' : '订阅失败') : connection === 'closed' ? (english ? 'Connection closed' : '连接已关闭') : (english ? 'Connecting' : '连接中')}</span>
            <button type="button" className="icon-btn" aria-label={english ? 'Settings' : '设置'} title={english ? 'Settings' : '设置'} onClick={() => setPage('settings')}><Icon name="gear" /></button>
            <span className="ok-avatar">Y</span>
          </div>
        </header>

        {page === 'chat' ? (
          <section className="page-chat" aria-label={english ? 'Chat' : '对话'}>
            <div className="context">
              <div className="context-title"><h1>{activeSession?.title ?? (english ? 'No session selected' : '未选择会话')}</h1><span className="muted">{english ? 'Main window · aggregate view' : '主窗口 · 聚合视图'}</span>{activeSession?.archived ? <span className="badge warning">{english ? 'Archived · read-only' : '已归档 · 只读'}</span> : null}</div>
              <span className="seg"><button type="button" className="active">{english ? 'This session' : '仅本会话'}</button><button type="button" disabled title={english ? 'This version loads the current session only' : '当前版本仅加载当前会话'}>{english ? 'Include child sessions' : '含子会话'}</button></span>
            </div>
            <div className="chat">
              <div className="chat-col">
                <div className="chat-tabs"><span className="chat-chip">{english ? 'Chat' : '对话'}</span></div>
                <div className="chat-body">
                  <ConversationPanel
                    density={appearance?.layout === 'compact' ? 'compact' : 'normal'}
                    timeline={<TimelineGroups ariaLabel={english ? 'Message timeline' : '消息时间轴'} messages={timelineGroupMessages} currentSessionId={activeId} activeMessageId={combinedMessages[activeMessage]?.id} onJump={(messageId) => { const index = combinedMessages.findIndex((message) => message.id === messageId); if (index >= 0) { jumpToMessage(index) } }} />}
                    state={loadingMessages && messages.length === 0 ? 'loading' : error && messages.length === 0 ? 'error' : combinedMessages.length === 0 && !nextParent ? 'empty' : 'ready'}
                    empty={emptyConversation}
                    error={<ErrorState title={english ? 'Could not load messages' : '消息加载失败'} description={error} onRetry={() => void loadMessages(activeId)} />}
                    onRetry={() => void loadMessages(activeId)}
                    scrollRef={scrollerRef}
                    onScroll={syncTimeline}
                  >
                    <div className="chat-inner">
                      {nextParent && <div className="message-top"><button className="btn sm" type="button" disabled={ancestorLoading} aria-busy={ancestorLoading} title={nextParent.title} aria-label={`显示上级会话：${nextParent.title}`} onClick={() => void loadAncestor()}>{ancestorLoading ? '加载中…' : '显示上级会话'}</button></div>}
                      {nextParent && combinedMessages.length === 0 && emptyConversation}
                      {ancestorError && <p className="err-text" role="alert">{ancestorError}</p>}
                      {ancestorHint && <p className="ancestor-hint" role="status">{ancestorHint}</p>}
                      {error && messages.length > 0 && <p className="err-text" role="alert">{error}</p>}
                      {combinedMessages.map((message, index) => {
                        const previous = combinedMessages[index - 1]
                        const divider = !previous || previous.sessionId !== message.sessionId
                        return <div key={message.id} data-timeline-message={message.id} tabIndex={-1}>{divider && <div className="session-divider"><span>{message.sessionTitle ?? (message.sessionId === activeId ? activeSession?.title : '会话')}</span></div>}<MessageItem message={message} onCardAction={handleCardAction} readOnly={Boolean(activeSession?.archived) || message.sessionId !== activeId} onRetry={retryFailedReply} taskInfo={message.category === 'task' || message.category === 'confirmation' || (message.category === 'progress' && message.taskId) ? taskInfoFor(message) : undefined} /></div>
                      })}
                    </div>
                  </ConversationPanel>
                  {!atBottom && <button type="button" className="jump-bottom" onClick={scrollToBottom}>回到底部{unread > 0 ? ` · ${unread} 条新消息` : ''}</button>}
                </div>
                <Composer key={activeId} session={activeSession ?? undefined} disabled={!activeId || Boolean(activeSession?.archived)} streaming={messages.some((message) => message.status === 'streaming')} onSend={send} onStop={stopStreaming} prefill={composerPrefill ?? undefined} draftValue={composerDrafts[activeId] ?? ''} onDraftChange={value => setComposerDrafts(current => ({ ...current, [activeId]: value }))} />
              </div>
              <RightPanel
                session={activeSession}
                projection={projection}
                followups={activeSession && !activeSession.draft ? <SessionFollowups key={activeId} sessionId={activeId} revision={followupRevision} onNavigate={navigateFollowup} /> : null}
                loading={rightLoading}
                error={rightError}
                onRetry={() => void loadRight(activeId)}
                onTaskClick={locateTask}
                onArtifactOpen={(id) => void openArtifact(id)}
                onExpandGroup={expandRightGroup}
                groupErrors={rightGroupErrors}
                counts={taskCounts}
                tasks={tasks}
                tasksLoading={tasksLoading}
                tasksError={tasksError}
                tasksHasMore={tasksHasMore}
                taskFilter={taskFilter}
                jumpTaskId={jumpTaskId ?? undefined}
                tab={rightTab}
                onTabChange={changeRightTab}
                collapsed={rightCollapsed}
                onCollapsedChange={changeRightCollapsed}
                panelCommand={panelCommands[0]?.sessionId === activeId ? panelCommands[0] : undefined}
                onPanelCommandApplied={applyPanelCommand}
                onTaskFilterChange={setTaskFilter}
                onOpenTask={openTaskDetail}
                onJumpToTasks={jumpToTasks}
                onChangeListTask={activeSession?.archived ? undefined : changeListTask}
                childSessions={childSessions}
                onOpenChildSession={(sessionId) => switchSession(sessionId)}
                sourceSessionTitle={activeMeta && activeMeta.parentId ? activeMeta.title : ''}
                onLoadMoreTasks={() => { if (activeId) void loadTasks(activeId, taskFilter, true) }}
                onRetryTasks={() => { if (activeId) { taskBeforeRef.current = undefined; void loadTasks(activeId, taskFilter) } }}
                deliverableGroups={deliverableGroups}
                deliverablesLoading={tabDeliverablesLoading}
                deliverablesError={tabDeliverablesError}
                deliverablesHasMore={tabDeliverablesHasMore}
                deliverablesTotal={tabDeliverablesTotal}
                deliverablesFileCount={tabDeliverablesFileCount}
                onLoadMoreDeliverables={() => void loadMoreTabDeliverables()}
                onRetryDeliverables={() => { if (activeId) void loadTabDeliverables(activeId) }}
                onOpenTaskById={(taskId) => openTaskDetail(taskId)}
                onOpenFile={openTaskFile}
                detailTaskId={detailTaskId}
                detail={currentTaskDetail && displayedTask && displayedTask !== selectedTask ? { ...currentTaskDetail, task: displayedTask } : currentTaskDetail}
                detailTask={detailNotFound ? null : displayedTask}
                detailLoading={detailLoading}
                detailError={detailError}
                jumpStepId={jumpStepId}
                onCloseDetail={closeTaskDetail}
                onLoadEarlierTraces={activeId && detailTaskId ? async (before) => {
                  const page = await getTaskDetail(activeId, detailTaskId, { traceBefore: String(before) })
                  return normalizeTaskDetail(page, activeId)
                } : undefined}
                onRetryDetail={() => { if (activeId && detailTaskId) void loadTaskDetail(activeId, detailTaskId) }}
                onResumeDetail={() => { if (detailTaskId) void resumeTaskById(detailTaskId) }}
                resumeBusy={detailTaskId ? taskActionBusyId === detailTaskId : false}
                resumeNotice={resumeNotice?.taskId === detailTaskId ? resumeNotice?.text : ''}
                resumeError={resumeError?.taskId === detailTaskId ? resumeError?.message : ''}
                graphOpen={graphOpen}
                graph={taskGraph}
                graphLoading={graphLoading}
                graphError={graphError}
                onCloseGraph={() => setGraphOpen(false)}
                onRetryGraph={() => { if (activeId) void loadTaskGraph(activeId) }}
              />
            </div>
          </section>
        ) : page === 'team' ? (
          <TeamHub sessionId={activeId || MAIN_SESSION_ID} />
        ) : page === 'schedules' ? (
          <section className="page-workbench" aria-label="调度"><div className="page"><div className="page-inner"><ScheduleDashboard sessionId={activeId || MAIN_SESSION_ID} onOpenSession={id => { switchSession(id); setPage('chat') }} /></div></div></section>
        ) : page === 'settings' ? (
          <SettingsAndSystem onOpenTools={() => setPage('tools')} themeOverride={themeOverride} onThemeChange={takeOverTheme} />
        ) : page === 'tools' ? (
          <ToolsCapabilities />
        ) : (
          <section className="page-workbench" aria-label={english ? 'Workbench' : '工作台'}>
            <div className="page"><div className="page-inner">
              <div className="page-head"><h1>{english ? 'Workbench' : '工作台'}</h1></div>
              <MetricsDashboard
                state={metricsLoading ? 'loading' : metricsError ? 'error' : metrics && (metrics.totals.turns > 0 || metrics.totals.messages > 0 || metrics.totals.tasks > 0) ? 'ready' : 'empty'}
                windowKind={metricsRange}
                data={metrics ?? undefined}
                errorMessage={metricsError || undefined}
                onWindowChange={(value) => setMetricsRange(value)}
                onRetry={() => setMetricsRefresh(n=>n+1)}
              />
              <WorkbenchSummary totals={statsTotals} buckets={buckets} loading={workbenchLoading} error={workbenchError}
                permissions={permissions} sessions={flatSessions} sessionLoading={sessionsLoading} sessionError={sessionsError} activeAt={activityAt}
                retry={() => setStatsRefresh(n=>n+1)} retrySessions={() => { void loadSessions().catch(()=>{}) }}
                open={id => { switchSession(id); setPage('chat') }} />
              {activeId && <CustomViews key={activeId} sessionId={activeId} goToChat={text=>{
                setComposerPrefill({text, seq:++composerPrefillSeq.current})
                setPage('chat')
              }}/>}
              <WorkbenchDeliverables renderMarkdown={renderFileMarkdown} onChat={() => setPage('chat')} />
            </div></div>
          </section>
        )}
      </div>
      {opError && <button type="button" className="toast" role="alert" title="点击关闭" onClick={() => setOpError('')}>{opError}</button>}
      <StatusBar connection={connection} />
    </div>
  )
}
