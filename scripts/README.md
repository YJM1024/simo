# scripts/ · SDD 自动检查

> 本目录提供仓库级检查。分层覆盖率执行器将运行结果保存在 `build/`。
> 脚本零第三方依赖，使用仓库内置 Node（建议 `node scripts/check-sdd.mjs`）。

## 五域单元、集成覆盖率

先按项目方式安装前端锁定依赖、构建前端并同步到 Go 的 `internal/webui/dist`。在根目录运行以下命令。Go 默认从 PATH 查找，也可用环境变量 `GO` 指定可执行文件。涉及本地 Chrome 或 Office 的集成场景使用相应用例的可执行文件与依赖。

```sh
node scripts/five-domain-coverage.mjs
```

每层启动独立的 Go 和 Vitest 进程。Go 通过 `TestUnit…`、`TestIntegration…` 命名选择用例，用 `-count=1 -coverpkg=./cmd/simo,./internal/...` 统计当前平台可编译的生产语句。前端普通 `*.test.ts(x)` / `*.spec.ts(x)` 属于单元层，`*.integration.test.ts(x)` / `*.integration.spec.ts(x)` 属于集成层。V8 统计 `frontend/src` 生产代码的可执行行，未导入的生产文件也进入分母。共用包和前端共用文件整体统计，平台工具程序、测试夹具与类型声明不进入分母。

每次在 `build/five-domain-coverage/` 创建独立目录。`report.json` 给出四组分子、分母、运行结果、源码指纹和执行命令，子目录保留 Go profile、逐用例事件、前端原生覆盖率和用例报告。四组各须达到 95%，测试实际通过且前后源码指纹相同才返回成功。Go 语句和 TS 行数独立报告。产品 AC、端到端场景与 Windows 真机验收按产品验收表单独统计。

## check-sdd.mjs

最低 SDD 门禁：把“无 spec 不开工 / 有验收标准且可映射”变成可重复的自动检查。

```bash
# 在仓库根执行
node scripts/check-sdd.mjs

# 指定仓库根（默认取脚本上一级）
node scripts/check-sdd.mjs --root .

# 机器可读
node scripts/check-sdd.mjs --json
```

### 检查项

1. **每个 `specs/*/spec.md`**
   - 必须有非空「状态：」行；
   - 必须有「目标」章节；
   - 必须有「需求」章节，且含至少一个 `R` 编号（如 `R1`）；
   - 必须有「验收」章节，且含至少一个 `A` 编号（如 `A1`）；
   - 必须有「非目标」章节。
2. **A 编号可追溯**
   - 每个 A 编号必须出现在同目录 `test-plan.md` 或 `evidence.md` 中（按 `\bA<数字>\b` 精确匹配，避免 `A1` 误匹配 `A10`）。
3. **COMP-* 额外要求**
   - 必须有「验收」章节；
   - 必须有「影响范围」或「影响页面」章节。
4. **组件清单**
   - `frontend/src/components/manifest.json` 必须存在且 `components[]` 非空；
   - 每个组件必须有非空 `name`、`variants[]`、`states[]`/`state[]`；
   - 空 `states` 只告警（组件可能需要显式声明无状态变体）；重复 name / 缺字段算失败。

### 输出与退出码

- 默认输出：统计 + `[FAIL] 文件 — 原因` + `[WARN]` + `SUMMARY`；
- `--json` 输出 `{ok, root, stats, failures, warnings}`；
- **exit 0**：全部通过；**exit 1**：存在失败项；**exit 2**：无法读取 `specs/` 等前置错误。

### 当前基线（2026-11-12，首次运行，预期失败）

脚本首次运行用于暴露缺口；当前 **specs 11 个（COMP 3）/ A 编号 77 / 已映射 0 / manifest 32 组件**，共 **24 项失败、12 项告警**，退出码 1。主要缺口：

- COMP-* 三个 spec 均缺「目标」「需求」章节，且没有 `test-plan.md`/`evidence.md` → A 编号不可映射；
- FE-001 的 `test-plan.md`/`evidence.md` 未逐条引用 A 编号（A1–A12 无法映射）；
- FE-002 无 `test-plan.md`/`evidence.md`；
- FE-003/004/005/006 缺「非目标」；
- FE-004/005/006 的「验收」章节是 bullet 描述（无 A 编号）；
- FE-006 缺「目标」；
- FE-007 的「数据/接口需求」没有 R 编号，且无 test-plan/evidence；
- FE-008 缺「需求」章节（当前为接口契约/指标映射），且无 test-plan/evidence；
- manifest 中 Icon/Badge/Card/Empty/Skeleton/Section/SectionHeader/List/TaskItem/StatusDot/EmptyState/DeliverableItem 的 `states` 为空（告警，不阻塞）。

> 这些是**预期的文档缺口**，后续由各 spec owner 补齐；本脚本验收标准是“补齐后 exit 0”。

### 维护约定

- 新增 spec 时：先补「状态/目标/需求/验收/非目标」，再在 `test-plan.md` 或 `evidence.md` 为每个 A 编号写映射；
- 新增组件时：必须登记 `manifest.json` 的 `name/variants/states`；
- 脚本只读；不要把它改成自动修文档/写文件的工具。

## check-trace.mjs

产品需求追溯结构门禁：只检查 **PRD → TRACEABILITY → TEST 锚点 / 产品 spec / change 包** 的链接与结构完整性，不判断 PRD 是否 `covered`，也不把 `missing` 证据算通过。

```bash
# 在仓库根执行
node scripts/check-trace.mjs

# 在 frontend 中通过 pnpm 执行（CI 使用）
pnpm check:trace

# 指定仓库根 / 机器可读
node scripts/check-trace.mjs --root .
node scripts/check-trace.mjs --json
```

### 检查项

1. `docs/product/TREE.md` 的 PRD 行数与 `TREE.md`、`TRACEABILITY.md` 的「合计」一致（当前 **71**）；
2. TREE 的每个 PRD 都出现在 `TRACEABILITY.md`，且 TRACEABILITY 不出现 TREE 中不存在的 PRD；
3. TREE 与 TRACEABILITY 中每个 PRD 的 TEST 链接：
   - 指向 `specs/test/<域>/test-plan.md`；
   - 文件存在；
   - `#tc-...` 锚点在该文件中存在（显式 `id="..."`）。
4. TREE 的每个 PRD 在其产品 spec（`specs/product/<域>/spec.md`）中有声明；产品 spec 不应出现 TREE 外 PRD；
5. `specs/changes/**/spec.md` 必须含 `Implements: PRD-...`（同行、多行或 Markdown 列表均可），引用的 PRD 必须存在；
6. `specs/test/e2e/README.md` 必须存在。

### 输出与退出码

- 默认输出：PRD 总数 / 缺失 / 坏锚点 / 缺失 TEST 计划 / change 包数 / 失败明细 / `RESULT: PASS|FAIL`；
- `--json` 输出 `{ok, root, stats, failures, warnings}`；
- **exit 0**：结构通过；**exit 1**：存在失败项。注意：通过只代表“追溯结构完整”，不代表需求已覆盖或测试已执行。

### CI

`.github/workflows/ci.yml` 的 `quality` job 在 Ubuntu + Node 22 + pnpm 上执行 `pnpm check:trace`。E2E 不在该 job 运行（需要 Windows/Chrome/CDP），不能把未执行的 E2E 写成通过。
