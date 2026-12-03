import { useCallback, useEffect, useState } from 'react';
import { request } from '../api';
import { applyPreferences, preferenceText, savePreferences, useAppPreferences } from '../preferences';
type Model = {
  mode: string;
  provider: string;
  name: string;
  maxOutputTokens: number;
  credentialConfigured: boolean;
  editable: boolean;
  modeEditable: boolean;
  nameEditable: boolean;
  pending?: {
    mode: string;
    name: string;
  };
  restartRequired: boolean;
};
type Permission = {
  mode?: string;
  policy?: string;
  sandbox?: string;
  approval?: string;
};
type SystemInfo = {
  version: string;
  os: string;
  arch: string;
  listenAddress: string;
  localOnly: boolean;
  dataDirectory: string;
  databasePath: string;
  backupDirectory: string;
};
type RuntimeInfo = {
  ready?: boolean;
  uptimeMs?: number;
  activeTasks?: number;
  dbBytes?: number;
  recovering?: boolean;
};
type SystemPackage = {
  version: string;
  os: string;
  arch: string;
  available: boolean;
  filename?: string;
  size?: number;
  reason?: string;
  downloadUrl?: string;
};
type AuditEvent = {
  id: number;
  type: string;
  at: number;
  sessionId?: string;
  tool?: string;
  action?: string;
  result?: string;
  risk?: string;
};
type RuntimeLog = {
  id: number;
  at: number;
  level: string;
  message: string;
  method?: string;
  path?: string;
  status?: number;
};
type Backup = {
  id: string;
  createdAt?: number;
  size?: number;
  kind: string;
  available?: boolean;
  reason?: string;
};
type Capability = {
  id: string;
  name: string;
  description: string;
  kind: string;
  level: string;
  enabled: boolean;
  available: boolean;
  reason?: string;
  schema?: Record<string, unknown>;
  content?: string;
  source?: string;
  scope?: string;
  version?: string;
  risk?: string;
};
type McpServer = {
  id: string;
  name: string;
  transport: string;
  enabled: boolean;
  available: boolean;
  reason?: string;
  toolCount: number;
};
type CatalogCategory = {
  id: string;
  name: string;
  description?: string;
  level: string;
  available?: boolean;
  reason?: string;
};
type Approval = {
  id: string;
  tool: string;
  args: string;
  status: string;
  risk?: string;
  sandbox?: string;
  expiresAt: number;
  createdAt: number;
};
const SETTINGS_SECTIONS = ['模型与权限', '外观与快捷键', '数据与能力', '安全与备份', '运维与安装'] as const;
type SettingSection = typeof SETTINGS_SECTIONS[number];
function apiMessage(e: unknown) { return e instanceof Error ? e.message : '操作失败，请重试'; }
function humanBytes(bytes: number) {
  if (!Number.isFinite(bytes) || bytes < 0)
    return '大小未知'; if (bytes < 1024)
    return `${bytes} B`; return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}
/** Operator-facing settings and runtime console. All operational state is read from the local API. */
export function SettingsAndSystem(): React.ReactNode {
  const [section, setSection] = useState<SettingSection>('模型与权限');
  const [model, setModel] = useState<Model | null>(null);
  const [mode, setMode] = useState('mock');
  const [name, setName] = useState('');
  const [permission, setPermission] = useState<Permission | null>(null);
  const [info, setInfo] = useState<SystemInfo | null>(null);
  const [health, setHealth] = useState(false);
  const [runtime, setRuntime] = useState<RuntimeInfo | null>(null);
  const [systemPackage, setSystemPackage] = useState<SystemPackage | null>(null);
  const [packageError, setPackageError] = useState('');
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [logs, setLogs] = useState<RuntimeLog[]>([]);
  const [logsError, setLogsError] = useState('');
  const [nextBefore, setNextBefore] = useState(0);
  const [backups, setBackups] = useState<Backup[]>([]);
  const [pendingBackup, setPendingBackup] = useState<{
    id: string;
    kind: string;
  } | null>(null);
  const prefs = useAppPreferences();
  const english = prefs.language === 'en-US';
  const [loading, setLoading] = useState(true);
  const [systemDataKnown, setSystemDataKnown] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const [confirmRestore, setConfirmRestore] = useState<Backup | null>(null);
  const [sessionId, setSessionId] = useState('main');
  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const [modelRes, permRes, infoRes, auditRes, backupRes, healthRes, runtimeRes] = await Promise.all([
        request<{
          model: Model;
        }>('/api/settings/model'),
        request<Permission>('/api/permissions?sessionId=main'),
        request<SystemInfo>('/api/system/info'),
        request<{
          events?: AuditEvent[];
          nextBefore?: number;
        }>('/api/system/audit?limit=50'),
        request<{
          backups?: Backup[];
          pending?: {
            id: string;
            kind: string;
          };
        }>('/api/system/backups'),
        request<{
          ready?: boolean;
        }>('/api/health'),
        request<RuntimeInfo>('/api/runtime/status'),
      ]);
      setModel(modelRes.model);
      setMode(modelRes.model.mode);
      setName(modelRes.model.name);
      setPermission(permRes);
      setInfo(infoRes);
      setEvents(auditRes.events ?? []);
      setNextBefore(auditRes.nextBefore ?? 0);
      setBackups(backupRes.backups ?? []);
      setPendingBackup(backupRes.pending ?? null);
      setHealth(Boolean(healthRes.ready));
      setRuntime(runtimeRes);
      setSystemDataKnown(true);
      void refreshLogs();
      try {
        const pkg = await request<{
          package: SystemPackage;
        }>('/api/system/package');
        setSystemPackage(pkg.package);
        setPackageError('');
      }
      catch (cause) {
        setSystemPackage(null);
        setPackageError(apiMessage(cause));
      }
    }
    catch (cause) {
      setError(apiMessage(cause));
    }
    finally {
      setLoading(false);
    }
  }, []);
  async function refreshLogs() {
    try {
      const r = await request<{
        entries?: RuntimeLog[];
      }>('/api/system/logs?limit=50');
      setLogs(r.entries ?? []);
      setLogsError('');
    }
    catch (e) {
      setLogsError(apiMessage(e));
    }
  }
  useEffect(() => { void load(); applyPreferences(prefs); }, [load]);
  async function saveModel(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setNotice('');
    setError('');
    try {
      const res = await request<{
        model: Model;
      }>('/api/settings/model', { method: 'PUT', body: JSON.stringify({ mode, name: name.trim() }) });
      setModel(res.model);
      setMode(res.model.pending?.mode ?? res.model.mode);
      setName(res.model.pending?.name ?? res.model.name);
      setNotice(res.model.restartRequired ? '配置已暂存；重启后应用，当前运行模型保持不变。' : '模型设置已保存并应用。');
    }
    catch (cause) {
      setError(apiMessage(cause));
    }
    finally {
      setBusy(false);
    }
  }
  async function savePermissions(patch: {
    sandbox?: string;
    approval?: string;
  }) {
    const needsFullAccessConfirmation = patch.sandbox === 'danger-full-access' && (permission?.sandbox ?? permission?.mode) !== 'danger-full-access';
    if (needsFullAccessConfirmation && !window.confirm('完整访问会允许工具超出工作区访问文件或运行命令。只为确有需要的会话启用，并确认继续？'))
      return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const res = await request<Permission>('/api/permissions', { method: 'POST', body: JSON.stringify({ sessionId: 'main', ...patch, ...(needsFullAccessConfirmation ? { confirm: true } : {}) }) });
      setPermission(res);
      setNotice('权限策略已保存');
    }
    catch (cause) {
      setError(apiMessage(cause));
    }
    finally {
      setBusy(false);
    }
  }
  function updatePrefs(patch: Partial<typeof prefs>) { savePreferences(patch); setNotice(english ? 'Preferences saved and applied.' : '偏好已保存并立即生效'); }
  async function refreshAudit() {
    setError(''); try {
      const r = await request<{
        events?: AuditEvent[];
        nextBefore?: number;
      }>('/api/system/audit?limit=50');
      setEvents(r.events ?? []);
      setNextBefore(r.nextBefore ?? 0);
      setSystemDataKnown(true);
    }
      catch (e) {
        setError(apiMessage(e));
      }
  }
  async function moreAudit() {
    if (!nextBefore)
      return; try {
        const r = await request<{
          events?: AuditEvent[];
          nextBefore?: number;
        }>(`/api/system/audit?limit=50&before=${nextBefore}`);
        setEvents(prev => [...prev, ...(r.events ?? [])]);
        setNextBefore(r.nextBefore ?? 0);
      }
    catch (e) {
      setError(apiMessage(e));
    }
  }
  async function refreshBackups() {
    try {
      const r = await request<{
        backups?: Backup[];
        pending?: {
          id: string;
          kind: string;
        };
      }>('/api/system/backups');
      setBackups(r.backups ?? []);
      setPendingBackup(r.pending ?? null);
    }
    catch (e) {
      setError(apiMessage(e));
    }
  }
  async function createBackup() {
    setBusy(true); setError(''); setNotice(''); try {
      await request('/api/system/backups', { method: 'POST' });
      setNotice('备份已创建');
      await refreshBackups();
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy(false);
    }
  }
  async function restoreBackup(backup: Backup) {
    setBusy(true); setError(''); setNotice(''); try {
      const r = await request<{
        pending?: {
          id: string;
          kind: string;
        };
        restartRequired?: boolean;
      }>(`/api/system/backups/${encodeURIComponent(backup.id)}/restore`, { method: 'POST', body: JSON.stringify({ confirm: true }) });
      setPendingBackup(r.pending ?? { id: backup.id, kind: 'restore' });
      setNotice('恢复已暂存；重启服务后应用，可在应用前取消。');
      setConfirmRestore(null);
      await refreshBackups();
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy(false);
    }
  }
  async function cancelRestore() {
    setBusy(true); try {
      await request('/api/system/backups/pending', { method: 'DELETE' });
      setPendingBackup(null);
      setNotice('已取消暂存恢复');
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy(false);
    }
  }
  async function downloadBackup(id: string) {
    try {
      const response = await fetch(`/api/system/backups/${encodeURIComponent(id)}/download`);
      if (!response.ok)
        throw new Error(`下载失败（${response.status}）`);
      const blob = await response.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `simo-backup-${id}.zip`;
      a.click();
      URL.revokeObjectURL(url);
      setNotice('备份文件已下载');
    }
    catch (e) {
      setError(apiMessage(e));
    }
  }
  async function uploadBackup(file?: File) {
    if (!file)
      return; setBusy(true); try {
        const response = await fetch('/api/system/backups/import', { method: 'POST', headers: { 'Content-Type': 'application/zip' }, body: file });
        if (!response.ok)
          throw new Error(`导入失败（${response.status}）`);
        setNotice('备份已导入');
        await refreshBackups();
      }
    catch (e) {
      setError(apiMessage(e));
    }
    finally {
      setBusy(false);
    }
  }
  async function downloadPackage() {
    setBusy(true); setError(''); try {
      const response = await fetch('/api/system/package/download');
      if (!response.ok)
        throw new Error(`安装包下载失败（${response.status}）`);
      const blob = await response.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = systemPackage?.filename || 'simo-portable.zip';
      a.click();
      URL.revokeObjectURL(url);
      setNotice('便携包已下载；安装前请核验包内校验清单。');
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy(false);
    }
  }
  async function loadSessionPermission(id: string) {
    setSessionId(id); try {
      const r = await request<Permission>(`/api/permissions?sessionId=${encodeURIComponent(id)}`);
      setPermission(r);
    }
      catch (e) {
        setError(apiMessage(e));
      }
  }
  return <section className="page-workbench" aria-label="设置与系统"><div className="page"><div className="page-inner system-console">
    <header className="page-head system-head">
      <div>
        <p className="eyebrow">SIMO · CONTROL PLANE</p>
        <h1>{english ? 'Settings & system' : '设置与系统'}</h1>
        <p>{english ? 'Model, permissions, data and runtime. Live state comes from this SIMO service.' : '模型、权限、数据与运行状态。页面状态来自本机服务。'}</p>
      </div>
      <button type="button" className="btn sm" onClick={() => void load()} disabled={loading}>{english ? 'Refresh status' : '刷新状态'}</button>
    </header>
    <nav className="system-tabs" aria-label={english ? 'Settings sections' : '设置分类'}>{SETTINGS_SECTIONS.map(item => <button key={item} type="button" className={section === item ? 'active' : ''} aria-current={section === item ? 'page' : undefined} onClick={() => setSection(item)}>{preferenceText(item, prefs.language)}</button>)}</nav>
    {error && <div className="system-alert error" role="alert"><span>{error}</span><button className="btn sm" type="button" onClick={() => void load()}>重试</button></div>}{notice && <p className="system-alert success" role="status">{notice}</p>}
    {loading ? <p role="status" className="system-loading">正在读取设置与运行状态…</p> : <>
      {section === '模型与权限' && <div className="system-grid">
        <article className="system-card system-card-wide"><div className="system-card-title"><div><span className="eyebrow">MODEL ROUTING</span><h2>模型与 Provider</h2></div><span className={`state-pill ${model?.restartRequired ? 'warn' : 'good'}`}>{model?.restartRequired ? '等待重启应用' : '当前运行中'}</span></div>
          <div className="model-active">
            <div>
              <span>运行中</span>
              <strong>{model ? `${model.provider} / ${model.name}` : '读取失败'}</strong>
            </div>
            <div>
              <span>最大输出</span>
              <strong>{model ? model.maxOutputTokens.toLocaleString() : '读取失败'}</strong>
            </div>
            <div>
              <span>Provider 凭据</span>
              <strong>{model ? (model.credentialConfigured ? '已配置' : '未配置') : '读取失败'}</strong>
            </div>
          </div>
          {model?.pending && <p className="pending-model">待应用：{model.pending.mode} / {model.pending.name} · 重启后生效；当前请求继续使用运行中配置。</p>}
          <form className="system-form" onSubmit={saveModel}>
            <label>运行模式<select value={mode} disabled={!model?.modeEditable || busy} onChange={e => setMode(e.target.value)}>
              <option value="mock">Mock（本地测试）</option>
              <option value="real" disabled={!model?.credentialConfigured}>真实 Provider</option>
            </select>
              <small>{model?.modeEditable ? '切换模式会暂存到下次重启。' : '此模式由启动参数锁定。'}</small>
            </label>
            <label>模型名称<input value={name} disabled={!model?.nameEditable || busy} onChange={e => setName(e.target.value)} maxLength={160} />
              <small>{model?.nameEditable ? '模型名称同样在重启时应用。' : '模型名称由启动参数锁定。'}</small>
            </label>
            <button className="btn primary" disabled={busy || !model?.editable}>{busy ? '保存中…' : '保存模型设置'}</button>
          </form>
        </article>
        <article className="system-card"><div className="system-card-title"><div><span className="eyebrow">PERMISSION BOUNDARY</span><h2>权限·沙盒·审批</h2></div><span className="state-pill">默认会话策略</span></div><p className="muted">执行权限由服务端检查。界面隐藏或禁用操作不构成安全边界。</p>
          <div className="system-form">
            <label>作用会话<input value={sessionId} onChange={e => setSessionId(e.target.value)} onBlur={() => void loadSessionPermission(sessionId)} aria-label="作用会话" />
              <small>修改会话 ID 后离开输入框读取该会话策略。</small>
            </label>
            <label>文件与命令沙盒<select value={permission?.sandbox ?? permission?.mode ?? ''} disabled={busy || !permission} onChange={e => void savePermissions({ sandbox: e.target.value })}>{!permission && <option value="">读取失败</option>}<option value="read-only">只读</option>
              <option value="workspace-write">工作区写入</option>
              <option value="danger-full-access">完整访问（高风险）</option>
            </select>
            </label>
            <label>操作审批<select value={permission?.approval ?? permission?.policy ?? ''} disabled={busy || !permission} onChange={e => void savePermissions({ approval: e.target.value })}>{!permission && <option value="">读取失败</option>}<option value="ask">逐次询问</option>
              <option value="auto">自动批准</option>
              <option value="never">禁止工具调用</option>
            </select>
            </label>
          </div>
        </article>
      </div>}
      {section === '外观与快捷键' && <div className="system-grid">
        <article className="system-card">
          <span className="eyebrow">PREFERENCES</span>
          <h2>{english ? 'Appearance & language' : '外观与语言'}</h2>
          <label className="preference-row">{english ? 'Theme' : '主题'}<select value={prefs.theme} onChange={e => updatePrefs({ theme: e.target.value as typeof prefs.theme })}>
            <option value="light">{english ? 'Light' : '浅色'}</option>
            <option value="dark">{english ? 'Dark' : '深色'}</option>
            <option value="system">{english ? 'Follow system' : '跟随系统'}</option>
          </select>
          </label>
          <label className="preference-row">{english ? 'Interface language' : '界面语言'}<select value={prefs.language} onChange={e => updatePrefs({ language: e.target.value as typeof prefs.language })}>
            <option value="zh-CN">简体中文</option>
            <option value="en-US">English</option>
          </select>
          </label>
          <p className="muted">{english ? 'English is available for navigation and settings. Chat, workbench, schedules, teams, and tool details remain in Simplified Chinese. Theme and language preferences are restored from this browser after restart.' : '界面语言支持简体中文与 English；英文目前覆盖主导航和设置页，聊天、工作台、调度、团队与工具详情仍为简体中文。主题会立即应用，并在此浏览器保存、重启后恢复。'}</p>
        </article>
        <article className="system-card">
          <span className="eyebrow">KEYBOARD</span>
          <h2>{english ? 'Shortcuts' : '快捷键'}</h2>
          <dl className="shortcut-list">
            <div>
              <dt>{english ? 'Send message' : '发送消息'}</dt>
              <dd>
                <kbd>⌘ / Ctrl</kbd> + <kbd>Enter</kbd>
              </dd>
            </div>
            <div>
              <dt>{english ? 'New line' : '换行'}</dt>
              <dd>
                <kbd>Shift</kbd> + <kbd>Enter</kbd>
              </dd>
            </div>
            <div>
              <dt>{english ? 'Stop generation' : '停止生成'}</dt>
              <dd>
                <kbd>Esc</kbd>（生成中）</dd>
            </div>
            <div>
              <dt>{english ? 'Focus message input' : '聚焦消息输入'}</dt>
              <dd>
                <kbd>⌘ / Ctrl</kbd> + <kbd>Shift</kbd> + <kbd>M</kbd>
              </dd>
            </div>
          </dl>
          <p className="muted">快捷键由当前版本提供，无法在本页重映射。</p>
        </article>
        <article className="system-card">
          <span className="eyebrow">ABOUT</span>
          <h2>{english ? 'About SIMO' : '关于司墨'}</h2>
          <p>{english ? 'Local single-user workbench · version' : '本机单用户智能工作台 · 当前版本'} <strong>{info?.version || '读取中'}</strong>
          </p>
          <p className="muted">运行时、安装包与数据目录信息见「运维与安装」。</p>
        </article>
      </div>}
      {section === '数据与能力' && <div className="system-grid">
        <article className="system-card system-card-wide">
          <div className="system-card-title">
            <div>
              <span className="eyebrow">NATIVE BACKUPS</span>
              <h2>数据目录·备份·恢复</h2>
            </div>
            <div className="button-row">
              <label className="btn sm">导入备份<input type="file" accept=".zip,application/zip" hidden onChange={e => void uploadBackup(e.target.files?.[0])} disabled={busy} />
              </label>
              <button className="btn primary" type="button" disabled={busy} onClick={() => void createBackup()}>立即备份</button>
            </div>
          </div>
          <p className="muted">备份由本机服务创建并校验。恢复会先暂存，需重启应用才生效。</p>{pendingBackup && <div className="pending-restore" role="status">
            <strong>有一项恢复等待重启</strong>
            <span>{pendingBackup.kind} · {pendingBackup.id}</span>
            <button className="btn sm" type="button" disabled={busy} onClick={() => void cancelRestore()}>取消暂存</button>
          </div>}{!systemDataKnown ? <p className="system-empty">备份列表读取失败</p> : backups.length === 0 ? <p className="system-empty">暂无已保存备份</p> : <div className="backup-list">{backups.map(b => <article className="backup-row" key={b.id}>
            <div>
              <strong>{b.createdAt ? new Date(b.createdAt).toLocaleString() : '备份不可用'}</strong>
              <span>{b.kind} · {b.size == null ? '—' : humanBytes(b.size)}</span>
              <code>{b.id}</code>{b.reason && <small className="muted">{b.reason}</small>}</div>
            <div className="button-row">
              <button className="btn sm" type="button" disabled={b.available === false} onClick={() => void downloadBackup(b.id)}>下载</button>
              <button className="btn sm danger" type="button" disabled={b.available === false} onClick={() => setConfirmRestore(b)}>恢复</button>
            </div>
          </article>)}</div>}</article>
        <article className="system-card">
          <span className="eyebrow">DATA LOCATION</span>
          <h2>数据目录</h2>
          <dl className="info-list">
            <div>
              <dt>应用数据</dt>
              <dd>{info?.dataDirectory || '读取失败'}</dd>
            </div>
            <div>
              <dt>数据库</dt>
              <dd>{info?.databasePath || '读取失败'}</dd>
            </div>
            <div>
              <dt>备份</dt>
              <dd>{info?.backupDirectory || '读取失败'}</dd>
            </div>
          </dl>
        </article>
      </div>}
      {section === '安全与备份' && <div className="system-grid">
        <article className="system-card system-card-wide">
          <div className="system-card-title">
            <div>
              <span className="eyebrow">AUDIT TRAIL</span>
              <h2>系统与工具审计</h2>
            </div>
            <button className="btn sm" type="button" onClick={() => void refreshAudit()}>刷新</button>
          </div>
          <p className="muted">仅展示本机服务保存的权限、工具、模型与备份事件；不会展示密钥内容。</p>{!systemDataKnown ? <p className="system-empty">审计记录读取失败</p> : events.length === 0 ? <p className="system-empty">暂无审计事件</p> : <div className="audit-table-wrap">
            <table className="audit-table">
              <thead>
                <tr>
                  <th>时间</th>
                  <th>事件</th>
                  <th>对象</th>
                  <th>结果</th>
                  <th>风险</th>
                </tr>
              </thead>
              <tbody>{events.map(ev => <tr key={ev.id}>
                <td>{new Date(ev.at).toLocaleString()}</td>
                <td>{ev.type}</td>
                <td>{ev.tool || ev.action || ev.sessionId || '—'}</td>
                <td>{ev.result || '已记录'}</td>
                <td>{ev.risk || '—'}</td>
              </tr>)}</tbody>
            </table>
          </div>}{nextBefore > 0 && <button className="btn sm" type="button" onClick={() => void moreAudit()}>加载更早记录</button>}</article>
        <article className="system-card">
          <span className="eyebrow">LOCAL SECURITY</span>
          <h2>本机访问边界</h2>
          <p>{info ? (info.localOnly ? '仅本机访问' : '访问令牌已配置') : '读取失败'}</p>
          <p className="muted">服务监听：{info?.listenAddress || '读取失败'}</p>
          <p className="muted">权限由服务端对每次操作重新校验；审批状态和审计记录可在对应页面追踪。</p>
        </article>
      </div>}
      {section === '运维与安装' && <div className="system-grid">
        <article className="system-card system-card-wide">
          <span className="eyebrow">RUNTIME STATUS</span>
          <h2>健康检查与运行时状态</h2>
          <div className="runtime-status">
            <div>
              <span className="health-dot" style={{ background: health ? 'var(--success)' : 'var(--danger)' }} />{health ? '健康检查通过' : '健康检查未通过'}</div>
            <span>版本 {info?.version}</span>
            <span>{info?.os} · {info?.arch}</span>
            <span>地址 {info?.listenAddress}</span>
            <span>活动任务 {runtime?.activeTasks ?? '读取失败'}</span>
            <span>运行时 {runtime?.recovering ? '恢复中' : '正常'}</span>
            <span>运行时长 {runtime?.uptimeMs == null ? '读取失败' : `${Math.floor(runtime.uptimeMs / 1000)} 秒`}</span>
          </div>
          <p className="muted">健康状态来自 <code>/api/health</code>，活动任务与运行时来自 <code>/api/runtime/status</code>。</p>
        </article>
        <article className="system-card">
          <span className="eyebrow">INSTALLATION EVIDENCE</span>
          <h2>安装·升级·便携包</h2>
          <dl className="info-list">
            <div>
              <dt>运行版本</dt>
              <dd>{info?.version || '读取失败'}</dd>
            </div>
            <div>
              <dt>操作系统</dt>
              <dd>{info?.os || '读取失败'} / {info?.arch || '读取失败'}</dd>
            </div>
            <div>
              <dt>运行路径</dt>
              <dd>{info?.dataDirectory || '读取失败'}</dd>
            </div>
            <div>
              <dt>部署类型</dt>
              <dd>{info ? (info.localOnly ? '本机单用户' : '令牌保护') : '读取失败'}</dd>
            </div>
          </dl>
          {systemPackage ? (
            <>
              <p>{systemPackage.available ? '便携包可下载' : systemPackage.reason || '当前平台没有可用包'}</p>
              {systemPackage.filename && <p className="muted">{systemPackage.filename} · {humanBytes(systemPackage.size ?? -1)}</p>}
              {systemPackage.available && (
                <button className="btn sm" type="button" disabled={busy} onClick={() => void downloadPackage()}>
                  下载校验版便携包
                </button>
              )}
            </>
          ) : <p className="muted">安装包证据读取失败：{packageError || '暂无数据'}</p>}
          <p className="muted">
            {systemPackage?.os === 'windows'
              ? 'Windows：下载 ZIP 后使用同发行目录中的 deploy/install.ps1 -Package 安装；已安装环境使用 deploy/upgrade.ps1 -Package 升级，或 deploy/upgrade.ps1 -Rollback 回滚。'
              : 'macOS/Linux：解压便携 ZIP 并使用随包启动脚本运行；安装、升级和回滚由对应的离线部署脚本完成。应用不会在线替换自身。'}
          </p>
        </article>
        <article className="system-card system-card-wide">
          <div className="system-card-title">
            <div>
              <span className="eyebrow">DIAGNOSTICS</span>
              <h2>最近运行日志 <small>{logs.length}</small>
              </h2>
            </div>
            <button className="btn sm" type="button" onClick={() => void refreshLogs()}>刷新日志</button>
          </div>
          <p className="muted">来自服务端的有界运行记录；敏感值由服务端过滤。</p>{logsError ? <p className="system-empty">运行日志读取失败：{logsError}</p> : logs.length === 0 ? <p className="system-empty">暂无运行日志</p> : <div className="audit-table-wrap">
            <table className="audit-table">
              <thead>
                <tr>
                  <th>时间</th>
                  <th>级别</th>
                  <th>请求或说明</th>
                  <th>状态</th>
                </tr>
              </thead>
              <tbody>{logs.map(log => <tr key={log.id}>
                <td>{new Date(log.at).toLocaleString()}</td>
                <td>{log.level}</td>
                <td>{log.method && log.path ? `${log.method} ${log.path}` : log.message}</td>
                <td>{log.status ?? '—'}</td>
              </tr>)}</tbody>
            </table>
          </div>}</article>
      </div>}
    </>}
    {confirmRestore && <div className="system-dialog-backdrop" role="presentation">
      <section className="system-dialog" role="dialog" aria-modal="true" aria-labelledby="restore-title">
        <span className="eyebrow">RESTORE CHECKPOINT</span>
        <h2 id="restore-title">暂存此备份用于恢复？</h2>
        <p>服务将先保存恢复意图，不会立即覆盖运行数据。需要重启后应用；可在重启前取消。</p>
        <code>{confirmRestore.id}</code>
        <div className="button-row">
          <button className="btn" type="button" onClick={() => setConfirmRestore(null)}>返回</button>
          <button className="btn danger" type="button" disabled={busy} onClick={() => void restoreBackup(confirmRestore)}>确认暂存恢复</button>
        </div>
      </section>
    </div>}
  </div></div></section>;
}
/** Live capability registry, policy, approvals, and execution controls. */
export function ToolsCapabilities(): React.ReactNode {
  const { language } = useAppPreferences();
  const english = language === 'en-US';
  const [items, setItems] = useState<Capability[]>([]);
  const [approvals, setApprovals] = useState<Approval[]>([]);
  const [mcpServers, setMcpServers] = useState<McpServer[]>([]);
  const [registryKnown, setRegistryKnown] = useState(false);
  const [mcpKnown, setMcpKnown] = useState(false);
  const [mcpError, setMcpError] = useState('');
  const [categories, setCategories] = useState<CatalogCategory[]>([]);
  const [nextCursor, setNextCursor] = useState('');
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState('');
  const [sessionId, setSessionId] = useState('main');
  const [filter, setFilter] = useState('全部');
  const [searchInput, setSearchInput] = useState('');
  const [searchTerm, setSearchTerm] = useState('');
  const [runTarget, setRunTarget] = useState<Capability | null>(null);
  const [args, setArgs] = useState('{}');
  const [runResult, setRunResult] = useState('');
  const [detail, setDetail] = useState<Capability | null>(null);
  const load = useCallback(async () => {
    setLoading(true); setError(''); try {
      const query = searchTerm ? `?q=${encodeURIComponent(searchTerm)}` : '';
      const [caps, ap] = await Promise.all([request<{
        capabilities?: Capability[];
        categories?: CatalogCategory[];
        nextCursor?: string;
      }>(`/api/capabilities${query}`), request<{
        approvals?: Approval[];
      }>('/api/approvals?sessionId=' + encodeURIComponent(sessionId))]);
      setItems(caps.capabilities ?? []);
      setCategories(caps.categories ?? []);
      setNextCursor(caps.nextCursor ?? '');
      setApprovals(ap.approvals ?? []);
      setRegistryKnown(true);
    }
      catch (e) {
        setError(apiMessage(e));
        setRegistryKnown(false);
      }
      finally {
      try {
        const mcp = await request<{
          servers?: McpServer[];
        }>('/api/capabilities/mcp');
        setMcpServers(mcp.servers ?? []);
        setMcpKnown(true);
        setMcpError('');
      }
      catch (e) {
        setMcpKnown(false);
        setMcpError(apiMessage(e));
      }
      setLoading(false);
    }
  }, [sessionId, searchTerm]);
  useEffect(() => { void load(); }, [load]);
  async function toggle(item: Capability) {
    if (!item.available)
      return; setBusy(item.id); setError(''); try {
        const r = await request<{
          capability?: Capability;
        }>(`/api/capabilities/${encodeURIComponent(item.id)}`, { method: 'PUT', body: JSON.stringify({ enabled: !item.enabled }) });
        if (r.capability)
          setItems(prev => prev.map(c => c.id === item.id ? r.capability! : c));
        else
          await load();
        setNotice(`${item.name} 已${item.enabled ? '停用' : '启用'}`);
      }
    catch (e) {
      setError(apiMessage(e));
    }
    finally {
      setBusy('');
    }
  }
  async function refresh() {
    setError(''); setBusy('refresh'); try {
      const r = await request<{
        capabilities?: Capability[];
        categories?: CatalogCategory[];
        nextCursor?: string;
      }>('/api/capabilities/refresh', { method: 'POST' });
      setItems(r.capabilities ?? []);
      setCategories(r.categories ?? []);
      setNextCursor(r.nextCursor ?? '');
      setRegistryKnown(true);
      setNotice('能力清单已从本机服务刷新');
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy('');
    }
  }
  async function loadMore() {
    if (!nextCursor)
      return; setBusy('more'); try {
        const query = searchTerm ? `&q=${encodeURIComponent(searchTerm)}` : '';
        const r = await request<{
          capabilities?: Capability[];
          categories?: CatalogCategory[];
          nextCursor?: string;
        }>(`/api/capabilities?cursor=${encodeURIComponent(nextCursor)}${query}`);
        setItems(prev => [...prev, ...(r.capabilities ?? [])]);
        setCategories(prev => [...prev, ...(r.categories ?? [])]);
        setNextCursor(r.nextCursor ?? '');
      }
    catch (e) {
      setError(apiMessage(e));
    }
    finally {
      setBusy('');
    }
  }
  async function inspect(item: Capability) {
    setBusy(`detail:${item.id}`); setError(''); try {
      const r = await request<{
        capability?: Capability;
      }>(`/api/capabilities/${encodeURIComponent(item.id)}`);
      setDetail(r.capability ?? item);
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy('');
    }
  }
  async function mcpAction(server: McpServer, action: 'toggle' | 'check') {
    setBusy(server.id); setError(''); try {
      const result = await request<{
        server?: McpServer;
      }>(action === 'check' ? `/api/capabilities/mcp/${encodeURIComponent(server.id)}/check` : `/api/capabilities/mcp/${encodeURIComponent(server.id)}`, { method: action === 'check' ? 'POST' : 'PUT', ...(action === 'toggle' ? { body: JSON.stringify({ enabled: !server.enabled }) } : {}) });
      if (result.server)
        setMcpServers(prev => prev.map(s => s.id === server.id ? result.server! : s));
      else
        await load();
      setNotice(action === 'check' ? '连接检查已完成' : `MCP 服务已${server.enabled ? '停用' : '启用'}`);
      await load();
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy('');
    }
  }
  async function decide(a: Approval, decision: string) {
    setBusy(a.id); setError(''); try {
      const result = await request<{
        result?: string;
      }>(`/api/approvals/${encodeURIComponent(a.id)}?sessionId=${encodeURIComponent(sessionId)}`, { method: 'POST', body: JSON.stringify({ decision }) });
      if (decision !== 'deny' && result.result)
        setRunResult(result.result);
      setNotice(decision === 'deny' ? '已拒绝本次操作' : result.result ? '审批通过，操作已完成' : '审批已提交');
      await load();
    }
      catch (e) {
        setError(apiMessage(e));
      }
      finally {
      setBusy('');
    }
  }
  async function run() {
    if (!runTarget)
      return; setBusy(runTarget.id); setError(''); setRunResult(''); try {
        let parsed: unknown;
        try {
          parsed = JSON.parse(args);
        }
        catch {
          throw new Error('参数必须是合法 JSON 对象');
        }
        ;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))
          throw new Error('参数必须是 JSON 对象');
        const r = await request<{
          result?: unknown;
          approvalId?: string;
        }>(`/api/capabilities/${encodeURIComponent(runTarget.id)}/run`, { method: 'POST', body: JSON.stringify({ sessionId, arguments: parsed }) });
        setRunResult(typeof r.result === 'string' ? r.result : JSON.stringify(r.result ?? { approvalId: r.approvalId ?? '' }, null, 2));
        setNotice(r.approvalId ? '操作已提交审批' : '能力已执行');
        setRunTarget(null);
        await load();
      }
    catch (e) {
      setError(apiMessage(e));
    }
    finally {
      setBusy('');
    }
  }
  const kinds = ['全部', ...Array.from(new Set(items.map(i => i.kind)))];
  const shown = filter === '全部' ? items : items.filter(i => i.kind === filter);
  return <section className="page-workbench" aria-label="工具与能力"><div className="page"><div className="page-inner system-console">
    <header className="page-head system-head">
      <div>
        <p className="eyebrow">SIMO · CAPABILITY REGISTRY</p>
        <h1>{english ? 'Tools & capabilities' : '工具与能力'}</h1>
        <p>{english ? 'Manage registered local capabilities, execution permissions, and approvals.' : '管理本机已注册能力、执行权限与待处理审批。'}</p>
      </div>
      <div className="button-row">
        <button className="btn sm" type="button" onClick={() => void load()} disabled={loading}>{english ? 'Refresh' : '刷新'}</button>
        <button className="btn primary" type="button" onClick={() => void refresh()} disabled={busy === 'refresh'}>{busy === 'refresh' ? (english ? 'Scanning…' : '扫描中…') : (english ? 'Refresh catalog' : '刷新能力目录')}</button>
      </div>
    </header>
    {error && <div className="system-alert error" role="alert"><span>{error}</span><button className="btn sm" type="button" onClick={() => void load()}>重试</button></div>}{notice && <p className="system-alert success" role="status">{notice}</p>}
    <div className="capability-toolbar"><label>作用会话<input value={sessionId} onChange={e => setSessionId(e.target.value)} aria-label="作用会话" /></label><label>搜索能力<input value={searchInput} onChange={e => setSearchInput(e.target.value)} onKeyDown={e => {
      if (e.key === 'Enter') {
        e.preventDefault();
        setSearchTerm(searchInput.trim());
      }
    }} aria-label="搜索能力" placeholder="名称、ID 或描述" />
    </label>
      <div className="button-row">
        <button className="btn sm" type="button" onClick={() => setSearchTerm(searchInput.trim())}>搜索</button>{searchTerm && <button className="btn sm" type="button" onClick={() => { setSearchInput(''); setSearchTerm(''); }}>清除搜索</button>}</div>
      <div className="capability-filters" role="group" aria-label="能力类型筛选">{kinds.map(k => <button type="button" key={k} className={filter === k ? 'active' : ''} onClick={() => setFilter(k)}>{k === '全部' ? '全部' : k}</button>)}</div>
    </div>
    <div className="system-grid capability-grid">
      <article className="system-card system-card-wide">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">REGISTERED CAPABILITIES</span>
            <h2>能力清单 <small>{registryKnown && items.length ? `${items.length} 项` : ''}</small>
            </h2>
          </div>
        </div>{loading ? <p role="status">正在读取本机能力清单…</p> : !registryKnown ? <p className="system-empty">能力目录读取失败；重试以读取服务端状态。</p> : shown.length === 0 ? <p className="system-empty">服务端没有返回此类型的能力。</p> : <div className="capability-list">{shown.map(item => <article className={`capability-row ${!item.available ? 'unavailable' : ''}`} key={item.id}>
          <div className="capability-main">
            <div className="capability-name">
              <strong>{item.name}</strong>
              <span className={`state-pill ${item.available ? (item.enabled ? 'good' : 'warn') : ''}`}>{item.available ? (item.enabled ? '已启用' : '已停用') : '不可用'}</span>
              <span className="capability-meta">{item.kind} · {item.level}</span>
            </div>
            <code className="capability-id">{item.id}</code>
            <p>{item.description}</p>{item.reason && <small className="muted">{item.reason}</small>}</div>
          <div className="button-row">
            <button type="button" className="btn sm" disabled={busy === `detail:${item.id}`} onClick={() => void inspect(item)}>
              详情
            </button>
            {item.available && (
              <button type="button" className="btn sm" disabled={!item.enabled || busy === item.id} onClick={() => {
                setRunTarget(item)
                setArgs('{}')
                setRunResult('')
              }}>
                运行
              </button>
            )}
            <button
              type="button"
              className={`toggle ${item.enabled ? 'on' : ''}`}
              aria-label={`${item.name}${item.enabled ? '停用' : '启用'}`}
              aria-pressed={item.enabled}
              disabled={!item.available || busy === item.id}
              title={item.available ? '切换服务端能力状态' : item.reason || '能力不可用'}
              onClick={() => void toggle(item)}
            >
              <span />
            </button>
          </div>
        </article>)}</div>}{registryKnown && nextCursor && <button className="btn sm" type="button" disabled={busy === 'more'} onClick={() => void loadMore()}>{busy === 'more' ? '读取中…' : '加载更多能力'}</button>}</article>
      <article className="system-card system-card-wide">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">CAPABILITY CATALOG</span>
            <h2>能力目录 L0–L3</h2>
          </div>
        </div>{categories.length === 0 ? <p className="system-empty">服务端没有返回分类节点。</p> : <div className="catalog-categories">{categories.map(category => <div className="catalog-category" key={category.id}>
          <strong>{category.name}</strong>
          <span>{category.level} · {category.available === false ? '未接入' : '目录节点'}</span>{category.description && <small>{category.description}</small>}{category.reason && <small>{category.reason}</small>}</div>)}</div>}<p className="muted">L2 能力在上方清单中查看；选择“详情”读取 L3 参数结构或 Skill 内容。</p>
      </article>
      <article className="system-card system-card-wide">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">MCP CONNECTIONS</span>
            <h2>MCP 接入 <small>{mcpKnown && mcpServers.length ? `${mcpServers.length} 项` : ''}</small>
            </h2>
          </div>
        </div>
        <p className="muted">MCP 命令与远程地址从本机信任配置读取。界面只启停和检查已登记服务，不接受任意可执行路径或密钥。</p>{!mcpKnown ? <p className="system-empty">MCP 服务状态读取失败：{mcpError}</p> : mcpServers.length === 0 ? <p className="system-empty">尚无 MCP 服务。请在本机可信配置文件中登记后刷新。</p> : <div className="capability-list">{mcpServers.map(server => <article className="capability-row" key={server.id}>
          <div className="capability-main">
            <div className="capability-name">
              <strong>{server.name}</strong>
              <span className={`state-pill ${server.available ? 'good' : 'warn'}`}>{server.available ? '可连接' : '不可用'}</span>
              <span className="capability-meta">{server.transport} · {server.toolCount} 个工具</span>
            </div>{server.reason && <p>{server.reason}</p>}</div>
          <div className="button-row">
            <button className="btn sm" type="button" disabled={busy === server.id} onClick={() => void mcpAction(server, 'check')}>检查连接</button>
            <button type="button" className={`toggle ${server.enabled ? 'on' : ''}`} aria-label={`${server.name}${server.enabled ? '停用' : '启用'}`} aria-pressed={server.enabled} disabled={!server.available || busy === server.id} onClick={() => void mcpAction(server, 'toggle')}>
              <span />
            </button>
          </div>
        </article>)}</div>}</article>
      <article className="system-card">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">APPROVAL QUEUE</span>
            <h2>待审批 <small>{approvals.filter(a => a.status === 'pending').length}</small>
            </h2>
          </div>
        </div>
        <p className="muted">审批由服务端按会话权属校验。拒绝为默认安全选项。</p>{approvals.filter(a => a.status === 'pending').length === 0 ? <p className="system-empty">当前会话没有待处理审批。</p> : <div className="approval-list">{approvals.filter(a => a.status === 'pending').map(a => <article className="approval-card" key={a.id}>
          <div>
            <strong>{a.tool}</strong>
            <span>{a.risk || '风险等级未提供'} · {a.sandbox || '沙盒未提供'}</span>
            <code>{a.args}</code>
          </div>
          <div className="button-row">
            <button className="btn sm danger" type="button" disabled={busy === a.id} onClick={() => void decide(a, 'deny')}>拒绝</button>
            <button className="btn sm primary" type="button" disabled={busy === a.id} onClick={() => void decide(a, 'allow_once')}>仅本次允许</button>
          </div>
        </article>)}</div>}</article>
    </div>
    {runResult && <article className="system-card result-card"><div className="system-card-title"><h2>最近执行结果</h2><button type="button" className="btn sm" onClick={() => setRunResult('')}>关闭</button></div><pre>{runResult}</pre></article>}
    {detail && <div className="system-dialog-backdrop" role="presentation">
      <section className="system-dialog" role="dialog" aria-modal="true" aria-labelledby="detail-title">
        <span className="eyebrow">CAPABILITY DETAIL</span>
        <h2 id="detail-title">{detail.name}</h2>
        <p>{detail.description}</p>
        <dl className="info-list">
          <div>
            <dt>来源与范围</dt>
            <dd>{detail.source || '来源未提供'} · {detail.scope || '范围未提供'} · {detail.version || '无版本信息'}</dd>
          </div>
          <div>
            <dt>风险等级</dt>
            <dd>{detail.risk || '未提供'}</dd>
          </div>
        </dl>{detail.schema && <>
          <h3>参数结构</h3>
          <pre>{JSON.stringify(detail.schema, null, 2)}</pre>
        </>}{detail.content && <>
          <h3>Skill 内容</h3>
          <pre>{detail.content}</pre>
        </>}{!detail.schema && !detail.content && <p className="system-empty">服务端没有为此能力提供额外详情。</p>}<div className="button-row">
          <button className="btn" type="button" onClick={() => setDetail(null)}>关闭</button>
        </div>
      </section>
    </div>}
    {runTarget && <div className="system-dialog-backdrop" role="presentation">
      <section className="system-dialog" role="dialog" aria-modal="true" aria-labelledby="run-title">
        <span className="eyebrow">CAPABILITY RUN</span>
        <h2 id="run-title">运行 {runTarget.name}</h2>
        <p>{runTarget.description}</p>
        <label>参数（JSON 对象）<textarea rows={6} value={args} onChange={e => setArgs(e.target.value)} spellCheck={false} />
        </label>
        <div className="button-row">
          <button className="btn" type="button" onClick={() => setRunTarget(null)}>取消</button>
          <button className="btn primary" type="button" disabled={busy === runTarget.id} onClick={() => void run()}>提交执行</button>
        </div>
      </section>
    </div>}
  </div></div></section>;
}
