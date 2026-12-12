import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { request } from '../api';
import { applyPreferences, preferenceText, savePreferencesWithStatus, useAppPreferences, type ThemePreference } from '../preferences';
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
function isModel(value: unknown): value is Model {
  if (!value || typeof value !== 'object') return false;
  const model = value as Partial<Model>;
  const pending = model.pending;
  return typeof model.mode === 'string' && typeof model.provider === 'string' &&
    typeof model.name === 'string' && typeof model.maxOutputTokens === 'number' &&
    Number.isFinite(model.maxOutputTokens) && model.maxOutputTokens >= 0 &&
    typeof model.credentialConfigured === 'boolean' && typeof model.editable === 'boolean' &&
    typeof model.modeEditable === 'boolean' && typeof model.nameEditable === 'boolean' &&
    typeof model.restartRequired === 'boolean' && (pending == null ||
      (typeof pending.mode === 'string' && typeof pending.name === 'string'));
}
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
function toolExecutionFailure(result: string, english: boolean): string | null {
  const match = result.match(/^\s*Error:\s*([\s\S]*)$/i);
  if (!match) return null;
  const detail = match[1].replace(/https?:\/\/[^\s"'<>]+/gi, raw => {
    const urlPart = raw.replace(/[),.;!?]+$/, '');
    const punctuation = raw.slice(urlPart.length);
    try {
      const safe = new URL(urlPart);
      safe.username = '';
      safe.password = '';
      safe.search = '';
      safe.hash = '';
      return `${safe.origin}${safe.pathname}${punctuation}`;
    } catch {
      return `${english ? '[URL hidden]' : '[网址已隐藏]'}${punctuation}`;
    }
  });
  return `${english ? 'Tool execution failed: ' : '工具执行失败：'}${detail || (english ? 'Please retry.' : '请重试。')}`;
}
function isPermission(value: unknown): value is Permission {
  if (!value || typeof value !== 'object') return false;
  const record = value as Record<string, unknown>;
  const sandbox = record.sandbox ?? record.mode;
  const approval = record.approval ?? record.policy;
  return ['read-only', 'workspace-write', 'danger-full-access'].includes(String(sandbox)) &&
    ['ask', 'auto', 'never'].includes(String(approval));
}
function isSystemInfo(value: unknown): value is SystemInfo {
  if (!value || typeof value !== 'object') return false;
  const record = value as Record<string, unknown>;
  return ['version', 'os', 'arch', 'listenAddress', 'dataDirectory', 'databasePath', 'backupDirectory']
    .every(key => typeof record[key] === 'string' && (record[key] as string).length > 0) &&
    typeof record.localOnly === 'boolean';
}
function isRuntimeInfo(value: unknown): value is RuntimeInfo {
  if (!value || typeof value !== 'object') return false;
  const record = value as Record<string, unknown>;
  return Number.isFinite(record.uptimeMs) && Number.isFinite(record.activeTasks) &&
    (record.recovering === undefined || typeof record.recovering === 'boolean');
}
function humanBytes(bytes: number) {
  if (!Number.isFinite(bytes) || bytes < 0)
    return '大小未知'; if (bytes < 1024)
    return `${bytes} B`; return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}
/** Operator-facing settings and runtime console. All operational state is read from the local API. */
export function SettingsAndSystem({ onOpenTools, themeOverride, onThemeChange }: {
  onOpenTools?: () => void;
  themeOverride?: ThemePreference;
  onThemeChange?: () => void;
} = {}): React.ReactNode {
  const [section, setSection] = useState<SettingSection>('模型与权限');
  const [model, setModel] = useState<Model | null>(null);
  const [mode, setMode] = useState('mock');
  const [name, setName] = useState('');
  const [permission, setPermission] = useState<Permission | null>(null);
  const [permissionError, setPermissionError] = useState('');
  const [info, setInfo] = useState<SystemInfo | null>(null);
  const [health, setHealth] = useState<boolean | null>(null);
  const [healthError, setHealthError] = useState('');
  const [healthLoading, setHealthLoading] = useState(false);
  const [runtime, setRuntime] = useState<RuntimeInfo | null>(null);
  const [runtimeError, setRuntimeError] = useState('');
  const [runtimeLoading, setRuntimeLoading] = useState(false);
  const [systemPackage, setSystemPackage] = useState<SystemPackage | null>(null);
  const [packageError, setPackageError] = useState('');
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [auditKnown, setAuditKnown] = useState(false);
  const [auditLoading, setAuditLoading] = useState(false);
  const [auditError, setAuditError] = useState('');
  const [logs, setLogs] = useState<RuntimeLog[]>([]);
  const [logsError, setLogsError] = useState('');
  const [logsLoading, setLogsLoading] = useState(false);
  const [nextBefore, setNextBefore] = useState(0);
  const [backups, setBackups] = useState<Backup[]>([]);
  const [pendingBackup, setPendingBackup] = useState<{
    id: string;
    kind: string;
  } | null>(null);
  const prefs = useAppPreferences();
  const english = prefs.language === 'en-US';
  const text = (zh: string, en: string): string => english ? en : zh;
  const [loading, setLoading] = useState(true);
  const [systemDataKnown, setSystemDataKnown] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [preferenceError, setPreferenceError] = useState('');
  const [busy, setBusy] = useState(false);
  const [confirmRestore, setConfirmRestore] = useState<Backup | null>(null);
  const [sessionId, setSessionId] = useState('main');
  const permissionSession = useRef<string | null>('main');
  // A session ID alone cannot distinguish two reads in an A → B → A switch.
  const permissionRequest = useRef(0);
  function clearPermissionNotice() {
    setNotice(previous => previous === '权限策略已保存' ? '' : previous);
  }
  function editPermissionSession(value: string) {
    if (value === sessionId) return;
    permissionRequest.current++;
    permissionSession.current = null;
    setSessionId(value);
    setPermission(null);
    clearPermissionNotice();
    setPermissionError('');
  }
  const load = useCallback(async () => {
    permissionRequest.current++;
    clearPermissionNotice();
    setLoading(true);
    setError('');
    setModel(null);
    setMode('mock');
    setName('');
    setPermission(null);
    setPermissionError('');
    setInfo(null);
    setSystemDataKnown(false);
    setHealth(null);
    setHealthError('');
    setRuntime(null);
    setRuntimeError('');
    setEvents([]);
    setAuditKnown(false);
    setAuditError('');
    setLogs([]);
    setLogsError('');
    try {
      const [modelRes, infoResponse, backupRes] = await Promise.all([
        request<unknown>('/api/settings/model'),
        request<unknown>('/api/system/info'),
        request<{
          backups?: Backup[];
          pending?: {
            id: string;
            kind: string;
          };
        }>('/api/system/backups'),
      ]);
      if (!modelRes || typeof modelRes !== 'object' || !isModel((modelRes as { model?: unknown }).model))
        throw new Error(text('服务未返回有效模型配置；请刷新重试', 'The server returned an invalid model configuration. Refresh to retry.'));
      const selectedModel = (modelRes as { model: Model }).model;
      if (!isSystemInfo(infoResponse)) throw new Error('系统信息服务未返回有效状态；请刷新重试');
      setModel(selectedModel);
      setMode(selectedModel.mode);
      setName(selectedModel.pending?.name ?? selectedModel.name);
      setInfo(infoResponse);
      setNextBefore(0);
      setBackups(backupRes.backups ?? []);
      setPendingBackup(backupRes.pending ?? null);
      setSystemDataKnown(true);
      await loadSessionPermission('main');
      await Promise.all([refreshAudit(), refreshHealth(), refreshRuntime(), refreshLogs()]);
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
      setModel(null);
      setMode('mock');
      setName('');
      setPermission(null);
      setPermissionError('');
      setInfo(null);
      setSystemDataKnown(false);
      setHealth(null);
      setRuntime(null);
      setEvents([]);
      setAuditKnown(false);
      setLogs([]);
      setError(apiMessage(cause));
    }
    finally {
      setLoading(false);
    }
  }, []);
  async function refreshLogs() {
    setLogsLoading(true);
    setLogs([]);
    setLogsError('');
    try {
      const r = await request<{
        entries?: RuntimeLog[];
      }>('/api/system/logs?limit=50');
      if (!r || !Array.isArray(r.entries)) throw new Error('服务未返回有效运行日志；请刷新重试');
      setLogs(r.entries ?? []);
    }
    catch (e) {
      setLogs([]);
      setLogsError(apiMessage(e));
    }
    finally { setLogsLoading(false); }
  }
  async function refreshHealth() {
    setHealthLoading(true);
    setHealth(null);
    setHealthError('');
    try {
      const r = await request<unknown>('/api/health');
      if (!r || typeof r !== 'object' || typeof (r as { ready?: unknown }).ready !== 'boolean')
        throw new Error('服务未返回有效健康状态；请刷新重试');
      setHealth((r as { ready: boolean }).ready);
    }
    catch (cause) {
      setHealth(null);
      setHealthError(apiMessage(cause));
    }
    finally { setHealthLoading(false); }
  }
  async function refreshRuntime() {
    setRuntimeLoading(true);
    setRuntime(null);
    setRuntimeError('');
    try {
      const r = await request<unknown>('/api/runtime/status');
      if (!isRuntimeInfo(r)) throw new Error('服务未返回有效运行时状态；请刷新重试');
      setRuntime(r);
    }
    catch (cause) {
      setRuntime(null);
      setRuntimeError(apiMessage(cause));
    }
    finally { setRuntimeLoading(false); }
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
    const requestId = ++permissionRequest.current;
    setBusy(true);
    setError('');
    setNotice('');
    setPermission(null);
    setPermissionError('');
    try {
      const res: unknown = await request<unknown>('/api/permissions', { method: 'POST', body: JSON.stringify({ sessionId, ...patch, ...(needsFullAccessConfirmation ? { confirm: true } : {}) }) });
      if (requestId !== permissionRequest.current) return;
      if (!isPermission(res)) throw new Error('服务未返回有效权限策略；请刷新重试');
      setPermission(res);
      setPermissionError('');
      setNotice('权限策略已保存');
    }
    catch (cause) {
      if (requestId !== permissionRequest.current) return;
      setPermission(null);
      setPermissionError(apiMessage(cause));
    }
    finally {
      setBusy(false);
    }
  }
  function updatePrefs(patch: Partial<typeof prefs>) {
    const result = savePreferencesWithStatus(patch);
    const nextEnglish = (patch.language ?? prefs.language) === 'en-US';
    setPreferenceError(result.persisted ? '' : nextEnglish ? 'Applied for this session, but browser storage is unavailable. Retry to persist.' : '偏好已在本次会话应用，但浏览器存储不可用；可重试保存。');
    setNotice(result.persisted ? nextEnglish ? 'Preferences saved and applied.' : '偏好已保存并立即生效' : '');
  }
  function retryPreferenceSave() {
    const result = savePreferencesWithStatus(prefs);
    setPreferenceError(result.persisted ? '' : text('浏览器存储仍不可用，请稍后重试。', 'Browser storage is still unavailable. Try again later.'));
    setNotice(result.persisted ? text('偏好已保存并立即生效', 'Preferences saved and applied.') : '');
  }
  async function refreshAudit() {
    setAuditLoading(true);
    setAuditKnown(false);
    setAuditError('');
    setEvents([]);
    setNextBefore(0);
    try {
      const r = await request<{
        events?: AuditEvent[];
        nextBefore?: number;
      }>('/api/system/audit?limit=50');
      if (!r || !Array.isArray(r.events)) throw new Error('服务未返回有效审计记录；请刷新重试');
      setEvents(r.events ?? []);
      setNextBefore(r.nextBefore ?? 0);
      setAuditKnown(true);
    }
      catch (e) {
        setEvents([]);
        setAuditError(apiMessage(e));
      }
      finally {
        setAuditLoading(false);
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
    const target=id.trim();
    const requestId = ++permissionRequest.current;
    clearPermissionNotice();
    permissionSession.current=target;
    setSessionId(target);
    setPermission(null);
    setPermissionError('');
    try {
      const r: unknown = await request<unknown>(`/api/permissions?sessionId=${encodeURIComponent(target)}`);
      if (requestId !== permissionRequest.current) return;
      if (!isPermission(r)) throw new Error('服务未返回有效权限策略；请刷新重试');
      setPermission(r);
      setPermissionError('');
    }
    catch (e) {
      if (requestId !== permissionRequest.current) return;
      setPermission(null);
      setPermissionError(apiMessage(e));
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
    {error && <div className="system-alert error" role="alert"><span>{error}</span><button className="btn sm" type="button" onClick={() => void load()}>{text('重试', 'Retry')}</button></div>}{notice && <p className="system-alert success" role="status">{notice}</p>}
    {loading ? <p role="status" className="system-loading">{text('正在读取设置与运行状态…', 'Loading settings and runtime status…')}</p> : <>
      {section === '模型与权限' && <div className="system-grid">
        <article className="system-card system-card-wide"><div className="system-card-title"><div><span className="eyebrow">MODEL ROUTING</span><h2>{text('模型与 Provider', 'Model and provider')}</h2></div><span className={`state-pill ${model?.restartRequired ? 'warn' : 'good'}`}>{model?.restartRequired ? text('等待重启应用', 'Restart required') : text('当前运行中', 'Running')}</span></div>
          <div className="model-active">
            <div>
              <span>{text('运行中', 'Active model')}</span>
              <strong>{model ? `${model.provider} / ${model.name}` : text('读取失败', 'Unavailable')}</strong>
            </div>
            <div>
              <span>{text('最大输出', 'Maximum output')}</span>
              <strong>{model ? model.maxOutputTokens.toLocaleString() : text('读取失败', 'Unavailable')}</strong>
            </div>
            <div>
              <span>Provider {text('凭据', 'credential')}</span>
              <strong>{model ? (model.credentialConfigured ? text('已配置', 'Configured') : text('未配置', 'Not configured')) : text('读取失败', 'Unavailable')}</strong>
            </div>
          </div>
          {model?.pending && <p className="pending-model">{text('待应用：', 'Pending: ')}{model.pending.mode} / {model.pending.name} · {text('重启后生效；当前请求继续使用运行中配置。', 'Applies after restart. Current requests keep using the active configuration.')}</p>}
          <form className="system-form" onSubmit={saveModel}>
            <label>{text('运行模式', 'Runtime mode')}<select value={mode} disabled={!model?.modeEditable || busy} onChange={e => setMode(e.target.value)}>
              <option value="mock">Mock ({text('本地测试', 'local testing')})</option>
              <option value="real" disabled={!model?.credentialConfigured}>{text('真实 Provider', 'Live provider')}</option>
            </select>
              <small>{model?.modeEditable ? text('切换模式会暂存到下次重启。', 'The mode change is staged for the next restart.') : text('此模式由启动参数锁定。', 'The startup configuration locks this mode.')}</small>
            </label>
            <label>{text('模型名称', 'Model name')}<input value={name} disabled={!model?.nameEditable || busy} onChange={e => setName(e.target.value)} maxLength={160} />
              <small>{model?.nameEditable ? text('模型名称同样在重启时应用。', 'The model name also applies after restart.') : text('模型名称由启动参数锁定。', 'The startup configuration locks the model name.')}</small>
            </label>
            <button className="btn primary" disabled={busy || !model?.editable}>{busy ? text('保存中…', 'Saving…') : text('保存模型设置', 'Save model settings')}</button>
          </form>
        </article>
        <article className="system-card"><div className="system-card-title"><div><span className="eyebrow">PERMISSION BOUNDARY</span><h2>{text('权限·沙盒·审批', 'Permissions, sandbox, approvals')}</h2></div><span className="state-pill">{text('默认会话策略', 'Default session policy')}</span></div><p className="muted">{text('执行权限由服务端检查。界面隐藏或禁用操作不构成安全边界。', 'The server enforces execution permissions. Hiding or disabling controls is not a security boundary.')}</p>
          <div className="system-form">
            <label>{text('作用会话', 'Session scope')}<input value={sessionId} onChange={e => editPermissionSession(e.target.value)} onBlur={() => { const target=sessionId.trim(); if(target!==permissionSession.current)void loadSessionPermission(target) }} aria-label={text('作用会话', 'Session scope')} />
              <small>{text('修改会话 ID 后离开输入框读取该会话策略。', 'Change the session ID and leave the field to load its policy.')}</small>
            </label>
            {!permission && permissionError && <div className="system-empty" role="alert">
              {permissionError}
              <button className="btn sm" type="button" onClick={() => void loadSessionPermission(sessionId)}>{text('重试读取权限', 'Retry permission read')}</button>
            </div>}
            <label>{text('文件与命令沙盒', 'File and command sandbox')}<select value={permission?.sandbox ?? permission?.mode ?? ''} disabled={busy || !permission} onChange={e => void savePermissions({ sandbox: e.target.value })}>{!permission && <option value="">{text('未知', 'Unknown')}</option>}<option value="read-only">{text('只读', 'Read only')}</option>
              <option value="workspace-write">{text('工作区写入', 'Workspace write')}</option>
              <option value="danger-full-access">{text('完整访问（高风险）', 'Full access (high risk)')}</option>
            </select>
            </label>
            <label>{text('操作审批', 'Action approval')}<select value={permission?.approval ?? permission?.policy ?? ''} disabled={busy || !permission} onChange={e => void savePermissions({ approval: e.target.value })}>{!permission && <option value="">{text('读取失败', 'Unavailable')}</option>}<option value="ask">{text('逐次询问', 'Ask every time')}</option>
              <option value="auto">{text('自动批准', 'Approve automatically')}</option>
              <option value="never">{text('禁止工具调用', 'Block tool calls')}</option>
            </select>
            </label>
          </div>
        </article>
      </div>}
      {section === '外观与快捷键' && <div className="system-grid">
        <article className="system-card">
          <span className="eyebrow">PREFERENCES</span>
          <h2>{english ? 'Appearance & language' : '外观与语言'}</h2>
          <label className="preference-row">{english ? 'Theme' : '主题'}<select value={themeOverride ?? prefs.theme} onChange={e => {
            onThemeChange?.();
            updatePrefs({ theme: e.target.value as ThemePreference });
          }}>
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
          {preferenceError && <p role="alert" className="system-alert error">{preferenceError} <button className="btn sm" type="button" onClick={retryPreferenceSave}>{text('重试保存偏好', 'Retry saving preferences')}</button></p>}
          <p className="muted">{english ? 'English is available for the main navigation and key controls in chat, workbench, schedules, teams, tools, and system settings. User-authored content and server supplied names, descriptions, and error details keep their original text. Theme and language preferences are restored from this browser after restart.' : '界面语言支持简体中文与 English；英文覆盖主导航及对话、工作台、调度、团队、工具和系统设置的主要控件。用户编写内容以及服务端名称、描述和错误详情保留原文。主题会立即应用，并在浏览器保存后于重启时恢复。'}</p>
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
          <p className="muted">{text('快捷键由当前版本提供，无法在本页重映射。', 'Shortcuts are provided by this version and cannot be remapped here.')}</p>
        </article>
        <article className="system-card">
          <span className="eyebrow">ABOUT</span>
          <h2>{english ? 'About SIMO' : '关于司墨'}</h2>
          <p>{english ? 'Local single-user workbench · version' : '本机单用户智能工作台 · 当前版本'} <strong>{info?.version || (loading ? text('读取中…', 'Loading…') : text('不可用；请刷新重试', 'Unavailable; refresh to retry'))}</strong>
          </p>
          <p className="muted">{text('运行时、安装包与数据目录信息见「运维与安装」。', 'Runtime, package, and data location details are in Operations & install.')}</p>
        </article>
      </div>}
      {section === '数据与能力' && <div className="system-grid">
        <article className="system-card system-card-wide">
          <span className="eyebrow">CAPABILITY MANAGEMENT</span>
          <h2>{text('工具与能力', 'Tools & capabilities')}</h2>
          <p className="muted">{text('查看并管理已注册的工具、Skills、MCP 服务与联网能力。', 'Review and manage registered tools, Skills, MCP servers, and web access.')}</p>
          <button className="btn primary" type="button" onClick={onOpenTools}>{text('打开工具与能力', 'Open tools & capabilities')}</button>
        </article>
        <article className="system-card system-card-wide">
          <div className="system-card-title">
            <div>
              <span className="eyebrow">NATIVE BACKUPS</span>
              <h2>{text('数据目录·备份·恢复', 'Data, backup, and restore')}</h2>
            </div>
            <div className="button-row">
              <label className="btn sm">{text('导入备份', 'Import backup')}<input type="file" accept=".zip,application/zip" hidden onChange={e => void uploadBackup(e.target.files?.[0])} disabled={busy} />
              </label>
              <button className="btn primary" type="button" disabled={busy} onClick={() => void createBackup()}>{text('立即备份', 'Create backup')}</button>
            </div>
          </div>
          <p className="muted">{text('备份由本机服务创建并校验。恢复会先暂存，需重启应用才生效。', 'Backups are created and verified by the local service. Restore is staged and takes effect after an app restart.')}</p>{pendingBackup && <div className="pending-restore" role="status">
            <strong>{text('有一项恢复等待重启', 'A restore is waiting for restart')}</strong>
            <span>{pendingBackup.kind} · {pendingBackup.id}</span>
            <button className="btn sm" type="button" disabled={busy} onClick={() => void cancelRestore()}>{text('取消暂存', 'Cancel staged restore')}</button>
          </div>}{!systemDataKnown ? <p className="system-empty">{text('备份列表读取失败', 'Could not load backups')}</p> : backups.length === 0 ? <p className="system-empty">{text('暂无已保存备份', 'No saved backups')}</p> : <div className="backup-list">{backups.map(b => <article className="backup-row" key={b.id}>
            <div>
              <strong>{b.createdAt ? new Date(b.createdAt).toLocaleString(english ? 'en-US' : 'zh-CN') : text('备份不可用', 'Backup unavailable')}</strong>
              <span>{b.kind} · {b.size == null ? '—' : humanBytes(b.size)}</span>
              <code>{b.id}</code>{b.reason && <small className="muted">{b.reason}</small>}</div>
            <div className="button-row">
              <button className="btn sm" type="button" disabled={b.available === false} onClick={() => void downloadBackup(b.id)}>{text('下载', 'Download')}</button>
              <button className="btn sm danger" type="button" disabled={b.available === false} onClick={() => setConfirmRestore(b)}>{text('恢复', 'Restore')}</button>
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
          <p className="muted">仅展示本机服务保存的权限、工具、模型与备份事件；不会展示密钥内容。</p>{auditLoading ? <p role="status" className="system-empty">正在读取审计记录…</p> : auditError ? <p role="alert" className="system-empty">审计记录读取失败：{auditError} <button className="btn sm" type="button" onClick={() => void refreshAudit()}>重试</button></p> : !auditKnown ? <p className="system-empty">审计记录状态未知</p> : events.length === 0 ? <p className="system-empty">暂无审计事件</p> : <div className="audit-table-wrap">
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
          <h2>{text('本机访问边界', 'Local access boundary')}</h2>
          <p>{info ? (info.localOnly ? text('仅本机访问', 'Local access only') : text('非本机监听', 'Non-local listener')) : text('访问状态未知；请刷新重试', 'Access state unknown. Refresh to retry.')}</p>
          <p className="muted">{text('服务监听：', 'Listener: ')}{info?.listenAddress || text('未知', 'Unknown')}</p>
          <p className="muted">{text('权限由服务端对每次操作重新校验；审批状态和审计记录可在对应页面追踪。', 'The server checks permissions for every operation. Approval state and audit records are available in their respective sections.')}</p>
        </article>
      </div>}
      {section === '运维与安装' && <div className="system-grid">
        <article className="system-card system-card-wide">
          <div className="system-card-title">
            <div><span className="eyebrow">RUNTIME STATUS</span><h2>健康检查与运行时状态</h2></div>
            <button className="btn sm" type="button" onClick={() => { void refreshHealth(); void refreshRuntime(); }}>刷新运行状态</button>
          </div>
          <div className="runtime-status">
            <div>
              <span className="health-dot" style={{ background: health === null ? 'var(--muted)' : health ? 'var(--success)' : 'var(--danger)' }} />{healthLoading ? '健康状态读取中' : healthError ? `健康状态读取失败：${healthError}` : health === null ? '健康状态未知' : health ? '健康检查通过' : '健康检查未通过'}</div>
            <span>版本 {info?.version}</span>
            <span>{info?.os} · {info?.arch}</span>
            <span>地址 {info?.listenAddress}</span>
            {runtimeLoading ? <span role="status">正在读取运行时状态…</span> : runtimeError ? <span role="alert">运行时状态读取失败：{runtimeError}</span> : runtime ? <>
              <span>活动任务 {runtime.activeTasks}</span>
              <span>运行时 {runtime.recovering ? '恢复中' : '正常'}</span>
              <span>运行时长 {`${Math.floor((runtime.uptimeMs ?? 0) / 1000)} 秒`}</span>
            </> : <span>运行时状态未知</span>}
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
          <p className="muted">来自服务端的有界运行记录；敏感值由服务端过滤。</p>{logsLoading ? <p role="status" className="system-empty">正在读取运行日志…</p> : logsError ? <p role="alert" className="system-empty">运行日志读取失败：{logsError}</p> : logs.length === 0 ? <p className="system-empty">暂无运行日志</p> : <div className="audit-table-wrap">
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
  const text = (zh: string, en: string): string => english ? en : zh;
  const [items, setItems] = useState<Capability[]>([]);
  const [approvals, setApprovals] = useState<Approval[]>([]);
  const [approvalsKnown, setApprovalsKnown] = useState(false);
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
  const [scanning, setScanning] = useState(false);
  const catalogRead = useRef(0);
  const feedbackSequence = useRef(0);
  const catalogView = useRef<{ english: boolean; sessionId: string; searchTerm: string } | null>(null);
  useLayoutEffect(() => {
    catalogView.current = { english, sessionId, searchTerm };
    return () => {
      catalogView.current = null;
      catalogRead.current++;
    };
  }, [english, sessionId, searchTerm]);
  const load = useCallback(async (feedback = feedbackSequence.current) => {
    const view = catalogView.current;
    if (!view) return;
    const { english, searchTerm, sessionId } = view;
    const read = ++catalogRead.current;
    setLoading(true);
    if (feedback === feedbackSequence.current) setError('');
    setApprovalsKnown(false);
    setApprovals([]);
    setItems([]);
    setCategories([]);
    setNextCursor('');
    setRegistryKnown(false);
    setMcpKnown(false);
    setMcpServers([]);
    try {
      const query = searchTerm ? `?q=${encodeURIComponent(searchTerm)}` : '';
      const [caps, ap] = await Promise.all([request<{
        capabilities?: Capability[];
        categories?: CatalogCategory[];
        nextCursor?: string;
      }>(`/api/capabilities${query}`), request<{
        approvals?: Approval[];
      }>('/api/approvals?sessionId=' + encodeURIComponent(sessionId))]);
      if (read !== catalogRead.current) return;
      if (!Array.isArray(caps.capabilities)) throw new Error(english ? 'The server returned an invalid capability catalog. Refresh to retry.' : '服务未返回有效能力清单；请刷新重试');
      setItems(caps.capabilities ?? []);
      setCategories(caps.categories ?? []);
      setNextCursor(caps.nextCursor ?? '');
      setApprovals(ap.approvals ?? []);
      setApprovalsKnown(true);
      setRegistryKnown(true);
    }
      catch (e) {
      if (read !== catalogRead.current) return;
      if (feedback === feedbackSequence.current) setError(apiMessage(e));
      setApprovals([]);
      setApprovalsKnown(false);
      setRegistryKnown(false);
    }
    try {
      const mcp = await request<{
        servers?: McpServer[];
      }>('/api/capabilities/mcp');
      if (read !== catalogRead.current) return;
      if (!Array.isArray(mcp.servers)) throw new Error(english ? 'The server returned an invalid MCP list. Refresh to retry.' : '服务未返回有效 MCP 清单；请刷新重试');
      setMcpServers(mcp.servers ?? []);
      setMcpKnown(true);
      setMcpError('');
    }
    catch (e) {
      if (read !== catalogRead.current) return;
      setMcpKnown(false);
      setMcpError(apiMessage(e));
    }
    setLoading(false);
  }, []);
  useEffect(() => {
    void load();
  }, [english, sessionId, searchTerm, load]);
  function startFeedback() {
    // Reconciliation can finish independently. Only the latest action owns the shared feedback.
    const sequence = ++feedbackSequence.current;
    setError('');
    setNotice('');
    return {
      reload: () => load(sequence),
      succeed(message: string) {
        if (sequence === feedbackSequence.current) setNotice(message);
      },
      fail(cause: unknown) {
        if (sequence === feedbackSequence.current) setError(apiMessage(cause));
      },
    };
  }
  async function toggle(item: Capability) {
    if (!item.available) return;
    const feedback = startFeedback();
    setBusy(item.id); try {
        const r = await request<{
          capability?: Capability;
        }>(`/api/capabilities/${encodeURIComponent(item.id)}`, { method: 'PUT', body: JSON.stringify({ enabled: !item.enabled }) });
        if (r.capability)
          setItems(prev => prev.map(c => c.id === item.id ? r.capability! : c));
        else
          await feedback.reload();
        feedback.succeed(text(`${item.name} 已${item.enabled ? '停用' : '启用'}`, `${item.name} ${item.enabled ? 'disabled' : 'enabled'}.`));
      }
    catch (e) {
      feedback.fail(e);
    }
    finally {
      setBusy('');
    }
  }
  async function refresh() {
    const feedback = startFeedback();
    setScanning(true);
    setItems([]);
    setCategories([]);
    setNextCursor('');
    setRegistryKnown(false);
    setDetail(null);
    setRunTarget(null);
    try {
      const r = await request<{
        capabilities?: Capability[];
      }>('/api/capabilities/refresh', { method: 'POST' });
      if (!Array.isArray(r.capabilities)) throw new Error(english ? 'The server returned an invalid capability catalog. Refresh to retry.' : '服务未返回有效能力清单；请刷新重试');
      // The scan response is unfiltered. Read the current search and scope after it finishes.
      await feedback.reload();
      feedback.succeed(text('能力清单已从本机服务刷新', 'Capability catalog refreshed from the local service.'));
    }
    catch (e) {
      feedback.fail(e);
    }
    finally {
      setScanning(false);
    }
  }
  async function loadMore() {
    if (!nextCursor) return;
    const read = catalogRead.current;
    setBusy('more');
    try {
      const query = searchTerm ? `&q=${encodeURIComponent(searchTerm)}` : '';
      const r = await request<{
        capabilities?: Capability[];
        categories?: CatalogCategory[];
        nextCursor?: string;
      }>(`/api/capabilities?cursor=${encodeURIComponent(nextCursor)}${query}`);
      if (read !== catalogRead.current) return;
      setItems(prev => [...prev, ...(r.capabilities ?? [])]);
      setCategories(prev => [...prev, ...(r.categories ?? [])]);
      setNextCursor(r.nextCursor ?? '');
      }
    catch (e) {
      if (read === catalogRead.current) setError(apiMessage(e));
    }
    finally {
      setBusy(current => current === 'more' ? '' : current);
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
    const feedback = startFeedback();
    setBusy(server.id); try {
      const result = await request<{
        server?: McpServer;
      }>(action === 'check' ? `/api/capabilities/mcp/${encodeURIComponent(server.id)}/check` : `/api/capabilities/mcp/${encodeURIComponent(server.id)}`, { method: action === 'check' ? 'POST' : 'PUT', ...(action === 'toggle' ? { body: JSON.stringify({ enabled: !server.enabled }) } : {}) });
      if (result.server)
        setMcpServers(prev => prev.map(s => s.id === server.id ? result.server! : s));
      else
        await feedback.reload();
      feedback.succeed(action === 'check' ? text('连接检查已完成', 'Connection check completed.') : text(`MCP 服务已${server.enabled ? '停用' : '启用'}`, `MCP server ${server.enabled ? 'disabled' : 'enabled'}.`));
      await feedback.reload();
    }
      catch (e) {
        feedback.fail(e);
      }
      finally {
      setBusy('');
    }
  }
  async function decide(a: Approval, decision: string) {
    const feedback = startFeedback();
    setBusy(a.id); try {
      const result = await request<{
        result?: string;
      }>(`/api/approvals/${encodeURIComponent(a.id)}?sessionId=${encodeURIComponent(sessionId)}`, { method: 'POST', body: JSON.stringify({ decision }) });
      const failure = decision !== 'deny' && result.result ? toolExecutionFailure(result.result, english) : null;
      if (decision !== 'deny' && result.result)
        setRunResult(failure ?? result.result);
      await feedback.reload();
      if (decision === 'deny') feedback.succeed(text('已拒绝本次操作', 'This operation was denied.'));
      else if (failure) feedback.fail(new Error(failure));
      else feedback.succeed(result.result ? text('审批通过，操作已完成', 'Approval granted and operation completed.') : text('审批已提交', 'Approval submitted.'));
    }
      catch (e) {
        feedback.fail(e);
      }
      finally {
      setBusy('');
    }
  }
  async function run() {
    if (!runTarget) return;
    const feedback = startFeedback();
    setBusy(runTarget.id); setRunResult(''); try {
        let parsed: unknown;
        try {
          parsed = JSON.parse(args);
        }
        catch {
          throw new Error(text('参数必须是合法 JSON 对象', 'Arguments must be a valid JSON object.'));
        }
        ;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))
          throw new Error(text('参数必须是 JSON 对象', 'Arguments must be a JSON object.'));
        const r = await request<{
          result?: unknown;
          approvalId?: string;
        }>(`/api/capabilities/${encodeURIComponent(runTarget.id)}/run`, { method: 'POST', body: JSON.stringify({ sessionId, arguments: parsed }) });
        const resultText = typeof r.result === 'string' ? r.result : JSON.stringify(r.result ?? { approvalId: r.approvalId ?? '' }, null, 2);
        const failure = typeof r.result === 'string' ? toolExecutionFailure(r.result, english) : null;
        setRunResult(failure ?? resultText);
        await feedback.reload();
        if (failure) feedback.fail(new Error(failure));
        else {
          feedback.succeed(r.approvalId ? text('操作已提交审批', 'Operation submitted for approval.') : text('能力已执行', 'Capability executed.'));
          setRunTarget(null);
        }
      }
    catch (e) {
      feedback.fail(e);
    }
    finally {
      setBusy('');
    }
  }
  const kinds = ['全部', ...Array.from(new Set(items.map(i => i.kind)))];
  const shown = filter === '全部' ? items : items.filter(i => i.kind === filter);
  return <section className="page-workbench" aria-label={text('工具与能力', 'Tools & capabilities')}><div className="page"><div className="page-inner system-console">
    <header className="page-head system-head">
      <div>
        <p className="eyebrow">SIMO · CAPABILITY REGISTRY</p>
        <h1>{english ? 'Tools & capabilities' : '工具与能力'}</h1>
        <p>{english ? 'Manage registered local capabilities, execution permissions, and approvals.' : '管理本机已注册能力、执行权限与待处理审批。'}</p>
      </div>
      <div className="button-row">
        <button className="btn sm" type="button" onClick={() => void load()} disabled={loading}>{english ? 'Refresh' : '刷新'}</button>
        <button className="btn primary" type="button" onClick={() => void refresh()} disabled={scanning}>{scanning ? (english ? 'Scanning…' : '扫描中…') : (english ? 'Refresh catalog' : '刷新能力目录')}</button>
      </div>
    </header>
    {error && <div className="system-alert error" role="alert"><span>{error}</span><button className="btn sm" type="button" onClick={() => void load()}>{text('重试', 'Retry')}</button></div>}{notice && <p className="system-alert success" role="status">{notice}</p>}
    <div className="capability-toolbar"><label>{text('作用会话', 'Session scope')}<input value={sessionId} onChange={e => setSessionId(e.target.value)} aria-label={text('作用会话', 'Session scope')} /></label><label>{text('搜索能力', 'Search capabilities')}<input value={searchInput} onChange={e => setSearchInput(e.target.value)} onKeyDown={e => {
      if (e.key === 'Enter') {
        e.preventDefault();
        setSearchTerm(searchInput.trim());
      }
    }} aria-label={text('搜索能力', 'Search capabilities')} placeholder={text('名称、ID 或描述', 'Name, ID, or description')} />
    </label>
      <div className="button-row">
        <button className="btn sm" type="button" onClick={() => setSearchTerm(searchInput.trim())}>{text('搜索', 'Search')}</button>{searchTerm && <button className="btn sm" type="button" onClick={() => { setSearchInput(''); setSearchTerm(''); }}>{text('清除搜索', 'Clear search')}</button>}</div>
      <div className="capability-filters" role="group" aria-label={text('能力类型筛选', 'Filter capability type')}>{kinds.map(k => <button type="button" key={k} className={filter === k ? 'active' : ''} onClick={() => setFilter(k)}>{k === '全部' ? text('全部', 'All') : k}</button>)}</div>
    </div>
    <div className="system-grid capability-grid">
      <article className="system-card system-card-wide">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">REGISTERED CAPABILITIES</span>
            <h2>{text('能力清单', 'Capabilities')} <small>{registryKnown && items.length ? text(`${items.length} 项`, `${items.length} items`) : ''}</small>
            </h2>
          </div>
        </div>{loading ? <p role="status">{text('正在读取本机能力清单…', 'Loading the local capability catalog…')}</p> : scanning ? <p role="status">{text('正在扫描本机能力目录…', 'Scanning the local capability catalog…')}</p> : !registryKnown ? <p className="system-empty">{text('能力目录读取失败；重试以读取服务端状态。', 'Could not load the capability catalog. Retry to read the server state.')}</p> : shown.length === 0 ? <p className="system-empty">{text('服务端没有返回此类型的能力。', 'The server returned no capabilities for this type.')}</p> : <div className="capability-list">{shown.map(item => <article className={`capability-row ${!item.available ? 'unavailable' : ''}`} key={item.id}>
          <div className="capability-main">
            <div className="capability-name">
              <strong>{item.name}</strong>
              <span className={`state-pill ${item.available ? (item.enabled ? 'good' : 'warn') : ''}`}>{item.available ? (item.enabled ? text('已启用', 'Enabled') : text('已停用', 'Disabled')) : text('不可用', 'Unavailable')}</span>
              <span className="capability-meta">{item.kind} · {item.level}</span>
            </div>
            <code className="capability-id">{item.id}</code>
            <p>{item.description}</p>{item.reason && <small className="muted">{item.reason}</small>}</div>
          <div className="button-row">
            <button type="button" className="btn sm" disabled={busy === `detail:${item.id}`} onClick={() => void inspect(item)}>
              {text('详情', 'Details')}
            </button>
            {item.available && (
              <button type="button" className="btn sm" disabled={!item.enabled || busy === item.id} onClick={() => {
                setRunTarget(item)
                setArgs('{}')
                setRunResult('')
              }}>
                {text('运行', 'Run')}
              </button>
            )}
            <button
              type="button"
              className={`toggle ${item.enabled ? 'on' : ''}`}
              aria-label={english ? `${item.name} ${item.enabled ? 'disable' : 'enable'}` : `${item.name}${item.enabled ? '停用' : '启用'}`}
              aria-pressed={item.enabled}
              disabled={!item.available || busy === item.id}
              title={item.available ? text('切换服务端能力状态', 'Toggle server capability state') : item.reason || text('能力不可用', 'Capability unavailable')}
              onClick={() => void toggle(item)}
            >
              <span />
            </button>
          </div>
        </article>)}</div>}{registryKnown && nextCursor && <button className="btn sm" type="button" disabled={busy === 'more'} onClick={() => void loadMore()}>{busy === 'more' ? text('读取中…', 'Loading…') : text('加载更多能力', 'Load more capabilities')}</button>}</article>
      <article className="system-card system-card-wide">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">CAPABILITY CATALOG</span>
            <h2>{text('能力目录 L0–L3', 'Capability catalog L0–L3')}</h2>
          </div>
        </div>{categories.length === 0 ? <p className="system-empty">{text('服务端没有返回分类节点。', 'The server returned no catalog categories.')}</p> : <div className="catalog-categories">{categories.map(category => <div className="catalog-category" key={category.id}>
          <strong>{category.name}</strong>
          <span>{category.level} · {category.available === false ? text('未接入', 'Not connected') : text('目录节点', 'Catalog node')}</span>{category.description && <small>{category.description}</small>}{category.reason && <small>{category.reason}</small>}</div>)}</div>}<p className="muted">{text('L2 能力在上方清单中查看；选择“详情”读取 L3 参数结构或 Skill 内容。', 'View L2 capabilities above. Select Details to read L3 arguments or Skill content.')}</p>
      </article>
      <article className="system-card system-card-wide">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">MCP CONNECTIONS</span>
            <h2>{text('MCP 接入', 'MCP connections')} <small>{mcpKnown && mcpServers.length ? text(`${mcpServers.length} 项`, `${mcpServers.length} items`) : ''}</small>
            </h2>
          </div>
        </div>
        <p className="muted">{text('MCP 命令与远程地址从本机信任配置读取。界面只启停和检查已登记服务，不接受任意可执行路径或密钥。', 'MCP commands and remote URLs come from trusted local configuration. This page can enable, disable, and check registered servers; it cannot accept arbitrary executables or secrets.')}</p>{!mcpKnown ? <p className="system-empty">{text('MCP 服务状态读取失败：', 'Could not read MCP server status: ')}{mcpError}</p> : mcpServers.length === 0 ? <p className="system-empty">{text('尚无 MCP 服务。请在本机可信配置文件中登记后刷新。', 'No MCP servers are registered. Add one to trusted local configuration, then refresh.')}</p> : <div className="capability-list">{mcpServers.map(server => <article className="capability-row" key={server.id}>
          <div className="capability-main">
            <div className="capability-name">
              <strong>{server.name}</strong>
              <span className={`state-pill ${server.available ? 'good' : 'warn'}`}>{server.available ? text('可连接', 'Reachable') : text('不可用', 'Unavailable')}</span>
              <span className="capability-meta">{server.transport} · {text(`${server.toolCount} 个工具`, `${server.toolCount} tools`)}</span>
            </div>{server.reason && <p>{server.reason}</p>}</div>
          <div className="button-row">
            <button className="btn sm" type="button" disabled={busy === server.id} onClick={() => void mcpAction(server, 'check')}>{text('检查连接', 'Check connection')}</button>
            <button type="button" className={`toggle ${server.enabled ? 'on' : ''}`} aria-label={english ? `${server.name} ${server.enabled ? 'disable' : 'enable'}` : `${server.name}${server.enabled ? '停用' : '启用'}`} aria-pressed={server.enabled} disabled={!server.available || busy === server.id} onClick={() => void mcpAction(server, 'toggle')}>
              <span />
            </button>
          </div>
        </article>)}</div>}</article>
      <article className="system-card">
        <div className="system-card-title">
          <div>
            <span className="eyebrow">APPROVAL QUEUE</span>
            <h2>{text('待审批', 'Pending approvals')} <small>{approvals.filter(a => a.status === 'pending').length}</small>
            </h2>
          </div>
        </div>
        <p className="muted">{text('审批由服务端按会话权属校验。拒绝为默认安全选项。', 'The server checks approval ownership by session. Denial is the safe default.')}</p>{!approvalsKnown ? <p className="system-empty" role="status">{loading ? text('正在读取待审批事项…', 'Loading approvals…') : text('审批列表不可用；刷新后重试。', 'Approvals are unavailable. Refresh to retry.')}</p> : approvals.filter(a => a.status === 'pending').length === 0 ? <p className="system-empty">{text('当前会话没有待处理审批。', 'There are no pending approvals for this session.')}</p> : <div className="approval-list">{approvals.filter(a => a.status === 'pending').map(a => <article className="approval-card" key={a.id}>
          <div>
            <strong>{a.tool}</strong>
            <span>{a.risk || '风险等级未提供'} · {a.sandbox || '沙盒未提供'}</span>
            <code>{a.args}</code>
          </div>
          <div className="button-row">
            <button className="btn sm danger" type="button" disabled={busy === a.id} onClick={() => void decide(a, 'deny')}>{text('拒绝', 'Deny')}</button>
            <button className="btn sm primary" type="button" disabled={busy === a.id} onClick={() => void decide(a, 'allow_once')}>{text('仅本次允许', 'Allow once')}</button>
          </div>
        </article>)}</div>}</article>
    </div>
    {runResult && <article className="system-card result-card"><div className="system-card-title"><h2>{text('最近执行结果', 'Latest execution result')}</h2><button type="button" className="btn sm" onClick={() => setRunResult('')}>{text('关闭', 'Close')}</button></div><pre>{runResult}</pre></article>}
    {detail && <div className="system-dialog-backdrop" role="presentation">
      <section className="system-dialog" role="dialog" aria-modal="true" aria-labelledby="detail-title">
        <span className="eyebrow">CAPABILITY DETAIL</span>
        <h2 id="detail-title">{detail.name}</h2>
        <p>{detail.description}</p>
        <dl className="info-list">
          <div>
            <dt>{text('来源与范围', 'Source and scope')}</dt>
            <dd>{detail.source || text('来源未提供', 'Source unavailable')} · {detail.scope || text('范围未提供', 'Scope unavailable')} · {detail.version || text('无版本信息', 'No version info')}</dd>
          </div>
          <div>
            <dt>{text('风险等级', 'Risk level')}</dt>
            <dd>{detail.risk || text('未提供', 'Not provided')}</dd>
          </div>
        </dl>{detail.schema && <>
          <h3>{text('参数结构', 'Argument schema')}</h3>
          <pre>{JSON.stringify(detail.schema, null, 2)}</pre>
        </>}{detail.content && <>
          <h3>Skill content</h3>
          <pre>{detail.content}</pre>
        </>}{!detail.schema && !detail.content && <p className="system-empty">{text('服务端没有为此能力提供额外详情。', 'The server did not provide additional details for this capability.')}</p>}<div className="button-row">
          <button className="btn" type="button" onClick={() => setDetail(null)}>{text('关闭', 'Close')}</button>
        </div>
      </section>
    </div>}
    {runTarget && <div className="system-dialog-backdrop" role="presentation">
      <section className="system-dialog" role="dialog" aria-modal="true" aria-labelledby="run-title">
        <span className="eyebrow">CAPABILITY RUN</span>
        <h2 id="run-title">{text('运行', 'Run')} {runTarget.name}</h2>
        <p>{runTarget.description}</p>
        <label>{text('参数（JSON 对象）', 'Arguments (JSON object)')}<textarea rows={6} value={args} onChange={e => setArgs(e.target.value)} spellCheck={false} />
        </label>
        <div className="button-row">
          <button className="btn" type="button" onClick={() => setRunTarget(null)}>{text('取消', 'Cancel')}</button>
          <button className="btn primary" type="button" disabled={busy === runTarget.id} onClick={() => void run()}>{text('提交执行', 'Run capability')}</button>
        </div>
      </section>
    </div>}
  </div></div></section>;
}
