#!/usr/bin/env node
/**
 * prepare-round.mjs — 把“准备测试轮次”做成一条可重复执行的命令。
 *
 * 做四件事：
 *   1. 从干净臂复制出每个臂，清空 CHG-FILE-001 内容但保留目录，重建 129 字节 INDEX 表头，
 *      并核对每个臂的文件数与字节数（默认 1,258 / 31,799,712）。
 *   2. 按 round.json 的字段替换模板占位符，生成每臂的输入包、公共块、运行说明、起跑清单，
 *      并生成共用的 CARD-TEMPLATE.md。
 *   3. 扫描生成文档与 round.json 里的绝对路径，逐个 fs.existsSync；同时校验卡文件一条目、
 *      状态文件五项字段。
 *   4. 正常模式写 out\PREP-REPORT.json；控制台只打一行结论。
 *
 * 用法：
 *   node scripts/prepare-round.mjs --config scripts/round.config.example.json
 *   node scripts/prepare-round.mjs --source <干净臂> --out <轮次目录> --arms a,b \
 *     --template scripts/round-templates --config scripts/round.config.example.json
 *   node scripts/prepare-round.mjs --config scripts/round.config.p18-check.json --check-only
 *
 * 退出码：
 *   0 成功（check-only 时表示校验通过）
 *   1 参数、配置、模板、占位符或臂计数错误
 *   2 起跑前校验失败（缺路径、卡文件不是一条目、状态文件不是五项）
 *
 * 只读约束：--check-only 不复制、不生成、不写报告，只读 out 做校验。
 */
import {
  existsSync,
  readFileSync,
  readdirSync,
  mkdirSync,
  writeFileSync,
  cpSync,
  statSync,
} from 'node:fs';
import { join, dirname, resolve, relative, sep } from 'node:path';

const EXIT_OK = 0;
const EXIT_PREP = 1;
const EXIT_CHECK = 2;

const DEFAULT_EXPECTED = { files: 1258, bytes: 31799712, indexBytes: 129 };
const DEFAULT_CHG_DIR = 'specs/changes/CHG-FILE-001';
const DEFAULT_INDEX_FILE = 'specs/INDEX.md';
const DEFAULT_INDEX_HEADER =
  '# 变更索引\n\n| 变更号 | 类型 | 标题 | 状态 | 变更包 | 受理日期 | 更新时间 |\n|---|---|---|---|---|---|---|\n';

const DEFAULT_DOCUMENTS = [
  { key: 'packet', template: 'PACKET.md.tpl', name: 'PACKET-{round}-{arm}.md', scope: 'arm' },
  { key: 'commonPm', template: 'PM-COMMON.md.tpl', name: 'PM-COMMON-{round}-{arm}.md', scope: 'arm' },
  { key: 'commonProduct', template: 'PRODUCT-COMMON.md.tpl', name: 'PRODUCT-COMMON-{round}-{arm}.md', scope: 'arm' },
  { key: 'run', template: 'ROUND.md.tpl', name: 'ROUND-{round}-{arm}.md', scope: 'arm' },
  { key: 'start', template: 'START.md.tpl', name: 'START-{round}-{arm}.md', scope: 'arm' },
  { key: 'cardTemplate', template: 'CARD-TEMPLATE.md.tpl', name: 'CARD-TEMPLATE.md', scope: 'round' },
];

class PrepError extends Error {
  constructor(message, exitCode = EXIT_PREP) {
    super(message);
    this.name = 'PrepError';
    this.exitCode = exitCode;
  }
}

function parseArgs(argv) {
  const opts = { checkOnly: false };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--check-only') {
      opts.checkOnly = true;
      continue;
    }
    if (!arg.startsWith('--')) {
      throw new PrepError(`无法识别的参数: ${arg}`);
    }
    const key = arg.slice(2);
    const value = argv[i + 1];
    if (value === undefined || value.startsWith('--')) {
      throw new PrepError(`参数 ${arg} 缺少值`);
    }
    i += 1;
    if (!['source', 'out', 'arms', 'template', 'config'].includes(key)) {
      throw new PrepError(`未知参数: ${arg}`);
    }
    opts[key] = value;
  }
  return opts;
}

function readJson(file) {
  let text;
  try {
    text = readFileSync(file, 'utf8');
  } catch (error) {
    throw new PrepError(`读不到配置文件: ${file}（${error.code ?? error.message}）`);
  }
  try {
    return JSON.parse(text.replace(/^\uFEFF/, ''));
  } catch (error) {
    throw new PrepError(`配置文件不是合法 JSON: ${file}（${error.message}）`);
  }
}

function resolveFrom(baseDir, value) {
  if (typeof value !== 'string' || value.length === 0) {
    return value;
  }
  return /^[A-Za-z]:[\\/]/.test(value) || value.startsWith('\\\\') || value.startsWith('//')
    ? resolve(value)
    : resolve(baseDir, value);
}

function normalizeSlashes(value) {
  return value.split(sep).join('/');
}

function expandBraces(value, vars) {
  if (typeof value !== 'string') {
    return value;
  }
  return value.replace(/\{(round|roundId|arm|armRoot|out|source)\}/g, (match, key) => {
    const replacement = vars[key];
    return replacement === undefined ? match : String(replacement);
  });
}

function expandPath(value, baseDir, vars) {
  return resolveFrom(baseDir, expandBraces(value, vars));
}

function readText(file) {
  return readFileSync(file, 'utf8').replace(/^\uFEFF/, '');
}

function loadConfig(opts) {
  if (!opts.config) {
    throw new PrepError('缺少 --config <round.json>');
  }
  const configPath = resolve(opts.config);
  const baseDir = dirname(configPath);
  const raw = readJson(configPath);

  const roundId = String(raw.roundId ?? '').trim();
  if (!roundId) {
    throw new PrepError('round.json 缺少 roundId');
  }
  const arms = (opts.arms ? String(opts.arms).split(',') : raw.arms ?? [])
    .map((arm) => String(arm).trim())
    .filter(Boolean);
  if (arms.length === 0) {
    throw new PrepError('round.json 缺少 arms，或 --arms 传了空值');
  }
  if (new Set(arms).size !== arms.length) {
    throw new PrepError(`arms 有重复项: ${arms.join(',')}`);
  }

  const source = opts.source ?? raw.source;
  const out = opts.out ?? raw.out;
  if (!out) {
    throw new PrepError('round.json 缺少 out，或未传 --out');
  }
  if (!opts.checkOnly && !source) {
    throw new PrepError('正常准备缺少 --source <干净臂目录>');
  }

  const templateDir = resolveFrom(baseDir, opts.template ?? raw.templateDir ?? '');
  const config = {
    ...raw,
    configPath,
    baseDir,
    roundId,
    arms,
    source: source ? resolveFrom(baseDir, source) : null,
    out: resolveFrom(baseDir, out),
    templateDir: templateDir ? resolve(templateDir) : null,
    expected: { ...DEFAULT_EXPECTED, ...(raw.expected ?? {}) },
    chgDir: raw.chgDir ?? DEFAULT_CHG_DIR,
    indexFile: raw.indexFile ?? DEFAULT_INDEX_FILE,
    indexHeader: raw.indexHeader ?? DEFAULT_INDEX_HEADER,
    documents: raw.documents ?? DEFAULT_DOCUMENTS,
    placeholders: raw.placeholders ?? {},
    armLabels: raw.armLabels ?? {},
    paths: raw.paths ?? {},
    entryFiles: raw.entryFiles ?? [],
    statusFiles: raw.statusFiles ?? [],
    entryMarker: raw.entryMarker ?? '^[-*]\\s*卡号[:：]',
    entryCount: Number(raw.entryCount ?? 1),
    statusFields: raw.statusFields ?? ['卡号', 'owner', '状态', '开工', '结束'],
    statusFieldCount: Number(raw.statusFieldCount ?? 1),
    statusExactFive: raw.statusExactFive !== false,
    scanDocs: raw.scanDocs ?? [],
    scanExclude: raw.scanExclude ?? [],
  };
  return config;
}

function docTargetName(doc, vars) {
  return expandBraces(doc.name, vars);
}

function docKeyToContextKey(key) {
  return `${key.replace(/([a-z0-9])([A-Z])/g, '$1_$2').toUpperCase()}_DOC`;
}

function buildDocumentPlan(config) {
  const plan = [];
  const seen = new Set();
  for (const doc of config.documents) {
    for (const field of ['key', 'template', 'name']) {
      if (!doc[field]) {
        throw new PrepError(`documents 里有条目缺少 ${field}: ${JSON.stringify(doc)}`);
      }
    }
    const scope = doc.scope ?? 'arm';
    if (!['arm', 'round'].includes(scope)) {
      throw new PrepError(`文档 ${doc.key} 的 scope 只能是 arm 或 round: ${scope}`);
    }
    const key = `${scope}:${doc.name}`;
    if (seen.has(key)) {
      throw new PrepError(`文档输出名重复: ${doc.name}（scope=${scope}）`);
    }
    seen.add(key);
    plan.push({ ...doc, scope });
  }
  return plan;
}

function templatePath(config, doc) {
  if (!config.templateDir) {
    throw new PrepError('缺少 --template <模板目录>，无法生成文档');
  }
  return join(config.templateDir, doc.template);
}

function loadTemplates(config, plan) {
  const templates = new Map();
  for (const doc of plan) {
    const file = templatePath(config, doc);
    if (!existsSync(file)) {
      throw new PrepError(`模板缺失: ${file}`);
    }
    let text;
    try {
      text = readText(file);
    } catch (error) {
      throw new PrepError(`读不到模板: ${file}（${error.code ?? error.message}）`);
    }
    templates.set(doc.key, { file, text });
  }
  return templates;
}

function buildContext(config, arm, plan) {
  const armRoot = join(config.out, 'arms', arm);
  const vars = {
    round: config.roundId,
    roundId: config.roundId,
    arm,
    armRoot,
    out: config.out,
    source: config.source ?? '',
  };
  const context = {};
  for (const [key, value] of Object.entries(config.placeholders)) {
    context[key.toUpperCase()] = expandBraces(String(value), vars);
  }

  const docPaths = {};
  for (const doc of plan) {
    const name = docTargetName(doc, vars);
    const target = doc.scope === 'arm' ? join(config.out, name) : join(config.out, name);
    docPaths[doc.key] = target;
    context[docKeyToContextKey(doc.key)] = target;
  }
  Object.assign(context, docPaths);
  context.PACKET = docPaths.packet;
  context.COMMON = docPaths.commonPm;
  context.COMMON_PM = docPaths.commonPm;
  context.COMMON_PRODUCT = docPaths.commonProduct;
  context.RUN = docPaths.run;
  context.ROUND_DOC = docPaths.run;
  context.START = docPaths.start;
  context.CARD_TEMPLATE = docPaths.cardTemplate;

  context.ROUND_ID = config.roundId;
  context.ROUND_TITLE = String(config.title ?? config.roundId);
  context.ROUND = config.roundId;
  context.ARM = arm;
  context.ARM_LABEL = String(config.armLabels[arm] ?? arm.toUpperCase());
  context.ARM_ROOT = armRoot;
  context.OUT = config.out;
  context.SOURCE = config.source ?? '';
  context.EXPECTED_FILES = String(config.expected.files);
  context.EXPECTED_BYTES = String(config.expected.bytes);
  context.INDEX_BYTES = String(config.expected.indexBytes);

  const placeholderDefaults = {
    CARD_PATH: join(armRoot, '.dispatch', `CARD-${config.roundId}-${arm}.md`),
    STATUS_PATH: join(armRoot, '.dispatch', `STATUS-${config.roundId}-${arm}.md`),
    PRODUCT_PATH: join(armRoot, 'specs', 'changes', 'CHG-FILE-001', 'product.md'),
    SPEC_TEMPLATE: join(armRoot, 'docs', 'process', 'templates', 'spec.md'),
  };
  for (const [key, value] of Object.entries(placeholderDefaults)) {
    if (!context[key]) {
      context[key] = value;
    }
  }
  return { context, docPaths };
}

function renderTemplate(text, context, templateFile) {
  const missing = new Set();
  const rendered = text.replace(/\{\{([A-Za-z0-9_]+)\}\}/g, (match, key) => {
    const upper = key.toUpperCase();
    if (Object.prototype.hasOwnProperty.call(context, upper)) {
      return String(context[upper]);
    }
    missing.add(upper);
    return match;
  });
  if (missing.size > 0) {
    throw new PrepError(`模板 ${templateFile} 有未替换占位符: ${[...missing].join(', ')}`);
  }
  if (/\{\{[^}]+\}\}/.test(rendered)) {
    const rest = rendered.match(/\{\{[^}]+\}\}/g) ?? [];
    throw new PrepError(`模板 ${templateFile} 有未替换占位符: ${rest.join(', ')}`);
  }
  return rendered;
}

function renderAll(config, plan, templates) {
  const rendered = new Map();
  for (const arm of config.arms) {
    const { context } = buildContext(config, arm, plan);
    for (const doc of plan) {
      const tpl = templates.get(doc.key);
      const target = context[docKeyToContextKey(doc.key)];
      const key = `${doc.scope}:${target}`;
      if (rendered.has(key)) {
        continue;
      }
      const text = renderTemplate(tpl.text, context, tpl.file);
      rendered.set(key, { target, text, doc, arm });
    }
  }
  return rendered;
}

function walkFiles(root, onFile) {
  const stack = [root];
  while (stack.length > 0) {
    const current = stack.pop();
    let entries;
    try {
      entries = readdirSync(current, { withFileTypes: true });
    } catch (error) {
      throw new PrepError(`读不到目录: ${current}（${error.code ?? error.message}）`);
    }
    for (const entry of entries) {
      const file = join(current, entry.name);
      if (entry.isDirectory()) {
        stack.push(file);
      } else if (entry.isFile()) {
        onFile(file);
      } else if (entry.isSymbolicLink()) {
        try {
          if (statSync(file).isFile()) {
            onFile(file);
          }
        } catch {
          // 断链不计入文件数。
        }
      }
    }
  }
}

function measure(root) {
  let files = 0;
  let bytes = 0;
  walkFiles(root, (file) => {
    files += 1;
    bytes += statSync(file).size;
  });
  return { files, bytes };
}

function isDirEmpty(dir) {
  if (!existsSync(dir)) {
    return false;
  }
  try {
    return readdirSync(dir).length === 0;
  } catch {
    return false;
  }
}

function copyArm(config, arm) {
  const sourceArm = config.source;
  if (!existsSync(sourceArm)) {
    throw new PrepError(`源臂不存在: ${sourceArm}`);
  }
  const destArm = join(config.out, 'arms', arm);
  if (existsSync(destArm)) {
    throw new PrepError(`目标臂已存在，拒绝覆盖: ${destArm}`);
  }
  const chgRel = normalizeSlashes(config.chgDir);
  cpSync(sourceArm, destArm, {
    recursive: true,
    force: false,
    errorOnExist: true,
    filter: (src) => {
      const rel = normalizeSlashes(relative(sourceArm, src));
      if (rel === '' || rel === '.') {
        return true;
      }
      return !(rel === chgRel || rel.startsWith(`${chgRel}/`));
    },
  });
  mkdirSync(join(destArm, config.chgDir), { recursive: true });
  const indexTarget = join(destArm, config.indexFile);
  mkdirSync(dirname(indexTarget), { recursive: true });
  writeFileSync(indexTarget, config.indexHeader, 'utf8');
  return destArm;
}

function assertArm(config, arm, destArm) {
  const counts = measure(destArm);
  const indexTarget = join(destArm, config.indexFile);
  const indexExists = existsSync(indexTarget);
  const indexBytes = indexExists ? statSync(indexTarget).size : 0;
  let indexContentOk = false;
  if (indexExists) {
    try {
      indexContentOk = readText(indexTarget) === config.indexHeader;
    } catch {
      indexContentOk = false;
    }
  }
  const chgDir = join(destArm, config.chgDir);
  const result = {
    arm,
    root: destArm,
    files: counts.files,
    bytes: counts.bytes,
    expectedFiles: config.expected.files,
    expectedBytes: config.expected.bytes,
    indexBytes,
    expectedIndexBytes: config.expected.indexBytes,
    indexContentOk,
    chgEmpty: isDirEmpty(chgDir),
    ok: true,
    problems: [],
  };
  if (counts.files !== config.expected.files) {
    result.problems.push(`文件数 ${counts.files} != ${config.expected.files}`);
  }
  if (counts.bytes !== config.expected.bytes) {
    result.problems.push(`字节数 ${counts.bytes} != ${config.expected.bytes}`);
  }
  if (indexBytes !== config.expected.indexBytes) {
    result.problems.push(`INDEX ${indexBytes} 字节 != ${config.expected.indexBytes}`);
  }
  if (!indexContentOk) {
    result.problems.push('INDEX 内容与表头不一致');
  }
  if (!result.chgEmpty) {
    result.problems.push(`${config.chgDir} 不是空目录`);
  }
  result.ok = result.problems.length === 0;
  return result;
}

function extractAbsolutePaths(text) {
  const re = /[A-Za-z]:[\\/][^\s`"'<>|*?\r\n]*/g;
  const found = [];
  for (const match of text.matchAll(re)) {
    let value = match[0].replace(/[.,;:!?)\]}>。，；：！？）】》]+$/u, '');
    if (!value || value.includes('...')) {
      continue;
    }
    found.push(value);
  }
  return found;
}

function pathKey(value) {
  return resolve(value).toLowerCase();
}

function isDeferred(value, deferred) {
  const target = pathKey(value);
  return deferred.some((entry) => {
    const base = pathKey(entry);
    return target === base || target.startsWith(`${base}${sep}`) || target.startsWith(`${base}/`);
  });
}

function expandPerArm(value, config, arm) {
  const armRoot = join(config.out, 'arms', arm);
  return expandPath(value, config.baseDir, {
    round: config.roundId,
    roundId: config.roundId,
    arm,
    armRoot,
    out: config.out,
    source: config.source ?? '',
  });
}

function checkRequiredPaths(config) {
  const required = [...(config.paths.materials ?? []), ...(config.paths.inputs ?? [])];
  const missing = [];
  const checked = [];
  for (const arm of config.arms) {
    for (const raw of required) {
      const target = expandPerArm(raw, config, arm);
      const exists = existsSync(target);
      checked.push({ arm, path: target, exists });
      if (!exists) {
        missing.push({ arm, path: target, source: 'config.paths.materials' });
      }
    }
  }
  return { checked, missing };
}

function collectScanDocs(config, generatedDocs) {
  if (config.scanDocs.length > 0) {
    return config.scanDocs.map((raw) =>
      expandPath(raw, config.out, {
        round: config.roundId,
        roundId: config.roundId,
        arm: config.arms[0],
        armRoot: join(config.out, 'arms', config.arms[0]),
        out: config.out,
        source: config.source ?? '',
      }),
    );
  }
  return generatedDocs;
}

function scanDocsForMissing(config, scanDocs) {
  const missing = [];
  const references = new Map();
  const checked = [];
  const deferred = (config.paths.deferred ?? []).flatMap((raw) =>
    config.arms.map((arm) => expandPerArm(raw, config, arm)),
  );
  for (const file of scanDocs) {
    if (!existsSync(file)) {
      continue;
    }
    if (config.scanExclude.some((name) => file.endsWith(name))) {
      continue;
    }
    const text = readText(file);
    for (const value of extractAbsolutePaths(text)) {
      const key = pathKey(value);
      if (deferred.some((entry) => isDeferred(value, [entry]))) {
        continue;
      }
      if (!references.has(key)) {
        references.set(key, { path: value, referencedBy: [] });
      }
      references.get(key).referencedBy.push(file);
    }
  }
  for (const [key, item] of references) {
    checked.push({ path: item.path, referencedBy: [...new Set(item.referencedBy)] });
    if (!existsSync(item.path)) {
      missing.push({ path: item.path, referencedBy: [...new Set(item.referencedBy)] });
    }
  }
  return { checked, missing };
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function checkEntryFiles(config) {
  const results = [];
  for (const arm of config.arms) {
    for (const raw of config.entryFiles) {
      const file = expandPerArm(raw, config, arm);
      if (!existsSync(file)) {
        results.push({ arm, path: file, status: 'skipped', reason: '文件尚未创建（起跑后由 PM 写入）' });
        continue;
      }
      const text = readText(file);
      const re = new RegExp(config.entryMarker, 'gm');
      const matches = text.match(re) ?? [];
      const ok = matches.length === config.entryCount;
      results.push({
        arm,
        path: file,
        status: ok ? 'pass' : 'fail',
        entries: matches.length,
        expected: config.entryCount,
        reason: ok ? '' : `条目数 ${matches.length} != ${config.entryCount}`,
      });
    }
  }
  return results;
}

function checkStatusFiles(config) {
  const results = [];
  for (const arm of config.arms) {
    for (const raw of config.statusFiles) {
      const file = expandPerArm(raw, config, arm);
      if (!existsSync(file)) {
        results.push({ arm, path: file, status: 'skipped', reason: '文件尚未创建（起跑后由 PM 写入）' });
        continue;
      }
      const text = readText(file);
      const fields = [];
      for (const field of config.statusFields) {
        const re = new RegExp(`^\\s*${escapeRegExp(field)}\\s*[:：]`, 'gm');
        const matches = text.match(re) ?? [];
        fields.push({ field, count: matches.length });
      }
      const allPresent = fields.every((item) => item.count === config.statusFieldCount);
      let exactFive = true;
      if (config.statusExactFive) {
        const allFieldLines = [...text.matchAll(/^\s*([^：:\n]+)[：:]/gm)].map((item) => item[1].trim());
        exactFive = allFieldLines.length === config.statusFields.length;
      }
      const ok = allPresent && exactFive;
      results.push({
        arm,
        path: file,
        status: ok ? 'pass' : 'fail',
        fields,
        expectedFieldCount: config.statusFieldCount,
        fieldLineCount: [...text.matchAll(/^\s*([^：:\n]+)[：:]/gm)].length,
        expectedFieldLines: config.statusFields.length,
        reason: ok ? '' : '状态文件字段缺失或重复',
      });
    }
  }
  return results;
}

function collectStrings(value, out = []) {
  if (typeof value === 'string') {
    out.push(value);
  } else if (Array.isArray(value)) {
    for (const item of value) {
      collectStrings(item, out);
    }
  } else if (value && typeof value === 'object') {
    for (const item of Object.values(value)) {
      collectStrings(item, out);
    }
  }
  return out;
}

function scanConfigForMissing(config) {
  const missing = [];
  const checked = [];
  const deferred = (config.paths.deferred ?? []).flatMap((raw) =>
    config.arms.map((arm) => expandPerArm(raw, config, arm)),
  );
  const seen = new Set();
  for (const value of collectStrings(config)) {
    for (const item of extractAbsolutePaths(value)) {
      const key = pathKey(item);
      if (seen.has(key)) {
        continue;
      }
      seen.add(key);
      if (deferred.some((entry) => isDeferred(item, [entry]))) {
        continue;
      }
      checked.push({ path: item, referencedBy: ['round.json'] });
      if (!existsSync(item)) {
        missing.push({ path: item, source: 'round.json' });
      }
    }
  }
  return { checked, missing };
}

function mergeMissing(...lists) {
  const merged = new Map();
  const add = (item) => {
    const key = pathKey(item.path);
    if (!merged.has(key)) {
      merged.set(key, {
        path: item.path,
        arms: new Set(),
        sources: new Set(),
        referencedBy: new Set(),
      });
    }
    const entry = merged.get(key);
    if (item.arm) {
      entry.arms.add(item.arm);
    }
    if (item.source) {
      entry.sources.add(item.source);
    }
    for (const file of item.referencedBy ?? []) {
      entry.referencedBy.add(file);
    }
  };
  for (const list of lists) {
    for (const item of list) {
      add(item);
    }
  }
  return [...merged.values()].map((item) => ({
    path: item.path,
    arms: [...item.arms],
    sources: [...item.sources],
    referencedBy: [...item.referencedBy],
  }));
}

function validationResult(config, required, scan, configScan, entries, statuses) {
  const missing = mergeMissing(required.missing, scan.missing, configScan.missing);
  const entryFailures = entries.filter((item) => item.status === 'fail');
  const statusFailures = statuses.filter((item) => item.status === 'fail');
  return {
    ok: missing.length === 0 && entryFailures.length === 0 && statusFailures.length === 0,
    missingPaths: missing,
    entryFiles: entries,
    statusFiles: statuses,
    checkedPaths: required.checked.length + scan.checked.length + configScan.checked.length,
    scannedDocs: scan.checked.length,
    requiredPaths: required.checked,
    scannedPathDetails: scan.checked,
    configPaths: configScan.checked,
  };
}

function writeReport(config, arms, generatedDocs, validation) {
  const report = {
    roundId: config.roundId,
    generatedAt: new Date().toISOString(),
    mode: config.checkOnly ? 'check-only' : 'prepare',
    source: config.source,
    out: config.out,
    arms,
    generatedDocs: [...generatedDocs],
    missingPaths: validation.missingPaths,
    validation,
    result: validation.ok ? 'pass' : 'fail',
    exitCode: validation.ok ? EXIT_OK : EXIT_CHECK,
  };
  const reportPath = join(config.out, config.reportName ?? 'PREP-REPORT.json');
  writeFileSync(reportPath, `${JSON.stringify(report, null, 2)}\n`, 'utf8');
  return reportPath;
}

function measureOutArms(config) {
  const arms = [];
  for (const arm of config.arms) {
    const root = join(config.out, 'arms', arm);
    const exists = existsSync(root);
    const counts = exists ? measure(root) : { files: 0, bytes: 0 };
    arms.push({
      arm,
      root,
      exists,
      files: counts.files,
      bytes: counts.bytes,
      expectedFiles: config.expected.files,
      expectedBytes: config.expected.bytes,
      ok: exists && counts.files === config.expected.files && counts.bytes === config.expected.bytes,
    });
  }
  return arms;
}

function runCheckOnly(config) {
  if (!existsSync(config.out)) {
    throw new PrepError(`out 不存在，无法 check-only: ${config.out}`);
  }
  const plan = buildDocumentPlan(config);
  // check-only 也做模板预检，确保配置本身可用；但不写任何文件。
  const templates = loadTemplates(config, plan);
  renderAll(config, plan, templates);

  const arms = measureOutArms(config);
  const required = checkRequiredPaths(config);
  const generatedDocs = config.scanDocs.length > 0
    ? collectScanDocs(config, [])
    : readdirSync(config.out)
      .filter((name) => name.toLowerCase().endsWith('.md'))
      .map((name) => join(config.out, name));
  const scan = scanDocsForMissing(config, generatedDocs);
  const configScan = scanConfigForMissing(config);
  const entries = checkEntryFiles(config);
  const statuses = checkStatusFiles(config);
  const validation = validationResult(config, required, scan, configScan, entries, statuses);
  const missingNames = validation.missingPaths.map((item) => item.path);
  const armText = arms.map((item) => `${item.arm}=${item.files}文件/${item.bytes}字节`).join(' ');
  if (!validation.ok) {
    const names = missingNames.length > 0 ? missingNames.join('; ') : '条目或状态校验不通过';
    return {
      exitCode: EXIT_CHECK,
      line: `CHECK-FAIL round=${config.roundId} ${armText} 缺失=${validation.missingPaths.length} 项: ${names}；退出码 2`,
    };
  }
  return {
    exitCode: EXIT_OK,
    line: `CHECK-OK round=${config.roundId} ${armText} 路径=${validation.checkedPaths} 项 条目/状态通过；退出码 0`,
  };
}

function runPrepare(config) {
  if (existsSync(config.out) && readdirSync(config.out).length > 0) {
    throw new PrepError(`输出目录已存在且非空，拒绝覆盖: ${config.out}`);
  }
  if (!config.source || !existsSync(config.source)) {
    throw new PrepError(`源目录不存在: ${config.source}`);
  }
  const plan = buildDocumentPlan(config);
  const templates = loadTemplates(config, plan);
  const rendered = renderAll(config, plan, templates);

  mkdirSync(join(config.out, 'arms'), { recursive: true });
  const armResults = [];
  for (const arm of config.arms) {
    const destArm = copyArm(config, arm);
    const result = assertArm(config, arm, destArm);
    armResults.push(result);
    if (!result.ok) {
      throw new PrepError(
        `臂 ${arm} 计数不一致: ${result.problems.join('; ')}`,
      );
    }
  }

  const generatedDocs = [];
  for (const item of rendered.values()) {
    mkdirSync(dirname(item.target), { recursive: true });
    writeFileSync(item.target, item.text, 'utf8');
    generatedDocs.push(item.target);
  }

  const required = checkRequiredPaths(config);
  const scan = scanDocsForMissing(config, generatedDocs);
  const configScan = scanConfigForMissing(config);
  const entries = checkEntryFiles(config);
  const statuses = checkStatusFiles(config);
  const validation = validationResult(config, required, scan, configScan, entries, statuses);
  const reportPath = writeReport(config, armResults, generatedDocs, validation);
  const counts = armResults.map((item) => `${item.arm}=${item.files}文件/${item.bytes}字节`).join(' ');
  if (!validation.ok) {
    const names = validation.missingPaths.length > 0
      ? validation.missingPaths.map((item) => item.path).join('; ')
      : '条目或状态校验不通过';
    return {
      exitCode: EXIT_CHECK,
      line: `PREP-FAIL round=${config.roundId} ${counts} 缺失=${validation.missingPaths.length} 项: ${names}；报告=${reportPath}；退出码 2`,
    };
  }
  return {
    exitCode: EXIT_OK,
    line: `PREP-OK round=${config.roundId} ${counts} 路径=${validation.checkedPaths} 项 报告=${reportPath}；退出码 0`,
  };
}

function main() {
  let result;
  try {
    const opts = parseArgs(process.argv.slice(2));
    const config = loadConfig(opts);
    config.checkOnly = opts.checkOnly;
    result = opts.checkOnly ? runCheckOnly(config) : runPrepare(config);
  } catch (error) {
    const exitCode = error instanceof PrepError ? error.exitCode : EXIT_PREP;
    const message = error instanceof PrepError ? error.message : `未预期错误: ${error.message}`;
    result = { exitCode, line: `PREP-FAIL ${message}；退出码 ${exitCode}` };
  }
  process.stdout.write(`${result.line}\n`);
  process.exitCode = result.exitCode;
}

main();
