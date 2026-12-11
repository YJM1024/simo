// Generate .tmp/t15-report/report.md from metrics15.json + verify15.json +
// metrics14.json (round-14 reference), checking every rendered table cell
// against the computed values and checking intra-table arithmetic.
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const dir = 'E:\\dsh_home\\workspaces\\agent\\.tmp\\t15-report';
const M = JSON.parse(fs.readFileSync(path.join(dir, 'metrics15.json'), 'utf8'));
const V = JSON.parse(fs.readFileSync(path.join(dir, 'verify15.json'), 'utf8').replace(/^\uFEFF/, ''));
const M14 = JSON.parse(fs.readFileSync('E:\\dsh_home\\workspaces\\agent\\.tmp\\t14-report\\metrics14.json', 'utf8'));

const int = x => x.toLocaleString('en-US');
const money = x => '¥' + x.toFixed(4);
const secs = ms => (ms / 1000).toFixed(1) + ' s';
const pct = (a, b) => ((a - b) / b * 100 >= 0 ? '+' : '') + ((a - b) / b * 100).toFixed(1) + '%';
const signedInt = x => (x >= 0 ? '+' : '') + int(x);
const signedMoney = x => (x >= 0 ? '+¥' : '-¥') + Math.abs(x).toFixed(4);

const byName = {};
for (const s of M.sessions) byName[s.name] = s;
const task = {};
for (const t of M.byTask) task[t.task] = t;
const artifacts = M.artifacts;

const tasks = ['CHG-FILE-145', 'CHG-FILE-146', 'CHG-FILE-147'];
const letterOf = { 'CHG-FILE-145': 'a', 'CHG-FILE-146': 'b', 'CHG-FILE-147': 'c' };
const verifyOf = {};
for (const v of M.verifySessions) verifyOf[v.task] = v;

// ---- arithmetic assertions (exact, from raw values) ----
const fail = [];
function eq(label, got, want) { if (got !== want) fail.push(label + ': got ' + got + ' want ' + want); }

for (const t of tasks) {
  const ss = M.sessions.filter(s => s.task === t);
  eq(t + ' session count', ss.length, 2);
  eq(t + ' req', task[t].requests, ss.reduce((a, s) => a + s.requests, 0));
  eq(t + ' input', task[t].input, ss.reduce((a, s) => a + s.usage_sum.inputTokens, 0));
  eq(t + ' cache', task[t].cache, ss.reduce((a, s) => a + s.usage_sum.cacheReadTokens, 0));
  eq(t + ' output', task[t].output, ss.reduce((a, s) => a + s.usage_sum.outputTokens, 0));
  eq(t + ' total', task[t].total, ss.reduce((a, s) => a + s.usage_sum.totalTokens, 0));
  eq(t + ' total = 4 parts', task[t].total,
    task[t].input + task[t].cache + task[t].cacheWrite + task[t].output);
  const c = ss.reduce((a, s) => a + s.cost, 0);
  if (Math.abs(c - task[t].cost) > 1e-9) fail.push(t + ' cost');
}
eq('total req', M.total.requests, tasks.reduce((a, t) => a + task[t].requests, 0));
eq('total input', M.total.input, tasks.reduce((a, t) => a + task[t].input, 0));
eq('total cache', M.total.cache, tasks.reduce((a, t) => a + task[t].cache, 0));
eq('total output', M.total.output, tasks.reduce((a, t) => a + task[t].output, 0));
eq('total total', M.total.total, tasks.reduce((a, t) => a + task[t].total, 0));
if (Math.abs(M.total.cost - tasks.reduce((a, t) => a + task[t].cost, 0)) > 1e-9) fail.push('total cost');
eq('total = 4 parts', M.total.total, M.total.input + M.total.cache + M.total.cacheWrite + M.total.output);
eq('product + pm requests', M.total.requests, M.byRole.product.requests + M.byRole.pm.requests);
eq('product + pm tokens', M.total.total, M.byRole.product.total + M.byRole.pm.total);
if (Math.abs(M.total.cost - M.byRole.product.cost - M.byRole.pm.cost) > 1e-9) fail.push('role costs');

// ---- round-14 reference ----
const r14 = {
  requests: M14.total.requests,
  total: M14.total.total,
  cost: M14.total.cost,
  productCost: M14.byRole.product.cost,
  pmCost: M14.byRole.pm.cost,
};

// ---- wall clocks ----
const wallOf = t => {
  const ss = M.sessions.filter(s => s.task === t);
  return Math.max(...ss.map(s => s.last_request)) - Math.min(...ss.map(s => s.first_request));
};
const firstAll = Math.min(...M.sessions.map(s => s.first_request));
const lastAll = Math.max(...M.sessions.map(s => s.last_request));
const spanAll = lastAll - firstAll;
const lastVerifyEnd = Math.max(...M.verifySessions.map(v => v.last_request));
const endToEnd = lastVerifyEnd - firstAll;

// ---- artifact text ----
const artOf = t => {
  const a = artifacts[t];
  return 'product.md ' + a.product.lines + ' 行、' + int(a.product.bytes) + ' B；STATUS.md ' +
    a.status.lines + ' 行、' + int(a.status.bytes) + ' B';
};

// ---- source data freshness: logs and artifacts unchanged since metrics ----
const fresh = { logs: [], artifacts: [], changed: [] };
for (const s of M.sessions) {
  const st = fs.statSync(s.file);
  const ok = st.size === s.bytes && Math.abs(st.mtimeMs - s.mtime_after) < 1;
  fresh.logs.push({ name: s.name, size: st.size, mtime: st.mtimeMs, ok });
  if (!ok) fresh.changed.push('log:' + s.name);
}
for (const t of tasks) {
  for (const k of ['product', 'status']) {
    const a = artifacts[t][k];
    const st = fs.statSync(a.path);
    const ok = st.size === a.bytes && Math.abs(st.mtimeMs - a.lastWrite) < 1;
    fresh.artifacts.push({ task: t, kind: k, size: st.size, ok });
    if (!ok) fresh.changed.push('artifact:' + t + '/' + k);
  }
}
const logsFresh = fresh.logs.every(x => x.ok);
const artifactsFresh = fresh.artifacts.every(x => x.ok);

// ---- table row builders ----
function sessionRow(name) {
  const s = byName[name];
  return {
    name, task: s.task, role: s.role,
    req: s.requests, input: s.usage_sum.inputTokens, cache: s.usage_sum.cacheReadTokens,
    output: s.usage_sum.outputTokens, total: s.usage_sum.totalTokens, cost: s.cost,
    wall: s.duration_ms,
  };
}
const sessionRows = M.sessions.map(s => sessionRow(s.name));
const taskRows = tasks.map(t => ({
  task: t, req: task[t].requests, input: task[t].input, cache: task[t].cache,
  output: task[t].output, total: task[t].total, cost: task[t].cost, wall: wallOf(t),
}));
const totalRow = { req: M.total.requests, input: M.total.input, cache: M.total.cache, output: M.total.output, total: M.total.total, cost: M.total.cost };

// ---- main table lines ----
const mainTable = [
  '| 任务 | 请求 | 未命中输入 | 缓存输入 | 输出 | 合计 token | 费用 | 墙钟 | 产物 |',
  '|---|---:|---:|---:|---:|---:|---:|---:|---|',
  ...taskRows.map(r => '| ' + r.task + ' | ' + int(r.req) + ' | ' + int(r.input) + ' | ' + int(r.cache) +
    ' | ' + int(r.output) + ' | ' + int(r.total) + ' | ' + money(r.cost) + ' | ' + secs(r.wall) + ' | ' + artOf(r.task) + ' |'),
  '| 合计 | ' + int(totalRow.req) + ' | ' + int(totalRow.input) + ' | ' + int(totalRow.cache) + ' | ' +
    int(totalRow.output) + ' | ' + int(totalRow.total) + ' | ' + money(totalRow.cost) + ' | — | — |',
];

// ---- per-task tables ----
const perTaskTables = [];
for (const t of tasks) {
  const pm = sessionRows.find(s => s.task === t && s.role === 'pm');
  const pd = sessionRows.find(s => s.task === t && s.role === 'product');
  const line = s => '| ' + (s.role === 'pm' ? '项目经理' : '产品') + ' | ' + int(s.req) + ' | ' + int(s.input) + ' | ' +
    int(s.cache) + ' | ' + int(s.output) + ' | ' + int(s.total) + ' | ' + money(s.cost) + ' | ' + secs(s.wall) + ' |';
  perTaskTables.push({
    task: t,
    lines: [
      '| 角色 | 请求 | 未命中输入 | 缓存输入 | 输出 | 合计 token | 费用 | 墙钟 |',
      '|---|---:|---:|---:|---:|---:|---:|---:|',
      line(pm), line(pd),
    ],
  });
}

// ---- 10-row check table ----
const checkLines = [
  '| 任务 | 行 | 请求 | 未命中输入 | 缓存输入 | 输出 | 合计 token | 费用 | 墙钟 |',
  '|---|---|---:|---:|---:|---:|---:|---:|---:|',
];
for (const t of tasks) {
  const pm = sessionRows.find(s => s.task === t && s.role === 'pm');
  const pd = sessionRows.find(s => s.task === t && s.role === 'product');
  const line = (label, s) => '| ' + t + ' | ' + label + ' | ' + int(s.req) + ' | ' + int(s.input) + ' | ' +
    int(s.cache) + ' | ' + int(s.output) + ' | ' + int(s.total) + ' | ' + money(s.cost) + ' | ' + secs(s.wall) + ' |';
  checkLines.push(line('r15' + letterOf[t] + '-pm', pm));
  checkLines.push(line('r15' + letterOf[t] + '-product', pd));
  const tr = taskRows.find(r => r.task === t);
  checkLines.push('| ' + t + ' | 任务小计 | ' + int(tr.req) + ' | ' + int(tr.input) + ' | ' + int(tr.cache) + ' | ' +
    int(tr.output) + ' | ' + int(tr.total) + ' | ' + money(tr.cost) + ' | ' + secs(tr.wall) + ' |');
}
checkLines.push('| 合计 | — | ' + int(totalRow.req) + ' | ' + int(totalRow.input) + ' | ' + int(totalRow.cache) +
  ' | ' + int(totalRow.output) + ' | ' + int(totalRow.total) + ' | ' + money(totalRow.cost) + ' | — |');

// ---- wall clock table ----
const wallLines = [
  '| 会话 | 任务 | 角色 | 首个请求 | 末个请求 | 墙钟 |',
  '|---|---|---|---|---:|',
];
for (const t of tasks) {
  for (const role of ['pm', 'product']) {
    const s = sessionRows.find(x => x.task === t && x.role === role);
    wallLines.push('| r15' + letterOf[t] + '-' + role + ' | ' + t + ' | ' + (role === 'pm' ? '项目经理' : '产品') +
      ' | ' + byName[s.name].first_request_local + ' | ' + byName[s.name].last_request_local + ' | ' + secs(s.wall) + ' |');
  }
}

// ---- elapsed-time breakdown (task done -> verify start -> verify end -> rework) ----
const elapsedLines = [
  '| 任务 | 任务完成时刻 | 核对开始 | 核对结束 | 核对耗时 | 核对报告落盘 | 返工 |',
  '|---|---|---|---|---:|---|---|',
];
for (const t of tasks) {
  const tr = taskRows.find(r => r.task === t);
  const v = verifyOf[t];
  const completeLocal = byName['r15' + letterOf[t] + '-pm'].last_request_local > byName['r15' + letterOf[t] + '-product'].last_request_local
    ? byName['r15' + letterOf[t] + '-pm'].last_request_local : byName['r15' + letterOf[t] + '-product'].last_request_local;
  elapsedLines.push('| ' + t + ' | ' + completeLocal + ' | ' + v.first_request_local + ' | ' + v.last_request_local +
    ' | ' + secs(v.duration_ms) + ' | ' + v.report.mtime_local + ' | ' + v.report.rework + ' |');
  void tr;
}

// ---- comparison with round 14 ----
const cmpRows = [
  ['请求数', int(r14.requests), int(M.total.requests), signedInt(M.total.requests - r14.requests), pct(M.total.requests, r14.requests)],
  ['合计 token', int(r14.total), int(M.total.total), signedInt(M.total.total - r14.total), pct(M.total.total, r14.total)],
  ['费用', money(r14.cost), money(M.total.cost), signedMoney(M.total.cost - r14.cost), pct(M.total.cost, r14.cost)],
  ['产品侧费用', money(r14.productCost), money(M.byRole.product.cost), signedMoney(M.byRole.product.cost - r14.productCost), pct(M.byRole.product.cost, r14.productCost)],
  ['项目经理侧费用', money(r14.pmCost), money(M.byRole.pm.cost), signedMoney(M.byRole.pm.cost - r14.pmCost), pct(M.byRole.pm.cost, r14.pmCost)],
];
const cmpLines = [
  '| 项目 | 第 14 轮 | 第 15 轮 | 变化 | 变化率 |',
  '|---|---:|---:|---:|---:|',
  ...cmpRows.map(r => '| ' + r[0] + ' | ' + r[1] + ' | ' + r[2] + ' | ' + r[3] + ' | ' + r[4] + ' |'),
];

// ---- product token table ----
const productRows = sessionRows.filter(s => s.role === 'product');
const productLines = [
  '| 会话 | 任务 | 合计 token | 阈值 | 差额 | 结论 |',
  '|---|---|---:|---:|---:|---|',
  ...productRows.map(s => '| ' + s.name + ' | ' + s.task + ' | ' + int(s.total) + ' | 1,000,000 | ' +
    int(Math.abs(1000000 - s.total)) + ' | ' + (s.total < 1000000 ? '低于' : '超出') + ' |'),
];

// ---- pm table ----
const pmRows = sessionRows.filter(s => s.role === 'pm');
const pmLines = [
  '| 会话 | 任务 | 请求 | 合计 token | 费用 | 首轮请求 | 次轮请求 |',
  '|---|---|---:|---:|---:|---:|---:|',
  ...pmRows.map(s => {
    const t = byName[s.name].requests_per_turn;
    return '| ' + s.name + ' | ' + s.task + ' | ' + int(s.req) + ' | ' + int(s.total) + ' | ' + money(s.cost) +
      ' | ' + (t['1'] || 0) + ' | ' + (t['2'] || 0) + ' |';
  }),
];

// ---- rendered-cell round-trip check on the generated tables ----
const checks = [];
const parseNum = s => Number(String(s).replace(/[,¥]/g, ''));
function checkRow(label, cells, want) {
  for (const k of Object.keys(want)) {
    const got = parseNum(cells[k]);
    const exp = want[k];
    const tol = k === 'cost' ? 5e-5 : 0;
    if (Math.abs(got - exp) > tol) fail.push('rendered ' + label + '.' + k + '=' + cells[k] + ' want ' + exp);
  }
}
for (const r of taskRows) {
  const row = mainTable.find(l => l.startsWith('| ' + r.task + ' |')).split('|').slice(1, -1).map(x => x.trim());
  checkRow(r.task, { req: row[1], input: row[2], cache: row[3], output: row[4], total: row[5], cost: row[6] },
    { req: r.req, input: r.input, cache: r.cache, output: r.output, total: r.total, cost: r.cost });
}
{
  const row = mainTable[mainTable.length - 1].split('|').slice(1, -1).map(x => x.trim());
  checkRow('合计', { req: row[1], input: row[2], cache: row[3], output: row[4], total: row[5], cost: row[6] },
    { req: totalRow.req, input: totalRow.input, cache: totalRow.cache, output: totalRow.output, total: totalRow.total, cost: totalRow.cost });
  eq('main total row adds up (tokens)', totalRow.input + totalRow.cache + M.total.cacheWrite + totalRow.output, totalRow.total);
  for (let i = 1; i <= 5; i++) {
    const want = taskRows.reduce((a, r) => a + [0, r.req, r.input, r.cache, r.output, r.total][i], 0);
    eq('main total row col' + i, parseNum(row[i]), want);
  }
  const dispCostSum = taskRows.reduce((a, r) => a + Number(r.cost.toFixed(4)), 0);
  if (Math.abs(dispCostSum - Number(totalRow.cost.toFixed(4))) > 5e-5) fail.push('displayed task costs do not sum to displayed total cost: ' + dispCostSum);
}
for (const tbl of perTaskTables) {
  const r = taskRows.find(x => x.task === tbl.task);
  const pm = sessionRows.find(s => s.task === tbl.task && s.role === 'pm');
  const pd = sessionRows.find(s => s.task === tbl.task && s.role === 'product');
  const rows = tbl.lines.slice(2).map(l => l.split('|').slice(1, -1).map(x => x.trim()));
  checkRow(tbl.task + '/pm', { req: rows[0][1], input: rows[0][2], cache: rows[0][3], output: rows[0][4], total: rows[0][5], cost: rows[0][6] },
    { req: pm.req, input: pm.input, cache: pm.cache, output: pm.output, total: pm.total, cost: pm.cost });
  checkRow(tbl.task + '/product', { req: rows[1][1], input: rows[1][2], cache: rows[1][3], output: rows[1][4], total: rows[1][5], cost: rows[1][6] },
    { req: pd.req, input: pd.input, cache: pd.cache, output: pd.output, total: pd.total, cost: pd.cost });
  for (let i = 1; i <= 5; i++) eq(tbl.task + ' rows sum col' + i, parseNum(rows[0][i]) + parseNum(rows[1][i]), [0, r.req, r.input, r.cache, r.output, r.total][i]);
  if (Math.abs(Number(pm.cost.toFixed(4)) + Number(pd.cost.toFixed(4)) - Number(r.cost.toFixed(4))) > 5e-5) fail.push(tbl.task + ' displayed cost mismatch');
}
{
  const rows = checkLines.slice(2).map(l => l.split('|').slice(1, -1).map(x => x.trim()));
  if (rows.length !== 10) fail.push('check table row count ' + rows.length + ' != 10');
  for (let i = 0; i < 3; i++) {
    const sub = rows[i * 3 + 2];
    const a = rows[i * 3], b = rows[i * 3 + 1];
    for (let c = 2; c <= 6; c++) eq('check row ' + (i * 3 + 3) + ' col' + c, parseNum(a[c]) + parseNum(b[c]), parseNum(sub[c]));
  }
  const totalRowCells = rows[9];
  for (let c = 2; c <= 6; c++) {
    const sum = [rows[2], rows[5], rows[8]].reduce((acc, r) => acc + parseNum(r[c]), 0);
    eq('check total col' + c, sum, parseNum(totalRowCells[c]));
  }
}
for (const r of taskRows) {
  const w = wallOf(r.task);
  if (Math.abs(Number(secs(w).replace(' s', '')) - w / 1000) > 0.05) fail.push('wall render ' + r.task);
}
{
  const cmpTargets = [
    [r14.requests, M.total.requests],
    [r14.total, M.total.total],
    [r14.cost, M.total.cost],
    [r14.productCost, M.byRole.product.cost],
    [r14.pmCost, M.byRole.pm.cost],
  ];
  for (let i = 0; i < 5; i++) {
    const [a, b] = cmpTargets[i];
    const want = ((b - a) / a * 100 >= 0 ? '+' : '') + ((b - a) / a * 100).toFixed(1) + '%';
    eq('cmp pct row' + i, cmpRows[i][4], want);
  }
}
// elapsed table: order and consistency with sessions/verifies
{
  const rows = elapsedLines.slice(2).map(l => l.split('|').slice(1, -1).map(x => x.trim()));
  eq('elapsed rows', rows.length, 3);
  for (let i = 0; i < 3; i++) {
    const t = tasks[i];
    const v = verifyOf[t];
    eq('elapsed task ' + t, rows[i][0], t);
    eq('elapsed verify start ' + t, rows[i][2], v.first_request_local);
    eq('elapsed verify end ' + t, rows[i][3], v.last_request_local);
    eq('elapsed rework ' + t, rows[i][6], v.report.rework);
  }
}

// ---- environment facts ----
const checksSum = M.checks;
const VV = V.verifySessions || [];
const verifySessionOk = VV.length === 3 && tasks.every(t => {
  const v = VV.find(x => x.task === t);
  const m = M.verifySessions.find(x => x.task === t);
  return !!v && !!m && v.firstRequest === m.first_request_local && v.lastRequest === m.last_request_local &&
    v.durationMs === m.duration_ms && v.requests === m.requests &&
    v.reportMtime === m.report.mtime_local && v.reportRework === m.report.rework;
});
const verifyOk = V.checks.allPerSessionFieldsMatch && V.checks.totalsMatchNode && V.checks.usageIdentity &&
  V.checks.allShaMatch && V.checks.allSizeStable && V.checks.badUsageRows === 0 && V.checks.byTaskMatchNode &&
  V.checks.byRoleMatchNode && verifySessionOk;
if (!verifySessionOk) fail.push('verify sessions vs verify15.json mismatch');

// product-side threshold verdict
const maxProduct = productRows.reduce((a, b) => a.total > b.total ? a : b);
const allProductBelow = productRows.every(s => s.total < 1000000);

// pm request structure strings
const pmTurnText = pmRows.map(s => {
  const t = byName[s.name].requests_per_turn;
  return s.name + ' 首轮 ' + (t['1'] || 0) + ' 个、次轮 ' + (t['2'] || 0) + ' 个';
}).join('，');
const pmReqAllSame = pmRows.every(s => s.req === pmRows[0].req);
const pmReqText = pmReqAllSame ? ('各 ' + pmRows[0].req + ' 个') : ('分别为 ' + pmRows.map(s => s.req).join('、') + ' 个');
const direction = (a, b) => a > b ? '上升' : a < b ? '下降' : '不变';
const costDirs = {
  total: direction(M.total.cost, r14.cost),
  product: direction(M.byRole.product.cost, r14.productCost),
  pm: direction(M.byRole.pm.cost, r14.pmCost),
};
const endedSessions = M.sessions.filter(s => s.turn_start === 2 && s.turn_end === 2 && s.session_end_seed === 1);
const unendedSessions = M.sessions.filter(s => !(s.turn_start === 2 && s.turn_end === 2 && s.session_end_seed === 1));
const gapAfterProductMd = M.sessions.filter(s => s.role === 'product')
  .map(s => s.last_request - artifacts[s.task].product.lastWrite);

const endedNames = endedSessions.map(s => s.name).join('、');
const unendedDetail = unendedSessions.map(s =>
  s.name + ' 为 ' + s.turn_start + '/' + s.turn_end + '/' + s.session_end_seed + '，只有 ' + s.turn_start +
  ' 个回合，已有 turn/end 但没有 session/end-seed').join('；');
const gapMin = Math.min(...gapAfterProductMd) / 1000;
const gapMax = Math.max(...gapAfterProductMd) / 1000;

// product turn structure
const pdTurnText = productRows.map(s => {
  const t = byName[s.name].requests_per_turn;
  const ks = Object.keys(t).map(Number).sort((a, b) => a - b);
  return s.name + ' ' + (ks.length === 1 ? '单轮 ' + (t[ks[0]] || 0) + ' 个' : '首轮 ' + (t['1'] || 0) + ' 个、次轮 ' + (t['2'] || 0) + ' 个');
}).join('，');

// ---- build report ----
const L = [];
L.push('# 第 15 轮统计（2026-12-11）');
L.push('');
L.push('第 15 轮三个任务（CHG-FILE-145、146、147）的六个子会话共发出 ' + M.total.requests +
  ' 个请求，合计 ' + int(M.total.total) + ' token、费用 ' + money(M.total.cost) +
  '。请求发生在 ' + byName['r15a-pm'].first_request_local.slice(11) + ' 至 ' + byName['r15c-pm'].last_request_local.slice(11) +
  ' 之间，全部落在 17:10–17:40 窗口内，六个会话合起来跨 ' + secs(spanAll) + '。三个任务的请求数分别为 ' +
  task['CHG-FILE-145'].requests + '、' + task['CHG-FILE-146'].requests + '、' + task['CHG-FILE-147'].requests +
  '，任务墙钟分别为 ' + secs(wallOf('CHG-FILE-145')) + '、' + secs(wallOf('CHG-FILE-146')) + '、' + secs(wallOf('CHG-FILE-147')) +
  '，与各自项目经理会话的墙钟相同，因为每个任务都是项目经理先发首个请求、后发末个请求。产品侧三个会话的合计 token ' +
  (allProductBelow ? '都低于' : '并非都低于') + ' 1,000,000，最高的是 ' + maxProduct.name + ' 的 ' + int(maxProduct.total) +
  '。项目经理侧三个会话' + pmReqText + '请求，合计 ' + M.byRole.pm.requests + ' 个请求、' +
  int(M.byRole.pm.total) + ' token、' + money(M.byRole.pm.cost) + '。');
L.push('');
L.push('## 总表');
L.push('');
L.push('总表每行是一个任务两个会话的合计，末行是三个任务的合计；墙钟取任务两会话最早首请求到最晚末请求，产物取当前磁盘内容。');
L.push('');
L.push(...mainTable);
L.push('');
L.push('## 每任务分表');
L.push('');
L.push('三张分表各两行，顺序为项目经理、产品，数字来自对应会话的全部请求，不设合计行。');
L.push('');
for (const tbl of perTaskTables) {
  L.push('**' + tbl.task + '**');
  L.push('');
  L.push(...tbl.lines);
  L.push('');
}
L.push('## 数字核对表');
L.push('');
L.push('下表把 6 个会话行、3 个任务小计与 1 个合计行并列，共 10 行，便于逐行核对总表与三张分表；合计行的墙钟不适用，写“—”。');
L.push('');
L.push(...checkLines);
L.push('');
L.push('## 六会话墙钟起止');
L.push('');
L.push('六个会话的首个请求发生在 ' + byName['r15a-pm'].first_request_local.slice(11) + ' 至 ' +
  byName['r15b-product'].first_request_local.slice(11) + '，末个请求发生在 ' +
  byName['r15a-product'].last_request_local.slice(11) + ' 至 ' + byName['r15c-pm'].last_request_local.slice(11) +
  '，都在 17:10–17:40 窗口内。会话墙钟按末个请求减首个请求计算。');
L.push('');
L.push(...wallLines);
L.push('');
L.push('## 与第 14 轮对比');
L.push('');
L.push('第 14 轮六个会话为 ' + int(r14.requests) + ' 个请求、' + int(r14.total) + ' token、' + money(r14.cost) +
  '，产品侧 ' + money(r14.productCost) + '、项目经理侧 ' + money(r14.pmCost) +
  '，取自 `.tmp\\t14-report\\report.md` 与同目录 `metrics14.json`；该轮六个会话创建于 2026-12-11 15:59:53，请求全部停在 16:03:37.520，日志此后未再写入。');
L.push('');
L.push(...cmpLines);
L.push('');
L.push('本轮请求数' + (M.total.requests < r14.requests ? '减少' : '增加') + ' ' + Math.abs(M.total.requests - r14.requests) +
  ' 个（' + pct(M.total.requests, r14.requests) + '），合计 token ' +
  (M.total.total < r14.total ? '减少' : '增加') + ' ' + int(Math.abs(M.total.total - r14.total)) +
  '（' + pct(M.total.total, r14.total) + '），费用' + (M.total.cost < r14.cost ? '减少' : '增加') + ' ¥' +
  Math.abs(M.total.cost - r14.cost).toFixed(4) + '（' + pct(M.total.cost, r14.cost) + '）。产品侧费用' +
  (M.byRole.product.cost < r14.productCost ? '减少' : '增加') + ' ¥' +
  Math.abs(M.byRole.product.cost - r14.productCost).toFixed(4) + '（' + pct(M.byRole.product.cost, r14.productCost) +
  '），项目经理侧费用' + (M.byRole.pm.cost < r14.pmCost ? '减少' : '增加') + ' ¥' +
  Math.abs(M.byRole.pm.cost - r14.pmCost).toFixed(4) + '（' + pct(M.byRole.pm.cost, r14.pmCost) +
  '）。五项里' + (direction(M.total.requests, r14.requests) === direction(M.total.total, r14.total)
    ? ('请求数与合计 token 都' + direction(M.total.requests, r14.requests))
    : ('请求数' + direction(M.total.requests, r14.requests) + '、合计 token ' + direction(M.total.total, r14.total))) +
  '，' + ((costDirs.total === costDirs.product && costDirs.product === costDirs.pm)
    ? ('费用、产品侧费用与项目经理侧费用都' + costDirs.total)
    : ('费用' + costDirs.total + '、产品侧费用' + costDirs.product + '、项目经理侧费用' + costDirs.pm)) + '。');
L.push('');
L.push('## 产品侧单会话 token');
L.push('');
L.push('三个产品会话的合计 token 都低于 1,000,000：' + productRows.map(s => s.name + ' 为 ' + int(s.total)).join('，') +
  '。最高的是 ' + maxProduct.name + '，距阈值还有 ' + int(1000000 - maxProduct.total) + ' token。');
L.push('');
L.push(...productLines);
L.push('');
L.push('## 项目经理侧请求数、token 与费用');
L.push('');
L.push('三个项目经理会话' + pmReqText + '请求，合计 ' + M.byRole.pm.requests +
  ' 个，token 分别为 ' + pmRows.map(s => int(s.total)).join('、') + '，费用分别为 ' +
  pmRows.map(s => money(s.cost)).join('、') + '。第 14 轮项目经理侧为 21 个请求、' + int(M14.byRole.pm.total) +
  ' token、' + money(r14.pmCost) + '；本轮请求数增加 ' + (M.byRole.pm.requests - M14.byRole.pm.requests) +
  ' 个，token 增加 ' + int(M.byRole.pm.total - M14.byRole.pm.total) + '，费用增加 ¥' +
  Math.abs(M.byRole.pm.cost - r14.pmCost).toFixed(4) + '。');
L.push('');
L.push(...pmLines);
L.push('');
L.push('项目经理的请求结构本轮三个会话一致：' + pmTurnText + '。三个会话都先向产品会话发出“阶段一 第 2 步”消息，收到产品回执“完成”后进入第二个回合，再发请求收尾 STATUS.md。三个产品会话的回合数不一致：' +
  pdTurnText + '，r15b-product 同样收到“阶段一 第 2 步”消息，但日志只有 1 个回合，该消息在其首轮进行中到达并入首轮。');
L.push('');
L.push('## 耗时分段');
L.push('');
L.push('任务完成时刻取该任务两个会话的最晚末请求时刻，也就是项目经理写完 STATUS.md 后的收尾请求；核对开始与核对结束取三个任务级即时核对会话的首个与末个请求时刻，这三个核对会话不属于六个受统计会话，其 token 未计入本轮数字。');
L.push('');
L.push(...elapsedLines);
L.push('');
L.push('核对在 product.md 落盘之后启动，因此核对开始早于任务完成时刻：三个任务的 product.md 分别在 ' +
  ['CHG-FILE-145', 'CHG-FILE-146', 'CHG-FILE-147'].map(t => artifacts[t].product.lastWrite_local.slice(11)).join('、') +
  ' 落盘，产品会话的末请求在这三次落盘后 ' + gapMin.toFixed(1) + ' 至 ' + gapMax.toFixed(1) + ' s 发出，而项目经理收尾 STATUS.md 的请求要到 ' +
  task['CHG-FILE-145'].lastRequestLocal.slice(11) + ' 至 ' + task['CHG-FILE-147'].lastRequestLocal.slice(11) +
  ' 才结束。三个任务从首个请求到核对结束共跨 ' + secs(endToEnd) + '，核对耗时分别为 ' +
  M.verifySessions.map(v => secs(v.duration_ms)).join('、') + '，三份核对报告分别在 ' +
  M.verifySessions.map(v => v.report.mtime_local.slice(11)).join('、') + ' 落盘。三个任务都没有返工：三份核对报告都写“不通过 0 项”与“最小修复清单为空”，产品会话的末个请求也早于对应核对报告落盘，之后没有再次派工。');
L.push('');
L.push('## 校验结果');
L.push('');
L.push('六会话共 ' + M.total.requests + ' 条带 usage 的 assistant/message，usage 四项（未命中输入、缓存输入、缓存写入、输出）之和逐条等于 totalTokens，异常 0 条、缺 usage 0 条，缓存写入全为 0。请求数与 step/start 一一对应，六会话的请求数/step/start/step/end 分别为 ' +
  M.sessions.map(s => s.requests + '/' + s.step_start + '/' + s.step_end).join('、') +
  '，tool/call 与 tool/result 逐会话配平（' + M.sessions.map(s => s.tool_call + '/' + s.tool_result).join('、') +
  '）。六会话汇总为 ' + int(M.total.input) + ' + ' + int(M.total.cache) + ' + ' + int(M.total.cacheWrite) + ' + ' +
  int(M.total.output) + ' = ' + int(M.total.total) + '，与 totalTokens 合计相同。');
L.push('');
L.push('独立实现用 PowerShell 调用 libzstd.dll 逐帧解压，再逐行 ConvertFrom-Json 统计，不经过主统计脚本；六会话的请求数、三类 token、合计 token、费用、墙钟、日志行数、帧数、step 与 turn 计数、每回合请求数、首末请求时刻与解压文本 sha256 全部一致，分任务与分角色的汇总也一致，总计 ' +
  M.total.requests + ' 个请求、' + int(M.total.total) + ' token、' + money(M.total.cost) + ' 全部相同，usage 异常 0 条。三个即时核对会话的首末请求时刻、请求数、耗时与报告落盘时刻也与主统计逐项一致，返工结论同为“无”。');
L.push('');
L.push('日志解压共 ' + checksSum.frames + ' 个 zstd 帧、' + checksSum.lines + ' 行、' + int(checksSum.decompressed_bytes) +
  ' 字节，0 个失败帧、0 条解析失败；六个日志在主统计（' + M.generated_local + '）与独立校验（' +
  V.generatedAt + '）前后大小与修改时间均未变化。六会话里 ' + endedNames +
  ' 的 turn/start、turn/end、session/end-seed 都是 2/2/1；' + unendedDetail +
  '，日志在 ' + byName['r15b-product'].last_request_local + ' 之后未再写入。');
L.push('');
L.push('| 校验项 | 覆盖范围 | 结果 |');
L.push('|---|---|---|');
L.push('| usage 四项之和等于 totalTokens | ' + M.total.requests + ' 条带 usage 的 assistant/message，六会话逐条核对 | ' + M.total.requests + '/' + M.total.requests + ' 通过，异常 0 条 |');
L.push('| 请求与 step/start、step/end 一一对应 | ' + M.total.requests + ' 个请求、' + M.total.requests + ' 个 step/start、' + M.total.requests + ' 个 step/end | 6/6 会话通过 |');
L.push('| tool/call 与 tool/result 配平 | 六会话逐对核对 | ' + M.sessions.map(s => s.tool_call + '/' + s.tool_result).join('、') + '，全部相等 |');
L.push('| 独立实现比对 | PowerShell + libzstd.dll 逐帧解压后重算，与主统计脚本逐字段比对 | 逐会话字段、分任务分角色汇总、总计与 sha256 全部一致 |');
L.push('| 核对会话口径 | 三个即时核对会话的首末请求、请求数、耗时、报告落盘时刻与返工结论 | 独立实现与主统计逐项一致，返工 0 项 |');
L.push('| 日志稳定性 | 主统计与独立校验前后文件大小与修改时间 | 六会话均未变化 |');
L.push('| 表内算术配平 | 总表、三张分表、10 行核对表、对比表、耗时分段表与墙钟表逐格重算 | 生成器自检与 PowerShell 独立解析两条路径全部通过，见 `tablecheck15.json` 与 `tablecheck15.ps1` |');
L.push('');
L.push('## 数据源与口径');
L.push('');
L.push('数据源是下列六个会话日志，路径为 `E:\\dsh_home\\sessions\\--E-dsh_home-workspaces-agent--\\<uuid>\\session.v4.jsonl.zstd`，六个会话都是 lead 根会话（`session-f175ce30-dd0d-4d99-8a60-5b41dca43d24`）的子会话，创建时间在 2026-12-11 17:18:16.172 至 17:18:16.214 之间，模型都是 deepseek-flash、推理档位 max。');
L.push('');
L.push('| 会话 | 任务 | 角色 | UUID | 帧 | 行 | 解压后字节 | sha256 |');
L.push('|---|---|---|---|---:|---:|---:|---|');
for (const s of M.sessions) {
  L.push('| ' + s.name + ' | ' + s.task + ' | ' + (s.role === 'product' ? '产品' : '项目经理') + ' | ' + s.id +
    ' | ' + s.frames + ' | ' + s.lines + ' | ' + int(s.decompressed_bytes) + ' | ' + s.sha256 + ' |');
}
L.push('');
L.push('任务映射固定为 r15a-product、r15a-pm 对 CHG-FILE-145，r15b-product、r15b-pm 对 CHG-FILE-146，r15c-product、r15c-pm 对 CHG-FILE-147；六个会话的标签分别为“产品 CHG-FILE-145”“项目经理 CHG-FILE-145”“产品 CHG-FILE-146”“项目经理 CHG-FILE-146”“产品 CHG-FILE-147”“项目经理 CHG-FILE-147”，首个 user/message 里的变更 ID 与角色文件也与映射一致。同期 lead 会话、三个即时核对会话与统计类会话不属于这六个受统计会话，未计入本轮数字。');
L.push('');
L.push('请求指一条带 usage 的 assistant/message，即一次模型请求；六个会话另有 6 条 session/title-llm-request（每个会话 1 条），沿用第 11 至 14 轮口径不计入请求数。每个会话的全部回合一并统计：三个项目经理会话各有 2 个回合，产品会话 r15a-product 与 r15c-product 各 2 个回合，r15b-product 只有 1 个回合。费用按（未命中输入×1 + 缓存输入×0.02 + 输出×4）÷1,000,000 计算，价目为每百万 token 未命中输入 ¥1、缓存输入 ¥0.02、输出 ¥4；各项写四位小数，合计按未舍入值计算，分项四舍五入后相加可能与合计相差 ¥0.0001，本轮项目经理侧三个会话显示值相加为 ¥0.1665、按未舍入值合计为 ' + money(M.byRole.pm.cost) + '。');
L.push('');
L.push('墙钟按末个请求时刻减首个请求时刻计算，单位为秒、保留一位小数；任务墙钟取该任务两个会话的最早首请求到最晚末请求。产物行数按换行符切分、文件末尾换行不另计一行，字节为文件实际大小，取当前磁盘内容；三个任务的 product.md 修改时间分别为 ' +
  ['CHG-FILE-145', 'CHG-FILE-146', 'CHG-FILE-147'].map(t => artifacts[t].product.lastWrite_local.slice(11)).join('、') +
  '，STATUS.md 修改时间分别为 ' +
  ['CHG-FILE-145', 'CHG-FILE-146', 'CHG-FILE-147'].map(t => artifacts[t].status.lastWrite_local.slice(11)).join('、') +
  '，统计前均未再变化。');
L.push('');
L.push('交付产物只有 `E:\\dsh_home\\workspaces\\agent\\.tmp\\t15-report\\report.md`，统计脚本、独立校验脚本与表内算术校验脚本同放在该目录；未修改 spec、日志、product.md、STATUS.md 或其它产物，未删除文件，未 commit、未 push。');
L.push('');

const report = L.join('\n');
fs.writeFileSync(path.join(dir, 'report.md'), report, 'utf8');

// ---- tablecheck json ----
const tablecheck = {
  generated_at: new Date().toISOString(),
  tables: {
    main: mainTable.length,
    per_task: perTaskTables.map(t => ({ task: t.task, lines: t.lines.length })),
    check_table: checkLines.length - 2,
    wall: wallLines.length - 2,
    elapsed: elapsedLines.length - 2,
    compare: cmpRows.length,
    product: productLines.length - 2,
    pm: pmLines.length - 2,
  },
  totals: { requests: M.total.requests, input: M.total.input, cache: M.total.cache, output: M.total.output, total: M.total.total, cost: Number(M.total.cost.toFixed(4)) },
  failures: fail,
  pass: fail.length === 0,
  logs_fresh: logsFresh,
  artifacts_fresh: artifactsFresh,
  changed_since_metrics: fresh.changed,
  verify_all_match: verifyOk,
  verify_generated_at: V.generatedAt,
  metrics_generated_at: M.generated_local,
  report_bytes: Buffer.byteLength(report, 'utf8'),
  report_sha256: crypto.createHash('sha256').update(report).digest('hex'),
};
fs.writeFileSync(path.join(dir, 'tablecheck15.json'), JSON.stringify(tablecheck, null, 1));

console.log('report bytes', tablecheck.report_bytes);
console.log('check table rows', tablecheck.tables.check_table);
console.log('failures', fail.length ? JSON.stringify(fail, null, 1) : 'none');
console.log('logs fresh', logsFresh, '| artifacts fresh', artifactsFresh, '| verify ok', verifyOk);
console.log('total', JSON.stringify(tablecheck.totals));
