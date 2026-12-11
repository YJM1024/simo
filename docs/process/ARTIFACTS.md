# 交付产物白名单（ARTIFACTS）

- 版本：v1.0.0（2026-11-28）
- 变更摘要：首版，建立文档与脚本白名单、存量分类、新增与退役两级流程。
- 适用：本工作区全部产品视角与技术视角变更
- 依据：`AGENTS.md` 的「规格与流程」「任务拆分与 Agent 派发」两节，`docs/process/TASK-DISPATCH.md`，`docs/process/FLOW-POINTS.md`（规则与模板）
- 维护：规则正文由 `arch-spec` 修改；新增白名单条目须用户书面确认后由 `arch-spec` 落盘并升版本号

本文件把流程中允许产生的文档与脚本固定下来，回答三个问题：哪些产出属于长期资产、每个需求额外允许产出什么、清单外的产出怎么处理。全文九节；第 1 节与第 9 节落实长期资产与单次产出物的界线，第 3 节与第 4 节是白名单，第 5 节至第 8 节是禁止、判定、测试代码边界与新增退役流程。

## 1. 长期资产与单次产出物的界线

本文件把交付产出物分成两类。长期资产包括代码、单元测试、集成测试、端到端用例、长期维护脚本、长期 spec 与框架正文。它们随产品持续存在，下次做需求还会用到，产品上线也需要，按正常流程增改，允许持久保存。单次产出物指每个需求为完成本次工作额外产生的文档与脚本，它们不进入产品交付，不需要长期保留，必须落在本文件的白名单内。

需求改代码属于长期资产，不属于额外产出。限制的对象是每个需求额外创建的文档与临时脚本，不是正常代码。代码、测试与长期 spec 按各自 spec 与 scope 增改，不受第 3 节文档白名单的限制；新增长期脚本仍要按第 8 节登记复用场景并经用户确认。

每个需求额外产出的文档只有第 3.1 节列出的种类，清单外默认禁止创建任何新文档。临时脚本的预期数量是零；确实需要时按第 8 节做例外评估，写清用途、现有脚本为什么不能满足、预计删除还是保留、由谁评估，评估通过才允许创建，用完按隔离目录处理。长期资产也不是随意新增：新增长期脚本或长期文档，同样要登记用途、复用场景、owner 与自检方式，并经用户确认。

这条界线的目的，是让正常交付的代码与测试可以长期积累，同时把每个需求额外产生的文档与脚本压到可审计的最小集合。判断一份产出属于哪一类，看它下次需求是否还会使用、上线后是否还需要；会继续使用的按长期资产走，只服务本次任务的按单次产出物走。

## 2. 适用范围与白名单原则

本文件管两件事：流程中产生的文档，以及流程中产生的可执行脚本。产品、设计、架构、前端、后端、测试、完成确认（项目经理）、规范、版本、工程环境、流程文档十一类工作都按本文件执行。业务代码、单元测试、集成测试、端到端用例、产品配置与框架正文属于长期资产，按第 1 节与各自 spec 管理，不在本文件的白名单限制内。

白名单原则有四条。第一，第 3.1、3.2、3.3 节与第 4.1 节列出的路径是允许存在的文档与脚本。第二，清单外的文档与脚本不得新建；确需新增，先改本文件，写明路径、用途、owner、复用场景与自检方式，经用户确认后才能动手。第三，未确认先创建、先建后补登记的，按流程事故登记。第四，已经创建的清单外文件按第 8 节移入隔离目录，不删除。

路径写法统一使用工作区相对路径。`<CHG-ID>`、`<YYYYMMDD>`、`<REQ-ID>`、`<域代码>` 是占位符，不是可以直接创建的文件名。所有新文件都放在本文件列出的目录内，不另建 `tmp-docs/`、`notes/`、`analysis/` 这类目录。

## 3. 文档清单

### 3.1 每个需求额外产出的文档（固定白名单）

每个需求允许新增的文档只有下表 11 项。清单外默认禁止创建任何新文档；确需新增，先改本节并经用户确认。

| 文件或位置 | 何时产生 | 谁写 | 是否可省 |
|---|---|---|---|
| `specs/changes/<CHG-ID>/product.md` | 产品视角受理并分配变更号后 | `product-spec` | 产品视角不可省；技术视角不建 |
| `specs/changes/<CHG-ID>/design.md` | 产品视角设计阶段，首部登记 `product.md` 的 sha256 | `design-spec` | 产品视角不可省；技术视角不建 |
| `specs/changes/<CHG-ID>/tech.md` | 技术视角受理后 | `arch-spec` | 技术视角不可省；产品视角不建 |
| `specs/changes/<CHG-ID>/frontend.md` | 架构定前端契约时 | `arch-spec` | 涉及前端时不可省，不涉及写 N/A 理由 |
| `specs/changes/<CHG-ID>/backend.md` | 架构定后端契约时 | `arch-spec` | 涉及后端时不可省，不涉及写 N/A 理由 |
| `specs/changes/<CHG-ID>/test.md` | 测试点建立后 | `test-author` | 不可省 |
| `docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md` | 变更收尾阶段 | `project-manager` | 不可省，每次变更一份 |
| `docs/plan/RETRO-<YYYYMMDD>-<REQ-ID>.md` | 收口后 | `product-spec`，项目经理可代写 | 不可省，每次变更一份 |
| `specs/INDEX.md` 的增量行 | 阶段三验收回写后，更新本变更那一行的状态与日期 | `acceptance` 维护 | 不可省，只加行不新建文件 |
| `docs/plan/TECH-DEBT.md` 的增量行 | 已建，收口时登记未解决事项，只加行 | `arch-spec` | 可省，没有技术债时不加行 |
| `specs/changes/<CHG-ID>/flow-points.md` | 受理后建点、改状态、补证据路径时，每次变更一份 | `project-manager` 建行；各点 owner 更新自己名下状态 | 不可省，每个变更包一份 |
| `specs/contract/<域代码>/code-map.md` | 首次变更触及该域且该域尚无 code-map 时，建一份 | `arch-spec` | 每域一份，不可省 |

产品视角写 `product.md`、`design.md`、`frontend.md`、`backend.md`、`test.md` 五份；技术视角写 `tech.md`、涉及侧的前后端 spec 与 `test.md`。两种视角都不写本视角不需要的文件，不用空文件占位。`ACCEPT` 与 `RETRO` 的文件名按上表拼写，不改前缀、不换日期格式、不加第二后缀。

3.1 第 11 项已改为变更包内的 `flow-points.md`，项数增为 12；`docs/process/FLOW-POINTS.md` 只保留规则与模板，不再承载具体变更的点行。

`specs/INDEX.md` 当前尚未创建，首次受理时创建，创建前按「未到产生时点」处理，不算清单外文件；`docs/plan/TECH-DEBT.md` 已建，登记技术债时只加行。其余 3.1 路径在对应变更内按表产生。

### 3.2 每个需求点的落点

需求点不单独建文件。点的正文、状态与用例落在以下共享位置，只为每个点加条目或加行，不为每个点新建文档。

| 位置 | 何时产生 | 谁写 | 是否可省 |
|---|---|---|---|
| `specs/changes/<CHG-ID>/product.md` 第 5 节的需求点条目 | 产品写 `product.md` 时按点逐条写 | `product-spec` | 不可省 |
| `specs/changes/<CHG-ID>/flow-points.md` 的 `REQ-<域>-<序号>` 行 | 受理后建点，每次变更一份 | `project-manager` 建行；`product-spec` 更新状态与证据路径 | 不可省 |
| `specs/changes/<CHG-ID>/test.md` 的点对应用例 | 测试点建立后 | `test-author` | 不可省 |

点的编号以 `specs/changes/<CHG-ID>/flow-points.md` 为准。首次交付行留在首个变更的 flow-points 文件里，备注列写「已转：<后续变更号>」；追加交付在后续变更的 flow-points 文件里另占一行，备注列写「追加交付：<变更号>」，不另建文档。

### 3.3 项目级长期文档（只维护，不按需求新建）

以下文件是项目级长期资产，已经存在或按建域时点创建。需求中只允许维护，不允许以「本项目需要」为名另建同类文件。`specs/INDEX.md` 的增量行已经在 3.1 列出，本节不重复；`docs/process/FLOW-POINTS.md` 已退为规则与模板，列在本节。

| 文件或位置 | 何时产生 | 谁写 | 是否可省 |
|---|---|---|---|
| `docs/product/TREE.md` | 功能树建立时 | `product-spec` | 不可省 |
| `docs/product/TREE-FULL.md` | 需要全量功能点视图时 | `product-spec` | 可省，仅规划用 |
| `docs/product/ID-SPEC.md` | 项目建立时 | `product-spec` | 不可省 |
| `docs/product/TRACEABILITY.md` | 需求追溯建立时 | `product-spec`，`test-author` 补 TEST 链接 | 不可省 |
| `docs/product/SPEC-GAP.md` | 发现规格缺口时 | `product-spec` | 可省，无缺口时不更新 |
| `specs/contract/<域代码>/product.md` | 建域时 | `product-spec` | 建域时不可省，验收完成后回写 |
| `specs/contract/<域代码>/design.md` | 建域时 | `design-spec` | 建域时不可省，验收完成后回写 |
| `specs/contract/<域代码>/test.md` | 建域时 | `test-author` | 建域时不可省，验收完成后回写 |
| `specs/contract/<域代码>/tech.md` | 建域时 | `arch-spec` | 建域时不可省 |
| `specs/contract/<域代码>/frontend.md` | 建域时 | `arch-spec` | 建域时不可省，验收完成后回写 |
| `specs/contract/<域代码>/backend.md` | 建域时 | `arch-spec` | 建域时不可省，验收完成后回写 |
| `specs/contract/<域代码>/code-map.md` | 建域时 | `arch-spec` | 建域时不可省，每域一份，验收完成后回写 |
| `docs/process/TASK-DISPATCH.md` | 固定名册建立时 | `arch-spec` | 不可省 |
| `docs/process/ARTIFACTS.md` | 本文件建立时 | `arch-spec` | 不可省 |
| `docs/process/TEAM-SCHEDULING.md` | 调度条款建立时 | `arch-spec` | 不可省 |
| `docs/process/SPEC-STANDARD.md` | 语言标准建立时 | `arch-spec` | 不可省 |
| `docs/process/roles/<角色>.md` | 角色建立时 | 各角色 owner | 不可省，开工建执行者会话前读 |
| `docs/process/templates/<模板>.md` | 模板建立时 | `product-spec` | 不可省，模板正文与版本说明 |
| `docs/process/FLOW-POINTS.md` | 规则与模板建立时 | `arch-spec` | 不可省，只保留规则、模板与旧数据去向说明 |
| `docs/plan/DECISIONS.md` | 每次裁决后追加 | `project-manager` 登记；Lead 签发 | 不可省 |
| `docs/plan/TECH-DEBT.md` | 已建，登记时只加行 | `arch-spec` | 不可省 |
| `HANDOFF.md` | 跨会话、跨日或需要交接时 | 交接方 owner，项目经理组织 | 可省，同会话内嵌不需要 |

长期 spec 的 `product.md`、`design.md`、`test.md`、`frontend.md`、`backend.md` 五份与 `code-map.md` 都在验收完成后回写：产品写 `product.md`，设计写 `design.md`，测试写 `test.md`，架构写 `frontend.md`、`backend.md` 与 `code-map.md`；验收不回写，回写完成才算收口。

`docs/process/FLOW-POINTS.md` 当前为 v1.6.0、193 行、10 节，模板在第 166–180 行；引用模板时以该区间为准。

`arch-spec` 是 `TASK-DISPATCH.md` v1.2.0 固定池里的架构执行者，流程规则文件修订按该文件第 4 节归它；维护规则不改变它的执行者身份，也不新增执行者。新增项目级文档属于长期资产新增，按第 8 节登记复用场景并经用户确认，不在需求内直接创建。

## 4. 脚本清单

### 4.1 长期脚本清单

下表 40 个脚本是已登记的可长期复用脚本。判定标准见第 6 节，三个条件都满足才可留在清单里。脚本只允许放在 `scripts/`、`scripts/lib/`、`frontend/scripts/`、`moxian-framework/scripts/` 四类目录；其他目录不得新增流程脚本。

**仓库根 `scripts/`（26 个）**

| 路径 | 用途 | 跨需求复用 | 维护者 |
|---|---|---|---|
| `scripts/verify-all.mjs` | 全量验证单一入口：L0 结构门禁、构建、四层测试、变异抽查、汇总 | 是 | `backend-dev` |
| `scripts/check-gates.mjs` | 结构门禁汇总入口，逐项执行子门禁并汇总 | 是 | `backend-dev` |
| `scripts/check-sdd.mjs` | SDD 基础门禁：spec 章节、R/A 编号映射、组件清单 | 是 | `backend-dev` |
| `scripts/check-trace.mjs` | 产品需求追溯门禁：TREE、TRACEABILITY、test 锚点与变更引用 | 是 | `backend-dev` |
| `scripts/check-contract.mjs` | 墨线契约一致性门禁：契约表与前后端 spec | 是 | `backend-dev` |
| `scripts/check-contract-coverage.mjs` | 契约错误码与状态迁移到断言的覆盖检查 | 是 | `backend-dev` |
| `scripts/check-evidence.mjs` | 证据完整性门禁 | 是 | `backend-dev` |
| `scripts/check-fp-coverage.mjs` | 功能点覆盖门禁：AC 到功能点映射 | 是 | `backend-dev` |
| `scripts/check-incremental-coverage.mjs` | 增量覆盖率门禁 | 是 | `backend-dev` |
| `scripts/check-matrix-coverage.mjs` | 任务矩阵覆盖率门禁 | 是 | `backend-dev` |
| `scripts/check-spec-language.mjs` | AC 语言门禁：状态词、编号与判定用词 | 是 | `backend-dev` |
| `scripts/ac-coverage.mjs` | AC 验收标准覆盖统计：test-plan 映射矩阵 | 是 | `backend-dev` |
| `scripts/check-archive.mjs` | 归档完整性、附录 D 修订、回写补丁与复盘自检 | 是 | `backend-dev` |
| `scripts/check-docs.mjs` | 框架文档版本与发布记录一致性 | 是 | `backend-dev` |
| `scripts/check-format.mjs` | 字段位置、节名、列名、编号顺序的格式体检，退出码恒 0 | 是 | `backend-dev` |
| `scripts/check-mapping.mjs` | 变更包、受理、编号登记与映射自检 | 是 | `backend-dev` |
| `scripts/check-points.mjs` | 流程点链、派单、步骤与检查点自检 | 是 | `backend-dev` |
| `scripts/check-rule-fields.mjs` | 规则卡字段与执行手段自检 | 是 | `backend-dev` |
| `scripts/check-visual-baseline.mjs` | 视觉基线四档、阈值与验收截图自检 | 是 | `backend-dev` |
| `scripts/run-ac.mjs` | AC 断言汇总 runner，扫描 `scripts/ac/` 并调度 | 是 | `test-author` |
| `scripts/probe-cdp.mjs` | CDP 端点可达性探测，决定继续还是标 blocked | 是 | `test-author` |
| `scripts/measure-perf.mjs` | 性能层测量与阈值判定 | 是 | `backend-dev` |
| `scripts/measure-net.mjs` | TCP 网络测量：延迟、抖动、丢包、带宽 | 是 | `backend-dev` |
| `scripts/spec-slice.mjs` | 按需求或章节截取 spec，减少整篇读取 | 是 | `backend-dev` |
| `scripts/test-summary.mjs` | 把长测试日志压成可判读摘要 | 是 | `backend-dev` |
| `scripts/serve.ps1` | 启停本地后端测试服务 | 是 | `backend-dev` |

**`scripts/lib/`（3 个）**

| 路径 | 用途 | 跨需求复用 | 维护者 |
|---|---|---|---|
| `scripts/lib/ac-cdp.mjs` | AC 断言公共层：HTTP 取样、CDP 页面操作、证据落盘与退出码 | 是 | `test-author` |
| `scripts/lib/framework-root.mjs` | 解析框架正文位置，按 `SIMO_FRAMEWORK_ROOT` 回退同级目录 | 是 | `backend-dev` |
| `scripts/lib/v2-rule-mode.mjs` | 门禁脚本共用件：参数解析、规则模式、结果输出与自检夹具目录 | 是 | `backend-dev` |

**`frontend/scripts/`（2 个）**

| 路径 | 用途 | 跨需求复用 | 维护者 |
|---|---|---|---|
| `frontend/scripts/capture-visual.mjs` | 启动无头浏览器抓取四档视觉截图 | 是 | `frontend-dev` |
| `frontend/scripts/check-visual-baseline.mjs` | 比较当前截图与视觉基线，输出差异 | 是 | `frontend-dev` |

**`moxian-framework/scripts/`（9 个，框架仓为准）**

| 路径 | 用途 | 跨需求复用 | 维护者 |
|---|---|---|---|
| `moxian-framework/scripts/check-contract.mjs` | 框架版契约一致性门禁 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/check-evidence.mjs` | 框架版证据完整性门禁 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/check-gates.mjs` | 框架版结构门禁汇总 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/check-incremental-coverage.mjs` | 框架版增量覆盖率门禁 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/check-matrix-coverage.mjs` | 框架版任务矩阵覆盖率门禁 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/check-spec-language.mjs` | 框架版 AC 语言门禁 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/check-trace.mjs` | 框架版需求追溯门禁 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/measure-net.mjs` | 框架版 TCP 网络测量 | 是 | 框架仓维护者 |
| `moxian-framework/scripts/measure-perf.mjs` | 框架版性能测量 | 是 | 框架仓维护者 |

框架仓 9 个脚本由框架仓维护者维护，本仓同步责任归 `backend-dev`。本仓与框架仓同名的脚本以框架仓为准，本仓副本只用于本地门禁，改动先改框架仓再同步。`scripts/ac/` 下的 AC 用例、测试支撑库与夹具，以及 `frontend/e2e/scripts/` 下的运行器属于测试代码，按第 7 节管理，不计入上表 40 个。

### 4.2 存量分类

对仓库与框架仓已有脚本按三类处置。本节只出结论，不删除任何文件。扫描范围：`scripts/` 29 个、`scripts/lib/` 3 个、`frontend/scripts/` 2 个、`moxian-framework/scripts/` 9 个，合计 43 个非测试脚本；其中 40 个登记为 4.1 的长期脚本，3 个来源不明列在第三类。另 `scripts/ac/` 89 个 AC 用例、19 个测试支撑库、`frontend/e2e/scripts/` 4 个测试运行器按测试代码管理；`backend/scripts/office_helper.py` 是编译时嵌入的产品代码，按长期资产管理。`.tmp` 下剔除 `_gate-trash` 后有 1114 个脚本类文件，框架仓 `.tmp` 另有 12 个；多数是任务目录下的探针、修补、备份与工作树副本，按下面的目录族分类。

**第一类：可长期复用，已登记进 4.1**

| 范围 | 数量 | 结论 |
|---|---|---|
| 仓库根 `scripts/` 的 26 个、`scripts/lib/` 的 3 个、`frontend/scripts/` 的 2 个、`moxian-framework/scripts/` 的 9 个 | 40 | 已在 4.1 登记，保留 |

**第二类：只服务已结束任务，建议移入隔离目录，不删除**

| 路径或目录族 | 内容 | 结论 |
|---|---|---|
| `scripts/ac/CHG-CONV-007-realrun.mjs` | 只服务 CHG-CONV-007 的真实模型运行与用量核对 | 建议移入 `E:\dsh_home\trash\pending-delete\scripts\ac\CHG-CONV-007-realrun.mjs` |
| `moxian-framework/.tmp/insert-gates-41.mjs`、`sync-scripts-v171.mjs`、`sync-scripts.mjs`、`sync-v171.mjs`、`_fix2.mjs` | v2.1.7 门禁插入与脚本同步的一次性脚本 | 整组移入隔离目录 |
| `moxian-framework/.tmp/repo-sync-v17/` 下的 `compare.mjs`、`dump-diff.mjs`、`final-verify.mjs`、`inspect-diffs.mjs`、`script-diff.mjs`、`sync.mjs`、`verify-rewrite.mjs` | v2.1.7 仓库同步比对与复核 | 整目录移入隔离目录 |
| `.tmp/fw-pilot/arm-next/` 240 个、`.tmp/fw-pilot/arm-v2/` 237 个、`.tmp/fw-pilot/framework/` 20 个、`.tmp/fw-pilot/review/` 8 个、`.tmp/fw-pilot/_token-recon/` 16 个 | 双流程试点的两套工作树、框架副本、复核与 token 核对脚本 | 整目录移入隔离目录 |
| `.tmp/chg-007-harness/backup-orig/` 62 个 | CHG-CONV-007 harness 改造前的备份副本 | 整目录移入隔离目录 |
| `.tmp/absorb-align/` 9 个、`.tmp/acc-fix-*`、`.tmp/accept4/` 3 个、`.tmp/fw-v21/`、`.tmp/fw-v20-reset/`、`.tmp/fw-compare/`、`.tmp/fw-weight-audit/`、`.tmp/impl-p2-us1us2/`、`.tmp/mx-reconcile/`、`.tmp/p2-*`、`.tmp/gates-warn/`、`.tmp/v2-*`、`.tmp/extract-probe2/` | 各次任务的一次性探针、修补、对比与验收脚本 | 按任务目录整组移入隔离目录 |
| `.tmp/chg-007-realrun-fix/gomodcache/` 18 个 | 单次真实运行留下的 Go 模块缓存目录，内含 18 个脚本类文件 | 随任务目录移入隔离目录 |
| `.tmp/_gate-trash/` | 门禁自测失败样本的隔离目录 | 保持现状，不再扩散 |
| `.tmp/ac-tooling/fixtures/` 6 个、`.tmp/v2-p4/self/` 75 个 | 门禁与 AC 自测夹具 | 按测试代码管理，保留，不算临时脚本 |

**第三类：来源不明，列路径待确认**

| 路径 | 内容 | 结论 |
|---|---|---|
| `scripts/publish-github.ps1` | 发布源码到 GitHub 的辅助脚本，`docs/GITHUB.md:16` 有调用示例，但没有登记 owner 与复用场景 | 待确认：补 owner 与复用场景后登记，或移入隔离目录 |
| `scripts/smoke_deepseek.py` | 最小对话冒烟，文件最后修改于 2026-11-10，仓库内没有调用引用 | 待确认 |
| `scripts/verify_deepseek.py` | 验证 DeepSeek key 与模型 id，文件最后修改于 2026-11-10，仓库内没有调用引用 | 待确认 |
| `.tmp/` 顶层 26 个脚本 | 单次探针、修补、生成脚本，没有任务目录或登记信息 | 待确认：补任务号后归入第二类，或移入隔离目录 |

`.tmp/` 顶层 26 个脚本是：`add-carrier.mjs`、`apply-p1.mjs`、`apply-p1b.mjs`、`cmp.mjs`、`count-check.mjs`、`diag-r2.mjs`、`diag-r6.mjs`、`diag-r6b.mjs`、`docs-readme-cols.mjs`、`fix-fw-headers.mjs`、`fix-fw-refs.mjs`、`fix-fw-refs2.mjs`、`fold-p2p4.mjs`、`fp-status-probe.mjs`、`fw-link-check.mjs`、`gen-tree-view.mjs`、`gen-unimpl.mjs`、`probe-003-05.mjs`、`qa-check.mjs`、`qa-check2.mjs`、`qa-check3.mjs`、`rail-probe.mjs`、`restore-s7.ps1`、`rewrite-framework-paths.mjs`、`s2-b-registry.py`、`style-check.mjs`。

## 5. 禁止项

**临时脚本默认禁止创建。** 一次性校验、迁移、重命名、批量替换、临时统计、对比脚本都属于这一类；确实需要时按第 8 节做例外评估，没有评估记录不得创建。一次性动作优先用已有脚本参数或会话内命令完成，不落成文件。

**禁止在 `.tmp` 下留可复用工具。** `.tmp` 只放任务证据、检查点与经过评估的一次性例外脚本；用完移入 `E:\dsh_home\trash\pending-delete\`，保留原路径结构。`.tmp` 里出现可复用工具，按清单外脚本处理。

**清单外默认禁止创建新文档。** 临时说明、分析、对比、总结、迁移记录、会议记录都不在新文档白名单内；需要写的内容并进 3.1 的 spec、`ACCEPT`、`RETRO`、`INDEX` 增量、`TECH-DEBT` 增量或变更包内 `flow-points.md` 的 `REQ-<域>-<序号>` 行。禁止用文档替代 spec 或验收报告。

**禁止把测试用例写成临时脚本。** 单元、集成、端到端用例按 `test.md` 与 AC 组织，长期保留；不得用「测试」名义写一次性探针、对比脚本或临时统计。测试代码的判定见第 7 节。

**禁止先建后补登记。** 清单外的文档或脚本先创建再补登记，按流程事故记录；已经创建的移入隔离目录，不删除。**禁止删除任何文件。** 退役与清理只允许移入隔离目录，不允许使用 `Remove-Item`、`rm`、`del`、`rmdir`、`git clean -fdx` 等删除命令。

## 6. 判定标准

长期脚本要同时满足三条：多个需求会再次使用；有明确的 owner；有自检或断言。缺一条不得留在 4.1。长期文档要同时满足三条：路径在 3.1 或 3.3；有明确的 owner；跨需求持续维护。缺一条不得新建。

单次产出物的例外要同时满足四条：写清用途；写清现有脚本为什么不能满足；写清预计删除还是保留；写清由谁评估。缺一条不得创建。评估人默认是项目经理，涉及对外交付、安全或用户可见行为时由用户确认。

测试代码的判定看三条：能映射到 `test.md` 或某条 AC；随测试长期保留；由 `test-author` 维护。三条都满足按测试代码管理，不按临时脚本处理；缺一条就按临时脚本或清单外脚本处理。

三个例子。`scripts/run-ac.mjs` 三条全过，是长期脚本。`scripts/ac/CHG-CONV-007-realrun.mjs` 只服务一个已经结束的变更，三条不过，归入存量分类第二类。`scripts/publish-github.ps1` 没有 owner 与复用登记，归入存量分类第三类，补登记前不得作为长期脚本使用。

## 7. 测试代码与脚本的区别

单元测试、集成测试、端到端用例属于代码，不属于临时脚本。它们按 `test.md` 与 AC 组织，长期保留，不适用第 5 节的临时脚本禁令。测试代码也要挂在具体的测试点或 AC 下，不得用「测试」名义写一次性探针、对比脚本或临时统计。

`scripts/ac/` 下的 89 个 `AC-*.mjs` 是 AC 断言用例，`scripts/ac/lib/` 下的 19 个文件是测试支撑库，`scripts/ac/groups.json` 与 `scripts/ac/impact-map.json` 是调度配置，`frontend/e2e/scripts/` 下的 4 个文件是端到端运行器。它们都按测试代码管理，由 `test-author` 维护，不要求在 4.1 登记，但不得放在 `.tmp` 作为长期工具。

`backend/scripts/office_helper.py` 是产品代码，编译时嵌入后端二进制，按长期资产管理，不属于流程脚本。测试代码与产品代码的增改按各自 spec 与 scope 执行，不受第 3 节文档白名单的限制；新增测试文件仍要能指向 `test.md` 或 AC，不能成为清单外的一次性脚本。

## 8. 新增与退役流程

### 8.1 两级流程

| 类型 | 入口 | 通过条件 | 批准 | 落盘位置 |
|---|---|---|---|---|
| 单次产出物 | 默认禁止加例外评估 | 用途、现有脚本不足、删除或保留、评估人四项齐全 | 项目经理评估；涉及对外交付、安全或用户可见行为时用户确认 | `.tmp/<task-id>/`，用完移入隔离目录 |
| 长期资产 | 登记复用场景加用户确认 | 路径、用途、复用场景、owner、自检或断言五项齐全 | 用户确认 | 3.1、3.3 或 4.1，并升本文件版本号 |

### 8.2 新增

新增长期脚本，先改 4.1，写清路径、用途、跨需求复用理由、owner、自检或断言，经用户确认后升版本号，再创建文件。新增长期文档，先改 3.1 或 3.3，写清路径、产生时点、owner、可省条件，经用户确认后升版本号，再创建文件。两项都没有确认就创建，按流程事故登记。

单次例外不另建文档。评估结论写进派单卡的禁止项栏；没有派单卡时写进 `.tmp/<task-id>/checkpoint.md`。脚本只创建在 `.tmp/<task-id>/` 下，文件名带任务号，任务结束后按 8.3 移入隔离目录。例外脚本不得被别的任务引用；一旦出现第二个任务引用，按长期资产重新登记，不能继续留在 `.tmp`。

### 8.3 退役

长期脚本退役，先移入 `E:\dsh_home\trash\pending-delete\` 下与工作区相对路径一致的位置，再从 4.1 删除该行并升版本号。长期文档退役同样移入隔离目录，不删除。单次例外脚本在任务结束后移入隔离目录；任务目录里的证据与检查点可以保留到变更收口，收口后一并移入隔离目录。

退役不改变历史记录。本文件只维护当前有效清单，退役条目在版本说明里写一行「移出」及去向，不另建退役记录文档。

### 8.4 版本

本文件每次改动升版本号，版本行写在本文件首部，版本行下一行写本次改动摘要。版本摘要不另建 `CHANGELOG` 或变更记录文档，避免为了记录版本再产生一份清单外文档。

## 9. 自检清单

- [ ] 本需求新增文档是否都在 3.1 清单内
- [ ] 新增脚本是否有评估记录（单次）或 4.1 登记（长期）
- [ ] 清单内路径是否存在，未到产生时点的是否标注
- [ ] 是否有清单外的新文档或新脚本
- [ ] `.tmp` 下是否出现可复用脚本
- [ ] 每个脚本行是否有路径、用途、复用、owner、自检或断言
- [ ] 测试代码是否按第 7 节管理，没有被当成临时脚本
- [ ] 退役文件是否只移入隔离目录，没有删除
- [ ] 是否有临时说明、分析、对比、总结类文档
- [ ] 本文件版本号是否已升，变更说明是否写在首部
