import { useCallback, useEffect, useRef, useState } from 'react';
import { request } from '../api';
import { useAppPreferences } from '../preferences';
type Agent = {
  id: string;
  name: string;
  model?: string;
  role?: string;
  persona?: string;
};
type Member = {
  id: string;
  sessionId: string;
  roleKey: string;
  agentId: string;
  name: string;
  status: string;
};
type Team = {
  id: string;
  name: string;
  leadSessionId: string;
  status: string;
  templateId?: string;
};
type Snapshot = {
  team: Team | null;
  members: Member[];
};
type BoardItem = {
  agentId: string;
  name: string;
  role: string;
  status: string;
  progress: number;
  sessionId: string;
  taskId?: string;
  stateReason?: string;
  attempt?: number;
};
type BoardWarning = {
  code: string;
  message: string;
};
type BoardProjection = {
  members: BoardItem[];
  warnings: BoardWarning[];
};
type Trigger = {
  id: string;
  fromMemberId: string;
  toMemberId: string;
  status: string;
  onEvent: string;
  retryCount: number;
  maxRetries: number;
};
type TeamMessage = {
  id: string;
  fromSessionId: string;
  toSessionId: string;
  payload?: {
    content?: string;
  };
  status: string;
  createdAt: number;
};
async function readTeamBoard(sessionId: string, team: Team | null, members: Member[]): Promise<BoardProjection> {
  const sessions = team
    ? [...new Set(members.filter(member => member.status === 'active').map(member => member.sessionId))]
    : [sessionId];
  if (sessions.length === 0)
    sessions.push(team?.leadSessionId ?? sessionId);
  const results = await Promise.all(sessions.map(id => request<{
    members?: BoardItem[];
    warnings?: BoardWarning[];
  }>(`/api/team?sessionId=${encodeURIComponent(id)}`)));
  return {
    members: results.flatMap(result => result.members ?? []),
    warnings: results.flatMap(result => result.warnings ?? []),
  };
}
/** Live team and agent projection. All displayed state comes from the persisted API. */
export function TeamHub({ sessionId }: {
  sessionId: string;
}): React.ReactNode {
  const english = useAppPreferences().language === 'en-US';
  const text = (zh: string, en: string): string => english ? en : zh;
  const [agents, setAgents] = useState<Agent[]>([]);
  const [snapshot, setSnapshot] = useState<Snapshot>({ team: null, members: [] });
  const [board, setBoard] = useState<BoardItem[]>([]);
  const [boardWarnings, setBoardWarnings] = useState<BoardWarning[]>([]);
  const [templateId, setTemplateId] = useState('');
  const [triggers, setTriggers] = useState<Trigger[]>([]);
  const [messages, setMessages] = useState<TeamMessage[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [name, setName] = useState('');
  const [memberNames, setMemberNames] = useState('研究员, 工程师');
  const [roleAgentIds, setRoleAgentIds] = useState<Record<number, string>>({});
  const [message, setMessage] = useState('');
  const [taskGoal, setTaskGoal] = useState('独立核验材料，整理可验证结论与来源。');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const activeSessionId = useRef(sessionId);
  activeSessionId.current = sessionId;
  const loadGeneration = useRef(0);
  const isCurrentSession = () => activeSessionId.current === sessionId;
  useEffect(() => {
    try {
      setTemplateId(window.sessionStorage.getItem(`simo.team.template.${sessionId}`) ?? '');
    }
    catch {
      setTemplateId('');
    }
  }, [sessionId]);
  const load = useCallback(async () => {
    const generation = ++loadGeneration.current;
    const isCurrentLoad = () => generation === loadGeneration.current && isCurrentSession();
    setLoading(true);
    setError('');
    try {
      const [roster, projection] = await Promise.all([
        request<{
          agents?: Agent[];
        }>('/api/agents'),
        request<Snapshot>(`/api/sessions/${encodeURIComponent(sessionId)}/team`),
      ]);
      if (!isCurrentLoad()) return;
      setAgents(roster.agents ?? []);
      const nextSnapshot = { team: projection.team ?? null, members: projection.members ?? [] };
      setSnapshot(nextSnapshot);
      const nextBoard = await readTeamBoard(sessionId, nextSnapshot.team, nextSnapshot.members);
      if (!isCurrentLoad()) return;
      setBoard(nextBoard.members);
      setBoardWarnings(nextBoard.warnings);
      if (projection.team?.id) {
        const teamPath = `/api/teams/${encodeURIComponent(projection.team.id)}`;
        const [triggerData, messageData] = await Promise.all([
          request<{
            triggers?: Trigger[];
          }>(`${teamPath}/triggers`),
          request<{
            messages?: TeamMessage[];
          }>(`${teamPath}/messages?sessionId=${encodeURIComponent(sessionId)}`),
        ]);
        if (!isCurrentLoad()) return;
        setTriggers(triggerData.triggers ?? []);
        setMessages(messageData.messages ?? []);
      }
      else {
        setTriggers([]);
        setMessages([]);
      }
    }
    catch (cause) {
      if (isCurrentLoad()) setError(cause instanceof Error ? cause.message : '团队信息加载失败');
    }
    finally {
      if (isCurrentLoad()) setLoading(false);
    }
  }, [sessionId]);
  useEffect(() => {
    setSnapshot({ team: null, members: [] });
    setBoard([]);
    setBoardWarnings([]);
    setTriggers([]);
    setMessages([]);
    setError('');
    setNotice('');
    setBusy(false);
    void load();
    return () => { loadGeneration.current += 1; };
  }, [load]);
  const roleTitles = memberNames.split(',').map(title => title.trim()).filter(Boolean);
  const recommendedAgentId = (title: string, index: number) => {
    const normalized = title.toLocaleLowerCase();
    const matched = agents.find(agent => [agent.id, agent.name, agent.role].some(value => value && (normalized.includes(value.toLocaleLowerCase()) || value.toLocaleLowerCase().includes(normalized))));
    return matched?.id ?? agents[index]?.id ?? 'default';
  };
  const roleAgentId = (title: string, index: number) => roleAgentIds[index] ?? recommendedAgentId(title, index);
  const create = async () => {
    const isCurrent = isCurrentSession;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const args = { sessionId, name: name.trim() || '新团队', ...(templateId ? { templateId } : { members: roleTitles.map((member, index) => ({ name: member, roleKey: `member-${index + 1}`, agentId: roleAgentId(member, index) })) }) };
      await request('/api/actions/team.create', { method: 'POST', body: JSON.stringify(args) });
      if (!isCurrent()) return;
      setNotice(text('团队已创建并保存', 'Team created and saved.'));
      await load();
    }
    catch (cause) {
      if (isCurrent()) setError(cause instanceof Error ? cause.message : text('创建团队失败', 'Could not create the team.'));
    }
    finally {
      if (isCurrent()) setBusy(false);
    }
  };
  const saveTemplate = async () => {
    const isCurrent = isCurrentSession;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const roles = roleTitles.map((title, index) => ({ roleKey: `member-${index + 1}`, title, agentId: roleAgentId(title, index), responsibilities: title }));
      const result = await request<{
        data?: {
          id?: string;
        };
        id?: string;
      }>('/api/actions/team.template.upsert', { method: 'POST', body: JSON.stringify({ sessionId, name: name.trim() || '团队角色模板', roles }) });
      if (!isCurrent()) return;
      const id = result.data?.id ?? result.id;
      if (!id)
        throw new Error('模板已保存但没有返回模板编号，请刷新后重试');
      setTemplateId(id);
      try {
        window.sessionStorage.setItem(`simo.team.template.${sessionId}`, id);
      }
      catch { /* session storage may be unavailable */ }
      setNotice(text(`角色模板已保存（${id}），可用于创建团队`, `Role template saved (${id}) and ready to use.`));
    }
    catch (cause) {
      if (isCurrent()) setError(cause instanceof Error ? cause.message : text('保存模板失败', 'Could not save the template.'));
    }
    finally {
      if (isCurrent()) setBusy(false);
    }
  };
  const createTrigger = async () => {
    if (!snapshot.team || snapshot.members.length < 2)
      return;
    const isCurrent = isCurrentSession;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request('/api/actions/team.trigger.create', { method: 'POST', body: JSON.stringify({ sessionId, teamId: snapshot.team.id, fromMemberId: snapshot.members[0].id, toSessionId: snapshot.members[1].sessionId, content: '请复核对方提交的团队交付物', idempotencyKey: `team-trigger-${snapshot.team.id}` }) });
      if (!isCurrent()) return;
      setNotice(text('角色触发器已保存', 'Role handoff trigger saved.'));
      await load();
    }
    catch (cause) {
      if (isCurrent()) setError(cause instanceof Error ? cause.message : text('创建触发器失败', 'Could not create the trigger.'));
    }
    finally {
      if (isCurrent()) setBusy(false);
    }
  };
  const fireTrigger = async (trigger: Trigger) => {
    const isCurrent = isCurrentSession;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request('/api/actions/team.trigger.fire', {
        method: 'POST', body: JSON.stringify({
          id: trigger.id, artifactId: '', summary: '上游成员已完成交付，请下游角色开始复核。',
        })
      });
      if (!isCurrent()) return;
      setNotice(text('角色交接已投递到目标成员会话', 'Role handoff sent to the target member session.'));
      await load();
    }
    catch (cause) {
      if (isCurrent()) setError(cause instanceof Error ? cause.message : text('角色交接失败', 'Role handoff failed.'));
    }
    finally {
      if (isCurrent()) setBusy(false);
    }
  };
  const sendInternal = async () => {
    const team = snapshot.team;
    if (!team || snapshot.members.length < 2 || !message.trim())
      return;
    const isCurrent = isCurrentSession;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request('/api/actions/team.message.send', { method: 'POST', body: JSON.stringify({ sessionId, teamId: team.id, fromSessionId: snapshot.members[0].sessionId, toSessionId: snapshot.members[1].sessionId, content: message.trim(), idempotencyKey: `team-ui-${crypto.randomUUID()}` }) });
      if (!isCurrent()) return;
      setMessage('');
      setNotice(text('内部消息已投递', 'Internal message delivered.'));
      await load();
    }
    catch (cause) {
      if (isCurrent()) setError(cause instanceof Error ? cause.message : text('消息投递失败', 'Could not deliver the message.'));
    }
    finally {
      if (isCurrent()) setBusy(false);
    }
  };
  const dispatchParallelTasks = async () => {
    const team = snapshot.team;
    const members = snapshot.members.filter(member => member.status === 'active').slice(0, 3);
    if (!team || team.leadSessionId !== sessionId || members.length < 2 || !taskGoal.trim())
      return;
    const isCurrent = isCurrentSession;
    setBusy(true);
    setError('');
    setNotice('');
    const storageKey = `simo.team.dispatch.${team.id}`;
    let clientMutationId = '';
    try {
      clientMutationId = window.sessionStorage.getItem(storageKey) ?? '';
      if (!clientMutationId) {
        clientMutationId = `team-${crypto.randomUUID()}`;
        window.sessionStorage.setItem(storageKey, clientMutationId);
      }
    }
    catch {
      clientMutationId = `team-${crypto.randomUUID()}`;
    }
    try {
      await request('/api/actions/team.tasks.dispatch', {
        method: 'POST', body: JSON.stringify({
          sessionId, teamId: team.id, clientMutationId, goal: taskGoal.trim(),
          assignments: members.map(member => ({ memberId: member.id, title: `${member.name}：${taskGoal.trim()}` })),
        })
      });
      if (!isCurrent()) return;
      try {
        window.sessionStorage.removeItem(storageKey);
      }
      catch { /* storage may be unavailable */ }
      setNotice(text(`已为 ${members.length} 位成员并行分派任务`, `Tasks dispatched to ${members.length} team members in parallel.`));
      await load();
    }
    catch (cause) {
      if (isCurrent()) setError(cause instanceof Error ? cause.message : text('并行任务派发失败', 'Could not dispatch parallel tasks.'));
    }
    finally {
      if (isCurrent()) setBusy(false);
    }
  };
  const cancelTask = async (item: BoardItem) => {
    if (!item.taskId)
      return;
    const isCurrent = isCurrentSession;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request(`/api/tasks/${encodeURIComponent(item.taskId)}/cancel?sessionId=${encodeURIComponent(item.sessionId)}`, { method: 'POST' });
      if (!isCurrent()) return;
      setNotice(text(`已取消任务：${item.name}`, `Cancelled task: ${item.name}`));
      await load();
    }
    catch (cause) {
      if (isCurrent()) setError(cause instanceof Error ? cause.message : text('取消团队任务失败', 'Could not cancel the team task.'));
    }
    finally {
      if (isCurrent()) setBusy(false);
    }
  };
  useEffect(() => {
    if (!snapshot.team || !board.some(item => item.taskId && ['queued', 'pending', 'running'].includes(item.status)))
      return;
    let active = true;
    let requestSequence = 0;
    const timer = window.setInterval(() => {
      const requestId = ++requestSequence;
      void readTeamBoard(sessionId, snapshot.team, snapshot.members).then(nextBoard => {
        if (active && requestId === requestSequence && isCurrentSession()) {
          setBoard(nextBoard.members);
          setBoardWarnings(nextBoard.warnings);
          if (nextBoard.warnings.length === 0) setError('');
        }
      }).catch(cause => {
        if (active && requestId === requestSequence && isCurrentSession()) setError(cause instanceof Error ? cause.message : text('读取任务进度失败', 'Could not load task progress.'));
      });
    }, 1200);
    return () => { active = false; window.clearInterval(timer); };
  }, [board, sessionId, snapshot]);
  return <section className="page-workbench" aria-label={text('团队与智能体', 'Teams & agents')}><div className="page"><div className="page-inner">
    <header className="page-head"><div><h1>{text('团队与智能体', 'Teams & agents')}</h1><p>{text('查看可用智能体、团队成员和保存后的协作投影。', 'View available agents, team members, and saved collaboration state.')}</p></div><button type="button" className="btn sm" onClick={() => void load()} disabled={loading}>{text('刷新', 'Refresh')}</button></header>
    {error && <div role="alert" className="notice error"><span>{error}</span><button type="button" className="btn sm" onClick={() => void load()}>{text('重试', 'Retry')}</button></div>}
    {boardWarnings.length > 0 && <div role="alert" className="notice warning">
      <span>{[...new Set(boardWarnings.map(warning => warning.message))].join('；')}</span>
      <button type="button" className="btn sm" onClick={() => void load()}>{text('重试', 'Retry')}</button>
    </div>}
    {notice && <p role="status" className="notice success">{notice}</p>}
    {loading ? <p role="status">{text('正在加载团队与智能体…', 'Loading teams and agents…')}</p> : <>
      <section className="team-section" aria-labelledby="team-roster-title">
        <h2 id="team-roster-title">{text('智能体 roster 与模型', 'Agent roster and models')}</h2>{agents.length ? <ul className="team-agent-list">{agents.map(agent => <li key={agent.id}>
          <strong>{agent.name}</strong>
          <span>{agent.model || text('模型由运行时配置', 'Model configured at runtime')}</span>
          <small>{agent.role}{agent.persona ? ` · ${agent.persona}` : ''}</small>
        </li>)}</ul> : <p>{text('暂无可用智能体', 'No agents are available.')}</p>}</section>
      <section className="team-section" aria-labelledby="team-members-title">
        <h2 id="team-members-title">{text('成员与隔离', 'Members and isolation')}</h2>{snapshot.team ? <>
          <p>
            <strong>{snapshot.team.name}</strong> · 负责人会话 {snapshot.team.leadSessionId} · {snapshot.team.status}</p>
          <p className="muted">{text('成员与内部消息按团队会话边界保存。成员视图为只读投影。', 'Members and internal messages stay within team session boundaries. Member views are read-only projections.')}</p>
          <ul className="team-member-list">{snapshot.members.map(member => <li key={member.id}>
            <span>{member.name}</span>
            <span>{member.roleKey}</span>
            <span>{member.agentId}</span>
            <span>{member.status}</span>
            <code>{member.sessionId}</code>
          </li>)}</ul>{snapshot.members.length > 1 && <div className="team-inline-form">
            <label>{text('发送团队内部消息', 'Send an internal team message')}<input value={message} onChange={event => setMessage(event.target.value)} placeholder={text('写一条仅发给团队成员的消息', 'Write a message for team members only')} />
            </label>
            <button type="button" className="btn sm" disabled={busy || !message.trim()} onClick={() => void sendInternal()}>{text('发送', 'Send')}</button>
          </div>}
          {snapshot.team.leadSessionId === sessionId && snapshot.members.filter(member => member.status === 'active').length > 1 && <div className="team-dispatch-form">
            <label>{text('并行任务目标', 'Parallel task goal')}<input aria-label={text('团队任务目标', 'Team task goal')} value={taskGoal} onChange={event => setTaskGoal(event.target.value)} />
            </label>
            <button type="button" className="btn" disabled={busy || !taskGoal.trim()} onClick={() => void dispatchParallelTasks()}>{text('并行分派给团队成员', 'Dispatch to team members')}</button>
          </div>}
          <h3>{text('内部消息记录', 'Internal messages')}</h3>
          {messages.length ? <ul className="team-message-list">{messages.map(item => <li key={item.id}>
            <span>{item.payload?.content || text('团队内部消息', 'Internal team message')}</span>
            <small>{item.fromSessionId} → {item.toSessionId} · {item.status}</small>
          </li>)}</ul> : <p>{text('暂无团队内部消息', 'No internal messages yet.')}</p>}
          <h3>{text('角色触发器', 'Role handoff triggers')}</h3>
          {triggers.length ? <ul>{triggers.map(trigger => <li key={trigger.id}>
            {trigger.onEvent} · {trigger.status}
            {trigger.status === 'active' && <button type="button" className="btn sm" disabled={busy} onClick={() => void fireTrigger(trigger)}>{text('启动角色交接', 'Start role handoff')}</button>}
          </li>)}</ul> : <p>{text('暂无角色触发器', 'No role handoff triggers.')}</p>}
          {snapshot.members.length > 1 && <button type="button" className="btn sm" disabled={busy || triggers.length > 0} onClick={() => void createTrigger()}>{text('创建角色触发器', 'Create role handoff trigger')}</button>}
          </> : <>
          <p>{text('当前会话还没有团队。主会话可以保持为空。', 'This session has no team yet. The main session can remain empty.')}</p>
          <div className="team-create-form">
            <label>{text('团队名称', 'Team name')}<input value={name} onChange={event => setName(event.target.value)} placeholder={text('例如：方案评审组', 'For example: design review')} />
            </label>
            <label>{text('成员名称（逗号分隔）', 'Member names (comma separated)')}<input value={memberNames} onChange={event => setMemberNames(event.target.value)} />
            </label>
            {roleTitles.map((title, index) => <label key={`${title}-${index}`}>
              {title} {text('使用的智能体', 'agent')}
              <select aria-label={`${title} ${text('使用的智能体', 'agent')}`} value={roleAgentId(title, index)} onChange={event => setRoleAgentIds(current => ({ ...current, [index]: event.target.value }))}>
                {agents.length ? agents.map(agent => <option key={agent.id} value={agent.id}>{agent.name} · {agent.model || text('运行时模型', 'runtime model')}</option>) : <option value="default">{text('默认智能体', 'Default agent')}</option>}
              </select>
            </label>)}
            <button type="button" className="btn" disabled={busy} onClick={() => void create()}>{text('创建团队与子会话', 'Create team and child sessions')}</button>
            <button type="button" className="btn sm" disabled={busy} onClick={() => void saveTemplate()}>{text('保存角色模板', 'Save role template')}</button>{templateId && <button type="button" className="btn sm" disabled={busy} onClick={() => void create()}>{text('使用已保存模板创建团队', 'Create team from saved template')}</button>}</div>
        </>}</section>
      <section className="team-section" aria-labelledby="team-projection-title">
        <h2 id="team-projection-title">{text('团队只读投影与任务板', 'Read-only team projection and task board')}</h2>{snapshot.team ? <>
          <p>{text('团队成员、角色和任务状态来自各成员子会话的真实任务记录；进度自动刷新，任务可以取消。', 'Members, roles, and task status come from each child session. Progress refreshes automatically, and tasks can be cancelled.')}</p>{board.length ? <ul className="team-board-list">{board.map((item, index) => <li key={item.taskId || item.sessionId || `${item.name}-${index}`}>
            <strong>{item.name}</strong>
            <span>{item.role === 'session' ? text('子会话', 'Child session') : text('任务', 'Task')}</span>
            <span>{item.agentId}</span>
            <span>{item.status} · {item.progress}%</span>
            <progress value={item.progress} max={100} aria-label={`${item.name} ${text('进度', 'progress')}`} />
            {item.stateReason && <small>{item.stateReason}</small>}
            {item.taskId && ['queued', 'pending', 'running'].includes(item.status) && <button type="button" className="btn sm" disabled={busy} onClick={() => void cancelTask(item)}>{text('取消任务', 'Cancel task')}</button>}
          </li>)}</ul> : <p>{text('当前团队还没有任务或成员子会话。', 'This team has no tasks or child sessions yet.')}</p>}
        </> : <p>{text('创建团队后，此处显示已保存的成员投影。未创建时不会显示虚构任务。', 'After you create a team, saved member projections will appear here. No placeholder tasks are shown.')}</p>}</section>
    </>}
  </div></div></section>;
}
