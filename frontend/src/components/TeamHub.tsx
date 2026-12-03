import { useCallback, useEffect, useState } from 'react';
import { request } from '../api';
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
async function readTeamBoard(sessionId: string, team: Team | null, members: Member[]): Promise<BoardItem[]> {
  const sessions = team
    ? [...new Set(members.filter(member => member.status === 'active').map(member => member.sessionId))]
    : [sessionId];
  if (sessions.length === 0)
    sessions.push(team?.leadSessionId ?? sessionId);
  const results = await Promise.all(sessions.map(id => request<{
    members?: BoardItem[];
  }>(`/api/team?sessionId=${encodeURIComponent(id)}`)));
  return results.flatMap(result => result.members ?? []);
}
/** Live team and agent projection. All displayed state comes from the persisted API. */
export function TeamHub({ sessionId }: {
  sessionId: string;
}): React.ReactNode {
  const [agents, setAgents] = useState<Agent[]>([]);
  const [snapshot, setSnapshot] = useState<Snapshot>({ team: null, members: [] });
  const [board, setBoard] = useState<BoardItem[]>([]);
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
  useEffect(() => {
    try {
      setTemplateId(window.sessionStorage.getItem(`simo.team.template.${sessionId}`) ?? '');
    }
    catch {
      setTemplateId('');
    }
  }, [sessionId]);
  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const [roster, projection] = await Promise.all([
        request<{
          agents?: Agent[];
        }>('/api/agents'),
        request<Snapshot>(`/api/sessions/${encodeURIComponent(sessionId)}/team`),
      ]);
      setAgents(roster.agents ?? []);
      const nextSnapshot = { team: projection.team ?? null, members: projection.members ?? [] };
      setSnapshot(nextSnapshot);
      setBoard(await readTeamBoard(sessionId, nextSnapshot.team, nextSnapshot.members));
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
        setTriggers(triggerData.triggers ?? []);
        setMessages(messageData.messages ?? []);
      }
      else {
        setTriggers([]);
        setMessages([]);
      }
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '团队信息加载失败');
    }
    finally {
      setLoading(false);
    }
  }, [sessionId]);
  useEffect(() => { void load(); }, [load]);
  const roleTitles = memberNames.split(',').map(title => title.trim()).filter(Boolean);
  const recommendedAgentId = (title: string, index: number) => {
    const normalized = title.toLocaleLowerCase();
    const matched = agents.find(agent => [agent.id, agent.name, agent.role].some(value => value && (normalized.includes(value.toLocaleLowerCase()) || value.toLocaleLowerCase().includes(normalized))));
    return matched?.id ?? agents[index]?.id ?? 'default';
  };
  const roleAgentId = (title: string, index: number) => roleAgentIds[index] ?? recommendedAgentId(title, index);
  const create = async () => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const args = { sessionId, name: name.trim() || '新团队', ...(templateId ? { templateId } : { members: roleTitles.map((member, index) => ({ name: member, roleKey: `member-${index + 1}`, agentId: roleAgentId(member, index) })) }) };
      await request('/api/actions/team.create', { method: 'POST', body: JSON.stringify(args) });
      setNotice('团队已创建并保存');
      await load();
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '创建团队失败');
    }
    finally {
      setBusy(false);
    }
  };
  const saveTemplate = async () => {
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
      const id = result.data?.id ?? result.id;
      if (!id)
        throw new Error('模板已保存但没有返回模板编号，请刷新后重试');
      setTemplateId(id);
      try {
        window.sessionStorage.setItem(`simo.team.template.${sessionId}`, id);
      }
      catch { /* session storage may be unavailable */ }
      setNotice(`角色模板已保存（${id}），可用于创建团队`);
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '保存模板失败');
    }
    finally {
      setBusy(false);
    }
  };
  const createTrigger = async () => {
    if (!snapshot.team || snapshot.members.length < 2)
      return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request('/api/actions/team.trigger.create', { method: 'POST', body: JSON.stringify({ sessionId, teamId: snapshot.team.id, fromMemberId: snapshot.members[0].id, toSessionId: snapshot.members[1].sessionId, content: '请复核对方提交的团队交付物', idempotencyKey: `team-trigger-${snapshot.team.id}` }) });
      setNotice('角色触发器已保存');
      await load();
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '创建触发器失败');
    }
    finally {
      setBusy(false);
    }
  };
  const fireTrigger = async (trigger: Trigger) => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request('/api/actions/team.trigger.fire', {
        method: 'POST', body: JSON.stringify({
          id: trigger.id, artifactId: '', summary: '上游成员已完成交付，请下游角色开始复核。',
        })
      });
      setNotice('角色交接已投递到目标成员会话');
      await load();
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '角色交接失败');
    }
    finally {
      setBusy(false);
    }
  };
  const sendInternal = async () => {
    const team = snapshot.team;
    if (!team || snapshot.members.length < 2 || !message.trim())
      return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request('/api/actions/team.message.send', { method: 'POST', body: JSON.stringify({ sessionId, teamId: team.id, fromSessionId: snapshot.members[0].sessionId, toSessionId: snapshot.members[1].sessionId, content: message.trim(), idempotencyKey: `team-ui-${crypto.randomUUID()}` }) });
      setMessage('');
      setNotice('内部消息已投递');
      await load();
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '消息投递失败');
    }
    finally {
      setBusy(false);
    }
  };
  const dispatchParallelTasks = async () => {
    const team = snapshot.team;
    const members = snapshot.members.filter(member => member.status === 'active').slice(0, 3);
    if (!team || team.leadSessionId !== sessionId || members.length < 2 || !taskGoal.trim())
      return;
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
      try {
        window.sessionStorage.removeItem(storageKey);
      }
      catch { /* storage may be unavailable */ }
      setNotice(`已为 ${members.length} 位成员并行分派任务`);
      await load();
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '并行任务派发失败');
    }
    finally {
      setBusy(false);
    }
  };
  const cancelTask = async (item: BoardItem) => {
    if (!item.taskId)
      return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await request(`/api/tasks/${encodeURIComponent(item.taskId)}/cancel?sessionId=${encodeURIComponent(item.sessionId)}`, { method: 'POST' });
      setNotice(`已取消任务：${item.name}`);
      await load();
    }
    catch (cause) {
      setError(cause instanceof Error ? cause.message : '取消团队任务失败');
    }
    finally {
      setBusy(false);
    }
  };
  useEffect(() => {
    if (!snapshot.team || !board.some(item => item.taskId && ['queued', 'pending', 'running'].includes(item.status)))
      return;
    const timer = window.setInterval(() => {
      void readTeamBoard(sessionId, snapshot.team, snapshot.members).then(setBoard).catch(cause => {
        setError(cause instanceof Error ? cause.message : '读取任务进度失败');
      });
    }, 1200);
    return () => window.clearInterval(timer);
  }, [board, sessionId, snapshot]);
  return <section className="page-workbench" aria-label="团队与智能体"><div className="page"><div className="page-inner">
    <header className="page-head"><div><h1>团队与智能体</h1><p>查看可用智能体、团队成员和保存后的协作投影。</p></div><button type="button" className="btn sm" onClick={() => void load()} disabled={loading}>刷新</button></header>
    {error && <div role="alert" className="notice error"><span>{error}</span><button type="button" className="btn sm" onClick={() => void load()}>重试</button></div>}
    {notice && <p role="status" className="notice success">{notice}</p>}
    {loading ? <p role="status">正在加载团队与智能体…</p> : <>
      <section className="team-section" aria-labelledby="team-roster-title">
        <h2 id="team-roster-title">智能体 roster 与模型</h2>{agents.length ? <ul className="team-agent-list">{agents.map(agent => <li key={agent.id}>
          <strong>{agent.name}</strong>
          <span>{agent.model || '模型由运行时配置'}</span>
          <small>{agent.role}{agent.persona ? ` · ${agent.persona}` : ''}</small>
        </li>)}</ul> : <p>暂无可用智能体</p>}</section>
      <section className="team-section" aria-labelledby="team-members-title">
        <h2 id="team-members-title">成员与隔离</h2>{snapshot.team ? <>
          <p>
            <strong>{snapshot.team.name}</strong> · 负责人会话 {snapshot.team.leadSessionId} · {snapshot.team.status}</p>
          <p className="muted">成员与内部消息按团队会话边界保存。成员视图为只读投影。</p>
          <ul className="team-member-list">{snapshot.members.map(member => <li key={member.id}>
            <span>{member.name}</span>
            <span>{member.roleKey}</span>
            <span>{member.agentId}</span>
            <span>{member.status}</span>
            <code>{member.sessionId}</code>
          </li>)}</ul>{snapshot.members.length > 1 && <div className="team-inline-form">
            <label>发送团队内部消息<input value={message} onChange={event => setMessage(event.target.value)} placeholder="写一条仅发给团队成员的消息" />
            </label>
            <button type="button" className="btn sm" disabled={busy || !message.trim()} onClick={() => void sendInternal()}>发送</button>
          </div>}
          {snapshot.team.leadSessionId === sessionId && snapshot.members.filter(member => member.status === 'active').length > 1 && <div className="team-dispatch-form">
            <label>并行任务目标<input aria-label="团队任务目标" value={taskGoal} onChange={event => setTaskGoal(event.target.value)} />
            </label>
            <button type="button" className="btn" disabled={busy || !taskGoal.trim()} onClick={() => void dispatchParallelTasks()}>并行分派给团队成员</button>
          </div>}
          <h3>内部消息记录</h3>
          {messages.length ? <ul className="team-message-list">{messages.map(item => <li key={item.id}>
            <span>{item.payload?.content || '团队内部消息'}</span>
            <small>{item.fromSessionId} → {item.toSessionId} · {item.status}</small>
          </li>)}</ul> : <p>暂无团队内部消息</p>}
          <h3>角色触发器</h3>
          {triggers.length ? <ul>{triggers.map(trigger => <li key={trigger.id}>
            {trigger.onEvent} · {trigger.status}
            {trigger.status === 'active' && <button type="button" className="btn sm" disabled={busy} onClick={() => void fireTrigger(trigger)}>启动角色交接</button>}
          </li>)}</ul> : <p>暂无角色触发器</p>}
          {snapshot.members.length > 1 && <button type="button" className="btn sm" disabled={busy || triggers.length > 0} onClick={() => void createTrigger()}>创建角色触发器</button>}
          </> : <>
          <p>当前会话还没有团队。主会话可以保持为空。</p>
          <div className="team-create-form">
            <label>团队名称<input value={name} onChange={event => setName(event.target.value)} placeholder="例如：方案评审组" />
            </label>
            <label>成员名称（逗号分隔）<input value={memberNames} onChange={event => setMemberNames(event.target.value)} />
            </label>
            {roleTitles.map((title, index) => <label key={`${title}-${index}`}>
              {title} 使用的智能体
              <select aria-label={`${title} 使用的智能体`} value={roleAgentId(title, index)} onChange={event => setRoleAgentIds(current => ({ ...current, [index]: event.target.value }))}>
                {agents.length ? agents.map(agent => <option key={agent.id} value={agent.id}>{agent.name} · {agent.model || '运行时模型'}</option>) : <option value="default">默认智能体</option>}
              </select>
            </label>)}
            <button type="button" className="btn" disabled={busy} onClick={() => void create()}>创建团队与子会话</button>
            <button type="button" className="btn sm" disabled={busy} onClick={() => void saveTemplate()}>保存角色模板</button>{templateId && <button type="button" className="btn sm" disabled={busy} onClick={() => void create()}>使用已保存模板创建团队</button>}</div>
        </>}</section>
      <section className="team-section" aria-labelledby="team-projection-title">
        <h2 id="team-projection-title">团队只读投影与任务板</h2>{snapshot.team ? <>
          <p>团队成员、角色和任务状态来自各成员子会话的真实任务记录；进度自动刷新，任务可以取消。</p>{board.length ? <ul className="team-board-list">{board.map((item, index) => <li key={item.taskId || item.sessionId || `${item.name}-${index}`}>
            <strong>{item.name}</strong>
            <span>{item.role === 'session' ? '子会话' : '任务'}</span>
            <span>{item.agentId}</span>
            <span>{item.status} · {item.progress}%</span>
            <progress value={item.progress} max={100} aria-label={`${item.name} 进度`} />
            {item.stateReason && <small>{item.stateReason}</small>}
            {item.taskId && ['queued', 'pending', 'running'].includes(item.status) && <button type="button" className="btn sm" disabled={busy} onClick={() => void cancelTask(item)}>取消任务</button>}
          </li>)}</ul> : <p>当前团队还没有任务或成员子会话。</p>}
        </> : <p>创建团队后，此处显示已保存的成员投影。未创建时不会显示虚构任务。</p>}</section>
    </>}
  </div></div></section>;
}
