# P4 · 文件与交付物 测试计划

状态：**执行证据已回写（2026-12-04；PRD AC 30/31 full，1 partial）** — 以 v11 同 SHA macOS/Windows 浏览器矩阵为当前执行证据；完整追溯覆盖与产品实现状态分开统计。
> 产品域 spec：[`../../product/P4-FILE/spec.md`](../../product/P4-FILE/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。

<!-- EVIDENCE-SUMMARY-20261204 -->
> **2026-12-04 双平台浏览器证据**：候选 `7a8a16da` 在 macOS Chrome 与 Windows Chrome 运行 `p4`、`p4-more`、`p4-paths` 场景；31 条 PRD AC 为 **30 full / 1 partial**（唯一 partial：`AC-FILE-006-02`），六个 PRD 的关键项 8/8 完整。真实证据包括附件上传/逐字节下载、错误恢复、路径越权拒绝、工作区根边界、实际生成 PDF/XLSX/PNG、重启后读取与交付物分页。正式索引与原件位置见[十域验收记录](../ten-domain-acceptance.md)。历史 CHG-LEGACY-P4-FILE 2026-11-20 归档内容保留作基线，不代表本轮结果。
> **复跑入口**：`node frontend/e2e/five/build.mjs <out>/build`；`node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p4,p4-more,p4-paths`。QA 记录平台对应同 SHA 原生与 Chrome 结果。

<!-- EVIDENCE-SUMMARY-20261120 -->
> **2026-11-20 证据汇总**：本域 9 个用例，**pass 0 / partial 4 / missing 5**；PRD 覆盖仍 **0 covered / 2 partial / 4 gap**。前端 `cd frontend && npm test`（**69/69 PASS**）、CDP `npm run test:e2e:cdp`（**11/11**，5 次）与后端 **223/223 PASS** 的交集；命令/环境见 [EVIDENCE](../../../docs/testing/EVIDENCE-20261120.md) 与 [BACKEND-EVIDENCE](../../../docs/testing/BACKEND-EVIDENCE-20261120.md)。

## 本轮实现与验收

本分类 6 个功能点均可经正式入口运行。下表列出原12月4日记为部分实现的功能点及本次核到的具体行为。[候选 `19949bd07fb5` 实测有失败，后继版本待验。](../ten-domain-acceptance.md#qualification-20261212)

| 功能点 | 核到的实现与专项 |
|---|---|
| PRD-FILE-001 | 会话右栏按类型读取正式文件列表，显示真实分页、空态及失败后原位重试。会话及来源标识在列表、预览间保持一致。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p4.mjs) |
| PRD-FILE-002 | 输入框和文件页均可提交附件；读回同一附件字节，超限、类型拒绝及重试已有专项。浏览器附件与真实落盘路径可比对。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SessionFiles.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p4-more.mjs) |
| PRD-FILE-004 | 会话文件行可预览图片和文本、打开PDF、下载原名文件并核对内容。预览、下载和失败恢复各有单独读数。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SessionFiles.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p4.mjs) |
| PRD-FILE-005 | 文件页使用会话工作区目录，正式读写校验路径归属，拒绝越界并可读取合法结果。隔离与可读文件两端取证。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SessionFiles.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p4-paths.mjs) |
| PRD-FILE-006 | 经审批的文件生成器能产生PDF、Office与图片；生成失败可追到同一任务的结果及未发布文件。阶段一已查失败任务的真实outcome、登记数和磁盘清理。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/FileApprovals.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p4-invalid-generation.mjs) |


## 1. 范围与证据口径

- 覆盖本域 6 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：component / integration / E2E；本页 §1 之前 2026-11-20 基线说明保留历史执行环境，当前 P4 E2E 通过隔离真实后端/SQLite 与浏览器执行。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p4-001"></a>
#### TC-P4-001 · PRD-FILE-001 会话文件聚合与列表

- 对应 PRD：`PRD-FILE-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从文件与交付物入口定位“会话文件聚合与列表”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-FILE-001-01` 主路径通过；`AC-FILE-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — v11 双平台真实浏览器 `AC-FILE-001-01..06` 6/6 full：空态、五文件聚合、错误时清除旧行/单次重试、来源、缺失会话 404 与真实生成/附件逐字段核对。截图和报告见[十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p4-002"></a>
#### TC-P4-002 · PRD-FILE-005 工作区目录与输出隔离

- 对应 PRD：`PRD-FILE-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从文件与交付物入口定位“工作区目录与输出隔离”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-FILE-005-01` 主路径通过；`AC-FILE-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — v11 双平台真实浏览器 `AC-FILE-005-01..05` 5/5 full：工作区持久与重载、公开范围、越权产物根拒绝、非法上传路径拒绝，以及合法根内读取/跨根 404。原生重启和文件字节核对见[十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p4-003"></a>
#### TC-P4-003 · PRD-FILE-002 上传与附件

- 对应 PRD：`PRD-FILE-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从文件与交付物入口定位“上传与附件”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-FILE-002-01` 主路径通过；`AC-FILE-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — v11 双平台真实浏览器 `AC-FILE-002-01..05` 5/5 full：真实上传/字节下载、附件引用、空与不支持类型拒绝、20 MiB 上限和整批失败后无部分写入。见[十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p4-004"></a>
#### TC-P4-004 · PRD-FILE-003 交付物卡片与列表

- 对应 PRD：`PRD-FILE-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从文件与交付物入口定位“交付物卡片与列表”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-FILE-003-01` 主路径通过；`AC-FILE-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component/integration（待接线；复用 FE-003/FE-005 用例）
- 历史执行记录：**pass** — v11 双平台真实浏览器 `AC-FILE-003-01..05` 5/5 full：工作台真实交付物、空态、六项分页集合及非法分页参数返回码均已核实。见[十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p4-005"></a>
#### TC-P4-005 · PRD-FILE-004 预览与下载

- 对应 PRD：`PRD-FILE-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从文件与交付物入口定位“预览与下载”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-FILE-004-01` 主路径通过；`AC-FILE-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component/integration（待接线；复用 FE-005 用例）
- 历史执行记录：**pass** — v11 双平台真实浏览器 `AC-FILE-004-01..06` 6/6 full：Markdown/代码/图片/PDF 分类型预览、真实下载文件名与字节、丢失文件错误恢复、路径安全和来源隔离。见[十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p4-006"></a>
#### TC-P4-006 · PRD-FILE-006 文件生成（PDF/Office/图片）

- 对应 PRD：`PRD-FILE-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从文件与交付物入口定位“文件生成（PDF/Office/图片）”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-FILE-006-01` 主路径通过；`AC-FILE-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**partial** — v11 双平台 `AC-FILE-006-01/03/04` full；`AC-FILE-006-02` 仅 partial。真实浏览器审批生成 PDF/XLSX/PNG、在期限内可读与同名去重已验证；失败路径只完成部分验收，故保留 partial。见[十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`


### 2.x 域级边界用例

<a id="tc-p4-e1"></a>
#### TC-P4-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：component/integration（待接线）
- 历史执行记录：**partial** — 2026-11-20 `cd frontend && npm test`（**69/69 PASS**）的 `frontend/src/components/RightPanel.test.tsx`（6/6）；只覆盖展示/局部路径。未覆盖：右栏交付物空/加载已测；文件域全状态未覆盖；保持 partial。

<a id="tc-p4-e2"></a>
#### TC-P4-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：component/integration（待接线）
- 历史执行记录：**partial** — 2026-11-20 `cd frontend && npm test`（**69/69 PASS**）的 `frontend/src/components/RightPanel.test.tsx`（6/6）；只覆盖展示/局部路径。未覆盖：右栏错误/重试已测；上传/下载失败未覆盖；保持 partial。

<a id="tc-p4-e3"></a>
#### TC-P4-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：component/integration（待接线）
- 历史执行记录：**missing** — 无测试落点；文件域键盘/375/权限边界未覆盖。


## 3. 验收映射（A1–A8）

> A1–A8 以下原始映射是 2026-11-20 基线；当时记录的 missing 用例状态不代表当前执行结果。2026-12-04 的 v11 双平台结果见本页 §2 用例与 §4。

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P4-NNN` | P0 主路径逐项执行；证据见各用例“当前证据”，未覆盖项仍 missing |
| A2 | `TC-P4-E1` / `TC-P4-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P4-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P4-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P4-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 历史版本的未实现与缺口

- 旧记录（按当时版本）　**unimplemented**：无（本域产品 spec 未标 unimplemented；上传/预览/生成仍 partial）。
- **当前 PRD AC 执行**：31 条双平台真实浏览器 AC **30 full / 1 partial**。历史 2026-11-20 的 9 个骨架用例数值仅为旧快照。
- 旧记录（按当时版本）　**PRD 覆盖**：5 covered / 1 partial / 0 gap；AC-FILE-006 的生成失败 AC 尚 partial。旧 `CHG-LEGACY-P4-FILE` 归档文件中的 2026-11-20 覆盖计数仍是历史值。
- **剩余缺口**：AC-FILE-006-02 的失败清理只 partial；域级综合矩阵还需继续完善，但所有六个 PRD 均有可定位的真实浏览器执行记录。
- **复跑入口**：`node frontend/e2e/five/build.mjs <out>/build`；`node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p4,p4-more,p4-paths`；本机平台对应原生启动证明见[十域验收记录](../ten-domain-acceptance.md)。
- **限制**：Chrome 使用 mock 模型，但后端、SQLite、上传文件、生成产物和重启读取均由隔离运行实例实测；P4 的单条 partial AC 不得标记为 full。
- 旧记录（按当时版本）　**不得宣称**：AC-FILE-006-02 仍 partial；不得把该项改写成 full。其他 PRD 的 trace `covered` 表示六类追溯产物和可复跑执行证据齐备，不等于所有文件能力的产品 AC 均全覆盖。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 结果写回本文件“当前证据”，并在 `../../../docs/product/TRACEABILITY.md` 更新覆盖状态。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。
